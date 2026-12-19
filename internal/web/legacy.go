package web

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tablero/docs"
)

// target is what an address resolves to: a redirect (301, 302), 410 Gone, or a page to render.
type target struct {
	status int
	to     string
	serve  http.HandlerFunc
}

func moved(to string) target     { return target{status: http.StatusMovedPermanently, to: to} }
func temporary(to string) target { return target{status: http.StatusFound, to: to} }

var gone = target{status: http.StatusGone}

// pageRules are the decisions for the 19 WordPress pages, see docs/redirects.md.
var pageRules = map[string]target{
	"/about/":                            moved("/whoami/"),
	"/about/politika-konfidencialnosti/": moved("/privacy/"),
	"/about/privacy-policy/":             moved("/privacy/en/"),
	"/android/":                          moved("/projects/"),
	"/android/agent-user-manual/":        moved("/projects/agent/"),
	"/android/podklyuchenie-polzovatelya-cherez-mobilnoe-prilozhenie-agent/": moved("/projects/agent/"),
	"/download/":                        moved("/files/"),
	"/fajly/":                           moved("/files/"),
	"/download/buxuchet-dlya-ukrainy/":  moved("/files/"),
	"/download/prostoj-uchet-8/":        moved("/files/"),
	"/download/servis/":                 moved("/files/"),
	"/download/torgovlya/":              moved("/files/"),
	"/download/universalnye-obrabotki/": moved("/files/"),
	"/download/zoloto-uchet-torgovli-yuvelirnymi-izdeliyami/": moved("/files/"),
	"/download/download-err/":                                 gone,
	"/download/error-vip/":                                    gone,
	"/kupit/":                                                 gone,
	"/opisanie/":                                              moved("/archive/prostoj-uchet/"),
	"/opisanie/prostoi-uchet/":                                moved("/archive/prostoj-uchet/"),
}

// oldRules are old addresses outside docs/urls.csv that still get visits, see docs/redirects.md.
var oldRules = map[string]target{
	"/prostoi-uchet/": moved("/projects/simple/"),
	"/prostoi-uchet":  moved("/projects/simple/"),
}

// legacyMap is docs/urls.csv indexed for the rules.
type legacyMap struct {
	pageByID   map[int]string
	attach     map[string]int
	attachByID map[int]string
	// uploads are the files of an attachment, relative to wp-content/uploads/, the main one first.
	uploads map[int][]string
	// downloads are the old file addresses with their WP-Filebase id (0: drainhole, ahm).
	downloads map[string]int
	catByID   map[int]string
}

func loadLegacy(src []byte) (*legacyMap, error) {
	rows, err := csv.NewReader(bytes.NewReader(src)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("urls.csv: %w", err)
	}
	m := &legacyMap{pageByID: map[int]string{}, attach: map[string]int{}, attachByID: map[int]string{},
		uploads: map[int][]string{}, downloads: map[string]int{}, catByID: map[int]string{}}
	for i, row := range rows {
		if i == 0 {
			continue
		}
		if len(row) < 5 {
			return nil, fmt.Errorf("urls.csv:%d: %d columns", i+1, len(row))
		}
		kind, u, id := row[0], row[1], 0
		if d, err := url.PathUnescape(u); err == nil && !strings.Contains(u, "?") {
			u = d // r.URL.Path is decoded
		}
		if row[2] != "" {
			if id, err = strconv.Atoi(row[2]); err != nil {
				return nil, fmt.Errorf("urls.csv:%d: id %q", i+1, row[2])
			}
		}
		switch kind {
		case "page":
			if _, ok := pageRules[u]; !ok {
				return nil, fmt.Errorf("urls.csv:%d: no rule for page %s", i+1, u)
			}
			m.pageByID[id] = u
		case "attachment":
			m.attach[u] = id
			m.attachByID[id] = u
		case "upload":
			rel := strings.TrimPrefix(u, "/wp-content/uploads/")
			if row[4] == "main" {
				m.uploads[id] = append([]string{rel}, m.uploads[id]...)
			} else {
				m.uploads[id] = append(m.uploads[id], rel)
			}
		case "download-wpfb", "download-drainhole", "download-ahm":
			if strings.HasPrefix(u, "/?") {
				continue // /?wpfb_dl=ID: resolved by id in queryTarget
			}
			if kind == "download-wpfb" {
				m.downloads[u] = id
			} else {
				m.downloads[u] = 0
			}
		case "category":
			m.catByID[id] = row[3]
		}
	}
	return m, nil
}

var legacyURLs = func() *legacyMap {
	m, err := loadLegacy(docs.URLs)
	if err != nil {
		panic(err) // embedded file, checked by tests
	}
	return m
}()

