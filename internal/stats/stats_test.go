package stats

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tablero/internal/state"
)

func TestCollector(t *testing.T) {
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var errs []string
	c := New(db, func(src, msg string) { errs = append(errs, src+": "+msg) })
	now := time.Date(2026, 11, 22, 10, 30, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	h := c.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/":
			w.Write([]byte("ok"))
		case "/boom":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	reqs := []struct {
		path, referer string
	}{
		{"/projects/", ""},
		{"/projects/", ""},
		{"/2010/05/old-post/", "https://www.google.com/search?q=x"},
		{"/2010/05/old-post/", "https://google.com/"},
		{"/2010/05/old-post/?utm=1", "https://forum.example/t/1"},
		{"/wp-login.php", ""},
		{"/boom", ""},
	}
	for _, r := range reqs {
		req := httptest.NewRequest(http.MethodGet, r.path, nil)
		req.RemoteAddr = "203.0.113.7:5555"
		req.Header.Set("User-Agent", "secret-agent")
		if r.referer != "" {
			req.Header.Set("Referer", r.referer)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A second flush in the same hour adds up.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wp-login.php", nil))
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	top, err := db.NotFoundTop(context.Background(), now.Add(-24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []state.NotFoundAgg{
		{Path: "/2010/05/old-post/", Referer: "google.com", Count: 3},
		{Path: "/wp-login.php", Count: 2},
	}
	if len(top) != len(want) {
		t.Fatalf("top %+v", top)
	}
	for i := range want {
		if top[i] != want[i] {
			t.Errorf("top[%d] = %+v, want %+v", i, top[i], want[i])
		}
	}

	st, err := db.RequestStats(context.Background(), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range st {
		got[r.Section+"/"+http.StatusText(r.Status)] = r.Count
	}
	for k, n := range map[string]int64{"projects/OK": 2, "post/Not Found": 3, "other/Not Found": 2, "other/Internal Server Error": 1} {
		if got[k] != n {
			t.Errorf("%s = %d, want %d (all %v)", k, got[k], n, got)
		}
	}
	if len(errs) != 1 {
		t.Errorf("5xx errors %v", errs)
	}
	if old, _ := db.NotFoundTop(context.Background(), now.Add(48*time.Hour), 10); len(old) != 0 {
		t.Errorf("period filter: %+v", old)
	}
}

func TestSection(t *testing.T) {
	tests := map[string]string{
		"/": "home", "/2010/05/x/": "post", "/projects/agent/": "projects", "/media/a.png": "media",
		"/mcp": "mcp", "/.well-known/oauth-authorization-server": "oauth", "/wp-admin/": "other", "/12345/": "other",
	}
	for in, want := range tests {
		if got := Section(in); got != want {
			t.Errorf("Section(%q) = %q, want %q", in, got, want)
		}
	}
}
