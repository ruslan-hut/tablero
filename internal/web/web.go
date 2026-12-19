// Package web renders the hub: server-side HTML pages and embedded static files.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tablero/internal/files"
	"tablero/internal/search"
	"tablero/internal/site"
	"tablero/internal/state"
	"tablero/internal/users"
)

//go:embed templates static
var webFS embed.FS

// navItem is a section link in the header; Key is its hotkey.
type navItem struct {
	Key, Section, Name, Href string
}

var navItems = []navItem{
	{"1", "projects", "projects", "/projects/"},
	{"2", "news", "news", "/news/"},
	{"3", "archive", "archive", "/archive/"},
	{"4", "files", "files", "/files/"},
	{"5", "whoami", "whoami", "/whoami/"},
}

// page is the data every template gets.
type page struct {
	Title       string
	Description string
	Section     string
	Path        string
	Stats       site.Stats
	Data        any
	// Canonical is the absolute address of the page; empty: the request path.
	Canonical string
	// Image is the Open Graph picture, a site path or absolute; empty: the default one.
	Image string
	// OGType is og:type: "article" for posts and news, "website" otherwise.
	OGType string
	// JSONLD is the structured data of the page, if any.
	JSONLD any
	// Feed is the RSS of the page, if it has its own besides /feed/.
	Feed    string
	NoIndex bool
	// Lang is the html lang and og:locale language; empty: ru.
	Lang string
	// User is the signed-in visitor, nil for anonymous ones; Accounts: the site has accounts.
	User     *state.User
	Accounts bool
	// GA4 is the Measurement ID when the page carries the tag and the consent banner.
	GA4 string
	// Verification is the google-site-verification code, if any.
	Verification string
}

// Server serves the hub pages.
type Server struct {
	src       func() *site.Site
	pages     map[string]*template.Template
	static    fs.FS
	version   map[string]string
	mux       *http.ServeMux
	onError   func(source, msg string)
	content   string
	publicURL string
	users     *users.Web
	fileStore *files.Store
	admin     *AdminOptions
	ga4       string
	gsc       string
	// host is the host of publicURL: the GA4 tag goes only there, not to staging addresses of the same process.
	host string

	searchMu   sync.Mutex
	searchSite *site.Site
	searchIx   *search.Index
}

func (s *Server) site() *site.Site { return s.src() }

// Options configure the handler.
type Options struct {
	// Content is the content directory: media from Content/media, downloads from Content/files.
	Content string
	// Telegram is the discussion link under posts and news; empty hides the line.
	Telegram string
	// OnError records render failures.
	OnError func(source, msg string)
	// PublicURL is the external address of the site, for canonical links, feeds and the sitemap.
	PublicURL string
	// Users serves site accounts (/login/, /register/, /account/ …); nil leaves them out.
	Users *users.Web
	// Files is the download archive (/files/); nil: an empty archive.
	Files *files.Store
	// Version is the build shown by /healthz (the commit).
	Version string
	// Admin is the web admin (/admin/); it needs Users and Files, nil leaves it out.
	Admin *AdminOptions
	// GA4 is the Measurement ID of Google Analytics; empty: no tag, no banner, the plain CSP. The tag is
	// served only on the PublicURL host.
	GA4 string
	// GSCVerification is the google-site-verification meta tag content; empty leaves it out.
	GSCVerification string
}