var (
	// botPaths are WordPress service addresses probed by bots: 410 without a page and without a 404 record.
	botRe      = regexp.MustCompile(`^/(wp-admin|wp-json|wp-includes|wp-content/(plugins|themes|cache|upgrade))(/|$)|^/(wp-login|xmlrpc|wp-cron|wp-signup|wp-trackback|wp-comments-post)\.php$`)
	periodRe   = regexp.MustCompile(`^/(\d{4})/(?:(\d{2})/)?$`)
	dayRe      = regexp.MustCompile(`^/(\d{4})/(\d{2})/\d{2}/$`)
	postSubRe  = regexp.MustCompile(`^(/\d{4}/\d{2}/[^/]+/)[^/]+(/.*)?$`)
	categoryRe = regexp.MustCompile(`^/category/(?:[^/]+/)*?([^/]+)/(feed/(?:[a-z0-9]+/)?)?(?:page/\d+/)?$`)
	tagRe      = regexp.MustCompile(`^/tag/([^/]+)/(feed/(?:[a-z0-9]+/)?)?(?:page/\d+/)?$`)
	feedRe     = regexp.MustCompile(`^/(feed/[a-z0-9]+/|comments/feed/(?:[a-z0-9]+/)?|rss/|rss2/|atom/)$`)
	sizeRe     = regexp.MustCompile(`-\d+x\d+(\.[A-Za-z0-9]+)$`)
	pagedRe    = regexp.MustCompile(`^/page/\d+/$`)
	monthQRe   = regexp.MustCompile(`^(\d{4})(\d{2})?$`)
)

func isBotPath(p string) bool { return botRe.MatchString(p) }

// isBotQuery is the WordPress REST API by query (/?rest_route=…), the same as /wp-json/.
func isBotQuery(q url.Values) bool { return q.Has("rest_route") }

// indexPHP answers the old front controller: a WordPress query resolves as on /?…, anything else
// goes to / with its query.
func (s *Server) indexPHP(w http.ResponseWriter, r *http.Request) {
	u := "/"
	if r.URL.RawQuery != "" {
		if t, ok := s.queryTarget(r.URL.Query()); ok {
			s.serveTarget(w, r, t, false)
			return
		}
		u += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, u, http.StatusMovedPermanently)
}

// resolve maps a path (no query) to its target; ok is false for an unknown address.
func (s *Server) resolve(p string) (target, bool) {
	st := s.site()
	if isBotPath(p) {
		return gone, true
	}
	switch {
	case strings.HasPrefix(p, "/wp-content/uploads/"):
		return s.upload(strings.TrimPrefix(p, "/wp-content/uploads/")), true
	case strings.HasPrefix(p, "/wp-content/gallery/"):
		return s.upload("../" + strings.TrimPrefix(p, "/wp-content/")), true
	case strings.HasPrefix(p, "/wp-content/"):
		return gone, true
	}
	if t, ok := pageRules[p]; ok {
		return t, true
	}
	if t, ok := oldRules[p]; ok {
		return t, true
	}
	if id, ok := legacyURLs.attach[p]; ok {
		return s.attachment(id), true
	}
	if id, ok := legacyURLs.downloads[p]; ok {
		return s.oldFile(id), true
	}
	if strings.HasPrefix(p, "/download/") || strings.HasPrefix(p, "/dl/") {
		return gone, true
	}
	if _, ok := st.Post(p); ok {
		return target{status: http.StatusOK, serve: s.postHandler(p)}, true
	}
	if rm, ok := st.RemovedPost(p); ok {
		return moved(rm.To), true
	}
	if m := periodRe.FindStringSubmatch(p); m != nil {
		if t, ok := s.periodTarget(m[1], m[2]); ok {
			return t, true
		}
	}
	if m := dayRe.FindStringSubmatch(p); m != nil {
		if t, ok := s.periodTarget(m[1], m[2]); ok {
			if t.to != "" {
				return t, true
			}
			return moved("/" + m[1] + "/" + m[2] + "/"), true
		}
		return target{}, false
	}
	if m := postSubRe.FindStringSubmatch(p); m != nil {
		if _, ok := st.Post(m[1]); ok {
			// feed/, amp/, N/ (pages of a post), comment-page-N/, trackback/.
			return moved(m[1]), true
		}
		if rm, ok := st.RemovedPost(m[1]); ok {
			return moved(rm.To), true
		}
	}
	if m := categoryRe.FindStringSubmatch(p); m != nil {
		if _, ok := st.Category(m[1]); ok {
			return moved("/archive/" + m[1] + "/" + feedSuffix(m[2])), true
		}
		return target{}, false
	}
	if m := tagRe.FindStringSubmatch(p); m != nil {
		if _, ok := st.Tag(m[1]); ok {
			return moved("/archive/tag/" + m[1] + "/" + feedSuffix(m[2])), true
		}
		return target{}, false
	}
	switch {
	case p == "/feed" || feedRe.MatchString(p):
		return moved("/feed/"), true
	case p == "/sitemap_index.xml" || p == "/wp-sitemap.xml" || p == "/sitemap/":
		return moved("/sitemap.xml"), true
	case pagedRe.MatchString(p), strings.HasPrefix(p, "/author/"):
		return moved("/"), true
	case strings.HasPrefix(p, "/search/"):
		q := strings.Trim(strings.TrimPrefix(p, "/search/"), "/")
		return temporary("/search?q=" + url.QueryEscape(q)), true
	}
	return target{}, false
}

