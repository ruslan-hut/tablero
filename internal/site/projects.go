package site

import (
	"cmp"
	"fmt"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Kinds lists project kinds in the order of /projects/ groups.
var Kinds = []string{"1c", "platform", "service", "tool", "android"}

var sources = []string{"open", "closed"}

var statuses = []string{"active", "maintained", "archived"}

var (
	slugRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	newsFileRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-([a-z0-9][a-z0-9-]*)\.md$`)
	// Markdown/HTML links and images to our own addresses: /media/… and posts /YYYY/MM/slug/.
	localRefRe = regexp.MustCompile(`(?:\]\(|src="|href=")(/(?:media/[^)"\s]+|\d{4}/\d{2}/[^/)"\s]+/))`)
)

// loadProjects reads projects/*.md; posts must be loaded already.
func (s *Site) loadProjects(l loader) error {
	names, err := fs.Glob(l.fsys, "projects/*.md")
	if err != nil {
		return err
	}
	for _, name := range names {
		p, err := s.readProject(l, name)
		if err != nil {
			return fmt.Errorf("%s: %w", l.name(name), err)
		}
		s.Projects = append(s.Projects, p)
	}
	taken := map[string]string{}
	for _, p := range s.Projects {
		taken[p.Slug] = p.Slug
	}
	for _, p := range s.Projects {
		for _, old := range p.MovedFrom {
			if !slugRe.MatchString(old) {
				return fmt.Errorf("%s: moved_from %q — не slug", l.name("projects/"+p.Slug+".md"), old)
			}
			if by, ok := taken[old]; ok {
				if by == old {
					return fmt.Errorf("%s: moved_from %s — это slug проекта %s", l.name("projects/"+p.Slug+".md"), old, old)
				}
				return fmt.Errorf("%s: moved_from %s уже у проекта %s", l.name("projects/"+p.Slug+".md"), old, by)
			}
			taken[old] = p.Slug
		}
	}
	slices.SortStableFunc(s.Projects, func(a, b Project) int {
		return cmp.Or(cmp.Compare(pinRank(a), pinRank(b)), cmp.Compare(slices.Index(Kinds, a.Kind), slices.Index(Kinds, b.Kind)), cmp.Compare(a.Slug, b.Slug))
	})
	return nil
}

func (s *Site) readProject(l loader, name string) (Project, error) {
	src, err := fs.ReadFile(l.fsys, name)
	if err != nil {
		return Project{}, err
	}
	var fm ProjectMatter
	body, err := parseFrontMatter(src, &fm)
	if err != nil {
		return Project{}, err
	}
	slug := strings.TrimSuffix(path.Base(name), ".md")
	source := fm.Source
	if source == "" {
		source = "open"
		if fm.Kind == "android" {
			source = "closed"
		}
	}
	switch {
	case !slugRe.MatchString(slug):
		return Project{}, fmt.Errorf("имя файла %q — не slug", slug)
	case fm.Title == "" || fm.Summary == "" || fm.Since == 0:
		return Project{}, fmt.Errorf("front matter: нужны title, summary, since")
	case !slices.Contains(Kinds, fm.Kind):
		return Project{}, fmt.Errorf("kind %q, ожидается %s", fm.Kind, strings.Join(Kinds, "|"))
	case !slices.Contains(statuses, fm.Status):
		return Project{}, fmt.Errorf("status %q, ожидается %s", fm.Status, strings.Join(statuses, "|"))
	case !slices.Contains(sources, source):
		return Project{}, fmt.Errorf("source %q, ожидается %s", fm.Source, strings.Join(sources, "|"))
	case fm.Kind == "android" && source != "closed":
		return Project{}, fmt.Errorf("android-проект — только source: closed")
	case fm.Order < 0:
		return Project{}, fmt.Errorf("order %d: нужно 0 или больше", fm.Order)
	case source == "closed" && len(fm.Repos) > 0:
		return Project{}, fmt.Errorf("у проекта с закрытым кодом не должно быть repos")
	case source == "closed" && strings.Contains(string(body), "github.com"):
		return Project{}, fmt.Errorf("у проекта с закрытым кодом в тексте ссылка на github.com")
	case source == "open" && len(fm.Repos) == 0:
		return Project{}, fmt.Errorf("нужны repos")
	}
	if fm.Category != "" {
		if _, ok := s.Category(fm.Category); !ok {
			return Project{}, fmt.Errorf("нет рубрики %s", fm.Category)
		}
	}
	for _, p := range fm.Posts {
		if _, ok := s.Post(p); !ok {
			return Project{}, fmt.Errorf("нет статьи %s", p)
		}
	}
	for _, f := range fm.Files {
		if !ValidContentPath(f) {
			return Project{}, fmt.Errorf("files: путь %q", f)
		}
	}
	images := make([]string, len(fm.Images))
	for i, name := range fm.Images {
		if name == "" || strings.ContainsAny(name, `/\`) {
			return Project{}, fmt.Errorf("картинка %q: нужно имя файла", name)
		}
		images[i] = "/media/projects/" + slug + "/" + name
	}
	if err := s.checkRefs(l, images, body); err != nil {
		return Project{}, err
	}
	html, err := RenderMarkdown(body)
	if err != nil {
		return Project{}, err
	}
	return Project{
		Slug: slug, Kind: fm.Kind, Title: fm.Title, Summary: fm.Summary, Stack: fm.Stack, Since: fm.Since,
		Status: fm.Status, Repos: fm.Repos, Store: fm.Store, Category: fm.Category, Posts: fm.Posts,
		Images: images, Body: html, Order: fm.Order, Source: source, Files: fm.Files,
		MovedFrom: fm.MovedFrom,
	}, nil
}

// pinRank sorts pinned projects (Order > 0) first, in Order.
func pinRank(p Project) int {
	if p.Order > 0 {
		return p.Order
	}
	return math.MaxInt
}

// checkRefs reports missing media files and articles referenced by refs and by links in body; a link
// to a removed post is fine, its address answers 301.
func (s *Site) checkRefs(l loader, refs []string, body []byte) error {
	for _, m := range localRefRe.FindAllSubmatch(body, -1) {
		refs = append(refs, string(m[1]))
	}
	for _, ref := range refs {
		if rel, ok := strings.CutPrefix(ref, "/media/"); ok {
			if !l.exists("media/" + rel) {
				return fmt.Errorf("нет картинки %s", ref)
			}
			continue
		}
		if _, ok := s.Post(ref); ok {
			continue
		}
		if _, ok := s.removed[ref]; !ok {
			return fmt.Errorf("нет статьи %s", ref)
		}
	}
	return nil
}

// loadNews reads news/YYYY-MM-DD-slug.md; projects must be loaded already.
// AllNews keeps every entry; News drops drafts unless drafts is set.
func (s *Site) loadNews(l loader, drafts bool) error {
	names, err := fs.Glob(l.fsys, "news/*.md")
	if err != nil {
		return err
	}
	for _, name := range names {
		n, err := s.readNews(l, name)
		if err != nil {
			return fmt.Errorf("%s: %w", l.name(name), err)
		}
		s.AllNews = append(s.AllNews, n)
	}
	slices.SortStableFunc(s.AllNews, func(a, b News) int {
		return cmp.Or(b.Date.Compare(a.Date), cmp.Compare(a.Slug, b.Slug))
	})
	for _, n := range s.AllNews {
		if drafts || !n.Draft {
			s.News = append(s.News, n)
		}
	}
	return nil
}

func (s *Site) readNews(l loader, name string) (News, error) {
	m := newsFileRe.FindStringSubmatch(path.Base(name))
	if m == nil {
		return News{}, fmt.Errorf("имя файла — не YYYY-MM-DD-slug.md")
	}
	src, err := fs.ReadFile(l.fsys, name)
	if err != nil {
		return News{}, err
	}
	var fm NewsMatter
	body, err := parseFrontMatter(src, &fm)
	if err != nil {
		return News{}, err
	}
	if fm.Title == "" {
		return News{}, fmt.Errorf("front matter: нужен title")
	}
	if fm.Date != m[1] {
		return News{}, fmt.Errorf("date %q не совпадает с именем файла", fm.Date)
	}
	date, err := time.Parse(time.DateOnly, fm.Date)
	if err != nil {
		return News{}, fmt.Errorf("date: %w", err)
	}
	if _, ok := s.Project(fm.Project); fm.Project != "" && !ok {
		return News{}, fmt.Errorf("нет проекта %s", fm.Project)
	}
	if _, ok := s.Post(fm.Post); fm.Post != "" && !ok {
		return News{}, fmt.Errorf("нет статьи %s", fm.Post)
	}
	if err := s.checkRefs(l, nil, body); err != nil {
		return News{}, err
	}
	html, err := RenderMarkdown(body)
	if err != nil {
		return News{}, err
	}
	return News{Date: date, Slug: m[1] + "-" + m[2], Title: fm.Title, Project: fm.Project, Post: fm.Post, Draft: fm.Draft, Body: html}, nil
}

// KindGroup is the projects of one kind.
type KindGroup struct {
	Kind     string
	Projects []Project
}

// ProjectGroups returns projects grouped by kind in Kinds order.
func (s *Site) ProjectGroups() []KindGroup {
	var out []KindGroup
	for _, p := range s.Projects {
		if len(out) == 0 || out[len(out)-1].Kind != p.Kind {
			out = append(out, KindGroup{Kind: p.Kind})
		}
		out[len(out)-1].Projects = append(out[len(out)-1].Projects, p)
	}
	return out
}
