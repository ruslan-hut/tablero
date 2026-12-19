package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"tablero/docs"
	"tablero/internal/site"
)

const testPublic = "https://example.test"

func newSEOServer(t *testing.T) *Server {
	t.Helper()
	return newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic})
}

func do(srv http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// follow resolves redirects inside the handler; it returns the final code and the chain of codes.
// A #fragment of a Location stays in the returned target and, as a browser does, out of the request.
func follow(srv http.Handler, target string) (int, []int, string) {
	var chain []int
	for range 5 {
		req, _, _ := strings.Cut(target, "#")
		rec := do(srv, "GET", req)
		chain = append(chain, rec.Code)
		if rec.Code != http.StatusMovedPermanently && rec.Code != http.StatusFound {
			return rec.Code, chain, target
		}
		target = rec.Header().Get("Location")
	}
	return 0, chain, target
}

// TestLegacyURLs runs every address of docs/urls.csv through the handler: no 404, and each type
// resolves the way docs/redirects.md says.
func TestLegacyURLs(t *testing.T) {
	checkLegacyURLs(t, newSEOServer(t))
}

// checkLegacyURLs is TestLegacyURLs for srv; posts removed in its content must answer 301 to their target.
func checkLegacyURLs(t *testing.T, srv *Server) {
	t.Helper()
	st := srv.site()
	rows, err := csv.NewReader(bytes.NewReader(docs.URLs)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// allowed[type] is the set of acceptable status chains.
	allowed := map[string][]string{
		"home":               {"200"},
		"post":               {"200"},
		"post-feed":          {"301 200"},
		"tag":                {"301 200"},
		"tag-feed":           {"301 200"},
		"category":           {"301 200"},
		"category-feed":      {"301 200"},
		"archive-month":      {"200"},
		"archive-year":       {"200"},
		"feed":               {"200", "301 200"},
		"page":               {"301 200", "410"},
		"attachment":         {"301 200", "410"},
		"upload":             {"301 200", "410"},
		"download-wpfb":      {"401", "301 401", "403", "301 403", "410"},
		"download-drainhole": {"410"},
		"download-ahm":       {"410"},
	}
	counts := map[string]map[string]int{}
	for _, row := range rows[1:] {
		kind, u := row[0], row[1]
		t.Run(kind+u, func(t *testing.T) {
			code, chain, final := follow(srv, u)
			key := chainKey(chain)
			if kind == "post" || kind == "post-feed" {
				from := u
				if kind == "post-feed" {
					from = strings.TrimSuffix(u, "feed/")
				}
				if rm, ok := st.RemovedPost(from); ok {
					if key != "301 200" || final != rm.To {
						t.Fatalf("removed %s → %s %s, want 301 200 %s", u, key, final, rm.To)
					}
					return
				}
			}
			if (kind == "archive-month" || kind == "archive-year") && len(st.Removed) > 0 && key == "301 200" {
				return
			}
			if counts[kind] == nil {
				counts[kind] = map[string]int{}
			}
			counts[kind][key]++
			if code == http.StatusNotFound || !contains(allowed[kind], key) {
				t.Fatalf("%s → %s (%s)", u, key, final)
			}
			switch kind {
			case "post-feed":
				if final != strings.TrimSuffix(u, "feed/") {
					t.Errorf("→ %s", final)
				}
			case "tag":
				if final != "/archive/tag/"+row[3]+"/" {
					t.Errorf("→ %s", final)
				}
			case "tag-feed":
				if final != "/archive/tag/"+row[3]+"/feed/" {
					t.Errorf("→ %s", final)
				}
			case "category":
				if final != "/archive/"+row[3]+"/" {
					t.Errorf("→ %s", final)
				}
			case "category-feed":
				if final != "/archive/"+row[3]+"/feed/" {
					t.Errorf("→ %s", final)
				}
			case "upload":
				if code == 200 && !strings.HasPrefix(final, "/media/") && !regexp.MustCompile(`^/\d{4}/\d{2}/[^/]+/$`).MatchString(final) && final != "/files/" {
					t.Errorf("→ %s", final)
				}
			case "download-wpfb":
				// The files kept by the migration serve the file (401 with a login link when anonymous), the rest are 410.
				id, _ := strconv.Atoi(row[2])
				kept := keptFiles[id]
				switch {
				case kept != "" && ((code != 401 && code != 403) || !sameFile(final, kept)):
					t.Errorf("kept wpfb %d → %d %s", id, code, final)
				case kept == "" && code != 410:
					t.Errorf("removed wpfb %d → %d", id, code)
				}
			}
		})
	}
	t.Logf("%v", counts)
}

// sameFile compares an address with an archive path, percent-encoding aside.
func sameFile(addr, p string) bool {
	u, err := url.PathUnescape(strings.TrimPrefix(addr, "/files/"))
	return err == nil && u == p
}

func chainKey(chain []int) string {
	parts := make([]string, len(chain))
	for i, n := range chain {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, " ")
}

func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

func TestOtherOldAddresses(t *testing.T) {
	srv := newSEOServer(t)
	post := srv.site().Posts[0]
	tests := []struct {
		target string
		code   int
		loc    string
	}{
		{"/?p=" + strconv.Itoa(post.ID), 301, post.OldPath()},
		{"/?p=999999", 404, ""},
		{"/?page_id=2", 301, "/whoami/"},
		{"/?page_id=26", 410, ""},
		{"/?s=1c+excel", 302, "/search?q=1c+excel"},
		{"/?p=abc", 404, ""},
		{"/feed", 301, "/feed/"},
		{"/2031/01/15/", 404, ""},
		{"/?feed=rss2", 301, "/feed/"},
		{"/?wpfb_dl=2", 301, "/files/universal-ert/zagruzka_doc_excel.ert"},
		{"/?wpfb_dl=3", 410, ""},
		{"/?wpfb_dl=x", 410, ""},
		{"/download/nope.rar", 410, ""},
		{"/download/servis/", 301, "/files/"},
		{"/?cat=148", 301, "/archive/1s-8-3/"},
		{"/?m=200807", 301, "/2008/07/"},
		{"/?utm_source=x", 200, ""},
		{"/files/conf/1Cv8.cf", 410, ""},
		{"/files/conf/demo.cf", 403, ""}, // no accounts here; with login enabled it is 401, see TestDownloadAccess
		{"/files/tools/readme.txt", 200, ""},
		{"/files/nope.zip", 404, ""},
		{"/2008/07/07/", 301, "/2008/07/"},
		{post.OldPath() + "amp/", 301, post.OldPath()},
		{post.OldPath() + "2/", 301, post.OldPath()},
		{"/category/1s-8-3/page/2/", 301, "/archive/1s-8-3/"},
		{"/category/nope/", 404, ""},
		{"/tag/nope/", 404, ""},
		{"/page/3/", 301, "/"},
		{"/author/admin/", 301, "/"},
		{"/search/excel/", 302, "/search?q=excel"},
		{"/comments/feed/", 301, "/feed/"},
		{"/sitemap_index.xml", 301, "/sitemap.xml"},
		{"/wp-content/uploads/nope.png", 410, ""},
		{"/wp-content/plugins/x/readme.txt", 410, ""},
		{"/2008", 301, "/2008/"},
		{"/about/politika-konfidencialnosti/", 301, "/privacy/"},
		{"/about/privacy-policy/", 301, "/privacy/en/"},
		{"/privacy", 301, "/privacy/"},
		{"/privacy/de/", 404, ""},
		{"/prostoi-uchet/", 301, "/projects/simple/"},
		{"/prostoi-uchet", 301, "/projects/simple/"},
		{"/index.php", 301, "/"},
		{"/index.php?p=" + strconv.Itoa(post.ID), 301, post.OldPath()},
		{"/index.php?s=1c+excel", 302, "/search?q=1c+excel"},
		{"/index.php?page_id=2", 301, "/whoami/"},
		{"/index.php?p=999999", 301, "/?p=999999"},
		{"/index.php?utm_source=x", 301, "/?utm_source=x"},
		{"/?rest_route=/batch/v1", 410, ""},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			rec := do(srv, "GET", tt.target)
			if rec.Code != tt.code {
				t.Fatalf("code %d, want %d (%s)", rec.Code, tt.code, rec.Header().Get("Location"))
			}
			if tt.loc != "" && rec.Header().Get("Location") != tt.loc {
				t.Errorf("Location %q, want %q", rec.Header().Get("Location"), tt.loc)
			}
		})
	}
}

