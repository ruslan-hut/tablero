package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tablero/internal/state"
)

// MinPassword is the shortest admin password accepted.
const MinPassword = 10

// HashPassword returns the bcrypt hash of an admin password.
func HashPassword(pw string) (string, error) {
	if len(pw) < MinPassword {
		return "", errors.New("password is shorter than 10 characters")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

// dummyHash is compared against when the login does not exist.
var dummyHash = func() string {
	b, _ := bcrypt.GenerateFromPassword([]byte(randomToken(16)), bcrypt.DefaultCost)
	return string(b)
}()

// NewPassword returns a random password for an admin created over MCP.
func NewPassword() string {
	return base64.RawURLEncoding.EncodeToString([]byte(randomToken(12)))[:20]
}

// --- registration (RFC 7591) ----------------------------------------------

const maxRedirectURIs = 10

// register is open by design: a client_id grants nothing without an admin's login, and redirect
// URIs, the security boundary, are validated strictly. Registrations are rate limited (429) and the
// number of stored clients is capped (503 temporarily_unavailable once purging unused ones frees
// nothing).
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "request body is not valid JSON")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > maxRedirectURIs {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "1 to 10 redirect_uris are required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !validRedirectURI(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect URIs must be https, or http on localhost: "+u)
			return
		}
	}
	// Only valid requests spend the budget: garbage must not lock out real clients.
	if now := s.now(); !s.regs.allow(now) {
		w.Header().Set("Retry-After", retrySeconds(s.regs.retryAfter(now)))
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many client registrations, try later")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if len(name) > 80 {
		name = name[:80]
	}
	c := state.Client{ID: randomToken(16), Name: name, RedirectURIs: req.RedirectURIs, CreatedAt: s.now().UTC()}
	s.regMu.Lock()
	full, err := s.clientsFull(r.Context(), c.CreatedAt)
	if err == nil && !full && c.ID != "" {
		err = s.db.SaveClient(r.Context(), c)
	}
	s.regMu.Unlock()
	switch {
	case full:
		w.Header().Set("Retry-After", retrySeconds(purgeAtCapAge))
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "client registry is full, try later")
		return
	case c.ID == "" || err != nil:
		oauthError(w, http.StatusInternalServerError, "server_error", "registration store failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        c.CreatedAt.Unix(),
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}

// purgeAtCapAge is how old an unused client must be to be dropped when the registry is full: shorter
// than state.UnusedClientAge, so a flood of registrations (10/h) cannot keep the cap filled for a day.
const purgeAtCapAge = time.Hour

// clientsFull reports whether MaxClients are stored even after purging clients unused for
// purgeAtCapAge.
func (s *Server) clientsFull(ctx context.Context, now time.Time) (bool, error) {
	n, err := s.db.CountClients(ctx)
	if err != nil || n < s.cfg.MaxClients {
		return false, err
	}
	if _, err := s.db.PurgeUnusedClients(ctx, now.Add(-purgeAtCapAge)); err != nil {
		return false, err
	}
	n, err = s.db.CountClients(ctx)
	return err == nil && n >= s.cfg.MaxClients, err
}

func retrySeconds(d time.Duration) string { return strconv.Itoa(int(math.Ceil(d.Seconds()))) }

// validRedirectURI admits https anywhere and plain http only on loopback; no fragments.
func validRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// --- authorize ------------------------------------------------------------

type authzParams struct {
	ResponseType, ClientID, RedirectURI, State, Challenge, Method, Scope, Resource string
}

func readAuthz(get func(string) string) authzParams {
	return authzParams{
		ResponseType: get("response_type"), ClientID: get("client_id"), RedirectURI: get("redirect_uri"),
		State: get("state"), Challenge: get("code_challenge"), Method: get("code_challenge_method"),
		Scope: get("scope"), Resource: get("resource"),
	}
}

// validate checks the request against the registered client. A bad client_id or redirect_uri shows
// an error page and never redirects (that would be an open redirect).
func (s *Server) validate(w http.ResponseWriter, r *http.Request, p authzParams) (state.Client, bool) {
	c, err := s.db.Client(r.Context(), p.ClientID)
	if err != nil {
		renderFatal(w, "Неизвестное приложение: client_id не зарегистрирован.")
		return state.Client{}, false
	}
	ok := false
	for _, u := range c.RedirectURIs {
		ok = ok || u == p.RedirectURI
	}
	if !ok {
		renderFatal(w, "Адрес возврата не совпадает с зарегистрированным.")
		return state.Client{}, false
	}
	if p.ResponseType != "code" {
		redirectBack(w, r, p, url.Values{"error": {"unsupported_response_type"}})
		return state.Client{}, false
	}
	if p.Challenge == "" || p.Method != "S256" {
		redirectBack(w, r, p, url.Values{"error": {"invalid_request"}, "error_description": {"PKCE with code_challenge_method=S256 is required"}})
		return state.Client{}, false
	}
	return c, true
}