// New builds the handler; src returns the current content and may change between requests.
func New(src func() *site.Site, o Options) (*Server, error) {
	static, err := fs.Sub(webFS, "static")
	if err != nil {
		return nil, err
	}
	if o.Users == nil || o.Files == nil {
		o.Admin = nil
	}
	srv := &Server{src: src, onError: o.OnError, content: o.Content, users: o.Users, fileStore: o.Files, admin: o.Admin, ga4: o.GA4, gsc: o.GSCVerification,
		publicURL: strings.TrimRight(cmpOr(o.PublicURL, "http://localhost:8080"), "/"), static: static, version: map[string]string{}, pages: map[string]*template.Template{}}
	if u, err := url.Parse(srv.publicURL); err == nil {
		srv.host = u.Host
	}
	for _, name := range []string{"term.css", "term.js", "ga.js"} {
		b, err := fs.ReadFile(static, name)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		srv.version[name] = hex.EncodeToString(sum[:4])
	}

	funcs := template.FuncMap{
		"nav":          func() []navItem { return navItems },
		"static":       srv.staticURL,
		"projectSlugs": srv.projectSlugs,
		"date":         func(t time.Time) string { return t.Format(time.DateOnly) },
		"when": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.UTC().Format("2006-01-02 15:04")
		},
		"join":     strings.Join,
		"plural":   plural,
		"size":     size,
		"category": srv.categoryName,
		"tag":      func(slug string) string { return srv.site().TagName(slug) },
		"contains": func(h template.HTML, sub string) bool { return strings.Contains(string(h), sub) },
		"telegram": func() string { return o.Telegram },
		"storeName": func(u string) string {
			if strings.Contains(u, "play.google.com") {
				return "Google Play"
			}
			return u
		},
		"themeScript": func() template.JS { return themeScript },
		"abs":         srv.abs,
		"post": func(path string) *site.Post {
			if p, ok := srv.site().Post(path); ok {
				return &p
			}
			return nil
		},
	}
	for _, name := range []string{"home", "projects", "project", "news", "archive", "category", "files", "whoami", "search", "post", "404", "tag", "tags", "period", "newsitem", "page",
		"login", "register", "notice", "confirm", "reset", "account",
		"admin-login", "admin-users", "admin-user", "admin-files", "admin-file"} {
		tpl := []string{"templates/base.html", "templates/posts.html", "templates/forms.html", "templates/" + name + ".html"}
		if strings.HasPrefix(name, "admin-") {
			tpl = append(tpl, "templates/admin.html")
		}
		t, err := template.New(name).Funcs(funcs).ParseFS(webFS, tpl...)
		if err != nil {
			return nil, err
		}
		srv.pages[name] = t
	}

	m := http.NewServeMux()
	m.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	// Icons at the root: browsers and bots ask for them without a <link>. favicon.svg picks its colours
	// for the OS theme with an inline <style>, which the site CSP would block.
	for path, name := range map[string]string{"favicon.ico": "favicon.ico", "favicon.svg": "favicon.svg",
		"apple-touch-icon.png": "apple-touch-icon.png", "apple-touch-icon-precomposed.png": "apple-touch-icon.png"} {
		m.Handle("GET /"+path, cacheStatic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
			http.ServeFileFS(w, r, static, name)
		})))
	}
	m.Handle("GET /media/", http.StripPrefix("/media/", srv.movedMedia(cacheMedia(http.FileServerFS(os.DirFS(filepath.Join(o.Content, "media")))))))
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte("ok " + cmpOr(o.Version, "dev") + "\n"))
	})
	m.HandleFunc("GET /{$}", srv.home)
	m.HandleFunc("GET /feed/{$}", srv.feed)
	m.HandleFunc("GET /sitemap.xml", srv.sitemap)
	m.HandleFunc("GET /robots.txt", srv.robots)
	m.HandleFunc("GET /projects/{$}", srv.projects)
	m.HandleFunc("GET /projects/{slug}/{$}", srv.project)
	m.HandleFunc("GET /projects/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := srv.site().ProjectMovedFrom(r.PathValue("slug")); ok {
			http.Redirect(w, r, p.URL(), http.StatusMovedPermanently)
			return
		}
		u := *r.URL
		u.Path += "/"
		http.Redirect(w, r, u.String(), http.StatusMovedPermanently)
	})
	m.HandleFunc("GET /projects/{slug}/feed/{$}", srv.projectFeed)
	m.HandleFunc("GET /news/{$}", srv.news)
	m.HandleFunc("GET /news/{slug}/{$}", srv.newsItem)
	m.HandleFunc("GET /archive/{$}", srv.archive)
	m.HandleFunc("GET /archive/{category}/{$}", srv.category)
	m.HandleFunc("GET /archive/{a}/{b}/{$}", srv.archive2)
	m.HandleFunc("GET /archive/tag/{slug}/feed/{$}", srv.tagFeed)
	m.HandleFunc("GET /files/{$}", srv.filesPage)
	m.HandleFunc("GET /files/{path...}", srv.download)
	m.HandleFunc("GET /whoami/{$}", srv.whoami)
	m.HandleFunc("GET /search", srv.search)
	m.HandleFunc("GET /search.json", srv.searchJSON)
	if srv.users != nil {
		srv.authRoutes(m)
	}
	if srv.admin != nil {
		srv.adminRoutes(m)
	}
	m.HandleFunc("/", srv.fallback)
	srv.mux = m
	return srv, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(permanentRedirects{w}, r)
}