func TestBotPaths(t *testing.T) {
	srv := newSEOServer(t)
	for _, tt := range []struct{ method, path string }{
		{"GET", "/wp-login.php"}, {"POST", "/wp-login.php"}, {"GET", "/wp-admin/"}, {"GET", "/wp-admin/admin-ajax.php"},
		{"POST", "/xmlrpc.php"}, {"GET", "/wp-json/wp/v2/users"}, {"GET", "/wp-includes/js/jquery.js"},
		{"POST", "/?rest_route=/batch/v1"}, {"GET", "/?rest_route=%2Fbatch%2Fv1"},
	} {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			rec := do(srv, tt.method, tt.path)
			if rec.Code != http.StatusGone || rec.Body.Len() != 0 {
				t.Errorf("code %d, body %d bytes; want 410 without body", rec.Code, rec.Body.Len())
			}
		})
	}
}

// TestRootMethods: scanners POST to / every day; that is not a missing page.
func TestRootMethods(t *testing.T) {
	srv := newSEOServer(t)
	for _, m := range []string{"POST", "OPTIONS", "PUT"} {
		t.Run(m, func(t *testing.T) {
			rec := do(srv, m, "/")
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("code %d, Allow %q; want 405 GET, HEAD", rec.Code, rec.Header().Get("Allow"))
			}
		})
	}
	if rec := do(srv, "POST", "/nope/"); rec.Code != http.StatusNotFound {
		t.Errorf("POST /nope/ → %d, want 404", rec.Code)
	}
	if rec := do(srv, "HEAD", "/"); rec.Code != http.StatusOK {
		t.Errorf("HEAD / → %d, want 200", rec.Code)
	}
}

