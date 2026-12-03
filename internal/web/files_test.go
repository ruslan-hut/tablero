package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"tablero/internal/files"
	"tablero/internal/state"
	"tablero/internal/users"
)

// keptFiles are the WP-Filebase files kept on stage 4, by id.
var keptFiles = map[int]string{
	2:  "universal-ert/zagruzka_doc_excel.ert",
	6:  "universal-ert/КонсольРегламентныхЗаданий.epf",
	8:  "conf/1Cv8_5.cf",
	10: "conf/1Cv8_25_2_0.cf",
}

// testArchive is the stage 4 archive with stand-in contents, plus one public file.
func testArchive(t *testing.T) *files.Store {
	t.Helper()
	s, err := files.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for id, p := range keptFiles {
		access := files.Registered
		if id == 10 {
			access = files.Simple
		}
		if _, err := s.Put(files.Entry{Path: p, Title: "file " + p, Group: "Конфигурации", Date: "2025-03-01", Access: access, WPID: id},
			[]byte("content of "+p), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(files.Entry{Path: "tools/readme.txt", Title: "Readme", Date: "2026-01-01", Access: files.Public}, []byte("hello"), false); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDownloadAccess(t *testing.T) {
	e := newAccountEnv(t)
	ctx := context.Background()
	hash, _ := hashPw(t)
	u, err := e.db.CreateUser(ctx, state.User{Email: "dl@example.test", PasswordHash: hash, ConfirmedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}

	type want struct {
		code int
		body string
	}
	check := func(t *testing.T, path string, w want) {
		t.Helper()
		res, body := e.get(t, path)
		if res.StatusCode != w.code || !strings.Contains(body, w.body) {
			t.Errorf("%s: %d %.80q, want %d with %q", path, res.StatusCode, body, w.code, w.body)
		}
	}
	demo, full := "/files/conf/1Cv8_5.cf", "/files/conf/1Cv8_25_2_0.cf"

	// Anonymous: the public file downloads, protected ones show the login-required page.
	check(t, "/files/tools/readme.txt", want{200, "hello"})
	check(t, demo, want{401, "нужен вход"})
	check(t, full, want{401, "специальным доступом"})
	check(t, "/files/"+url.PathEscape("universal-ert")+"/"+url.PathEscape("КонсольРегламентныхЗаданий.epf"), want{401, "нужен вход"})

	// Login.
	res, _ := e.form(t, "/login/?next="+url.QueryEscape(demo), "/login/", 2*time.Second,
		url.Values{"email": {"dl@example.test"}, "password": {"password1"}, "next": {demo}})
	if res.StatusCode != 303 || res.Header.Get("Location") != demo {
		t.Fatalf("login: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, body := e.get(t, demo)
	if res.StatusCode != 200 || body != "content of conf/1Cv8_5.cf" {
		t.Fatalf("demo after login: %d %q", res.StatusCode, body)
	}
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || res.Header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("headers: %q %q", cd, res.Header.Get("Cache-Control"))
	}
	check(t, full, want{403, "нужен специальный доступ"})

	// Special access.
	e.db.SetAccessUntil(ctx, u.ID, time.Now().Add(24*time.Hour))
	check(t, full, want{200, "content of conf/1Cv8_25_2_0.cf"})
	// Expired.
	e.db.SetAccessUntil(ctx, u.ID, time.Now().Add(-time.Second))
	check(t, full, want{403, "нужен специальный доступ"})

	dl, _ := e.db.Downloads(ctx, u.ID, "", 10)
	if len(dl) != 2 || dl[0].File != "conf/1Cv8_25_2_0.cf" || dl[1].File != "conf/1Cv8_5.cf" {
		t.Errorf("downloads log %+v", dl)
	}

	// Listing: links according to rights.
	_, page := e.get(t, "/files/")
	if !strings.Contains(page, `href="/files/conf/1Cv8_5.cf" download`) || strings.Contains(page, `href="/files/conf/1Cv8_25_2_0.cf" download`) {
		t.Error("/files/ links do not follow the rights")
	}
	// The project card shows its files.
	_, card := e.get(t, "/projects/prostoy-uchet/")
	if !strings.Contains(card, `href="/files/conf/1Cv8_5.cf" download`) || !strings.Contains(card, "[ нужен доступ ]") {
		t.Error("no files block on the project page")
	}
}

func hashPw(t *testing.T) (string, error) {
	t.Helper()
	return users.HashPassword("password1")
}

func TestShortSHA(t *testing.T) {
	e := newAccountEnv(t)
	_, page := e.get(t, "/files/")
	sum := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" // sha256("hello"), tools/readme.txt
	if !strings.Contains(page, `title="sha256: `+sum+`" data-copy="`+sum+`">2cf24dba5fb0…</span>`) {
		t.Error("no short sha256 with the full value in title and data-copy")
	}
}
