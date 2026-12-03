package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tablero/internal/state"
)

func TestAllowed(t *testing.T) {
	now := time.Now()
	user := &state.User{ID: 1}
	paid := &state.User{ID: 2, AccessUntil: now.Add(time.Hour)}
	expired := &state.User{ID: 3, AccessUntil: now.Add(-time.Second)}
	off := &state.User{ID: 4, Disabled: true, AccessUntil: now.Add(time.Hour)}
	tests := []struct {
		access string
		u      *state.User
		want   bool
	}{
		{Public, nil, true}, {Registered, nil, false}, {Simple, nil, false},
		{Registered, user, true}, {Simple, user, false},
		{Simple, paid, true}, {Simple, expired, false},
		{Registered, off, false}, {Simple, off, false},
		{"vip", paid, false},
	}
	for _, tt := range tests {
		if got := Allowed(tt.access, tt.u, now); got != tt.want {
			t.Errorf("%s %+v: %v", tt.access, tt.u, got)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Put(Entry{Path: "conf/a.cf", Title: "A", Date: "2025-03-01", Access: Simple, WPID: 10}, []byte("data"), false)
	if err != nil {
		t.Fatal(err)
	}
	if e.Size != 4 || len(e.SHA256) != 64 || e.Href() != "/files/conf/a.cf" || e.Anchor() != "wpfb-10" {
		t.Errorf("%+v", e)
	}
	if got, ok := s.ByWPID(10); !ok || got.Path != "conf/a.cf" {
		t.Error("by wp_id")
	}
	// Reopening reads the manifest.
	s2, err := Open(dir)
	if err != nil || len(s2.List()) != 1 {
		t.Fatalf("reopen: %v %d", err, len(s2.List()))
	}
	// Content swapped, same size: Open lets it through, Verify catches it.
	os.WriteFile(filepath.Join(dir, "conf/a.cf"), []byte("evil"), 0o600)
	os.WriteFile(filepath.Join(dir, "stray.bin"), []byte("x"), 0o600)
	got := map[string]string{}
	for _, c := range s.Verify() {
		got[c.Path] = c.Status
	}
	if got["conf/a.cf"] != "sha256_mismatch" || got["stray.bin"] != "unlisted" {
		t.Errorf("verify %v", got)
	}
	// Different size: Open refuses.
	os.WriteFile(filepath.Join(dir, "conf/a.cf"), []byte("longer"), 0o600)
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "size") {
		t.Errorf("size mismatch: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "conf/a.cf"), []byte("data"), 0o600)

	if _, err := s.Update("conf/a.cf", func(e *Entry) { e.Access = "vip" }); err == nil {
		t.Error("bad access accepted")
	}
	if e, err := s.Update("conf/a.cf", func(e *Entry) { e.Access = Registered; e.Size = 1 }); err != nil || e.Size != 4 || e.Access != Registered {
		t.Errorf("update: %v %+v", err, e)
	}
	if err := s.Delete("conf/a.cf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "conf/a.cf")); !os.IsNotExist(err) {
		t.Error("file kept after delete")
	}
	for _, p := range []string{"", "manifest.json", "../x", "a/.git/c", "/abs"} {
		if ValidPath(p) {
			t.Errorf("%q valid", p)
		}
	}
}

func TestRename(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{
		{Path: "conf/a.cf", Title: "A", Date: "2025-03-01", Access: Simple, WPID: 10},
		{Path: "b.cf", Title: "B", Date: "2025-03-01", Access: Public},
	} {
		if _, err := s.Put(e, []byte("data "+e.Path), false); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "stray.cf"), []byte("x"), 0o600)

	tests := []struct {
		name, old, to, wantErr string
	}{
		{"unknown", "nope.cf", "x.cf", "no file"},
		{"same", "conf/a.cf", "conf/a.cf", "same"},
		{"taken by a file", "conf/a.cf", "b.cf", "already in the archive"},
		{"taken on disk", "conf/a.cf", "stray.cf", "exists on disk"},
		{"bad path", "conf/a.cf", "../a.cf", "path"},
		{"manifest", "conf/a.cf", Manifest, "path"},
		{"dot segment", "conf/a.cf", ".git/a.cf", "path"},
		{"ok", "conf/a.cf", "cf/new/a.cf", ""},
		{"former path of another file", "b.cf", "conf/a.cf", "redirects to cf/new/a.cf"},
		{"again", "cf/new/a.cf", "cf/a2.cf", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Rename(tt.old, tt.to)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("%v, want %q", err, tt.wantErr)
			}
		})
	}

	e, ok := s.Get("cf/a2.cf")
	if !ok || e.WPID != 10 || e.Access != Simple || e.Title != "A" || strings.Join(e.MovedFrom, ",") != "conf/a.cf,cf/new/a.cf" {
		t.Fatalf("renamed entry %+v", e)
	}
	for _, old := range []string{"conf/a.cf", "cf/new/a.cf"} {
		if _, ok := s.Get(old); ok {
			t.Errorf("%s still listed", old)
		}
		if r, ok := s.Resolve(old); !ok || r.Path != "cf/a2.cf" {
			t.Errorf("resolve %s: %+v", old, r)
		}
	}
	if r, ok := s.ByWPID(10); !ok || r.Path != "cf/a2.cf" {
		t.Errorf("wp_id: %+v", r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "cf/a2.cf")); err != nil || string(b) != "data conf/a.cf" {
		t.Errorf("content %q %v", b, err)
	}
	for _, d := range []string{"conf", "cf/new"} {
		if _, err := os.Stat(filepath.Join(dir, d)); err == nil {
			t.Errorf("empty dir %s left", d)
		}
	}
	if _, err := s.Upload("conf/a.cf", strings.NewReader("x"), 0, false, "2026-01-01", nil); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Errorf("upload at a former path: %v", err)
	}
	if e, err := s.Update("cf/a2.cf", func(e *Entry) { e.MovedFrom = nil; e.Version = "2" }); err != nil || len(e.MovedFrom) != 2 {
		t.Errorf("update dropped moved_from: %v %+v", err, e)
	}

	// Back to the former path: it stops being a redirect.
	if e, err := s.Rename("cf/a2.cf", "conf/a.cf"); err != nil || strings.Join(e.MovedFrom, ",") != "cf/new/a.cf,cf/a2.cf" {
		t.Errorf("rename back: %v %+v", err, e)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := s2.Resolve("cf/a2.cf"); !ok || r.Path != "conf/a.cf" {
		t.Errorf("reopen: %+v", r)
	}
	if v := s2.Verify(); len(v) != 3 || v[0].Status != "ok" || v[1].Status != "ok" || v[2].Path != "stray.cf" {
		t.Errorf("verify %+v", v)
	}

	// A redirect that matches a file: the manifest is corrupt.
	os.WriteFile(filepath.Join(dir, Manifest), []byte(`[{"path":"b.cf","title":"B","size":10,"sha256":"`+strings.Repeat("0", 64)+
		`","date":"2025-03-01","access":"public","moved_from":["b.cf"]}]`), 0o600)
	if _, err := Open(dir); err == nil {
		t.Error("moved_from equal to a path accepted")
	}
}
