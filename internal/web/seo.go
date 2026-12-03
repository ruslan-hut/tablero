package web

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"html"
	"html/template"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"tablero/internal/site"
)

const (
	siteName = "programmer.com.ua"
	// siteDescription is the description of pages that have none of their own.
	siteDescription = "Хаб разработок Руслана Хута: проекты на Go, Kotlin и 1С, новости и архив статей с 2007 года."
	authorName      = "Руслан Хут"
	defaultImage    = "/static/og.png"
	feedItems       = 20
)

// themeScript sets the theme before the first paint; it is the only inline script, allowed by hash.
const themeScript = `(function(){var t;try{t=localStorage.getItem("theme")}catch(e){}if(t!=="dark"&&t!=="light")t=matchMedia("(prefers-color-scheme: dark)").matches?"dark":"light";document.documentElement.setAttribute("data-theme",t)})()`

// CSP is the Content-Security-Policy of the site pages: no inline code except themeScript.
var CSP = csp("", "")

// CSPAnalytics is CSP for pages with the GA4 tag: gtag.js and its collection endpoints.
var CSPAnalytics = csp(" https://www.googletagmanager.com",
	" https://*.google-analytics.com https://*.analytics.google.com https://www.googletagmanager.com")

func csp(script, connect string) string {
	sum := sha256.Sum256([]byte(themeScript))
	return "default-src 'self'; script-src 'self' 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'" + script + "; " +
		"style-src 'self'; img-src 'self' data: https:; font-src 'self'; connect-src 'self'" + connect + "; object-src 'none'; " +
		"base-uri 'self'; form-action 'self'; frame-ancestors 'none'"
}

// noAnalytics reports the paths that never carry the GA4 tag.
func noAnalytics(p string) bool {
	for _, pre := range []string{"/admin", "/oauth"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// Secure adds the security headers to every response; a handler may replace the CSP (OAuth login
// page). HSTS is sent only when hsts is set: behind TLS in production.
func Secure(h http.Handler, hsts bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", CSP)
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		hd.Set("X-Frame-Options", "DENY")
		if hsts {
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}
		h.ServeHTTP(w, r)
	})
}

// abs makes a site path absolute with the public URL.
func (s *Server) abs(p string) string {
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return p
	}
	return s.publicURL + p
}

var (
	tagRe2   = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>|<[^>]*>`)
	spaceRe  = regexp.MustCompile(`\s+`)
	localRef = regexp.MustCompile(`((?:href|src)=")/([^/])`)
)

// excerpt is the first n runes of the HTML as plain text, cut at a word.
func excerpt(h template.HTML, n int) string {
	t := strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(tagRe2.ReplaceAllString(string(h), " ")), " "))
	if utf8.RuneCountInString(t) <= n {
		return t
	}
	r := []rune(t)[:n]
	if i := strings.LastIndexByte(string(r), ' '); i > n/2 {
		return string(r)[:i] + "…"
	}
	return string(r) + "…"
}

// absolutize rewrites local href/src in a body to absolute addresses (feeds are read off-site).
func (s *Server) absolutize(h template.HTML) string {
	return localRef.ReplaceAllString(string(h), "${1}"+s.publicURL+"/$2")
}

// blogPosting is the JSON-LD of an article or a news entry.
func (s *Server) blogPosting(title, desc, url, image string, published, modified time.Time, keywords []string) map[string]any {
	ld := map[string]any{
		"@context":         "https://schema.org",
		"@type":            "BlogPosting",
		"headline":         title,
		"description":      desc,
		"url":              url,
		"mainEntityOfPage": url,
		"image":            image,
		"inLanguage":       "ru",
		"datePublished":    published.Format(time.RFC3339),
		"dateModified":     cmp.Or(modified, published).Format(time.RFC3339),
		"author":           map[string]any{"@type": "Person", "name": authorName, "url": s.abs("/whoami/")},
		"publisher":        map[string]any{"@type": "Person", "name": authorName},
	}
	if len(keywords) > 0 {
		ld["keywords"] = strings.Join(keywords, ", ")
	}
	return ld
}

// --- RSS ---