func TestFeeds(t *testing.T) {
	srv := newSEOServer(t)
	cat := srv.site().Categories[0]
	tag := srv.site().Tags[0]
	for _, p := range []string{"/feed/", "/archive/" + cat.Slug + "/feed/", "/archive/tag/" + tag.Slug + "/feed/", "/projects/agent/feed/", "/projects/onec-mcp/feed/"} {
		t.Run(p, func(t *testing.T) {
			rec := do(srv, "GET", p)
			if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/rss+xml") {
				t.Fatalf("code %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			var doc struct {
				Version string `xml:"version,attr"`
				Channel struct {
					Title string `xml:"title"`
					Link  string `xml:"link"`
				} `xml:"channel"`
			}
			var items struct {
				Channel struct {
					Items []struct {
						Title       string `xml:"title"`
						Link        string `xml:"link"`
						PubDate     string `xml:"pubDate"`
						Description string `xml:"description"`
					} `xml:"item"`
				} `xml:"channel"`
			}
			if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if err := xml.Unmarshal(rec.Body.Bytes(), &items); err != nil {
				t.Fatal(err)
			}
			its := items.Channel.Items
			if doc.Version != "2.0" || doc.Channel.Title == "" || !strings.Contains(rec.Body.String(), "<link>"+testPublic) {
				t.Errorf("channel %+v", doc.Channel)
			}
			if len(its) == 0 && p != "/projects/onec-mcp/feed/" || len(its) > feedItems {
				t.Fatalf("%d items", len(its))
			}
			for _, it := range its {
				if it.Title == "" || !strings.HasPrefix(it.Link, testPublic+"/") || it.PubDate == "" || it.Description == "" {
					t.Errorf("item %q %q %q", it.Title, it.Link, it.PubDate)
				}
				if strings.Contains(it.Description, `src="/`) || strings.Contains(it.Description, `href="/`) && !strings.Contains(it.Description, `href="//`) {
					t.Errorf("%s: relative link in description", it.Link)
				}
			}
		})
	}
	if c := do(srv, "GET", "/archive/tag/nope/feed/").Code; c != 404 {
		t.Errorf("unknown tag feed: %d", c)
	}
}

