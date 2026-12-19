package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tablero/internal/site"
)

// contentDir is the content clone: $TABLERO_CONTENT or ../tablero-content next to the repo.
var contentDir = func() string {
	if d := os.Getenv("TABLERO_CONTENT"); d != "" {
		return d
	}
	return filepath.Join("..", "..", "..", "tablero-content")
}()

func newServer(t *testing.T) *Server {
	t.Helper()
	return newServerWith(t, site.Options{}, Options{Content: contentDir})
}

func newServerWith(t *testing.T, so site.Options, o Options) *Server {
	t.Helper()
	if _, err := os.Stat(filepath.Join(contentDir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s", contentDir)
	}
	if o.Files == nil {
		o.Files = testArchive(t)
	}
	s, err := site.Load(contentDir, so)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(func() *site.Site { return s }, o)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestRoutes(t *testing.T) {
	srv := newServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	client := ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	st := srv.site()
	nocat, _ := st.Category("bez-rubriki")
	c83, _ := st.Category("1s-8-3")

	tests := []struct {
		path    string
		status  int
		current string
		want    []string
	}{
		{"/", 200, "", []string{"$ ls -l ~/projects", `href="/projects/evsys/"`, "tail -n 10 news.log", "Поддержка", "5 файлов", strconv.Itoa(len(st.Posts)) + " posts", "2007–2025", strconv.Itoa(len(st.Projects)) + " projects"}},
		{"/projects/", 200, "/projects/", []string{"<h2>1c/ ", "<h2>platform/ ", "<h2>android/ ", `href="/projects/qrscan/"`, "active"}},
		{"/projects/agent/", 200, "/projects/", []string{"cat ~/projects/agent/README.md", "Агент: загрузка изменений", "История разработки"}},
		{"/projects/agentventa/", 200, "/projects/", []string{`class="gallery"`, `src="/media/projects/agentventa/menu.png"`, "play.google.com"}},
		{"/projects/evsys/", 200, "/projects/", []string{`href="https://github.com/ruslan-hut/evsys-back"`, `href="https://github.com/ruslan-hut/wattbrews-web"`}},
		{"/news/", 200, "/news/", nil},
		{"/archive/", 200, "/archive/", []string{"Без рубрики", strconv.Itoa(nocat.Count), "2009"}},
		{"/archive/1s-8-3/", 200, "/archive/", []string{"1С 8.3, " + strconv.Itoa(c83.Count), "Multipart это просто"}},
		{"/files/", 200, "/files/", []string{"5 файлов", "Конфигурации/", "Разное/", "file conf/demo.cf"}},
		{"/whoami/", 200, "/whoami/", []string{"Руслан Хут"}},
		{"/search?q=multipart", 200, "", []string{`grep -ri &#34;multipart&#34;`, `href="/2025/01/multipart-eto-prosto/"`, "<mark>"}},
		{"/nope", 404, "", []string{"No such file or directory"}},
		{"/projects/nope/", 404, "", []string{"cd /projects/nope/"}},
		{"/archive/nope/", 404, "", []string{"No such file or directory"}},
		{"/2025/03/opencart-api/", 200, "/archive/", []string{`<h1 class="post-title">OpenCart API</h1>`, `href="/archive/raznoe/"`, `<meta name="description"`, `src="/media/`}},
		{"/2018/03/oshibka-formata-potoka/", 200, "/archive/", []string{"<blockquote>", "USE [MyDB]<br>"}},
		{"/2009/05/1s-rabotaet-v-windows-7/", 200, "/archive/", []string{`href="/2007/12/1c-vista/"`, `# <a href="/archive/tag/`}},
		{"/2025/03/opencart-api", 301, "", nil},
		{"/2025/03/opencart-api?utm=x", 301, "", nil},
		{"/2025/03/nope/", 404, "", nil},
		{"/archive/raznoe/", 200, "/archive/", []string{`<a href="/2025/03/opencart-api/">OpenCart API</a>`}},
		{"/files/", 200, "/files/", []string{`id="wpfb-8"`, `id="wpfb-10"`, "simple", "registered", `href="/files/tools/readme.txt" download`}},
		{"/projects", 301, "", nil},
		{"/archive/tag/", 200, "/archive/", []string{"ls archive/tag/"}},
		{"/2008/", 200, "/archive/", []string{"ls archive/2008/", `href="/2008/07/"`}},
		{"/2008/07/", 200, "/archive/", []string{"ls archive/2008/07/"}},
		{"/1999/", 404, "", nil},
		{"/news/2026-11-22-nope/", 404, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			res, err := client.Get(ts.URL + tt.path)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.status)
			}
			if tt.status == 301 {
				return
			}
			html := string(b)
			for _, s := range []string{
				`data-theme`, `prefers-color-scheme`, `id="theme"`, `/static/term.css?v=`, `/static/term.js?v=`,
				`href="/projects/" data-key="1"`, `href="/whoami/" data-key="5"`,
				`action="/search"`, `id="cmd"`, `id="status"`,
			} {
				if !strings.Contains(html, s) {
					t.Errorf("missing %q", s)
				}
			}
			for _, s := range tt.want {
				if !strings.Contains(html, s) {
					t.Errorf("missing %q", s)
				}
			}
			if n := strings.Count(html, `aria-current="page"`); tt.current == "" && n != 0 || tt.current != "" && n != 1 {
				t.Errorf("aria-current count %d", n)
			}
			if tt.current != "" && !strings.Contains(html, `href="`+tt.current+`" data-key="`) {
				t.Errorf("nav for %s missing", tt.current)
			}
			if c := strings.Count(html, `id="cmd"`); c != 1 {
				t.Errorf("command line rendered %d times", c)
			}
		})
	}
}