type rssDoc struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Language    string    `xml:"language"`
	LastBuild   string    `xml:"lastBuildDate,omitempty"`
	Self        atomLink  `xml:"atom:link"`
	Items       []rssItem `xml:"item"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type rssItem struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	GUID        rssGUID  `xml:"guid"`
	PubDate     string   `xml:"pubDate"`
	Categories  []string `xml:"category"`
	Description string   `xml:"description"`
}

type rssGUID struct {
	Value     string `xml:",chardata"`
	Permalink bool   `xml:"isPermaLink,attr"`
}

type feedEntry struct {
	title string
	link  string
	date  time.Time
	cats  []string
	body  template.HTML
}

func (s *Server) postEntries(posts []site.Post) []feedEntry {
	out := make([]feedEntry, 0, len(posts))
	for _, p := range posts {
		cats := make([]string, 0, len(p.Categories))
		for _, c := range p.Categories {
			cats = append(cats, s.categoryName(c))
		}
		out = append(out, feedEntry{title: p.Title, link: p.OldPath(), date: p.Date, cats: cats, body: p.Body})
	}
	return out
}

func newsEntries(news []site.News) []feedEntry {
	out := make([]feedEntry, 0, len(news))
	for _, n := range news {
		var cats []string
		if n.Project != "" {
			cats = []string{n.Project}
		}
		out = append(out, feedEntry{title: n.Title, link: n.URL(), date: n.Date, cats: cats, body: n.Body})
	}
	return out
}

// writeFeed writes RSS 2.0 of the newest feedItems entries, full text.
func (s *Server) writeFeed(w http.ResponseWriter, r *http.Request, title, link, desc string, entries []feedEntry) {
	slices.SortStableFunc(entries, func(a, b feedEntry) int { return b.date.Compare(a.date) })
	entries = entries[:min(feedItems, len(entries))]
	ch := rssChannel{Title: title, Link: s.abs(link), Description: desc, Language: "ru",
		Self: atomLink{Href: s.abs(r.URL.Path), Rel: "self", Type: "application/rss+xml"}}
	if len(entries) > 0 {
		ch.LastBuild = entries[0].date.Format(time.RFC1123Z)
	}
	for _, e := range entries {
		u := s.abs(e.link)
		ch.Items = append(ch.Items, rssItem{Title: e.title, Link: u, GUID: rssGUID{Value: u, Permalink: true},
			PubDate: e.date.Format(time.RFC1123Z), Categories: e.cats, Description: s.absolutize(e.body)})
	}
	s.writeXML(w, "application/rss+xml; charset=utf-8", rssDoc{Version: "2.0", Atom: "http://www.w3.org/2005/Atom", Channel: ch})
}

func (s *Server) writeXML(w http.ResponseWriter, ctype string, v any) {
	b, err := xml.MarshalIndent(v, "", " ")
	if err != nil {
		s.fail(w, "xml", err)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Write([]byte(xml.Header))
	w.Write(b)
	w.Write([]byte("\n"))
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	st := s.site()
	entries := append(newsEntries(st.News), s.postEntries(st.Posts[:min(feedItems, len(st.Posts))])...)
	s.writeFeed(w, r, siteName, "/", siteDescription, entries)
}

func (s *Server) categoryFeed(w http.ResponseWriter, r *http.Request, c site.Category) {
	s.writeFeed(w, r, c.Name+" · "+siteName, "/archive/"+c.Slug+"/", "Статьи рубрики «"+c.Name+"»", s.postEntries(s.site().PostsIn(c.Slug)))
}

func (s *Server) tagFeed(w http.ResponseWriter, r *http.Request) {
	t, ok := s.site().Tag(r.PathValue("slug"))
	if !ok {
		s.notFound(w, r)
		return
	}
	s.writeFeed(w, r, t.Name+" · "+siteName, "/archive/tag/"+t.Slug+"/", "Статьи с тегом «"+t.Name+"»", s.postEntries(s.site().PostsTagged(t.Slug)))
}

func (s *Server) projectFeed(w http.ResponseWriter, r *http.Request) {
	st := s.site()
	p, ok := st.Project(r.PathValue("slug"))
	if !ok {
		s.movedProject(w, r, "feed/")
		return
	}
	entries := append(newsEntries(st.NewsOf(p.Slug)), s.postEntries(st.ProjectPosts(p))...)
	s.writeFeed(w, r, p.Title+" · "+siteName, p.URL(), p.Summary, entries)
}

// --- sitemap, robots ---

type urlset struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

func lastmod(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.DateOnly)
}

func newest(posts []site.Post) time.Time {
	var t time.Time
	for _, p := range posts {
		if u := p.Updated(); u.After(t) {
			t = u
		}
	}
	return t
}

// sitemapURLs lists every indexable page.
func (s *Server) sitemapURLs() []sitemapURL {
	st := s.site()
	var out []sitemapURL
	add := func(p string, t time.Time) { out = append(out, sitemapURL{Loc: s.abs(p), LastMod: lastmod(t)}) }
	all := newest(st.Posts)
	var newsDate time.Time
	if len(st.News) > 0 {
		newsDate = st.News[0].Date
	}
	add("/", maxTime(all, newsDate))
	add("/projects/", time.Time{})
	add("/news/", newsDate)
	add("/archive/", all)
	add("/archive/tag/", all)
	add("/files/", time.Time{})
	add("/whoami/", time.Time{})
	for _, p := range st.Pages {
		add(p.Path, p.Updated())
	}
	for _, p := range st.Projects {
		t := newest(st.ProjectPosts(p))
		if n := st.NewsOf(p.Slug); len(n) > 0 {
			t = maxTime(t, n[0].Date)
		}
		add(p.URL(), t)
	}
	for _, n := range st.News {
		add(n.URL(), n.Date)
	}
	for _, c := range st.Categories {
		if c.Count > 0 {
			add("/archive/"+c.Slug+"/", newest(st.PostsIn(c.Slug)))
		}
	}
	for _, t := range st.Tags {
		if t.Count > 0 {
			add("/archive/tag/"+t.Slug+"/", newest(st.PostsTagged(t.Slug)))
		}
	}
	for _, y := range periods(st.Posts) {
		add(y.Path, y.Updated)
		for _, m := range y.Months {
			add(m.Path, m.Updated)
		}
	}
	for _, p := range st.Posts {
		add(p.OldPath(), p.Updated())
	}
	return out
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	s.writeXML(w, "application/xml; charset=utf-8", urlset{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: s.sitemapURLs()})
}

func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write([]byte("User-agent: *\nDisallow: /mcp\nDisallow: /oauth/\nDisallow: /search\nDisallow: /login/\nDisallow: /register/\nDisallow: /reset/\nDisallow: /confirm/\nDisallow: /account/\nDisallow: /admin/\n\nSitemap: " + s.abs("/sitemap.xml") + "\n"))
}
