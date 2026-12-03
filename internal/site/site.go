// Package site holds the hub's content model: projects, news and the archive come
// from content/; files are fixtures until stage 4.
package site

import (
	"cmp"
	"fmt"
	"html/template"
	"slices"
	"time"
)

// Project is a card in ~/projects, content/projects/<slug>.md.
type Project struct {
	Slug    string
	Kind    string
	Title   string
	Summary string
	Stack   []string
	Since   int
	Status  string
	Repos   []string
	Store   string
	// Category, if set, adds the posts of an archive rubric to Posts.
	Category string
	// Posts are archive addresses, /YYYY/MM/slug/.
	Posts []string
	// Images are /media/projects/<slug>/… screenshots.
	Images []string
	Body   template.HTML
	// Order is the catalog position of pinned projects (1 first); 0 for the rest.
	Order int
	// Source is "open" or "closed".
	Source string
	// Files are download archive paths (internal/files); the archive is outside the content, so
	// missing ones are only left out on the page.
	Files []string
	// MovedFrom are former slugs; their addresses answer 301 to URL.
	MovedFrom []string
}

// Closed reports whether the project is presented without code: no repos, no links to code.
func (p Project) Closed() bool { return p.Source == "closed" }

// News is an entry of news.log, content/news/YYYY-MM-DD-slug.md, optionally tied to a project.
type News struct {
	Date    time.Time
	Slug    string
	Title   string
	Project string
	// Post is the archive address the entry is about, if any.
	Post  string
	Draft bool
	Body  template.HTML
}

// URL is the page of the entry, /news/YYYY-MM-DD-slug/.
func (n News) URL() string { return "/news/" + n.Slug + "/" }

// URL is the page of the project, /projects/<slug>/.
func (p Project) URL() string { return "/projects/" + p.Slug + "/" }

// Post is an article of the old WordPress blog.
type Post struct {
	ID          int
	Date        time.Time
	Modified    time.Time
	Slug        string
	Title       string
	SEOTitle    string
	Description string
	Image       string
	Categories  []string
	Tags        []string
	Body        template.HTML
}

// OldPath returns the WordPress address of the post, /YYYY/MM/slug/.
func (p Post) OldPath() string {
	return fmt.Sprintf("/%04d/%02d/%s/", p.Date.Year(), p.Date.Month(), p.Slug)
}

// Updated is the last modification time: Modified, or Date if the post was never edited.
func (p Post) Updated() time.Time {
	if p.Modified.After(p.Date) {
		return p.Modified
	}
	return p.Date
}

// Category is a WordPress rubric of the archive.
type Category struct {
	Slug  string
	Name  string
	Count int
}

// Stats is the summary shown in the status line.
type Stats struct {
	Posts, Projects int
	// Files is the size of the download archive; the content does not know it, the web layer fills it in.
	Files               int
	FirstYear, LastYear int
}

// Site is the whole content set.
type Site struct {
	Projects []Project
	// News is what the site shows: AllNews without drafts unless Options.Drafts.
	News       []News
	AllNews    []News
	Posts      []Post
	Categories []Category
	// Pages are the standalone pages of pages/ (privacy policy).
	Pages []Page
	// Tags are the archive tags in taxonomy order, with post counts.
	Tags []TagCount
	// Removed are the posts taken off the site, as redirects.json lists them.
	Removed []Removed
	tags    map[string]string
	removed map[string]Removed
}

// TagCount is a tag with the number of posts carrying it.
type TagCount struct {
	Tag
	Count int
}

// Tag returns the tag by slug.
func (s *Site) Tag(slug string) (TagCount, bool) {
	i := slices.IndexFunc(s.Tags, func(t TagCount) bool { return t.Slug == slug })
	if i < 0 {
		return TagCount{}, false
	}
	return s.Tags[i], true
}

// PostsTagged returns posts with the tag, newest first.
func (s *Site) PostsTagged(tag string) []Post {
	var out []Post
	for _, p := range s.Posts {
		if slices.Contains(p.Tags, tag) {
			out = append(out, p)
		}
	}
	return out
}

// PostByID returns the post with the WordPress id.
func (s *Site) PostByID(id int) (Post, bool) {
	i := slices.IndexFunc(s.Posts, func(p Post) bool { return p.ID == id })
	if i < 0 || id == 0 {
		return Post{}, false
	}
	return s.Posts[i], true
}

// NewsEntry returns the visible news entry by slug (YYYY-MM-DD-slug).
func (s *Site) NewsEntry(slug string) (News, bool) {
	i := slices.IndexFunc(s.News, func(n News) bool { return n.Slug == slug })
	if i < 0 {
		return News{}, false
	}
	return s.News[i], true
}

// uncategorized is the WordPress catch-all rubric, listed last.
const uncategorized = "bez-rubriki"

func countCategories(cats []Category, posts []Post) []Category {
	n := map[string]int{}
	for _, p := range posts {
		for _, c := range p.Categories {
			n[c]++
		}
	}
	out := make([]Category, len(cats))
	for i, c := range cats {
		c.Count = n[c.Slug]
		out[i] = c
	}
	slices.SortStableFunc(out, func(a, b Category) int {
		if (a.Slug == uncategorized) != (b.Slug == uncategorized) {
			if a.Slug == uncategorized {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.Count, a.Count)
	})
	return out
}

// Project returns the project by slug.
func (s *Site) Project(slug string) (Project, bool) {
	i := slices.IndexFunc(s.Projects, func(p Project) bool { return p.Slug == slug })
	if i < 0 {
		return Project{}, false
	}
	return s.Projects[i], true
}

// ProjectMovedFrom returns the project that was renamed from slug.
func (s *Site) ProjectMovedFrom(slug string) (Project, bool) {
	i := slices.IndexFunc(s.Projects, func(p Project) bool { return slices.Contains(p.MovedFrom, slug) })
	if i < 0 {
		return Project{}, false
	}
	return s.Projects[i], true
}

// Category returns the category by slug.
func (s *Site) Category(slug string) (Category, bool) {
	i := slices.IndexFunc(s.Categories, func(c Category) bool { return c.Slug == slug })
	if i < 0 {
		return Category{}, false
	}
	return s.Categories[i], true
}

// PostsIn returns posts of the category, newest first.
func (s *Site) PostsIn(category string) []Post {
	var out []Post
	for _, p := range s.Posts {
		if slices.Contains(p.Categories, category) {
			out = append(out, p)
		}
	}
	return out
}

// ProjectPosts returns the archive posts about the project, newest first.
func (s *Site) ProjectPosts(p Project) []Post {
	var out []Post
	for _, post := range s.Posts {
		if slices.Contains(p.Posts, post.OldPath()) || p.Category != "" && slices.Contains(post.Categories, p.Category) {
			out = append(out, post)
		}
	}
	return out
}

// NewsOf returns news of the project, newest first.
func (s *Site) NewsOf(project string) []News {
	var out []News
	for _, n := range s.News {
		if n.Project == project {
			out = append(out, n)
		}
	}
	return out
}

// Stats returns counts for the status line.
func (s *Site) Stats() Stats {
	st := Stats{Posts: len(s.Posts), Projects: len(s.Projects)}
	for _, p := range s.Posts {
		y := p.Date.Year()
		if st.FirstYear == 0 || y < st.FirstYear {
			st.FirstYear = y
		}
		if y > st.LastYear {
			st.LastYear = y
		}
	}
	return st
}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic("site: bad fixture date " + s)
	}
	return t
}