func get(t *testing.T, srv *Server, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Code, rec.Body.String()
}

func TestProjects(t *testing.T) {
	srv := newServer(t)
	ps := srv.site().Projects
	if len(ps) < 2 || ps[0].Order != 1 {
		t.Fatalf("%d projects, first %s order %d; want a pinned project first", len(ps), ps[0].Slug, ps[0].Order)
	}
	for _, page := range []string{"/", "/projects/"} {
		_, html := get(t, srv, page)
		first, next := strings.Index(html, `href="/projects/`+ps[0].Slug+`/"`), strings.Index(html, `href="/projects/`+ps[1].Slug+`/"`)
		if first < 0 || next < 0 || first > next {
			t.Errorf("%s: %s не первый (%d, %s %d)", page, ps[0].Slug, first, ps[1].Slug, next)
		}
	}
	for _, p := range srv.site().Projects {
		t.Run(p.Slug, func(t *testing.T) {
			code, html := get(t, srv, "/projects/"+p.Slug+"/")
			if code != 200 {
				t.Fatalf("status %d", code)
			}
			if !strings.Contains(html, "cat ~/projects/"+p.Slug+"/README.md") {
				t.Error("нет README")
			}
			if hasGitHub := strings.Contains(html, "github.com"); p.Closed() == hasGitHub {
				t.Errorf("closed=%v, ссылки на github.com: %v", p.Closed(), hasGitHub)
			}
			for _, img := range p.Images {
				if c, _ := get(t, srv, img); c != 200 {
					t.Errorf("%s: %d", img, c)
				}
			}
		})
	}
}

func TestDraftsAndTelegram(t *testing.T) {
	const tg = "https://t.me/example"
	tests := []struct {
		name     string
		drafts   bool
		telegram string
		draft    bool
	}{
		{"по умолчанию", false, "", false},
		{"-drafts -telegram", true, tg, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newServerWith(t, site.Options{Drafts: tt.drafts}, Options{Content: contentDir, Telegram: tt.telegram})
			_, news := get(t, srv, "/news/")
			_, post := get(t, srv, "/2025/03/opencart-api/")
			if got := strings.Contains(news, "[draft]"); got != tt.draft {
				t.Errorf("[draft] в /news/: %v, want %v", got, tt.draft)
			}
			for name, html := range map[string]string{"news": news, "post": post} {
				if tt.drafts && name == "news" && !strings.Contains(html, "$ discuss → ") {
					t.Errorf("%s: нет discuss", name)
				}
				if name == "post" && strings.Contains(html, "$ discuss → ") != (tt.telegram != "") {
					t.Errorf("%s: discuss при telegram=%q", name, tt.telegram)
				}
				if tt.telegram != "" && name == "post" && !strings.Contains(html, `href="`+tg+`"`) {
					t.Errorf("%s: нет ссылки %s", name, tg)
				}
			}
		})
	}
}

func TestStatic(t *testing.T) {
	srv := newServer(t)
	tests := []struct {
		path, cache string
		status      int
	}{
		{"/static/term.css?v=" + srv.version["term.css"], "immutable", 200},
		{"/static/term.js", "max-age=86400", 200},
		{"/static/fonts/JetBrainsMono-Regular.woff2", "max-age=86400", 200},
		{"/healthz", "", 200},
		{"/media/2012/11/prihodnaya.png", "max-age=2592000", 200},
		{"/media/2012/11/", "", 404},
		{"/media/nope.png", "", 404},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest("GET", tt.path, nil))
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d", rec.Code, tt.status)
			}
			if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, tt.cache) {
				t.Errorf("Cache-Control %q, want %q", got, tt.cache)
			}
		})
	}
}

func TestPlural(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{1, "файл"}, {2, "файла"}, {5, "файлов"}, {11, "файлов"}, {14, "файлов"}, {21, "файл"}, {64, "файла"}, {112, "файлов"},
	}
	for _, tt := range tests {
		if got := plural(tt.n, "файл", "файла", "файлов"); got != tt.want {
			t.Errorf("plural(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}
