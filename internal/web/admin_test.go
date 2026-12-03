package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"tablero/internal/files"
	"tablero/internal/oauth"
	"tablero/internal/site"
	"tablero/internal/state"
	"tablero/internal/users"
)

type adminEnv struct {
	*accountEnv
	files *files.Store
}

func newAdminEnv(t *testing.T, fileBytes int64) *adminEnv {
	t.Helper()
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &accountEnv{box: &outbox{}, clk: &testClock{t: time.Now().UTC()}, db: db}
	svc := users.New(db, e.box, users.Config{PublicURL: testPublic, Now: e.clk.now})
	acc := users.NewWeb(svc, users.WebConfig{PublicURL: "http://127.0.0.1", Key: []byte("k")})
	archive := testArchive(t)
	srv := newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic, Users: acc, Files: archive,
		Admin: &AdminOptions{Admins: oauth.NewAdmins(db), DB: db, FileBytes: fileBytes}})
	e.ts = httptest.NewServer(acc.Middleware(srv))
	t.Cleanup(e.ts.Close)
	jar, _ := cookiejar.New(nil)
	e.http = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	hash, err := oauth.HashPassword("admin-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAdmin(context.Background(), "ruslan", "Руслан", hash); err != nil {
		t.Fatal(err)
	}
	return &adminEnv{accountEnv: e, files: archive}
}

