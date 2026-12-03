package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tablero/internal/files"
	"tablero/internal/state"
)

func TestUsersExportImport(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	out := filepath.Join(t.TempDir(), "users.json")
	ctx := context.Background()

	db, err := state.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	reg := time.Date(2015, 3, 1, 10, 0, 0, 0, time.UTC)
	until := time.Date(2026, 10, 13, 10, 16, 5, 0, time.UTC)
	wp, _ := db.CreateUser(ctx, state.User{Email: "wp@example.test", Login: "wpuser", PasswordHash: "$P$Bhash", Source: state.SourceWP,
		ConfirmedAt: reg, AccessUntil: until, CreatedAt: reg})
	db.CreateUser(ctx, state.User{Email: "dev@example.test", PasswordHash: "$2a$x", Source: state.SourceSite})
	db.CreateUserSession(ctx, state.UserSession{Hash: "s", UserID: wp.ID, CreatedAt: reg, LastUsed: reg, ExpiresAt: time.Now().Add(time.Hour)})
	db.Close()

	run := func(dir string, args ...string) (int, string) {
		t.Setenv("TABLERO_DATA_DIR", dir)
		var o, e bytes.Buffer
		code := usersCmd(args, &o, &e)
		return code, o.String() + e.String()
	}
	if code, msg := run(src, "export", "-out", out); code != 0 || !strings.Contains(msg, "1 users (source wp)") {
		t.Fatalf("export: %d %s", code, msg)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(out); strings.Contains(string(b), "dev@example.test") {
		t.Error("dev user exported")
	}
	for range 2 {
		code, msg := run(dst, "import", "-in", out)
		if code != 0 {
			t.Fatalf("import: %s", msg)
		}
	}
	db, _ = state.Open(dst)
	defer db.Close()
	got, err := db.UserByEmail(ctx, "wp@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got.Login != "wpuser" || got.PasswordHash != "$P$Bhash" || !got.ConfirmedAt.Equal(reg) || !got.AccessUntil.Equal(until) || got.Source != state.SourceWP {
		t.Errorf("imported %+v", got)
	}
	if _, _, err := db.UserSessionByHash(ctx, "s", time.Now()); err == nil {
		t.Error("session carried over")
	}
	if us, _ := db.Users(ctx, state.UserFilter{}, time.Now()); len(us) != 1 {
		t.Errorf("%d users after two imports", len(us))
	}
	if code, _ := run(dst, "drop"); code != 2 {
		t.Error("usage")
	}
}

func TestFilesVerifyCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TABLERO_DATA_DIR", dir)
	st, _ := files.Open(filepath.Join(dir, "files"))
	if _, err := st.Put(files.Entry{Path: "a.cf", Title: "A", Date: "2025-01-01", Access: files.Public}, []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	if code := filesCmd([]string{"verify"}, &o, &e); code != 0 || !strings.Contains(o.String(), "0 problems") {
		t.Fatalf("%d %s %s", code, o.String(), e.String())
	}
	os.WriteFile(filepath.Join(dir, "files", "a.cf"), []byte("y"), 0o600)
	o.Reset()
	if code := filesCmd([]string{"verify"}, &o, &e); code != 1 || !strings.Contains(o.String(), "sha256_mismatch") {
		t.Errorf("tampered: %d %s", code, o.String())
	}
}
