package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tablero/internal/testutil"
)

func TestRenameProject(t *testing.T) {
	e := newEnv(t)
	must := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		out, msg := e.call(t, tool, args)
		if msg != "" {
			t.Fatalf("%s: %s", tool, msg)
		}
		return out
	}
	must("upload_media", map[string]any{"path": "projects/x/s.png", "data": png})
	must("update_project", map[string]any{"slug": "x", "images": []string{"s.png"}, "body": "## Что делает\n\nX. ![схема](/media/projects/x/s.png)"})
	must("update_post", map[string]any{"path": "/2025/03/a/", "body": "См. [X](/projects/x/) и [xy](/projects/xy/)."})
	must("create_project", map[string]any{"slug": "app", "title": "App", "kind": "android", "summary": "s", "since": 2020, "status": "active", "body": "Всё."})

	errs := []struct {
		name    string
		args    map[string]any
		wantErr string
	}{
		{"same", map[string]any{"slug": "x", "to": "x"}, "same"},
		{"taken", map[string]any{"slug": "x", "to": "app"}, "already exists"},
		{"unknown", map[string]any{"slug": "nope", "to": "y"}, "does not exist"},
		{"bad slug", map[string]any{"slug": "x", "to": "Simple"}, "lowercase"},
	}
	for _, tt := range errs {
		t.Run(tt.name, func(t *testing.T) {
			before := e.repo.RemoteLog()
			if _, msg := e.call(t, "rename_project", tt.args); !strings.Contains(msg, tt.wantErr) {
				t.Fatalf("error %q, want %q", msg, tt.wantErr)
			}
			if len(e.repo.RemoteLog()) != len(before) {
				t.Error("remote changed")
			}
		})
	}

	before := len(e.repo.RemoteLog())
	out := must("rename_project", map[string]any{"slug": "x", "to": "simple"})
	if log := e.repo.RemoteLog(); len(log) != before+1 || log[0] != "rename_project: x → simple" {
		t.Errorf("one commit expected: %v", log[:2])
	}
	if a, _ := e.db.AuditLog(context.Background(), "", "rename_project", 1); len(a) != 1 || a[0].Object != "x → simple" || a[0].Commit != out["commit"] {
		t.Errorf("audit %+v", a)
	}
	if refs, _ := out["refs"].([]any); len(refs) != 1 || refs[0] != "/2025/03/a/" {
		t.Errorf("refs %v", out["refs"])
	}
	card := testutil.Read(t, e.repo.Clone, "projects/simple.md")
	if !strings.Contains(card, `moved_from: ["x"]`) || !strings.Contains(card, "/media/projects/simple/s.png") || !strings.Contains(card, `title: "X"`) {
		t.Errorf("card:\n%s", card)
	}
	for _, gone := range []string{"projects/x.md", "media/projects/x/s.png"} {
		if testutil.Read(t, e.repo.Clone, gone) != "" {
			t.Errorf("%s left", gone)
		}
	}
	if testutil.Read(t, e.repo.Clone, "media/projects/simple/s.png") == "" {
		t.Error("media not moved")
	}
	if n := testutil.Read(t, e.repo.Clone, "news/2026-01-02-x-v1.md"); !strings.Contains(n, `project: "simple"`) || !strings.Contains(n, "Вышла 1.0.") {
		t.Errorf("news:\n%s", n)
	}

	web := []struct {
		path string
		code int
		loc  string
	}{
		{"/projects/x/", 301, "/projects/simple/"},
		{"/projects/x", 301, "/projects/simple/"},
		{"/projects/simple", 301, "/projects/simple/"},
		{"/projects/x/feed/", 301, "/projects/simple/feed/"},
		{"/media/projects/x/s.png", 301, "/media/projects/simple/s.png"},
		{"/media/projects/simple/s.png", 200, ""},
		{"/projects/simple/", 200, ""},
		{"/projects/xy/", 404, ""},
	}
	for _, tt := range web {
		rec := httptest.NewRecorder()
		e.web.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
		if rec.Code != tt.code || rec.Header().Get("Location") != tt.loc {
			t.Errorf("%s: %d %s", tt.path, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := httptest.NewRecorder()
	e.web.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	if body := rec.Body.String(); strings.Contains(body, "/projects/x/") || !strings.Contains(body, "/projects/simple/") {
		t.Error("sitemap: old address listed or new one missing")
	}

	// The former slug is held by the redirect: no other project can be renamed to it or created with it.
	if _, msg := e.call(t, "rename_project", map[string]any{"slug": "app", "to": "x"}); !strings.Contains(msg, "former slug of project simple") {
		t.Errorf("rename onto a former slug: %q", msg)
	}
	if _, msg := e.call(t, "create_project", map[string]any{"slug": "x", "title": "X", "kind": "android", "summary": "s", "since": 2020,
		"status": "active", "body": "т"}); !strings.Contains(msg, "moved_from x") {
		t.Errorf("create at a former slug: %q", msg)
	}
	// Renaming back is allowed: x stops being a redirect.
	must("rename_project", map[string]any{"slug": "simple", "to": "x"})
	if card := testutil.Read(t, e.repo.Clone, "projects/x.md"); !strings.Contains(card, `moved_from: ["simple"]`) {
		t.Errorf("back:\n%s", card)
	}
}
