package web

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tmail "tablero/internal/mail"
	"tablero/internal/site"
	"tablero/internal/state"
	"tablero/internal/users"
)

type outbox struct {
	mu   sync.Mutex
	msgs []tmail.Message
}

func (o *outbox) Enqueue(m tmail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, m)
	return nil
}

var tokenRe = regexp.MustCompile(`(/(?:confirm|reset)/)\?t=([0-9a-f]{64})`)

func (o *outbox) link(t *testing.T) string {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.msgs) == 0 {
		t.Fatal("no letter")
	}
	m := tokenRe.FindStringSubmatch(o.msgs[len(o.msgs)-1].Body)
	if m == nil {
		t.Fatalf("no link: %q", o.msgs[len(o.msgs)-1].Body)
	}
	return m[1] + "?t=" + m[2]
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type accountEnv struct {
	ts   *httptest.Server
	box  *outbox
	clk  *testClock
	db   *state.DB
	http *http.Client
}

func newAccountEnv(t *testing.T) *accountEnv {
	t.Helper()
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &accountEnv{box: &outbox{}, clk: &testClock{t: time.Now().UTC()}, db: db}
	svc := users.New(db, e.box, users.Config{PublicURL: testPublic, Now: e.clk.now})
	acc := users.NewWeb(svc, users.WebConfig{PublicURL: "http://127.0.0.1", Key: []byte("k")})
	srv := newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic, Users: acc})
	e.ts = httptest.NewServer(acc.Middleware(srv))
	t.Cleanup(e.ts.Close)
	jar, _ := cookiejar.New(nil)
	e.http = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e
}

var hiddenRe = regexp.MustCompile(`name="(csrf|ts)" value="([^"]*)"`)

// form GETs page, waits fill on the test clock and POSTs fields with the hidden guard of the page.
func (e *accountEnv) form(t *testing.T, page, action string, fill time.Duration, fields url.Values) (*http.Response, string) {
	t.Helper()
	res, body := e.get(t, page)
	if res.StatusCode != 200 {
		t.Fatalf("GET %s: %d", page, res.StatusCode)
	}
	if fields == nil {
		fields = url.Values{}
	}
	for _, m := range hiddenRe.FindAllStringSubmatch(body, -1) {
		if !fields.Has(m[1]) {
			fields.Set(m[1], m[2])
		}
	}
	e.clk.add(fill)
	return e.post(t, action, fields)
}