// cspBreakRe finds markup in rendered content that the CSP blocks: inline scripts and styles,
// frames and plugins, plain-http images.
var cspBreakRe = regexp.MustCompile(`<(?:script|iframe|object|embed|link)\b|\sstyle="|<img[^>]+src="http://`)

func TestContentCSP(t *testing.T) {
	st := newSEOServer(t).site()
	check := func(where string, body template.HTML) {
		if m := cspBreakRe.FindString(string(body)); m != "" {
			t.Errorf("%s: %q не пройдёт CSP", where, m)
		}
	}
	for _, p := range st.Posts {
		check(p.OldPath(), p.Body)
	}
	for _, n := range st.AllNews {
		check(n.URL(), n.Body)
	}
	for _, p := range st.Projects {
		check(p.URL(), p.Body)
	}
	for _, p := range st.Pages {
		check(p.Path, p.Body)
	}
}

// TestNoDeadFileLinks: content links to the archive by file address or by the anchor of a kept
// file's row on /files/ (#wpfb-N); anchors of files that are gone (stage 4) are dead.
func TestNoDeadFileLinks(t *testing.T) {
	srv := newSEOServer(t)
	st := srv.site()
	anchors := map[string]bool{}
	for _, e := range srv.fileStore.List() {
		anchors["#"+e.Anchor()] = true
	}
	re := regexp.MustCompile(`href="/files/([^"#]*)(#[^"]*)?"`)
	check := func(where string, body template.HTML) {
		for _, m := range re.FindAllStringSubmatch(string(body), -1) {
			if m[2] != "" {
				if m[1] != "" || !anchors[m[2]] {
					t.Errorf("%s: dead anchor link %s", where, m[0])
				}
				continue
			}
			if m[1] == "" {
				continue
			}
			p, _ := url.PathUnescape(m[1])
			if _, ok := srv.fileStore.Get(p); !ok {
				t.Errorf("%s: no archive file %s", where, p)
			}
		}
	}
	for _, p := range st.Posts {
		check(p.OldPath(), p.Body)
	}
	for _, n := range st.AllNews {
		check(n.URL(), n.Body)
	}
}

func TestPages(t *testing.T) {
	srv := newSEOServer(t)
	tests := []struct {
		path, lang, title, body, alt string
	}{
		{"/privacy/", "ru", "Политика конфиденциальности", "Мобильные приложения", `href="/privacy/en/" hreflang="en"`},
		{"/privacy/en/", "en", "Privacy policy", "Mobile apps", `href="/privacy/" hreflang="ru"`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			code, body := get(t, srv, tt.path)
			if code != 200 {
				t.Fatalf("code %d", code)
			}
			for _, want := range []string{`<html lang="` + tt.lang + `">`, tt.title, tt.body, tt.alt, `rel="canonical" href="` + testPublic + tt.path + `"`} {
				if !strings.Contains(body, want) {
					t.Errorf("no %q", want)
				}
			}
		})
	}
}