// permanentRedirects turns ServeMux's 307 for a missing trailing slash (Go 1.26) into 301: the
// address with the slash is the canonical one.
type permanentRedirects struct{ http.ResponseWriter }

func (w permanentRedirects) WriteHeader(code int) {
	if code == http.StatusTemporaryRedirect {
		code = http.StatusMovedPermanently
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w permanentRedirects) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) staticURL(name string) string {
	if v, ok := s.version[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	return "/static/" + name
}

func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("v") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		h.ServeHTTP(w, r)
	})
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Server) fail(w http.ResponseWriter, name string, err error) {
	log.Printf("render %s: %v", name, err)
	if s.onError != nil {
		s.onError("render", name+": "+err.Error())
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, p page) {
	p.Stats = s.site().Stats()
	p.Stats.Files = s.fileCount()
	if status != http.StatusOK {
		p.NoIndex = true
	}
	if p.Canonical == "" && !p.NoIndex {
		p.Canonical = s.abs(r.URL.Path)
	}
	p.Description = cmpOr(p.Description, siteDescription)
	p.Image = s.abs(cmpOr(p.Image, defaultImage))
	p.OGType = cmpOr(p.OGType, "website")
	p.Accounts = s.users != nil
	p.Verification = s.gsc
	if s.ga4 != "" && r.Host == s.host && !noAnalytics(r.URL.Path) {
		p.GA4 = s.ga4
		w.Header().Set("Content-Security-Policy", CSPAnalytics)
	}
	if c, ok := users.FromContext(r.Context()); ok {
		p.User = &c.User
		// A page with the visitor's name in it must not land in a shared cache.
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if p.Accounts {
		w.Header().Add("Vary", "Cookie")
	}
	var buf bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&buf, "base", p); err != nil {
		s.fail(w, name, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

const homeCategories = 6

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		if isBotQuery(r.URL.Query()) {
			s.serveTarget(w, r, gone, true)
			return
		}
		if t, ok := s.queryTarget(r.URL.Query()); ok {
			s.serveTarget(w, r, t, false)
			return
		}
		if q := r.URL.Query(); q.Has("p") || q.Has("page_id") || q.Has("attachment_id") || q.Has("cat") || q.Has("tag") {
			s.notFound(w, r)
			return
		}
	}
	cats := s.site().Categories
	top := cats[:min(homeCategories, len(cats))]
	news := s.site().News[:min(10, len(s.site().News))]
	s.render(w, r, http.StatusOK, "home", page{Section: "home", Path: "~", Data: map[string]any{
		"Projects":       s.site().Projects,
		"News":           news,
		"TopCategories":  top,
		"MoreCategories": len(cats) - len(top),
		"Files":          s.fileCount(),
	}})
}

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "projects", page{Title: "projects", Description: "Проекты: платформы, сервисы, инструменты и Android-приложения.",
		Section: "projects", Path: "~/projects", Data: s.site().ProjectGroups()})
}

func (s *Server) project(w http.ResponseWriter, r *http.Request) {
	p, ok := s.site().Project(r.PathValue("slug"))
	if !ok {
		s.movedProject(w, r, "")
		return
	}
	var img string
	if len(p.Images) > 0 {
		img = p.Images[0]
	}
	s.render(w, r, http.StatusOK, "project", page{Title: p.Title, Description: p.Summary, Section: "projects", Path: "~/projects/" + p.Slug,
		Image: img, Feed: p.URL() + "feed/", Data: map[string]any{
			"Project": p,
			"News":    s.site().NewsOf(p.Slug),
			"Posts":   s.site().ProjectPosts(p),
			"Files":   s.projectFiles(r, p.Files),
		}})
}