func (e *accountEnv) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	res, err := e.http.Get(e.ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func (e *accountEnv) post(t *testing.T, path string, v url.Values) (*http.Response, string) {
	t.Helper()
	res, err := e.http.PostForm(e.ts.URL+path, v)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestAccountFlow(t *testing.T) {
	e := newAccountEnv(t)

	_, home := e.get(t, "/")
	if !strings.Contains(home, `<a class="who" href="/login/">login</a>`) {
		t.Error("no login link in the header")
	}
	res, _ := e.get(t, "/account/")
	if res.StatusCode != 303 || res.Header.Get("Location") != "/login/?next=/account/" {
		t.Fatalf("/account/ anonymous: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	if res, _ := e.get(t, "/login/"); res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("/login/ Cache-Control %q", res.Header.Get("Cache-Control"))
	}
	res, body := e.form(t, "/register/", "/register/", 4*time.Second, url.Values{"email": {"new@example.test"}, "password": {"password1"}})
	if res.StatusCode != 200 || !strings.Contains(body, "Если адрес верный") {
		t.Fatalf("register: %d", res.StatusCode)
	}
	confirm := e.box.link(t)

	// A GET of the link uses nothing up: only the button does.
	res, body = e.get(t, confirm)
	if res.StatusCode != 200 || !strings.Contains(body, "[ подтвердить email ]") {
		t.Fatalf("confirm page: %d", res.StatusCode)
	}
	res, body = e.form(t, confirm, "/confirm/", 0, url.Values{"t": {strings.TrimPrefix(confirm, "/confirm/?t=")}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/account/?m=confirmed" {
		t.Fatalf("confirm: %d %s %s", res.StatusCode, res.Header.Get("Location"), body)
	}

	res, body = e.get(t, "/account/?m=confirmed")
	if res.StatusCode != 200 || !strings.Contains(body, "new@example.test") || !strings.Contains(body, "Email подтверждён") {
		t.Fatalf("account: %d", res.StatusCode)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	if !strings.Contains(body, `href="/account/" aria-label="Учётная запись">~new</a>`) {
		t.Error("no ~user in the header")
	}
	if !strings.Contains(body, `<meta name="robots" content="noindex">`) {
		t.Error("account page indexable")
	}

	// Logout, then login.
	res, _ = e.form(t, "/account/", "/logout/", 0, nil)
	if res.StatusCode != 303 {
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if res, _ = e.get(t, "/account/"); res.StatusCode != 303 {
		t.Fatal("still signed in after logout")
	}
	res, body = e.form(t, "/login/", "/login/", 2*time.Second, url.Values{"email": {"new@example.test"}, "password": {"wrong-pass"}})
	if res.StatusCode != 401 || !strings.Contains(body, "неверный email или пароль") {
		t.Fatalf("bad login: %d", res.StatusCode)
	}
	res, _ = e.form(t, "/login/?next=/projects/", "/login/", 2*time.Second,
		url.Values{"email": {"new@example.test"}, "password": {"password1"}, "next": {"/projects/"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/projects/" {
		t.Fatalf("login next: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// Password change, then deletion.
	res, _ = e.form(t, "/account/", "/account/password/", 0, url.Values{"old": {"password1"}, "password": {"password2"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/account/?m=password" {
		t.Fatalf("password: %d", res.StatusCode)
	}
	res, _ = e.form(t, "/account/", "/account/delete/", 0, url.Values{"password": {"password2"}})
	if res.StatusCode != 400 {
		t.Fatalf("delete without the checkbox: %d", res.StatusCode)
	}
	res, _ = e.form(t, "/account/", "/account/delete/", 0, url.Values{"password": {"password2"}, "sure": {"1"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/login/?m=deleted" {
		t.Fatalf("delete: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, err := e.db.UserByEmail(context.Background(), "new@example.test"); err == nil {
		t.Error("user not deleted")
	}
}

func TestAccountReset(t *testing.T) {
	e := newAccountEnv(t)
	hash, _ := users.HashPassword("password1")
	e.db.CreateUser(context.Background(), state.User{Email: "r@example.test", PasswordHash: hash, ConfirmedAt: time.Now()})

	res, body := e.form(t, "/reset/", "/reset/", 3*time.Second, url.Values{"email": {"r@example.test"}})
	if res.StatusCode != 200 || !strings.Contains(body, "Если адрес верный") {
		t.Fatalf("request: %d", res.StatusCode)
	}
	link := e.box.link(t)
	tok := strings.TrimPrefix(link, "/reset/?t=")
	res, body = e.form(t, link, "/reset/", 0, url.Values{"t": {tok}, "password": {"short"}})
	if res.StatusCode != 400 || !strings.Contains(body, "от 8 символов") {
		t.Fatalf("weak: %d", res.StatusCode)
	}
	res, _ = e.form(t, link, "/reset/", 0, url.Values{"t": {tok}, "password": {"brandnew1"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/account/?m=reset" {
		t.Fatalf("reset: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ = e.get(t, link); res.StatusCode != 400 {
		t.Errorf("spent link: %d", res.StatusCode)
	}
	// Unknown address: the same answer.
	res, body = e.form(t, "/reset/", "/reset/", 3*time.Second, url.Values{"email": {"nobody@example.test"}})
	if res.StatusCode != 200 || !strings.Contains(body, "Если адрес верный") {
		t.Fatalf("unknown: %d", res.StatusCode)
	}
}

func TestAccountFormGuard(t *testing.T) {
	e := newAccountEnv(t)
	reg := url.Values{"email": {"g@example.test"}, "password": {"password1"}}
	tests := []struct {
		name   string
		mutate func(v url.Values)
		fill   time.Duration
		status int
		body   string
	}{
		{"no csrf", func(v url.Values) { v.Set("csrf", "x") }, 4 * time.Second, 400, "форма устарела"},
		{"forged time", func(v url.Values) { v.Set("ts", "1.abc") }, 4 * time.Second, 400, "форма устарела"},
		{"honeypot", func(v url.Values) { v.Set("website", "http://spam") }, 4 * time.Second, 200, "Если адрес верный"},
		{"too fast", func(url.Values) {}, 0, 200, "Если адрес верный"},
		{"old form", func(url.Values) {}, 7 * time.Hour, 400, "форма устарела"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, page := e.get(t, "/register/")
			v := url.Values{}
			for k, vs := range reg {
				v[k] = vs
			}
			for _, m := range hiddenRe.FindAllStringSubmatch(page, -1) {
				v.Set(m[1], m[2])
			}
			tt.mutate(v)
			e.clk.add(tt.fill)
			res, body := e.post(t, "/register/", v)
			if res.StatusCode != tt.status || !strings.Contains(body, tt.body) {
				t.Errorf("%d, want %d with %q", res.StatusCode, tt.status, tt.body)
			}
		})
	}
	if len(e.box.msgs) != 0 {
		t.Errorf("%d letters from rejected forms", len(e.box.msgs))
	}
	if _, err := e.db.UserByEmail(context.Background(), "g@example.test"); err == nil {
		t.Error("account created by a rejected form")
	}

	// Foreign Origin.
	_, page := e.get(t, "/login/")
	v := url.Values{"email": {"g@example.test"}, "password": {"password1"}}
	for _, m := range hiddenRe.FindAllStringSubmatch(page, -1) {
		v.Set(m[1], m[2])
	}
	e.clk.add(2 * time.Second)
	req, _ := http.NewRequest("POST", e.ts.URL+"/login/", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.test")
	res, err := e.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Errorf("foreign origin: %d", res.StatusCode)
	}
}

func TestLocalNext(t *testing.T) {
	for in, want := range map[string]string{
		"/projects/": "/projects/", "": "", "//evil.test/": "", `/\evil.test`: "", "https://evil.test/": "",
		"projects/": "", "/a?b=c": "/a?b=c",
	} {
		if got := localNext(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestNoAccountsWithoutUsers(t *testing.T) {
	srv := newSEOServer(t)
	if code := do(srv, "GET", "/login/").Code; code != 404 {
		t.Errorf("/login/ without accounts: %d", code)
	}
	if strings.Contains(do(srv, "GET", "/").Body.String(), `class="who"`) {
		t.Error("login link without accounts")
	}
}

func TestSmallForm(t *testing.T) {
	e := newAccountEnv(t)
	res, err := e.http.Post(e.ts.URL+"/login/", "multipart/form-data; boundary=x", strings.NewReader("--x--"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 415 {
		t.Errorf("multipart: %d", res.StatusCode)
	}
	res, err = e.http.Post(e.ts.URL+"/login/", "application/x-www-form-urlencoded", strings.NewReader("email="+strings.Repeat("a", 20<<10)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Errorf("large body: %d", res.StatusCode)
	}
}
