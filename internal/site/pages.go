package site

import (
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Page is a standalone page of pages/<path>.md, served at /<path>/ (pages/privacy/en.md → /privacy/en/).
type Page struct {
	Path  string
	Title string
	Lang  string
	// Description is the meta description; empty: the site default.
	Description string
	Date        time.Time
	Modified    time.Time
	Body        template.HTML
}

// PageMatter is the front matter of pages/*.md.
type PageMatter struct {
	Title       string     `json:"title"`
	Date        time.Time  `json:"date"`
	Modified    *time.Time `json:"modified,omitempty"`
	WPID        int        `json:"wp_id,omitempty"`
	Lang        string     `json:"lang,omitempty"`
	Description string     `json:"description,omitempty"`
}

// Updated is the last change of the page: Modified, else Date.
func (p Page) Updated() time.Time {
	if p.Modified.IsZero() {
		return p.Date
	}
	return p.Modified
}

// Page returns the page served at path (/privacy/).
func (s *Site) Page(path string) (Page, bool) {
	i := slices.IndexFunc(s.Pages, func(p Page) bool { return p.Path == path })
	if i < 0 {
		return Page{}, false
	}
	return s.Pages[i], true
}

// PagesUnder returns the pages whose address starts with prefix, in content order.
func (s *Site) PagesUnder(prefix string) []Page {
	var out []Page
	for _, p := range s.Pages {
		if strings.HasPrefix(p.Path, prefix) {
			out = append(out, p)
		}
	}
	return out
}

var pageSegRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// reservedRoots are first segments the server routes itself: a page there would never be served.
var reservedRoots = []string{"projects", "news", "files", "whoami", "static", "media", "feed", "search", "admin", "account",
	"login", "logout", "register", "confirm", "reset", "oauth", "mcp", "authorize", "token", "revoke", "healthz", "wp-content"}

var yearRe = regexp.MustCompile(`^\d{4}$`)

// checkPagePath reports page addresses the router would not reach: reserved roots, years, and under
// /archive/ anything but /archive/<name>/ that is not a rubric or tag/.
func (s *Site) checkPagePath(segs []string) error {
	root := segs[0]
	switch {
	case slices.Contains(reservedRoots, root):
		return fmt.Errorf("адрес /%s/ занят разделом сайта", root)
	case yearRe.MatchString(root):
		return fmt.Errorf("адрес /%s/ занят архивом по годам", root)
	case root != "archive":
		return nil
	case len(segs) != 2:
		return fmt.Errorf("под /archive/ — только /archive/<имя>/")
	case segs[1] == "tag":
		return fmt.Errorf("адрес /archive/tag/ занят тегами")
	}
	if _, ok := s.Category(segs[1]); ok {
		return fmt.Errorf("адрес /archive/%s/ занят рубрикой", segs[1])
	}
	return nil
}

func (s *Site) loadPages(l loader) error {
	if !l.exists("pages") {
		return nil
	}
	return fs.WalkDir(l.fsys, "pages", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".md" {
			return err
		}
		file := l.name(name)
		p, err := s.readPage(l, name)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s.Pages = append(s.Pages, p)
		return nil
	})
}

func (s *Site) readPage(l loader, name string) (Page, error) {
	rel := strings.TrimSuffix(strings.TrimPrefix(name, "pages/"), ".md")
	segs := strings.Split(rel, "/")
	for _, seg := range segs {
		if !pageSegRe.MatchString(seg) {
			return Page{}, fmt.Errorf("имя %q: только a-z, 0-9 и -", seg)
		}
	}
	if err := s.checkPagePath(segs); err != nil {
		return Page{}, err
	}
	src, err := fs.ReadFile(l.fsys, name)
	if err != nil {
		return Page{}, err
	}
	var fm PageMatter
	body, err := parseFrontMatter(src, &fm)
	if err != nil {
		return Page{}, err
	}
	if fm.Title == "" || fm.Date.IsZero() {
		return Page{}, fmt.Errorf("front matter: нужны title, date")
	}
	if fm.Lang != "" && fm.Lang != "ru" && fm.Lang != "en" {
		return Page{}, fmt.Errorf("lang %q: ru или en", fm.Lang)
	}
	if err := s.checkRefs(l, nil, body); err != nil {
		return Page{}, err
	}
	html, err := RenderMarkdown(body)
	if err != nil {
		return Page{}, err
	}
	p := Page{Path: "/" + rel + "/", Title: fm.Title, Lang: fm.Lang, Description: fm.Description, Date: fm.Date, Body: html}
	if fm.Modified != nil {
		p.Modified = *fm.Modified
	}
	if p.Lang == "" {
		p.Lang = "ru"
	}
	return p, nil
}