func (s *Server) authorizePage(w http.ResponseWriter, r *http.Request) {
	p := readAuthz(r.URL.Query().Get)
	if c, ok := s.validate(w, r, p); ok {
		renderForm(w, c, p, "", "")
	}
}

func (s *Server) authorizeSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderFatal(w, "Некорректный запрос.")
		return
	}
	p := readAuthz(r.PostForm.Get)
	c, ok := s.validate(w, r, p)
	if !ok {
		return
	}
	login := strings.ToLower(strings.TrimSpace(r.PostForm.Get("login")))
	pw := r.PostForm.Get("password")
	if login == "" || pw == "" {
		renderForm(w, c, p, login, "Укажите логин и пароль.")
		return
	}
	a, err := s.admins.Check(r.Context(), login, pw)
	switch {
	case errors.Is(err, ErrTooMany):
		renderForm(w, c, p, login, "Слишком много попыток. Попробуйте позже.")
		return
	case err != nil:
		renderForm(w, c, p, login, "Неверный логин или пароль.")
		return
	}
	now := s.now()
	code := s.codes.issue(authCode{clientID: p.ClientID, redirectURI: p.RedirectURI, challenge: p.Challenge, login: a.Login}, now)
	if code == "" {
		renderFatal(w, "Сервис временно недоступен.")
		return
	}
	redirectBack(w, r, p, url.Values{"code": {code}})
}

// redirectBack sends the browser to the client's redirect URI with params plus state.
func redirectBack(w http.ResponseWriter, r *http.Request, p authzParams, params url.Values) {
	target, err := url.Parse(p.RedirectURI)
	if err != nil {
		renderFatal(w, "Некорректный адрес возврата.")
		return
	}
	q := target.Query()
	maps.Copy(q, params)
	if p.State != "" {
		q.Set("state", p.State)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// --- token ------------------------------------------------------------------

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.tokenCode(w, r)
	case "refresh_token":
		s.tokenRefresh(w, r)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "supported: authorization_code, refresh_token")
	}
}

func (s *Server) tokenCode(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	clientID, code, verifier, redirectURI := f.Get("client_id"), f.Get("code"), f.Get("code_verifier"), f.Get("redirect_uri")
	if clientID == "" || code == "" || verifier == "" || redirectURI == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "client_id, code, code_verifier and redirect_uri are required")
		return
	}
	if _, err := s.db.Client(r.Context(), clientID); err != nil {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client_id")
		return
	}
	ac, ok := s.codes.consume(code, s.now())
	if !ok {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "authorization code is invalid, expired or already used")
		return
	}
	if ac.clientID != clientID || ac.redirectURI != redirectURI {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "code was issued to a different client or redirect_uri")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(ac.challenge)) != 1 {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}
	if a, err := s.db.Admin(r.Context(), ac.login); err != nil || a.Disabled {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "admin is disabled or gone")
		return
	}
	now := s.now().UTC()
	refresh := randomToken(32)
	sess := state.Session{ID: randomToken(12), Admin: ac.login, ClientID: clientID, CreatedAt: now, ExpiresAt: now.Add(s.cfg.RefreshTTL)}
	if refresh == "" || sess.ID == "" || s.db.CreateSession(r.Context(), sess, hashToken(refresh)) != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "failed to start session")
		return
	}
	s.writeTokens(w, sess, refresh)
}

// tokenRefresh rotates the refresh token: the presented one is spent, a new one is returned.
func (s *Server) tokenRefresh(w http.ResponseWriter, r *http.Request) {
	old := r.PostForm.Get("refresh_token")
	if old == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}
	sess, err := s.db.SessionByRefresh(r.Context(), hashToken(old))
	if errors.Is(err, state.ErrNotFound) && s.db.RevokeReplayed(r.Context(), hashToken(old)) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token was already used; the session is revoked")
		return
	}
	if err != nil || !sess.Active(s.now()) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is invalid, used, expired or revoked")
		return
	}
	if cid := r.PostForm.Get("client_id"); cid != "" && cid != sess.ClientID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token was issued to a different client")
		return
	}
	if a, err := s.db.Admin(r.Context(), sess.Admin); err != nil || a.Disabled {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "admin is disabled or gone")
		return
	}
	next := randomToken(32)
	sess.ExpiresAt = s.now().UTC().Add(s.cfg.RefreshTTL)
	if next == "" || s.db.RotateRefresh(r.Context(), sess.ID, hashToken(old), hashToken(next), sess.ExpiresAt) != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token was already used")
		return
	}
	s.writeTokens(w, sess, next)
}