func (s *Server) news(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "news", page{Title: "news", Description: "Новости проектов и сайта.", Section: "news", Path: "~/news", Data: s.site().News})
}

func (s *Server) newsItem(w http.ResponseWriter, r *http.Request) {
	n, ok := s.site().NewsEntry(r.PathValue("slug"))
	if !ok {
		s.notFound(w, r)
		return
	}
	desc := excerpt(n.Body, 160)
	canon := s.abs(n.URL())
	s.render(w, r, http.StatusOK, "newsitem", page{Title: n.Title, Description: desc, Section: "news", Path: "~/news", OGType: "article",
		Canonical: canon, JSONLD: s.blogPosting(n.Title, desc, canon, s.abs(defaultImage), n.Date, time.Time{}, nil), Data: n})
}

type yearCount struct{ Year, Count int }

func (s *Server) archive(w http.ResponseWriter, r *http.Request) {
	var years []yearCount
	for _, p := range s.site().Posts {
		y := p.Date.Year()
		if len(years) == 0 || years[len(years)-1].Year != y {
			years = append(years, yearCount{Year: y})
		}
		years[len(years)-1].Count++
	}
	s.render(w, r, http.StatusOK, "archive", page{Title: "archive", Description: "Архив статей с 2007 года: рубрики, теги, годы.", Section: "archive", Path: "~/archive", Data: map[string]any{
		"Categories": s.site().Categories,
		"Years":      years,
		"Tags":       len(s.site().Tags),
		"Pages":      s.site().PagesUnder("/archive/"),
	}})
}

func (s *Server) category(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("category") == "tag" {
		s.render(w, r, http.StatusOK, "tags", page{Title: "теги", Description: "Теги архива статей.", Section: "archive", Path: "~/archive/tag", Data: s.site().Tags})
		return
	}
	c, ok := s.site().Category(r.PathValue("category"))
	if !ok {
		if pg, ok := s.site().Page(r.URL.Path); ok {
			s.page(w, r, pg)
			return
		}
		s.notFound(w, r)
		return
	}
	s.render(w, r, http.StatusOK, "category", page{Title: c.Name, Description: "Статьи рубрики «" + c.Name + "», " + strconv.Itoa(c.Count) + ".",
		Section: "archive", Path: "~/archive/" + c.Slug, Feed: "/archive/" + c.Slug + "/feed/", Data: map[string]any{
			"Category": c,
			"Posts":    s.site().PostsIn(c.Slug),
		}})
}

// archive2 serves /archive/tag/{slug}/ and /archive/{category}/feed/: one pattern, since the two
// would overlap on /archive/tag/feed/.
func (s *Server) archive2(w http.ResponseWriter, r *http.Request) {
	a, b := r.PathValue("a"), r.PathValue("b")
	if a == "tag" {
		t, ok := s.site().Tag(b)
		if !ok {
			s.notFound(w, r)
			return
		}
		s.render(w, r, http.StatusOK, "tag", page{Title: t.Name, Description: "Статьи с тегом «" + t.Name + "», " + strconv.Itoa(t.Count) + ".",
			Section: "archive", Path: "~/archive/tag/" + t.Slug, Feed: "/archive/tag/" + t.Slug + "/feed/", Data: map[string]any{
				"Tag":   t,
				"Posts": s.site().PostsTagged(t.Slug),
			}})
		return
	}
	if c, ok := s.site().Category(a); ok && b == "feed" {
		s.categoryFeed(w, r, c)
		return
	}
	s.notFound(w, r)
}

// period is an archive page of a year or a month.
type period struct {
	Year, Month int
	Path        string
	Updated     time.Time
	Posts       []site.Post
	Months      []period
}

// periods groups posts (newest first) by year and month.
func periods(posts []site.Post) []period {
	var out []period
	for _, p := range posts {
		y, m := p.Date.Year(), int(p.Date.Month())
		if len(out) == 0 || out[len(out)-1].Year != y {
			out = append(out, period{Year: y, Path: fmt.Sprintf("/%04d/", y)})
		}
		yp := &out[len(out)-1]
		yp.Posts = append(yp.Posts, p)
		yp.Updated = maxTime(yp.Updated, p.Updated())
		if len(yp.Months) == 0 || yp.Months[len(yp.Months)-1].Month != m {
			yp.Months = append(yp.Months, period{Year: y, Month: m, Path: fmt.Sprintf("/%04d/%02d/", y, m)})
		}
		mp := &yp.Months[len(yp.Months)-1]
		mp.Posts = append(mp.Posts, p)
		mp.Updated = maxTime(mp.Updated, p.Updated())
	}
	return out
}

