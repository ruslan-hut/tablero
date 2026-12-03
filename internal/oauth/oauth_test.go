package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"tablero/internal/state"
)

type flow struct {
	t      *testing.T
	ts     *httptest.Server
	db     *state.DB
	client *http.Client
	s      *Server
	id     string
}

const redirect = "http://localhost:33418/callback"

func newFlow(t *testing.T) *flow { t.Helper(); return newFlowWith(t, nil) }

// newFlowWith lets the test adjust the config before the server is built.
func newFlowWith(t *testing.T, adjust func(*Config)) *flow {
	t.Helper()
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAdmin(context.Background(), "ruslan", "Руслан", hash); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	cfg := Config{PublicURL: ts.URL, Secret: []byte("test-secret"), AccessTTL: time.Minute, RefreshTTL: time.Hour}
	if adjust != nil {
		adjust(&cfg)
	}
	s := New(cfg, db)
	s.Register(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := FromContext(r.Context())
		io.WriteString(w, id.Login+"/"+id.Client)
	}))
	c := ts.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &flow{t: t, ts: ts, db: db, client: c, s: s}
}

func (f *flow) postForm(path string, v url.Values) (*http.Response, map[string]any) {
	f.t.Helper()
	res, err := f.client.PostForm(f.ts.URL+path, v)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{"body": string(b)}
	}
	return res, out
}

func (f *flow) register() {
	f.t.Helper()
	res, err := f.client.Post(f.ts.URL+"/oauth/register", "application/json",
		strings.NewReader(`{"client_name":"Claude Code","redirect_uris":["`+redirect+`"]}`))
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusCreated {
		f.t.Fatalf("register: %d %v", res.StatusCode, err)
	}
	f.id = out.ClientID
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// login posts the authorize form and returns the redirect target (code or error) or the page.
func (f *flow) login(login, pw, verifier string) (*url.URL, string) {
	f.t.Helper()
	res, out := f.postForm("/oauth/authorize", url.Values{
		"response_type": {"code"}, "client_id": {f.id}, "redirect_uri": {redirect}, "state": {"st"},
		"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"}, "login": {login}, "password": {pw},
	})
	if res.StatusCode != http.StatusFound {
		body, _ := out["body"].(string)
		return nil, body
	}
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		f.t.Fatal(err)
	}
	return u, ""
}

func (f *flow) mcp(token string) (int, string) {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.ts.URL+"/mcp", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusUnauthorized && !strings.Contains(res.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		f.t.Error("401 without the resource_metadata challenge")
	}
	return res.StatusCode, string(b)
}

func TestFlow(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()

	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server", "/oauth/.well-known/oauth-authorization-server"} {
		res, err := f.client.Get(f.ts.URL + p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %v", p, res, err)
		}
		res.Body.Close()
	}
	if code, _ := f.mcp(""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	f.register()

	res, err := f.client.Get(f.ts.URL + "/oauth/authorize?" + url.Values{"response_type": {"code"}, "client_id": {f.id},
		"redirect_uri": {"https://evil.example/cb"}, "code_challenge": {"x"}, "code_challenge_method": {"S256"}}.Encode())
	if err != nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("foreign redirect_uri must not redirect: %v", res.StatusCode)
	}

	if _, page := f.login("ruslan", "wrong password", "v1"); !strings.Contains(page, "Неверный логин или пароль") {
		t.Fatalf("wrong password page: %s", page)
	}
	const verifier = "verifier-0123456789-0123456789-0123456789"
	u, page := f.login("ruslan", "correct horse", verifier)
	if u == nil || u.Query().Get("state") != "st" || u.Query().Get("code") == "" {
		t.Fatalf("login: %v %s", u, page)
	}
	code := u.Query().Get("code")

	tok := url.Values{"grant_type": {"authorization_code"}, "client_id": {f.id}, "code": {code}, "redirect_uri": {redirect}}
	tok.Set("code_verifier", "wrong-verifier")
	if res, out := f.postForm("/oauth/token", tok); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %v", out)
	}
	// The code is spent by the failed attempt: start over.
	u, _ = f.login("ruslan", "correct horse", verifier)
	tok.Set("code", u.Query().Get("code"))
	tok.Set("code_verifier", verifier)
	res, out := f.postForm("/oauth/token", tok)
	if res.StatusCode != 200 || out["access_token"] == nil || out["refresh_token"] == nil {
		t.Fatalf("token: %v", out)
	}
	if res, _ := f.postForm("/oauth/token", tok); res.StatusCode != 400 {
		t.Fatal("code reused")
	}
	access, refresh := out["access_token"].(string), out["refresh_token"].(string)
	if code, body := f.mcp(access); code != 200 || body != "ruslan/Claude Code" {
		t.Fatalf("mcp with token: %d %s", code, body)
	}
	if code, _ := f.mcp(access + "x"); code != 401 {
		t.Fatalf("tampered token: %d", code)
	}

	// Refresh rotates: the old refresh token is spent.
	res, out = f.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {f.id}})
	if res.StatusCode != 200 || out["refresh_token"] == refresh {
		t.Fatalf("refresh: %v", out)
	}
	access2, refresh2 := out["access_token"].(string), out["refresh_token"].(string)
	if code, _ := f.mcp(access2); code != 200 {
		t.Fatalf("new access: %d", code)
	}
	// Replaying the spent refresh token means it leaked: the whole session is revoked.
	if res, out := f.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}); res.StatusCode != 400 ||
		!strings.Contains(out["error_description"].(string), "session is revoked") {
		t.Fatalf("old refresh: %v", out)
	}
	if code, _ := f.mcp(access2); code != 401 {
		t.Fatalf("access after replay: %d", code)
	}
	if res, _ := f.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}}); res.StatusCode != 400 {
		t.Fatal("refresh of a replayed session accepted")
	}

	// A fresh sign-in for the revocation checks.
	u, _ = f.login("ruslan", "correct horse", verifier)
	tok.Set("code", u.Query().Get("code"))
	_, out = f.postForm("/oauth/token", tok)
	access2, refresh2 = out["access_token"].(string), out["refresh_token"].(string)

	// Revoking the session stops access and refresh tokens at once.
	sessions, _ := f.db.Sessions(ctx, "ruslan", true)
	if len(sessions) != 1 || sessions[0].ClientName != "Claude Code" {
		t.Fatalf("sessions %+v", sessions)
	}
	if err := f.db.RevokeSession(ctx, sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.mcp(access2); code != 401 {
		t.Fatalf("revoked access: %d", code)
	}
	if res, _ := f.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}}); res.StatusCode != 400 {
		t.Fatal("revoked refresh accepted")
	}

	// RFC 7009 revocation and a disabled admin.
	u, _ = f.login("ruslan", "correct horse", verifier)
	tok.Set("code", u.Query().Get("code"))
	_, out = f.postForm("/oauth/token", tok)
	access3, refresh3 := out["access_token"].(string), out["refresh_token"].(string)
	if res, _ := f.postForm("/oauth/revoke", url.Values{"token": {refresh3}}); res.StatusCode != 200 {
		t.Fatal("revoke endpoint")
	}
	if code, _ := f.mcp(access3); code != 401 {
		t.Fatalf("access after /oauth/revoke: %d", code)
	}
	u, _ = f.login("ruslan", "correct horse", verifier)
	tok.Set("code", u.Query().Get("code"))
	_, out = f.postForm("/oauth/token", tok)
	// A new password ends existing sessions.
	hash, _ := HashPassword("another horse")
	if err := f.db.SetPassword(ctx, "ruslan", hash); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.mcp(out["access_token"].(string)); code != 401 {
		t.Fatalf("access after passwd: %d", code)
	}
	u, _ = f.login("ruslan", "another horse", verifier)
	tok.Set("code", u.Query().Get("code"))
	_, out = f.postForm("/oauth/token", tok)
	if err := f.db.SetDisabled(ctx, "ruslan", true); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.mcp(out["access_token"].(string)); code != 401 {
		t.Fatalf("disabled admin: %d", code)
	}
	if _, page := f.login("ruslan", "another horse", verifier); !strings.Contains(page, "Неверный логин или пароль") {
		t.Fatal("disabled admin signed in")
	}
	tok.Del("redirect_uri")
	if res, _ := f.postForm("/oauth/token", tok); res.StatusCode != 400 {
		t.Fatal("token without redirect_uri")
	}
}