func (s *Server) writeTokens(w http.ResponseWriter, sess state.Session, refresh string) {
	access, err := s.accessToken(sess)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "failed to issue token")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int64(s.cfg.AccessTTL / time.Second),
		"refresh_token": refresh,
	})
}

// revoke is RFC 7009 for refresh tokens: the whole session ends. Unknown tokens answer 200 too.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return
	}
	if sess, err := s.db.SessionByRefresh(r.Context(), hashToken(r.PostForm.Get("token"))); err == nil {
		_ = s.db.RevokeSession(r.Context(), sess.ID)
	}
	w.WriteHeader(http.StatusOK)
}

// --- login page ---------------------------------------------------------------

type formData struct {
	Client   string
	Redirect string
	Login    string
	Error    string
	Fatal    bool
	Hidden   map[string]string
}

func renderForm(w http.ResponseWriter, c state.Client, p authzParams, login, errMsg string) {
	name := c.Name
	if name == "" {
		name = "MCP-клиент"
	}
	host := p.RedirectURI
	if u, err := url.Parse(p.RedirectURI); err == nil {
		host = u.Host
	}
	writePage(w, http.StatusOK, formData{Client: name, Redirect: host, Login: login, Error: errMsg, Hidden: map[string]string{
		"response_type": p.ResponseType, "client_id": p.ClientID, "redirect_uri": p.RedirectURI, "state": p.State,
		"code_challenge": p.Challenge, "code_challenge_method": p.Method, "scope": p.Scope, "resource": p.Resource,
	}})
}

func renderFatal(w http.ResponseWriter, msg string) {
	writePage(w, http.StatusBadRequest, formData{Error: msg, Fatal: true})
}

func writePage(w http.ResponseWriter, status int, d formData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", loginCSP)
	w.WriteHeader(status)
	_ = loginTmpl.Execute(w, d)
}

// loginTmpl is self-contained and in the site's TTY look; html/template escapes client values.
var loginTmpl = template.Must(template.New("login").Parse(loginPage))

// loginCSP allows only the page's own <style> block (by hash). No form-action: browsers apply it to
// the redirect to the client after the POST.
var loginCSP = func() string {
	css := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(loginPage)[1]
	sum := sha256.Sum256([]byte(css))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		"base-uri 'none'; frame-ancestors 'none'"
}()

const loginPage = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex">
<title>login · programmer.com.ua</title>
<style>
:root { --bg: #f5f4ee; --fg: #1c1f1a; --dim: #5a6355; --accent: #16702a; --line: #9aa094; }
@media (prefers-color-scheme: dark) { :root { --bg: #0f120f; --fg: #d5ddd0; --dim: #8d9987; --accent: #7fe05f; --line: #3a4635; } }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: var(--bg); color: var(--fg);
  font: 15px/1.6 "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
main { width: min(28rem, calc(100vw - 2rem)); border: 1px solid var(--line); padding: 16px 20px; }
h1 { margin: 0 0 8px; font-size: inherit; color: var(--accent); }
p { margin: 0 0 12px; }
.dim { color: var(--dim); }
.err { color: var(--accent); font-weight: 700; }
label { display: block; margin-bottom: 12px; color: var(--dim); }
input { display: block; width: 100%; box-sizing: border-box; margin-top: 4px; padding: 6px 2px; font: inherit; color: var(--fg);
  background: transparent; border: 0; border-bottom: 1px solid var(--dim); border-radius: 0; }
input:focus { outline: none; border-bottom-color: var(--accent); }
button { margin-top: 4px; padding: 6px 12px; font: inherit; color: var(--fg); background: transparent; border: 1px solid var(--line); cursor: pointer; }
button:hover, button:focus-visible { color: var(--accent); border-color: var(--accent); }
</style>
</head>
<body>
<main>
<h1>$ sudo tablero-mcp</h1>
{{if .Fatal}}
<p class="err">{{.Error}}</p>
<p class="dim">Вернитесь в приложение и подключитесь заново.</p>
{{else}}
<p><strong>{{.Client}}</strong> <span class="dim">запрашивает доступ администратора к контенту сайта (MCP).
Ответ уйдёт на</span> <strong>{{.Redirect}}</strong><span class="dim"> — разрешайте, только если это ваш клиент.</span></p>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
<form method="post" action="authorize">
{{range $k, $v := .Hidden}}{{if $v}}<input type="hidden" name="{{$k}}" value="{{$v}}">
{{end}}{{end}}<label>login
<input type="text" name="login" value="{{.Login}}" required autofocus autocomplete="username" autocapitalize="off" spellcheck="false"></label>
<label>password
<input type="password" name="password" required autocomplete="current-password"></label>
<button type="submit">[ войти и разрешить ]</button>
</form>
<p class="dim">Если подключение начали не вы — закройте страницу.</p>
{{end}}
</main>
</body>
</html>
`