func TestSitemapRobots(t *testing.T) {
	srv := newSEOServer(t)
	rec := do(srv, "GET", "/sitemap.xml")
	var us struct {
		URLs []struct {
			Loc     string `xml:"loc"`
			LastMod string `xml:"lastmod"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &us); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, u := range us.URLs {
		if have[u.Loc] {
			t.Errorf("duplicate %s", u.Loc)
		}
		have[u.Loc] = true
	}
	st := srv.site()
	var want []string
	for _, p := range st.Posts {
		want = append(want, p.OldPath())
	}
	for _, p := range st.Projects {
		want = append(want, p.URL())
	}
	for _, n := range st.News {
		want = append(want, n.URL())
	}
	want = append(want, "/", "/projects/", "/news/", "/archive/", "/files/", "/whoami/", "/privacy/", "/privacy/en/", "/archive/1s-8-3/", "/2008/", "/2008/07/")
	for _, p := range want {
		if !have[testPublic+p] {
			t.Errorf("sitemap: no %s", p)
		}
	}
	// every sitemap address answers 200 itself
	for _, u := range us.URLs {
		if c := do(srv, "GET", strings.TrimPrefix(u.Loc, testPublic)).Code; c != 200 {
			t.Errorf("%s: %d", u.Loc, c)
		}
	}
	robots := do(srv, "GET", "/robots.txt").Body.String()
	for _, s := range []string{"Disallow: /mcp", "Disallow: /oauth/", "Disallow: /search", "Sitemap: " + testPublic + "/sitemap.xml"} {
		if !strings.Contains(robots, s) {
			t.Errorf("robots.txt: no %q", s)
		}
	}
}

var (
	metaRe = regexp.MustCompile(`<(?:meta (?:name|property)="([^"]+)" content="([^"]*)"|link rel="canonical" href="([^"]*)")>`)
	ldRe   = regexp.MustCompile(`<script type="application/ld\+json">(.*?)</script>`)
)

func TestMeta(t *testing.T) {
	// news are drafts until published; preview mode shows them
	srv := newServerWith(t, site.Options{Drafts: true}, Options{Content: contentDir, PublicURL: testPublic})
	post, _ := srv.site().Post("/2025/01/multipart-eto-prosto/")
	news := srv.site().News[0]
	tests := []struct {
		path, canonical, title, ogType string
		ld, image                      bool
	}{
		{"/", testPublic + "/", "programmer.com.ua", "website", false, false},
		{"/projects/agentventa/?x=1", testPublic + "/projects/agentventa/", "", "website", false, true},
		{post.OldPath(), testPublic + post.OldPath(), cmpOr(post.SEOTitle, post.Title), "article", true, false},
		{news.URL(), testPublic + news.URL(), news.Title, "article", true, false},
		{"/archive/tag/" + srv.site().Tags[0].Slug + "/", testPublic + "/archive/tag/" + srv.site().Tags[0].Slug + "/", "", "website", false, false},
		{"/2008/", testPublic + "/2008/", "", "website", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := do(srv, "GET", tt.path)
			html := rec.Body.String()
			m := map[string]string{}
			for _, x := range metaRe.FindAllStringSubmatch(html, -1) {
				if x[3] != "" {
					m["canonical"] = x[3]
				} else {
					m[x[1]] = x[2]
				}
			}
			if m["canonical"] != tt.canonical || m["og:url"] != tt.canonical {
				t.Errorf("canonical %q og:url %q, want %q", m["canonical"], m["og:url"], tt.canonical)
			}
			if tt.title != "" && m["og:title"] != tt.title {
				t.Errorf("og:title %q, want %q", m["og:title"], tt.title)
			}
			for _, k := range []string{"description", "og:description", "og:image", "twitter:card", "twitter:image"} {
				if m[k] == "" {
					t.Errorf("no %s", k)
				}
			}
			if !strings.HasPrefix(m["og:image"], testPublic+"/") {
				t.Errorf("og:image %q", m["og:image"])
			}
			if tt.image && strings.HasSuffix(m["og:image"], defaultImage) {
				t.Errorf("og:image is the default one")
			}
			if m["og:type"] != tt.ogType {
				t.Errorf("og:type %q", m["og:type"])
			}
			if !strings.Contains(html, `<html lang="ru">`) {
				t.Error("no lang=ru")
			}
			ld := ldRe.FindStringSubmatch(html)
			if (ld != nil) != tt.ld {
				t.Fatalf("JSON-LD present %v", ld != nil)
			}
			if ld != nil {
				var v map[string]any
				if err := json.Unmarshal([]byte(ld[1]), &v); err != nil {
					t.Fatalf("JSON-LD: %v: %s", err, ld[1])
				}
				if v["@type"] != "BlogPosting" || v["url"] != tt.canonical || v["headline"] == "" || v["datePublished"] == "" {
					t.Errorf("JSON-LD %v", v)
				}
			}
		})
	}
	if html := do(srv, "GET", "/nope/").Body.String(); !strings.Contains(html, `content="noindex"`) || strings.Contains(html, `rel="canonical"`) {
		t.Error("404: want noindex without canonical")
	}
	if html := do(srv, "GET", "/search?q=x").Body.String(); !strings.Contains(html, `content="noindex"`) {
		t.Error("search: want noindex")
	}
	if c := do(srv, "GET", "/static/og.png").Code; c != 200 {
		t.Errorf("og.png: %d", c)
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv := newSEOServer(t)
	for _, hsts := range []bool{false, true} {
		rec := do(Secure(srv, hsts), "GET", "/")
		h := rec.Header()
		csp := h.Get("Content-Security-Policy")
		if strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "script-src 'self' 'sha256-") {
			t.Errorf("CSP %q", csp)
		}
		// the inline theme script in the page is the one the hash allows
		script := regexp.MustCompile(`<script>(.*?)</script>`).FindStringSubmatch(rec.Body.String())
		if script == nil {
			t.Fatal("no inline script")
		}
		sum := sha256.Sum256([]byte(script[1]))
		if !strings.Contains(csp, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
			t.Errorf("inline script hash not in CSP")
		}
		if strings.Contains(rec.Body.String(), ` style="`) {
			t.Error("inline style attribute: blocked by CSP")
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") == "" {
			t.Errorf("headers %v", h)
		}
		if (h.Get("Strict-Transport-Security") != "") != hsts {
			t.Errorf("hsts=%v: %q", hsts, h.Get("Strict-Transport-Security"))
		}
	}
}

