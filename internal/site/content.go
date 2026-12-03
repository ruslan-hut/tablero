package site

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Tag is a WordPress tag of the archive.
type Tag struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// TaxonomyFile is the content file with the archive rubrics and tags.
const TaxonomyFile = "taxonomy.json"

// Taxonomy is the content of taxonomy.json.
type Taxonomy struct {
	Categories []TaxCategory `json:"categories"`
	Tags       []Tag         `json:"tags"`
}

// TaxCategory is a rubric as taxonomy.json lists it.
type TaxCategory struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// EncodeTaxonomy is the file form of t: indented JSON with a trailing newline, as the repo keeps it.
func EncodeTaxonomy(t Taxonomy) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(t); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Options tune Load.
type Options struct {
	// Drafts shows news marked draft: true in Site.News (local preview); Site.AllNews always has them.
	Drafts bool
}

// Load reads the content directory: taxonomy.json, posts/YYYY/MM/slug.md, redirects.json (removed
// posts), projects/*.md, news/*.md, pages/**/*.md. Broken references (unknown project, missing post, image or file) fail
// with the file path.
func Load(dir string, o Options) (*Site, error) {
	return LoadFS(os.DirFS(dir), filepath.ToSlash(dir), o)
}

// LoadFS is Load over fsys; prefix is prepended to file paths in errors.
func LoadFS(fsys fs.FS, prefix string, o Options) (*Site, error) {
	l := loader{fsys: fsys, prefix: prefix}
	var tx Taxonomy
	b, err := fs.ReadFile(fsys, TaxonomyFile)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &tx); err != nil {
		return nil, fmt.Errorf("%s: %w", l.name(TaxonomyFile), err)
	}
	s := &Site{tags: map[string]string{}}
	cats := make([]Category, 0, len(tx.Categories))
	known := map[string]bool{}
	for _, c := range tx.Categories {
		switch {
		case !slugRe.MatchString(c.Slug) || c.Slug == "tag":
			return nil, fmt.Errorf("%s: рубрика %q — не slug или занятое имя", l.name(TaxonomyFile), c.Slug)
		case strings.TrimSpace(c.Name) == "":
			return nil, fmt.Errorf("%s: у рубрики %s нет name", l.name(TaxonomyFile), c.Slug)
		case known[c.Slug]:
			return nil, fmt.Errorf("%s: рубрика %s указана дважды", l.name(TaxonomyFile), c.Slug)
		}
		cats = append(cats, Category{Slug: c.Slug, Name: c.Name})
		known[c.Slug] = true
	}
	for _, t := range tx.Tags {
		s.tags[t.Slug] = t.Name
	}

	seen := map[string]string{}
	seenID := map[int]string{}
	err = fs.WalkDir(fsys, "posts", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".md" {
			return err
		}
		file := l.name(name)
		p, err := l.readPost(name)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if want := strings.TrimSuffix(strings.TrimPrefix(name, "posts/"), ".md"); p.OldPath() != "/"+want+"/" {
			return fmt.Errorf("%s: адрес %s не совпадает с путём файла", file, p.OldPath())
		}
		if prev, ok := seen[p.OldPath()]; ok {
			return fmt.Errorf("%s: адрес %s уже занят %s", file, p.OldPath(), prev)
		}
		seen[p.OldPath()] = file
		if prev, ok := seenID[p.ID]; ok && p.ID != 0 {
			return fmt.Errorf("%s: wp_id %d уже занят %s", file, p.ID, prev)
		}
		seenID[p.ID] = file
		for _, c := range p.Categories {
			if !known[c] {
				return fmt.Errorf("%s: нет рубрики %s в taxonomy.json", file, c)
			}
		}
		s.Posts = append(s.Posts, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(s.Posts, func(a, b Post) int { return b.Date.Compare(a.Date) })
	if err := s.loadRedirects(l); err != nil {
		return nil, err
	}
	s.Categories = countCategories(cats, s.Posts)
	tagN := map[string]int{}
	for _, p := range s.Posts {
		for _, t := range p.Tags {
			tagN[t]++
		}
	}
	for _, t := range tx.Tags {
		s.Tags = append(s.Tags, TagCount{Tag: t, Count: tagN[t.Slug]})
	}
	if err := s.loadProjects(l); err != nil {
		return nil, err
	}
	if err := s.loadNews(l, o.Drafts); err != nil {
		return nil, err
	}
	if err := s.loadPages(l); err != nil {
		return nil, err
	}
	if err := s.checkRedirects(l); err != nil {
		return nil, err
	}
	return s, nil
}

// loader reads content files from fsys and names them for errors.
type loader struct {
	fsys   fs.FS
	prefix string
}

func (l loader) name(p string) string { return path.Join(l.prefix, p) }

func (l loader) exists(p string) bool {
	_, err := fs.Stat(l.fsys, p)
	return err == nil
}

func (l loader) readPost(name string) (Post, error) {
	src, err := fs.ReadFile(l.fsys, name)
	if err != nil {
		return Post{}, err
	}
	var fm PostMatter
	body, err := parseFrontMatter(src, &fm)
	if err != nil {
		return Post{}, err
	}
	if fm.Title == "" || fm.Slug == "" || fm.Date.IsZero() {
		return Post{}, fmt.Errorf("front matter: нужны title, slug, date")
	}
	html, err := RenderMarkdown(body)
	if err != nil {
		return Post{}, err
	}
	return Post{
		ID: fm.WPID, Date: fm.Date, Modified: fm.modified(), Slug: fm.Slug, Title: fm.Title,
		Categories: fm.Categories, Tags: fm.Tags, SEOTitle: fm.SEOTitle, Description: fm.Description,
		Image: fm.Image, Body: html,
	}, nil
}

// parseFrontMatter decodes the `key: <JSON>` lines between --- into v and returns the body.
func parseFrontMatter(src []byte, v any) ([]byte, error) {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	head, body, ok := bytes.Cut(bytes.TrimPrefix(src, []byte("---\n")), []byte("\n---\n"))
	if !ok || !bytes.HasPrefix(src, []byte("---\n")) {
		return nil, fmt.Errorf("нет front matter")
	}
	// Every line is `key: value` with a JSON value; they are joined into one object.
	var obj bytes.Buffer
	obj.WriteByte('{')
	for i, line := range bytes.Split(head, []byte("\n")) {
		k, v, ok := bytes.Cut(line, []byte(": "))
		if !ok {
			return nil, fmt.Errorf("front matter, строка %d: нет «: »", i+1)
		}
		if i > 0 {
			obj.WriteByte(',')
		}
		kj, _ := json.Marshal(string(k))
		obj.Write(kj)
		obj.WriteByte(':')
		obj.Write(v)
	}
	obj.WriteByte('}')
	dec := json.NewDecoder(&obj)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return nil, fmt.Errorf("front matter: %w", err)
	}
	return body, nil
}

// Post returns the article at /YYYY/MM/slug/.
func (s *Site) Post(path string) (Post, bool) {
	i := slices.IndexFunc(s.Posts, func(p Post) bool { return p.OldPath() == path })
	if i < 0 {
		return Post{}, false
	}
	return s.Posts[i], true
}

// TagName returns the display name of a tag slug.
func (s *Site) TagName(slug string) string {
	if n, ok := s.tags[slug]; ok {
		return n
	}
	return slug
}