func (e *adminEnv) login(t *testing.T) {
	t.Helper()
	res, body := e.form(t, "/admin/login/", "/admin/login/", 0, url.Values{"login": {"ruslan"}, "password": {"admin-password"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/admin/users/" {
		t.Fatalf("admin login: %d %s %s", res.StatusCode, res.Header.Get("Location"), body)
	}
}

// upload GETs page for the guard fields and POSTs them, then fields, then the file as multipart.
func (e *adminEnv) upload(t *testing.T, page string, fields map[string]string, name string, data []byte) (*http.Response, string) {
	t.Helper()
	_, body := e.get(t, page)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, m := range hiddenRe.FindAllStringSubmatch(body, 2) {
		mw.WriteField(m[1], m[2])
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	res, err := e.http.Post(e.ts.URL+"/admin/files/upload/", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func (e *adminEnv) audit(t *testing.T, tool string) state.AuditEntry {
	t.Helper()
	log, err := e.db.AuditLog(context.Background(), "", tool, 1)
	if err != nil || len(log) == 0 {
		t.Fatalf("no audit entry %s: %v", tool, err)
	}
	return log[0]
}

func TestAdminSignIn(t *testing.T) {
	e := newAdminEnv(t, 1<<10)
	ctx := context.Background()

	res, _ := e.get(t, "/admin/users/?f=active")
	if res.StatusCode != 303 || res.Header.Get("Location") != "/admin/login/?next=%2Fadmin%2Fusers%2F%3Ff%3Dactive" {
		t.Fatalf("anonymous: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, body := e.get(t, "/admin/login/")
	if res.Header.Get("X-Robots-Tag") == "" || !strings.Contains(body, `content="noindex"`) || res.Header.Get("Cache-Control") != "no-store" {
		t.Error("admin login page indexable or cacheable")
	}
	_, robots := e.get(t, "/robots.txt")
	if !strings.Contains(robots, "Disallow: /admin/") {
		t.Error("robots.txt does not disallow /admin/")
	}

	// A site visitor's account is not an admin.
	hash, _ := hashPw(t)
	e.db.CreateUser(ctx, state.User{Email: "ruslan@example.test", PasswordHash: hash, ConfirmedAt: time.Now()})
	res, _ = e.form(t, "/admin/login/", "/admin/login/", 0, url.Values{"login": {"ruslan@example.test"}, "password": {"password1"}})
	if res.StatusCode != 401 {
		t.Errorf("visitor credentials: %d", res.StatusCode)
	}
	res, _ = e.form(t, "/admin/login/", "/admin/login/", 0, url.Values{"login": {"ruslan"}, "password": {"wrong-password"}})
	if res.StatusCode != 401 {
		t.Errorf("wrong password: %d", res.StatusCode)
	}
	res, _ = e.post(t, "/admin/login/", url.Values{"login": {"ruslan"}, "password": {"admin-password"}})
	if res.StatusCode != 400 {
		t.Errorf("no csrf: %d", res.StatusCode)
	}
	res, _ = e.form(t, "/admin/login/", "/admin/login/", 0,
		url.Values{"login": {"ruslan"}, "password": {"admin-password"}, "next": {"https://evil.test/"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/admin/users/" {
		t.Fatalf("login: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "__Host-adm" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/" || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("admin cookie %+v", cookie)
	}

	// The session is one of the admin's sessions: listed, ended by disabling the admin.
	ss, _ := e.db.Sessions(ctx, "ruslan", true)
	if len(ss) != 1 || ss[0].ClientID != oauth.WebClient {
		t.Fatalf("sessions %+v", ss)
	}
	if res, _ := e.get(t, "/admin/users/"); res.StatusCode != 200 {
		t.Fatalf("signed in: %d", res.StatusCode)
	}
	if err := e.db.CreateAdmin(ctx, "other", "", hash); err != nil {
		t.Fatal(err)
	}
	e.db.SetDisabled(ctx, "ruslan", true)
	if res, _ := e.get(t, "/admin/users/"); res.StatusCode != 303 {
		t.Errorf("disabled admin still in: %d", res.StatusCode)
	}
	e.db.SetDisabled(ctx, "ruslan", false)

	e.login(t)
	res, _ = e.form(t, "/admin/users/", "/admin/logout/", 0, nil)
	if res.StatusCode != 303 || res.Header.Get("Location") != "/admin/login/?m=out" {
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if res, _ := e.get(t, "/admin/users/"); res.StatusCode != 303 {
		t.Error("still in after logout")
	}
}

func TestAdminUsers(t *testing.T) {
	e := newAdminEnv(t, 1<<10)
	ctx := context.Background()
	now := time.Now().UTC()
	wp, _ := e.db.CreateUser(ctx, state.User{Email: "wp@example.test", Login: "wpuser", Source: state.SourceWP, PasswordHash: "x",
		ConfirmedAt: now.AddDate(-5, 0, 0), AccessUntil: now.AddDate(0, 1, 0)})
	fresh, _ := e.db.CreateUser(ctx, state.User{Email: "fresh@example.test", PasswordHash: "x"})
	off, _ := e.db.CreateUser(ctx, state.User{Email: "off@example.test", PasswordHash: "x", ConfirmedAt: now, Disabled: true})
	e.db.TouchLogin(ctx, wp.ID, now)
	e.db.LogDownload(ctx, wp.ID, "conf/1Cv8_25_2_0.cf", now)
	e.login(t)

	for _, tt := range []struct {
		query     string
		want, not []string
	}{
		{"", []string{"wp@example.test", "fresh@example.test", "off@example.test", "wpuser"}, nil},
		{"?f=active", []string{"wp@example.test"}, []string{"fresh@", "off@"}},
		{"?f=disabled", []string{"off@example.test"}, []string{"wp@", "fresh@"}},
		{"?f=unconfirmed", []string{"fresh@example.test"}, []string{"wp@", "off@"}},
		{"?q=wpus", []string{"wp@example.test"}, []string{"fresh@", "off@"}},
	} {
		res, body := e.get(t, "/admin/users/"+tt.query)
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d", tt.query, res.StatusCode)
		}
		for _, w := range tt.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: no %q", tt.query, w)
			}
		}
		for _, n := range tt.not {
			if strings.Contains(body, n) {
				t.Errorf("%s: has %q", tt.query, n)
			}
		}
	}
	card := "/admin/users/" + strconv.FormatInt(wp.ID, 10) + "/"
	if _, body := e.get(t, card); !strings.Contains(body, "conf/1Cv8_25_2_0.cf") || !strings.Contains(body, now.Format("2006-01-02 15:04")) {
		t.Error("card: no download or last sign-in")
	}

	until := now.AddDate(0, 2, 0).Format(time.DateOnly)
	path := func(u state.User, action string) string {
		return "/admin/users/" + strconv.FormatInt(u.ID, 10) + "/" + action + "/"
	}
	tests := []struct {
		name   string
		user   state.User
		action string
		fields url.Values
		code   int
		tool   string
		check  func(t *testing.T, u state.User, err error)
	}{
		{"grant", fresh, "grant", url.Values{"until": {until}}, 303, "grant_access", func(t *testing.T, u state.User, _ error) {
			if u.AccessUntil.Format(time.DateOnly) != until {
				t.Errorf("access until %v", u.AccessUntil)
			}
		}},
		{"grant past", fresh, "grant", url.Values{"until": {"2020-01-01"}}, 400, "grant_access", nil},
		{"revoke", wp, "revoke", nil, 303, "revoke_access", func(t *testing.T, u state.User, _ error) {
			if u.HasAccess(time.Now().Add(time.Second)) {
				t.Error("access not revoked")
			}
		}},
		{"disable", wp, "disable", nil, 303, "disable_user", func(t *testing.T, u state.User, _ error) {
			if !u.Disabled {
				t.Error("not disabled")
			}
		}},
		{"enable", off, "enable", nil, 303, "enable_user", func(t *testing.T, u state.User, _ error) {
			if u.Disabled {
				t.Error("still disabled")
			}
		}},
		{"resend", fresh, "resend", nil, 303, "resend_confirmation", func(t *testing.T, _ state.User, _ error) {
			e.box.link(t)
		}},
		{"delete wrong confirm", off, "delete", url.Values{"confirm": {"wp@example.test"}}, 400, "delete_user", nil},
		{"delete", off, "delete", url.Values{"confirm": {"OFF@example.test"}}, 303, "delete_user", func(t *testing.T, _ state.User, err error) {
			if err == nil {
				t.Error("user still there")
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card := "/admin/users/" + strconv.FormatInt(tt.user.ID, 10) + "/"
			res, body := e.form(t, card, path(tt.user, tt.action), 0, tt.fields)
			if res.StatusCode != tt.code {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
			a := e.audit(t, tt.tool)
			if a.Admin != "ruslan" || a.Client != oauth.WebClient || !strings.HasPrefix(a.Object, strconv.FormatInt(tt.user.ID, 10)) || (a.Error == "") != (tt.code == 303) {
				t.Errorf("audit %+v", a)
			}
			if tt.check != nil {
				u, err := e.db.UserByID(ctx, tt.user.ID)
				tt.check(t, u, err)
			}
		})
	}

	// Without the CSRF fields nothing changes.
	res, _ := e.post(t, path(wp, "enable"), url.Values{})
	if u, _ := e.db.UserByID(ctx, wp.ID); res.StatusCode != 400 || !u.Disabled {
		t.Errorf("no csrf: %d, disabled %v", res.StatusCode, u.Disabled)
	}
}

func TestAdminFiles(t *testing.T) {
	e := newAdminEnv(t, 64)
	e.login(t)

	_, body := e.get(t, "/admin/files/")
	if !strings.Contains(body, "conf/1Cv8_25_2_0.cf") || !strings.Contains(body, "tools/readme.txt") {
		t.Fatal("files list incomplete")
	}

	data := []byte("new configuration")
	res, body := e.upload(t, "/admin/files/", map[string]string{"path": "conf/new.cf", "version": "1.0", "access": "simple"}, "local.cf", data)
	if res.StatusCode != 303 || res.Header.Get("Location") != "/admin/files/edit/?p=conf%2Fnew.cf&m=uploaded" {
		t.Fatalf("upload: %d %s", res.StatusCode, body)
	}
	sum := sha256.Sum256(data)
	got, ok := e.files.Get("conf/new.cf")
	if !ok || got.SHA256 != hex.EncodeToString(sum[:]) || got.Size != int64(len(data)) || got.Access != files.Simple ||
		got.Version != "1.0" || got.Title != "new.cf" || got.Date != files.Today(time.Now()) {
		t.Fatalf("entry %+v", got)
	}
	if a := e.audit(t, "add_file"); a.Object != "conf/new.cf" || a.Client != oauth.WebClient || a.Error != "" {
		t.Errorf("audit %+v", a)
	}

	// The path defaults to the file name; an existing one is not overwritten silently.
	if res, _ := e.upload(t, "/admin/files/", nil, "plain.txt", []byte("x")); res.StatusCode != 303 {
		t.Errorf("upload by name: %d", res.StatusCode)
	}
	if _, ok := e.files.Get("plain.txt"); !ok {
		t.Error("no plain.txt")
	}
	if res, _ := e.upload(t, "/admin/files/", map[string]string{"path": "conf/new.cf"}, "x.cf", []byte("other")); res.StatusCode != 400 {
		t.Errorf("duplicate: %d", res.StatusCode)
	}
	if res, _ := e.upload(t, "/admin/files/", map[string]string{"path": "../etc/passwd"}, "x", []byte("x")); res.StatusCode != 400 {
		t.Errorf("bad path: %d", res.StatusCode)
	}
	if res, _ := e.upload(t, "/admin/files/", map[string]string{"path": "big.bin"}, "big.bin", bytes.Repeat([]byte("x"), 65)); res.StatusCode != 413 {
		t.Errorf("too large: %d", res.StatusCode)
	}
	if _, ok := e.files.Get("big.bin"); ok {
		t.Error("big.bin stored")
	}

	edit := "/admin/files/edit/?p=conf%2Fnew.cf"
	res, body = e.upload(t, edit, map[string]string{"path": "conf/new.cf", "overwrite": "1", "version": "1.1"}, "local.cf", []byte("v1.1"))
	if res.StatusCode != 303 {
		t.Fatalf("replace: %d %s", res.StatusCode, body)
	}
	if got, _ := e.files.Get("conf/new.cf"); got.Size != 4 || got.Version != "1.1" || got.Access != files.Simple || got.Title != "new.cf" {
		t.Errorf("replaced %+v", got)
	}

	res, _ = e.form(t, edit, "/admin/files/update/", 0, url.Values{"path": {"conf/new.cf"}, "title": {"Новая"}, "version": {"2"},
		"description": {"описание"}, "access": {"registered"}})
	if got, _ := e.files.Get("conf/new.cf"); res.StatusCode != 303 || got.Title != "Новая" || got.Access != files.Registered || got.Description != "описание" || got.Size != 4 {
		t.Errorf("update: %d %+v", res.StatusCode, got)
	}
	res, _ = e.form(t, edit, "/admin/files/update/", 0, url.Values{"path": {"conf/new.cf"}, "title": {"x"}, "access": {"vip"}})
	if res.StatusCode != 400 {
		t.Errorf("bad access: %d", res.StatusCode)
	}

	res, _ = e.form(t, edit, "/admin/files/delete/", 0, url.Values{"path": {"conf/new.cf"}})
	if res.StatusCode != 400 {
		t.Errorf("delete unconfirmed: %d", res.StatusCode)
	}
	res, _ = e.form(t, edit, "/admin/files/delete/", 0, url.Values{"path": {"conf/new.cf"}, "sure": {"1"}})
	if _, ok := e.files.Get("conf/new.cf"); res.StatusCode != 303 || ok {
		t.Errorf("delete: %d, still there %v", res.StatusCode, ok)
	}
	if a := e.audit(t, "delete_file"); a.Object != "conf/new.cf" || a.Error != "" {
		t.Errorf("audit %+v", a)
	}

	// Anonymous uploads are turned away before the body is read.
	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, _ := anon.Post(e.ts.URL+"/admin/files/upload/", "multipart/form-data; boundary=x", strings.NewReader("--x--"))
	if r.StatusCode != 303 {
		t.Errorf("anonymous upload: %d", r.StatusCode)
	}
}

func TestAdminRenameFile(t *testing.T) {
	e := newAdminEnv(t, 64)
	e.login(t)
	ctx := context.Background()
	hash, _ := hashPw(t)
	u, err := e.db.CreateUser(ctx, state.User{Email: "mv@example.test", PasswordHash: hash, ConfirmedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	e.db.LogDownload(ctx, u.ID, "conf/1Cv8_5.cf", time.Now())

	old, to := "conf/1Cv8_5.cf", "conf/prostoy-uchet-demo.cf"
	edit := "/admin/files/edit/?p=" + url.QueryEscape(old)
	tests := []struct {
		name, to string
		code     int
		body     string
	}{
		{"taken", "conf/1Cv8_25_2_0.cf", 400, "already in the archive"},
		{"bad path", "../x.cf", 400, "no dot segments"},
		{"ok", to, 303, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, body := e.form(t, edit, "/admin/files/rename/", 0, url.Values{"path": {old}, "to": {tt.to}})
			if res.StatusCode != tt.code || !strings.Contains(body, tt.body) {
				t.Fatalf("%d %.200s", res.StatusCode, body)
			}
		})
	}
	if a := e.audit(t, "rename_file"); a.Object != old+" → "+to || a.Error != "" || a.Client != oauth.WebClient {
		t.Errorf("audit %+v", a)
	}
	if dl, _ := e.db.Downloads(ctx, 0, to, 10); len(dl) != 1 {
		t.Errorf("download log not moved: %+v", dl)
	}

	// The former address is a 301, /?wpfb_dl=8 goes to the new one, and so does the project card (files: with the old path).
	res, _ := e.get(t, "/files/"+old)
	if res.StatusCode != 301 || res.Header.Get("Location") != "/files/"+to {
		t.Errorf("old path: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.get(t, "/?wpfb_dl=8")
	if res.StatusCode != 301 || res.Header.Get("Location") != "/files/"+to {
		t.Errorf("wpfb_dl: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, card := e.get(t, "/projects/prostoy-uchet/"); !strings.Contains(card, "next=%2ffiles%2fconf%2fprostoy-uchet-demo.cf") {
		t.Error("project card does not follow the rename")
	}
	_, body := e.get(t, "/admin/files/edit/?p="+url.QueryEscape(to))
	if !strings.Contains(body, "/files/"+old) || !strings.Contains(body, "projects/prostoy-uchet.md: files") || !strings.Contains(body, "mv@example.test") {
		t.Errorf("card: no former path, its refs or the moved log")
	}
}

func TestAdminNoAnalytics(t *testing.T) {
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	acc := users.NewWeb(users.New(db, &outbox{}, users.Config{PublicURL: testPublic}), users.WebConfig{PublicURL: testPublic, Key: []byte("k")})
	srv := newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic, Users: acc, Files: testArchive(t),
		Admin: &AdminOptions{Admins: oauth.NewAdmins(db), DB: db, FileBytes: 1 << 20}, GA4: "G-TEST12345"})
	h := Secure(acc.Middleware(srv), false)
	rec := do(h, "GET", testPublic+"/admin/login/")
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "ga.js") || strings.Contains(body, `id="consent"`) {
		t.Error("GA4 tag or banner on the admin login page")
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != CSP {
		t.Errorf("admin CSP %q", got)
	}
	if !strings.Contains(do(h, "GET", testPublic+"/").Body.String(), "ga.js") {
		t.Error("no GA4 tag on the home page")
	}
}