func TestSearchPage(t *testing.T) {
	srv := newSEOServer(t)
	tests := []struct {
		q    string
		want []string
		not  []string
	}{
		{"", []string{"Введите текст"}, []string{"<mark>"}},
		{"multipart", []string{`href="/2025/01/multipart-eto-prosto/"`, "<mark>"}, nil},
		{"zzqqxx", []string{"ничего не найдено"}, nil},
		{`<script>alert(1)</script>`, []string{"&lt;script&gt;"}, []string{"<script>alert"}},
		{"%' OR 1=1 --", []string{"grep -ri"}, nil},
		{"1С", []string{"стр. 1 из", `rel="next"`}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			rec := do(srv, "GET", "/search?q="+url.QueryEscape(tt.q))
			if rec.Code != 200 {
				t.Fatalf("code %d", rec.Code)
			}
			html := rec.Body.String()
			for _, s := range tt.want {
				if !strings.Contains(html, s) {
					t.Errorf("no %q", s)
				}
			}
			for _, s := range tt.not {
				if strings.Contains(html, s) {
					t.Errorf("has %q", s)
				}
			}
		})
	}
	if html := do(srv, "GET", "/search?q=1%D0%A1&page=2").Body.String(); !strings.Contains(html, "стр. 2 из") || !strings.Contains(html, `rel="prev"`) {
		t.Error("page 2")
	}
}

func TestIcons(t *testing.T) {
	srv := Secure(newSEOServer(t), false)
	for path, ctype := range map[string]string{"/favicon.ico": "image/", "/favicon.svg": "image/svg+xml",
		"/apple-touch-icon.png": "image/png", "/apple-touch-icon-precomposed.png": "image/png",
		"/static/icon-192.png": "image/png", "/static/icon-512.png": "image/png"} {
		rec := do(srv, "GET", path)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), ctype) ||
			rec.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Errorf("%s: %d %q %q", path, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
		}
	}
	if csp := do(srv, "GET", "/favicon.svg").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'unsafe-inline'") {
		t.Errorf("favicon.svg CSP %q", csp)
	}
	body := do(srv, "GET", "/").Body.String()
	for _, link := range []string{`<link rel="icon" href="/favicon.svg" type="image/svg+xml">`,
		`<link rel="icon" href="/favicon.ico" sizes="32x32">`, `<link rel="apple-touch-icon" href="/apple-touch-icon.png">`} {
		if !strings.Contains(body, link) {
			t.Errorf("no %s", link)
		}
	}
}

