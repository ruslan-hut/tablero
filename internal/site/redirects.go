package site

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// RedirectsFile is the content file with the addresses of removed posts.
const RedirectsFile = "redirects.json"

// Removed is an archive post taken off the site: its address /YYYY/MM/slug/ (and what lies under
// it, feed/ and the like) answers 301 to To. It is in no listing, feed, sitemap or search.
type Removed struct {
	From string `json:"from"`
	To   string `json:"to"`
	// WPID keeps /?p=<id> of the old site working.
	WPID  int    `json:"wp_id,omitempty"`
	Title string `json:"title,omitempty"`
	// Date is the day of removal, YYYY-MM-DD.
	Date string `json:"date,omitempty"`
}

// Redirects is the content of redirects.json.
type Redirects struct {
	Posts []Removed `json:"posts"`
}

var (
	// PostPathRe matches a post address /YYYY/MM/slug/.
	PostPathRe   = regexp.MustCompile(`^/\d{4}/\d{2}/[a-z0-9][a-z0-9_-]*/$`)
	fragmentRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	sectionURLs  = []string{"/", "/projects/", "/news/", "/archive/", "/archive/tag/", "/files/", "/whoami/", "/feed/"}
	periodPathRe = regexp.MustCompile(`^/\d{4}/(?:\d{2}/)?$`)
)

// ParseRedirects decodes redirects.json; a missing file is no redirects.
func ParseRedirects(fsys fs.FS) (Redirects, error) {
	var r Redirects
	b, err := fs.ReadFile(fsys, RedirectsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("%s: %w", RedirectsFile, err)
	}
	return r, nil
}

// EncodeRedirects is the file form of r: indented JSON with a trailing newline.
func EncodeRedirects(r Redirects) ([]byte, error) {
	if r.Posts == nil {
		r.Posts = []Removed{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// loadRedirects reads redirects.json; posts must be loaded already. Targets are checked by
// checkRedirects once the rest of the content is loaded.
func (s *Site) loadRedirects(l loader) error {
	r, err := ParseRedirects(l.fsys)
	if err != nil {
		return fmt.Errorf("%s: %w", l.prefix, err)
	}
	file := l.name(RedirectsFile)
	s.removed = map[string]Removed{}
	ids := map[int]string{}
	for _, p := range s.Posts {
		if p.ID != 0 {
			ids[p.ID] = p.OldPath()
		}
	}
	for _, rm := range r.Posts {
		switch {
		case !PostPathRe.MatchString(rm.From):
			return fmt.Errorf("%s: from %q — не адрес статьи /YYYY/MM/slug/", file, rm.From)
		case rm.To == "":
			return fmt.Errorf("%s: %s — нет to", file, rm.From)
		}
		if _, ok := s.Post(rm.From); ok {
			return fmt.Errorf("%s: %s — статья на месте, снятой её не сделать", file, rm.From)
		}
		if _, dup := s.removed[rm.From]; dup {
			return fmt.Errorf("%s: %s указан дважды", file, rm.From)
		}
		if prev, ok := ids[rm.WPID]; ok && rm.WPID != 0 {
			return fmt.Errorf("%s: %s — wp_id %d уже у %s", file, rm.From, rm.WPID, prev)
		}
		if rm.WPID != 0 {
			ids[rm.WPID] = rm.From
		}
		s.removed[rm.From] = rm
		s.Removed = append(s.Removed, rm)
	}
	return nil
}

// checkRedirects reports targets that are not pages of the site, chains and loops.
func (s *Site) checkRedirects(l loader) error {
	for _, rm := range s.Removed {
		if err := s.checkTarget(rm.To); err != nil {
			return fmt.Errorf("%s: %s → %s: %w", l.name(RedirectsFile), rm.From, rm.To, err)
		}
	}
	return nil
}

func (s *Site) checkTarget(to string) error {
	p, frag, hasFrag := strings.Cut(to, "#")
	if hasFrag && !fragmentRe.MatchString(frag) {
		return fmt.Errorf("якорь %q: латиница, цифры, _ . -", frag)
	}
	if _, ok := s.removed[p]; ok {
		return errors.New("цель сама снята — цепочка редиректов")
	}
	if !s.HasURL(p) {
		return errors.New("нет такой страницы на сайте")
	}
	return nil
}

// HasURL reports whether p is the address of a page of the content: a section, post, page,
// project, published news entry, rubric, tag, or a year or month with posts.
func (s *Site) HasURL(p string) bool {
	if slices.Contains(sectionURLs, p) {
		return true
	}
	if _, ok := s.Post(p); ok {
		return true
	}
	if _, ok := s.Page(p); ok {
		return true
	}
	if slug, ok := under(p, "/projects/"); ok {
		_, found := s.Project(slug)
		return found
	}
	if slug, ok := under(p, "/news/"); ok {
		return slices.ContainsFunc(s.AllNews, func(n News) bool { return n.Slug == slug && !n.Draft })
	}
	if periodPathRe.MatchString(p) {
		return slices.ContainsFunc(s.Posts, func(po Post) bool {
			return strings.HasPrefix(po.OldPath(), p)
		})
	}
	if slug, ok := under(p, "/archive/tag/"); ok {
		_, found := s.Tag(slug)
		return found
	}
	if slug, ok := under(p, "/archive/"); ok {
		_, found := s.Category(slug)
		return found
	}
	return false
}

// under returns name when p is prefix + name + "/" with one path segment in name.
func under(p, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(p, prefix)
	name, ok2 := strings.CutSuffix(rest, "/")
	return name, ok && ok2 && name != "" && !strings.Contains(name, "/")
}

// RemovedPost returns the removal record of the post address /YYYY/MM/slug/.
func (s *Site) RemovedPost(path string) (Removed, bool) {
	r, ok := s.removed[path]
	return r, ok
}

// RemovedByID returns the removal record of the post with the WordPress id.
func (s *Site) RemovedByID(id int) (Removed, bool) {
	if id == 0 {
		return Removed{}, false
	}
	i := slices.IndexFunc(s.Removed, func(r Removed) bool { return r.WPID == id })
	if i < 0 {
		return Removed{}, false
	}
	return s.Removed[i], true
}

// PostRefs lists the texts (posts, projects, news with drafts, pages) that link to the post
// address p, and the project cards and news entries that name it in their front matter.
func (s *Site) PostRefs(p string) []string {
	var out []string
	for _, pr := range s.Projects {
		if slices.Contains(pr.Posts, p) {
			out = append(out, "projects/"+pr.Slug+".md: posts")
		}
	}
	for _, n := range s.AllNews {
		if n.Post == p {
			out = append(out, "news/"+n.Slug+".md: post")
		}
	}
	return append(out, s.textRefs(func(html string) bool { return refersTo(html, p, "") })...)
}