var monthNames = [...]string{"", "январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь"}

func (s *Server) periodTarget(year, month string) (target, bool) {
	y, _ := strconv.Atoi(year)
	m, _ := strconv.Atoi(month)
	for _, yp := range periods(s.site().Posts) {
		if yp.Year != y {
			continue
		}
		pp := yp
		if m != 0 {
			i := slices.IndexFunc(yp.Months, func(x period) bool { return x.Month == m })
			if i < 0 {
				return s.emptiedPeriod(y, m)
			}
			pp = yp.Months[i]
		}
		title := strconv.Itoa(y)
		if m != 0 {
			title = monthNames[m] + " " + title
		}
		return target{status: http.StatusOK, serve: func(w http.ResponseWriter, r *http.Request) {
			s.render(w, r, http.StatusOK, "period", page{Title: "архив · " + title,
				Description: fmt.Sprintf("Статьи за %s: %d.", title, len(pp.Posts)),
				Section:     "archive", Path: "~/archive" + strings.TrimSuffix(pp.Path, "/"), Data: pp})
		}}, true
	}
	return s.emptiedPeriod(y, m)
}

// emptiedPeriod sends a year or month left without posts by removals to what is left: the year, else
// the archive. Periods that never had posts stay unknown.
func (s *Server) emptiedPeriod(y, m int) (target, bool) {
	st := s.site()
	had := slices.ContainsFunc(st.Removed, func(r site.Removed) bool {
		var ry, rm int
		fmt.Sscanf(r.From, "/%d/%d/", &ry, &rm)
		return ry == y && (m == 0 || rm == m)
	})
	if !had {
		return target{}, false
	}
	if m != 0 && slices.ContainsFunc(st.Posts, func(p site.Post) bool { return p.Date.Year() == y }) {
		return moved(fmt.Sprintf("/%04d/", y)), true
	}
	return moved("/archive/"), true
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "whoami", page{Title: "whoami", Description: "Руслан Хут — программист: Go, Kotlin, 1С.", Section: "whoami", Path: "~/whoami"})
}

const searchPerPage = 20

// index returns the search index of the current content, rebuilt after a reload.
func (s *Server) index() *search.Index {
	st := s.site()
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if s.searchSite != st {
		s.searchIx, s.searchSite = search.Build(st), st
	}
	return s.searchIx
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if r := []rune(q); len(r) > 200 {
		q = string(r[:200])
	}
	pg, _ := strconv.Atoi(r.URL.Query().Get("page"))
	res := s.index().Search(q, pg, searchPerPage)
	var prev, next string
	link := func(n int) string { return "/search?q=" + url.QueryEscape(q) + "&page=" + strconv.Itoa(n) }
	if res.Page > 1 {
		prev = link(res.Page - 1)
	}
	if res.Page < res.Pages {
		next = link(res.Page + 1)
	}
	s.render(w, r, http.StatusOK, "search", page{Title: "grep " + q, Path: "~", NoIndex: true, Data: map[string]any{
		"Q": q, "Result": res, "Prev": prev, "Next": next,
	}})
}

// fallback serves what ServeMux patterns cannot express: posts at /YYYY/MM/slug/ (that pattern
// would conflict with /static/ and /media/), date archives and the old WordPress addresses.
func (s *Server) fallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if isBotPath(r.URL.Path) || isBotQuery(r.URL.Query()) {
			w.WriteHeader(http.StatusGone)
			return
		}
		if r.URL.Path == "/" {
			// POST / and OPTIONS / are scanners: the page exists, the method does not.
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.notFound(w, r)
		return
	}
	p := r.URL.Path
	if p == "/index.php" {
		s.indexPHP(w, r)
		return
	}
	if pg, ok := s.site().Page(p); ok {
		s.page(w, r, pg)
		return
	}
	if t, ok := s.resolve(p); ok {
		s.serveTarget(w, r, t, isBotPath(p))
		return
	}
	if !strings.HasSuffix(p, "/") && path.Ext(p) == "" {
		_, isPage := s.site().Page(p + "/")
		if _, ok := s.resolve(p + "/"); ok || isPage {
			u := p + "/"
			if r.URL.RawQuery != "" {
				u += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, u, http.StatusMovedPermanently)
			return
		}
	}
	s.notFound(w, r)
}