func TestAnalytics(t *testing.T) {
	const id, code = "G-TEST12345", "abcDEF_123-verification"
	off := Secure(newSEOServer(t), false)
	on := Secure(newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic, GA4: id, GSCVerification: code}), false)
	tag := `src="/static/ga.js?v=`
	tests := []struct {
		name    string
		srv     http.Handler
		path    string
		csp     string
		tag     bool
		meta    bool
		privacy string
	}{
		{"off", off, "/", CSP, false, false, ""},
		{"off 404", off, "/nope/", CSP, false, false, ""},
		{"on", on, testPublic + "/", CSPAnalytics, true, true, "/privacy/"},
		{"on news", on, testPublic + "/news/", CSPAnalytics, true, true, "/privacy/"},
		{"on 404", on, testPublic + "/nope/", CSPAnalytics, true, true, "/privacy/"},
		{"on admin", on, testPublic + "/admin/", CSP, false, true, ""},
		{"on admin sub", on, testPublic + "/admin/x", CSP, false, true, ""},
		{"on oauth", on, testPublic + "/oauth/x", CSP, false, true, ""},
		{"on staging host", on, "https://staging.example.test/", CSP, false, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(tt.srv, "GET", tt.path)
			body := rec.Body.String()
			if got := rec.Header().Get("Content-Security-Policy"); got != tt.csp {
				t.Errorf("CSP %q, want %q", got, tt.csp)
			}
			if strings.Contains(body, tag) != tt.tag || strings.Contains(body, `data-id="`+id+`"`) != tt.tag ||
				strings.Contains(body, `id="consent"`) != tt.tag || strings.Contains(body, `id="consent-open"`) != tt.tag {
				t.Errorf("tag and banner: want %v", tt.tag)
			}
			if strings.Contains(body, "googletagmanager") {
				t.Error("gtag.js is loaded by ga.js after consent, not by the page")
			}
			if tt.privacy != "" && !strings.Contains(body, `id="consent-open" href="`+tt.privacy+`"`) {
				t.Errorf("no cookie settings link to %s", tt.privacy)
			}
			meta := `<meta name="google-site-verification" content="` + code + `">`
			if strings.Contains(body, meta) != tt.meta {
				t.Errorf("verification meta: want %v", tt.meta)
			}
		})
	}
	if CSP == CSPAnalytics || strings.Contains(CSP, "google") {
		t.Errorf("plain CSP %q", CSP)
	}
	for _, src := range []string{"script-src 'self' 'sha256-", "https://www.googletagmanager.com;",
		"connect-src 'self' https://*.google-analytics.com https://*.analytics.google.com https://www.googletagmanager.com;"} {
		if !strings.Contains(CSPAnalytics, src) {
			t.Errorf("CSPAnalytics has no %q", src)
		}
	}
	if strings.Contains(CSPAnalytics, "unsafe-inline") {
		t.Error("unsafe-inline")
	}
	js := do(on, "GET", "/static/ga.js").Body.String()
	for _, s := range []string{`ad_storage: "denied"`, `ad_user_data: "denied"`, `ad_personalization: "denied"`, `analytics_storage: "denied"`} {
		if !strings.Contains(js, s) {
			t.Errorf("ga.js: no default %s", s)
		}
	}
	if regexp.MustCompile(`ad_(storage|user_data|personalization): "granted"`).MatchString(js) {
		t.Error("ga.js grants an advertising signal")
	}
}

func TestAnalyticsEnglish(t *testing.T) {
	on := Secure(newServerWith(t, site.Options{}, Options{Content: contentDir, PublicURL: testPublic, GA4: "G-TEST12345"}), false)
	body := do(on, "GET", testPublic+"/privacy/en/").Body.String()
	if !strings.Contains(body, `href="/privacy/en/">cookie settings</a>`) || !strings.Contains(body, ">Decline</button>") {
		t.Error("English banner and link on /privacy/en/")
	}
}
