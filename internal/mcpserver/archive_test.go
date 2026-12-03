package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"tablero/internal/testutil"
)

func TestDeletePostRedirect(t *testing.T) {
	e := newEnv(t)
	steps := []struct {
		tool string
		args map[string]any
	}{
		{"create_post", map[string]any{"date": "2024-05-02T10:00:00+02:00", "slug": "b", "title": "Простой учет 4.5", "categories": []string{"raznoe"}, "description": "d", "body": "т"}},
		{"create_post", map[string]any{"date": "2024-06-02T10:00:00+02:00", "slug": "c", "title": "C", "categories": []string{"raznoe"}, "description": "d", "body": "т"}},
		{"create_page", map[string]any{"path": "/archive/versions/", "title": "История версий"}},
		{"create_news", map[string]any{"date": "2026-11-20", "name": "n", "title": "N", "body": "См. [4.5](/2024/05/b/)."}},
	}
	for _, s := range steps {
		if _, errText := e.call(t, s.tool, s.args); errText != "" {
			t.Fatalf("%s: %s", s.tool, errText)
		}
	}

	out, errText := e.call(t, "delete_post", map[string]any{"path": "/2024/05/b/", "to": "/archive/versions/#simple-4-5"})
	if errText != "" {
		t.Fatal(errText)
	}
	if out["pushed"] != true || out["redirect"] != "/2024/05/b/ → /archive/versions/#simple-4-5" {
		t.Errorf("result %v", out)
	}
	if refs, _ := out["refs"].([]any); len(refs) != 1 || refs[0] != "/news/2026-11-20-n/" {
		t.Errorf("refs %v", out["refs"])
	}
	if got := testutil.Read(t, e.repo.Clone, "posts/2024/05/b.md"); got != "" {
		t.Errorf("post still there:\n%s", got)
	}
	want := `{"from":"/2024/05/b/","to":"/archive/versions/#simple-4-5","title":"Простой учет 4.5","date":"2026-11-22"}`
	var rd struct{ Posts []json.RawMessage }
	if err := json.Unmarshal([]byte(testutil.Read(t, e.repo.Clone, "redirects.json")), &rd); err != nil || len(rd.Posts) != 1 {
		t.Fatalf("redirects.json: %v %v", rd, err)
	}
	var compact strings.Builder
	json.NewEncoder(&compact).Encode(rd.Posts[0])
	if got := strings.Join(strings.Fields(compact.String()), " "); got != want {
		t.Errorf("record %s\nwant %s", got, want)
	}
	if log := e.repo.RemoteLog(); !strings.HasPrefix(log[0], "delete_post: /2024/05/b/ → ") {
		t.Errorf("remote log %v", log)
	}

	st := e.store.Site()
	if _, ok := st.Post("/2024/05/b/"); ok || len(st.Posts) != 2 {
		t.Errorf("posts %d", len(st.Posts))
	}
	for _, c := range []struct{ path, loc string }{
		{"/2024/05/b/", "/archive/versions/#simple-4-5"},
		{"/2024/05/b/feed/", "/archive/versions/#simple-4-5"},
		{"/2024/05/", "/2024/"},
	} {
		rec := httptest.NewRecorder()
		e.web.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != c.loc {
			t.Errorf("%s → %d %s, want 301 %s", c.path, rec.Code, rec.Header().Get("Location"), c.loc)
		}
	}

	out, _ = e.call(t, "list_redirects", nil)
	if out["total"] != float64(1) {
		t.Errorf("list_redirects %v", out)
	}

	bad := []struct {
		args    map[string]any
		wantErr string
	}{
		{map[string]any{"path": "/2024/06/c/", "to": "/2024/05/b/"}, "цепочка"},
		{map[string]any{"path": "/2024/06/c/", "to": "/archive/nope/"}, "нет такой страницы"},
		{map[string]any{"path": "/2024/05/b/", "to": "/archive/versions/"}, "does not exist"},
	}
	before := e.repo.RemoteLog()
	for _, b := range bad {
		if _, errText := e.call(t, "delete_post", b.args); !strings.Contains(errText, b.wantErr) {
			t.Errorf("%v: error %q, want %q", b.args, errText, b.wantErr)
		}
	}
	if got := e.repo.RemoteLog(); !slices.Equal(got, before) {
		t.Errorf("remote changed: %v", got)
	}
}