// page serves a standalone page of pages/ with links to its other-language versions.
func (s *Server) page(w http.ResponseWriter, r *http.Request, pg site.Page) {
	root, _, _ := strings.Cut(strings.Trim(pg.Path, "/"), "/")
	var alt []site.Page
	for _, o := range s.site().Pages {
		if o.Path != pg.Path && strings.HasPrefix(o.Path, "/"+root+"/") && o.Lang != pg.Lang {
			alt = append(alt, o)
		}
	}
	var section string
	if root == "archive" {
		section = "archive"
	}
	s.render(w, r, http.StatusOK, "page", page{
		Title: pg.Title, Description: cmpOr(pg.Description, excerpt(pg.Body, 160)), Path: "~" + strings.TrimSuffix(pg.Path, "/"), Section: section,
		Lang: pg.Lang, Data: map[string]any{"Page": pg, "Alternates": alt},
	})
}

func (s *Server) postHandler(p string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if post, ok := s.site().Post(p); ok {
			s.post(w, r, post)
			return
		}
		s.notFound(w, r)
	}
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, p site.Post) {
	title := p.Title
	if p.SEOTitle != "" {
		title = p.SEOTitle
	}
	desc := cmpOr(p.Description, excerpt(p.Body, 160))
	canon := s.abs(p.OldPath())
	img := s.abs(cmpOr(p.Image, defaultImage))
	tags := make([]string, len(p.Tags))
	for i, t := range p.Tags {
		tags[i] = s.site().TagName(t)
	}
	s.render(w, r, http.StatusOK, "post", page{Title: title, Description: desc, Section: "archive", OGType: "article",
		Canonical: canon, Image: p.Image, JSONLD: s.blogPosting(p.Title, desc, canon, img, p.Date, p.Modified, tags),
		Path: fmt.Sprintf("~/archive/%d", p.Date.Year()), Data: p})
}

func (s *Server) projectSlugs() string {
	ps := s.site().Projects
	slugs := make([]string, len(ps))
	for i, p := range ps {
		slugs[i] = p.Slug
	}
	return strings.Join(slugs, " ")
}

// download serves files listed in the manifest; anything else under files/ is not public.
func (s *Server) categoryName(slug string) string {
	if c, ok := s.site().Category(slug); ok {
		return c.Name
	}
	return slug
}

// cacheMedia serves post media, which never change; directories are not listed.
// movedProject answers a former slug of a renamed project with 301 to its address plus rest,
// anything else with 404.
func (s *Server) movedProject(w http.ResponseWriter, r *http.Request, rest string) {
	if p, ok := s.site().ProjectMovedFrom(r.PathValue("slug")); ok {
		http.Redirect(w, r, p.URL()+rest, http.StatusMovedPermanently)
		return
	}
	s.notFound(w, r)
}

// movedMedia sends /media/projects/<former slug>/<name> of a renamed project to its new folder.
func (s *Server) movedMedia(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "projects/"); ok {
			if slug, name, ok := strings.Cut(rest, "/"); ok {
				if p, ok := s.site().ProjectMovedFrom(slug); ok {
					http.Redirect(w, r, "/media/projects/"+p.Slug+"/"+name, http.StatusMovedPermanently)
					return
				}
			}
		}
		h.ServeHTTP(w, r)
	})
}

func cacheMedia(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=2592000")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusNotFound, "404", page{Title: "404", Path: "~", Data: map[string]any{"Path": r.URL.Path}})
}

func plural(n int, one, few, many string) string {
	n %= 100
	if n >= 11 && n <= 14 {
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	}
	return many
}

func size(n int64) string {
	switch {
	case n <= 0:
		return "—"
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f K", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f M", float64(n)/(1<<20))
}