func feedSuffix(f string) string {
	if f != "" {
		return "feed/"
	}
	return ""
}

// queryTarget handles the WordPress short links on the home page: /?p=ID, /?page_id=ID, /?s=…
func (s *Server) queryTarget(q url.Values) (target, bool) {
	st := s.site()
	id := func(k string) int {
		n, err := strconv.Atoi(q.Get(k))
		if err != nil || n <= 0 {
			return -1 // never a key of the maps
		}
		return n
	}
	switch {
	case q.Has("p"):
		if p, ok := st.PostByID(id("p")); ok {
			return moved(p.OldPath()), true
		}
		if rm, ok := st.RemovedByID(id("p")); ok {
			return moved(rm.To), true
		}
		if _, ok := legacyURLs.attachByID[id("p")]; ok {
			return s.attachment(id("p")), true
		}
		if u, ok := legacyURLs.pageByID[id("p")]; ok {
			return pageRules[u], true
		}
		return target{}, false
	case q.Has("page_id"):
		if u, ok := legacyURLs.pageByID[id("page_id")]; ok {
			return pageRules[u], true
		}
		return target{}, false
	case q.Has("attachment_id"):
		if _, ok := legacyURLs.attachByID[id("attachment_id")]; ok {
			return s.attachment(id("attachment_id")), true
		}
		return target{}, false
	case q.Has("s"):
		return temporary("/search?q=" + url.QueryEscape(q.Get("s"))), true
	case q.Has("feed"):
		return moved("/feed/"), true
	case q.Has("wpfb_dl"):
		if n := id("wpfb_dl"); n > 0 {
			return s.oldFile(n), true
		}
		return gone, true
	case q.Has("cat"):
		if c, ok := legacyURLs.catByID[id("cat")]; ok {
			return moved("/archive/" + c + "/"), true
		}
		return target{}, false
	case q.Has("tag"):
		if _, ok := st.Tag(q.Get("tag")); ok {
			return moved("/archive/tag/" + q.Get("tag") + "/"), true
		}
		return target{}, false
	case q.Has("m"):
		if m := monthQRe.FindStringSubmatch(q.Get("m")); m != nil {
			if m[2] != "" {
				return moved("/" + m[1] + "/" + m[2] + "/"), true
			}
			return moved("/" + m[1] + "/"), true
		}
	}
	return target{}, false
}

// attachment sends an attachment page to its file in /media/, or to the post or page it belongs to.
func (s *Server) attachment(id int) target {
	for _, rel := range legacyURLs.uploads[id] {
		if s.mediaExists(rel) {
			return moved(mediaURL(rel))
		}
	}
	p := legacyURLs.attachByID[id]
	parent := path.Dir(strings.TrimSuffix(p, "/")) + "/"
	if _, ok := s.site().Post(parent); ok {
		return moved(parent)
	}
	if rm, ok := s.site().RemovedPost(parent); ok {
		return moved(rm.To)
	}
	if t, ok := pageRules[parent]; ok {
		return t
	}
	return gone
}

// upload sends /wp-content/uploads/<rel> to /media/<rel>, or to the full-size image when only the
// original of a WordPress thumbnail (-WxH) was kept; 410 when the file was not carried over.
func (s *Server) upload(rel string) target {
	if s.mediaExists(rel) {
		return moved(mediaURL(rel))
	}
	if full := sizeRe.ReplaceAllString(rel, "$1"); full != rel && s.mediaExists(full) {
		return moved(mediaURL(full))
	}
	return gone
}

// mediaURL is the escaped /media/ address; rel may start with ../ for wp-content/gallery.
func mediaURL(rel string) string {
	if g, ok := strings.CutPrefix(rel, "../"); ok {
		rel = g
	}
	return (&url.URL{Path: "/media/" + rel}).EscapedPath()
}

func (s *Server) mediaExists(rel string) bool {
	rel = strings.TrimPrefix(rel, "../")
	if !fs.ValidPath(rel) || s.content == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(s.content, "media", filepath.FromSlash(rel)))
	return err == nil && fi.Mode().IsRegular()
}

// serveTarget writes a resolved target.
func (s *Server) serveTarget(w http.ResponseWriter, r *http.Request, t target, bare bool) {
	switch {
	case t.serve != nil:
		t.serve(w, r)
	case t.status == http.StatusGone && bare:
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusGone)
	case t.status == http.StatusGone:
		s.render(w, r, http.StatusGone, "404", page{Title: "410", NoIndex: true, Data: map[string]any{"Path": r.URL.Path, "Gone": true}})
	default:
		http.Redirect(w, r, t.to, t.status)
	}
}

// oldFile is where a download of the old site goes: the archive file that replaced its WP-Filebase
// id (301; the same address answers itself when the path did not change), or 410 for the files
// left out of the archive (stage 4).
func (s *Server) oldFile(wpfbID int) target {
	if s.fileStore != nil && wpfbID != 0 {
		if e, ok := s.fileStore.ByWPID(wpfbID); ok {
			return moved(e.Href())
		}
	}
	return gone
}