func TestAuthorizeRequests(t *testing.T) {
	f := newFlow(t)
	f.register()
	tests := []struct {
		name   string
		params url.Values
		status int
		want   string
	}{
		{"без PKCE", url.Values{"response_type": {"code"}, "redirect_uri": {redirect}}, http.StatusFound, "error=invalid_request"},
		{"plain PKCE", url.Values{"response_type": {"code"}, "redirect_uri": {redirect}, "code_challenge": {"x"}, "code_challenge_method": {"plain"}}, http.StatusFound, "error=invalid_request"},
		{"token flow", url.Values{"response_type": {"token"}, "redirect_uri": {redirect}, "code_challenge": {"x"}, "code_challenge_method": {"S256"}}, http.StatusFound, "unsupported_response_type"},
		{"неизвестный клиент", url.Values{"client_id": {"nope"}, "response_type": {"code"}, "redirect_uri": {redirect}}, http.StatusBadRequest, "client_id не зарегистрирован"},
		{"форма входа", url.Values{"response_type": {"code"}, "redirect_uri": {redirect}, "code_challenge": {"x"}, "code_challenge_method": {"S256"}}, http.StatusOK, "localhost:33418"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.params.Has("client_id") {
				tt.params.Set("client_id", f.id)
			}
			res, err := f.client.Get(f.ts.URL + "/oauth/authorize?" + tt.params.Encode())
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.status)
			}
			if got := res.Header.Get("Location") + string(b); !strings.Contains(got, tt.want) {
				t.Errorf("%s, want %q", got, tt.want)
			}
		})
	}
}

func TestRegisterRedirects(t *testing.T) {
	f := newFlow(t)
	tests := []struct {
		uri    string
		status int
	}{
		{"https://claude.ai/api/mcp/auth_callback", 201},
		{"http://127.0.0.1:5000/cb", 201},
		{"http://example.com/cb", 400},
		{"https://example.com/cb#frag", 400},
		{"javascript:alert(1)", 400},
	}
	for _, tt := range tests {
		res, err := f.client.Post(f.ts.URL+"/oauth/register", "application/json", strings.NewReader(`{"redirect_uris":["`+tt.uri+`"]}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tt.status {
			t.Errorf("%s: %d, want %d", tt.uri, res.StatusCode, tt.status)
		}
	}
}

func TestLockout(t *testing.T) {
	f := newFlow(t)
	f.register()
	for range maxFails {
		f.login("ruslan", "wrong password", "v")
	}
	if _, page := f.login("ruslan", "correct horse", "v"); !strings.Contains(page, "Слишком много попыток") {
		t.Fatal("not locked after 5 failures")
	}
}
