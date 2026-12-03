package mcpserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/site"
	"tablero/internal/store"
)

// postZone is the time zone of the blog's dates.
var postZone = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Kyiv"); err == nil {
		return l
	}
	return time.UTC
}()

// doc is a content file as the tools return it.
type doc struct {
	File  string `json:"file"`
	URL   string `json:"url,omitempty"`
	Front any    `json:"front"`
	Body  string `json:"body"`
}

type written struct {
	store.WriteResult
	File string `json:"file"`
	URL  string `json:"url,omitempty"`
}

// readDoc parses file of fsys into front and returns the body and the raw source.
func readDoc(fsys fs.FS, file string, front any) (string, []byte, error) {
	src, err := fs.ReadFile(fsys, file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("%s does not exist", file)
	}
	if err != nil {
		return "", nil, err
	}
	body, err := site.ParseDoc(src, front)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", file, err)
	}
	return strings.TrimLeft(string(body), "\n"), src, nil
}

func exists(fsys fs.FS, file string) bool {
	_, err := fs.Stat(fsys, file)
	return err == nil
}

func (t *Tools) read(file string, front any) (string, []byte, error) {
	return readDoc(t.Store.FS(), file, front)
}

// edit writes file from what f builds out of the current clone: front matter, body and the source
// being replaced (nil for a new file).
func (t *Tools) edit(ctx context.Context, tool, file, url string, f func(fsys fs.FS) (front any, body string, orig []byte, err error)) (any, error) {
	res, err := t.write(ctx, tool, file, func(fsys fs.FS) ([]store.Change, error) {
		front, body, orig, err := f(fsys)
		if err != nil {
			return nil, err
		}
		data, err := site.EncodeDoc(front, body, orig)
		if err != nil {
			return nil, err
		}
		return []store.Change{{Path: file, Data: data}}, nil
	})
	if err != nil {
		return nil, err
	}
	return written{WriteResult: res, File: file, URL: url}, nil
}

// create is edit for a new file: it must not exist yet.
func (t *Tools) create(ctx context.Context, tool, file, url string, front any, body string) (any, error) {
	return t.edit(ctx, tool, file, url, func(fsys fs.FS) (any, string, []byte, error) {
		if exists(fsys, file) {
			return nil, "", nil, fmt.Errorf("%s already exists", file)
		}
		return front, body, nil, nil
	})
}

func (t *Tools) remove(ctx context.Context, tool, file string) (any, error) {
	res, err := t.write(ctx, tool, file, func(fsys fs.FS) ([]store.Change, error) {
		if !exists(fsys, file) {
			return nil, fmt.Errorf("%s does not exist", file)
		}
		return []store.Change{{Path: file, Delete: true}}, nil
	})
	if err != nil {
		return nil, err
	}
	return written{WriteResult: res, File: file}, nil
}

func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

// --- news -------------------------------------------------------------------

type newsRow struct {
	Slug    string `json:"slug"`
	Date    string `json:"date"`
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
	Post    string `json:"post,omitempty"`
	Draft   bool   `json:"draft,omitempty"`
}

type listNewsIn struct {
	Project string `json:"project,omitempty" jsonschema:"only news of this project slug"`
	Drafts  string `json:"drafts,omitempty" jsonschema:"all (default) | only | none"`
}

type slugIn struct {
	Slug string `json:"slug" jsonschema:"news slug YYYY-MM-DD-name, as list_news shows"`
}

type createNewsIn struct {
	Date    string `json:"date,omitempty" jsonschema:"YYYY-MM-DD; default today"`
	Name    string `json:"name" jsonschema:"latin slug after the date, e.g. ocapi-v1-2 (file news/<date>-<name>.md)"`
	Title   string `json:"title" jsonschema:"headline, Russian"`
	Project string `json:"project,omitempty" jsonschema:"project slug (list_projects); empty for general news"`
	Post    string `json:"post,omitempty" jsonschema:"archive post address /YYYY/MM/slug/ the news is about"`
	Body    string `json:"body" jsonschema:"1–3 short paragraphs, Markdown, Russian"`
	Draft   *bool  `json:"draft,omitempty" jsonschema:"default true: hidden on the site until set_draft draft=false"`
}

type updateNewsIn struct {
	Slug    string  `json:"slug" jsonschema:"news slug YYYY-MM-DD-name"`
	Title   *string `json:"title,omitempty" jsonschema:"new headline"`
	Project *string `json:"project,omitempty" jsonschema:"project slug; empty string detaches"`
	Post    *string `json:"post,omitempty" jsonschema:"archive post address; empty string clears"`
	Body    *string `json:"body,omitempty" jsonschema:"new body (replaces the old one)"`
}

type setDraftIn struct {
	Slug  string `json:"slug" jsonschema:"news slug YYYY-MM-DD-name"`
	Draft bool   `json:"draft" jsonschema:"true hides the news on the site, false publishes it"`
}

func newsFile(slug string) string { return "news/" + slug + ".md" }

var newsSlugRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-[a-z0-9][a-z0-9-]*$`)

func checkNewsSlug(s string) error {
	if !newsSlugRe.MatchString(s) {
		return fmt.Errorf("news slug %q: YYYY-MM-DD-name", s)
	}
	return nil
}

// --- projects -------------------------------------------------------------------

type projectRow struct {
	Slug    string `json:"slug"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Since   int    `json:"since"`
	Summary string `json:"summary"`
}

type projectSlugIn struct {
	Slug string `json:"slug" jsonschema:"project slug, as list_projects shows"`
}

type renameProjectIn struct {
	Slug string `json:"slug" jsonschema:"current project slug"`
	To   string `json:"to" jsonschema:"new slug, e.g. simple"`
}

type projectFields struct {
	Title    *string   `json:"title,omitempty" jsonschema:"display name"`
	Kind     *string   `json:"kind,omitempty" jsonschema:"1c | platform | service | tool | android"`
	Summary  *string   `json:"summary,omitempty" jsonschema:"one line, Russian"`
	Stack    *[]string `json:"stack,omitempty" jsonschema:"technologies"`
	Since    *int      `json:"since,omitempty" jsonschema:"year of the first commit"`
	Status   *string   `json:"status,omitempty" jsonschema:"active | maintained | archived"`
	Repos    *[]string `json:"repos,omitempty" jsonschema:"repository URLs; must be empty for closed source"`
	Store    *string   `json:"store,omitempty" jsonschema:"Google Play or product site URL"`
	Category *string   `json:"category,omitempty" jsonschema:"archive rubric slug whose posts belong to the project"`
	Posts    *[]string `json:"posts,omitempty" jsonschema:"archive post addresses /YYYY/MM/slug/"`
	Images   *[]string `json:"images,omitempty" jsonschema:"file names in /media/projects/<slug>/ (upload_media first)"`
	Body     *string   `json:"body,omitempty" jsonschema:"README of the project, Markdown, Russian"`
	Order    *int      `json:"order,omitempty" jsonschema:"catalog position of pinned projects, 1 first; 0 keeps the kind order"`
	Source   *string   `json:"source,omitempty" jsonschema:"open | closed (no repos, no code links); empty: closed for android, open otherwise"`
	Files    *[]string `json:"files,omitempty" jsonschema:"download archive paths (list_files) shown as a block on the project page"`
}

type createProjectIn struct {
	Slug string `json:"slug" jsonschema:"latin slug, file projects/<slug>.md, address /projects/<slug>/"`
	projectFields
}

type updateProjectIn struct {
	Slug string `json:"slug" jsonschema:"project slug"`
	projectFields
}

func (f projectFields) apply(m *site.ProjectMatter, body *string) {
	set(&m.Title, f.Title)
	set(&m.Kind, f.Kind)
	set(&m.Summary, f.Summary)
	set(&m.Stack, f.Stack)
	set(&m.Since, f.Since)
	set(&m.Status, f.Status)
	set(&m.Repos, f.Repos)
	set(&m.Store, f.Store)
	set(&m.Category, f.Category)
	set(&m.Posts, f.Posts)
	set(&m.Images, f.Images)
	set(&m.Order, f.Order)
	set(&m.Source, f.Source)
	set(&m.Files, f.Files)
	set(body, f.Body)
}

func projectFile(slug string) string { return "projects/" + slug + ".md" }

// --- posts ----------------------------------------------------------------------

type postRow struct {
	Path       string   `json:"path"`
	Date       string   `json:"date"`
	Title      string   `json:"title"`
	Categories []string `json:"categories"`
}

type listPostsIn struct {
	Year     int    `json:"year,omitempty" jsonschema:"only this year"`
	Category string `json:"category,omitempty" jsonschema:"only this rubric slug"`
	Search   string `json:"search,omitempty" jsonschema:"substring of the title, case-insensitive"`
	Offset   int    `json:"offset,omitempty" jsonschema:"paging offset; 50 per page"`
}

type postPathIn struct {
	Path string `json:"path" jsonschema:"post address /YYYY/MM/slug/"`
}

type postFields struct {
	Title       *string   `json:"title,omitempty" jsonschema:"title"`
	Categories  *[]string `json:"categories,omitempty" jsonschema:"rubric slugs (taxonomy.json)"`
	Tags        *[]string `json:"tags,omitempty" jsonschema:"tag slugs"`
	SEOTitle    *string   `json:"seo_title,omitempty" jsonschema:"<title> override"`
	Description *string   `json:"description,omitempty" jsonschema:"meta description, ~160 chars"`
	Image       *string   `json:"image,omitempty" jsonschema:"cover image /media/..."`
	Body        *string   `json:"body,omitempty" jsonschema:"Markdown body"`
}

type createPostIn struct {
	Date string `json:"date,omitempty" jsonschema:"RFC 3339; default now (Europe/Kyiv). Year and month set the address"`
	Slug string `json:"slug" jsonschema:"latin slug; address /YYYY/MM/<slug>/"`
	postFields
}

type updatePostIn struct {
	Path string `json:"path" jsonschema:"post address /YYYY/MM/slug/"`
	postFields
}

func (f postFields) apply(m *site.PostMatter, body *string) {
	set(&m.Title, f.Title)
	set(&m.Categories, f.Categories)
	set(&m.Tags, f.Tags)
	set(&m.SEOTitle, f.SEOTitle)
	set(&m.Description, f.Description)
	set(&m.Image, f.Image)
	set(body, f.Body)
}

var postPathRe = regexp.MustCompile(`^/(\d{4})/(\d{2})/([a-z0-9][a-z0-9_-]*)/$`)

func postFile(p string) (string, error) {
	m := postPathRe.FindStringSubmatch(p)
	if m == nil {
		return "", fmt.Errorf("post path %q: /YYYY/MM/slug/", p)
	}
	return "posts/" + m[1] + "/" + m[2] + "/" + m[3] + ".md", nil
}

// --- pages ------------------------------------------------------------------

type pageRow struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Lang    string `json:"lang"`
	Updated string `json:"updated"`
}

type pagePathIn struct {
	Path string `json:"path" jsonschema:"page address, e.g. /privacy/ or /privacy/en/"`
}

type updatePageIn struct {
	Path        string  `json:"path" jsonschema:"page address, e.g. /privacy/ or /privacy/en/"`
	Title       *string `json:"title,omitempty" jsonschema:"title"`
	Description *string `json:"description,omitempty" jsonschema:"meta description, ~160 chars; empty string: the site default"`
	Body        *string `json:"body,omitempty" jsonschema:"Markdown body"`
}

var pagePathRe = regexp.MustCompile(`^/(?:[a-z0-9][a-z0-9-]*/)+$`)

// pageFile maps /privacy/en/ to pages/privacy/en.md.
func pageFile(p string) (string, error) {
	if !pagePathRe.MatchString(p) {
		return "", fmt.Errorf("page path %q: /name/ or /name/sub/, a-z, 0-9 and '-'", p)
	}
	return "pages/" + strings.Trim(p, "/") + ".md", nil
}

// --- media, validate, reload ------------------------------------------------------

type uploadMediaIn struct {
	Path      string `json:"path" jsonschema:"path under /media/, e.g. projects/agent/main.png or 2026/11/scheme.png"`
	Data      string `json:"data" jsonschema:"file content, base64"`
	Overwrite bool   `json:"overwrite,omitempty" jsonschema:"replace an existing file"`
}

type reloadIn struct {
	Pull bool `json:"pull,omitempty" jsonschema:"pull --rebase from the remote first"`
}

type emptyIn struct{}

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

func (t *Tools) addContentTools(srv *mcp.Server) {
	add(srv, "list_news", "All news, newest first, drafts included unless drafts=none. Rows: slug, date, title, project, post, draft.",
		func(ctx context.Context, in listNewsIn) (any, error) {
			rows := []newsRow{}
			for _, n := range t.Store.Site().AllNews {
				if in.Project != "" && n.Project != in.Project || in.Drafts == "only" && !n.Draft || in.Drafts == "none" && n.Draft {
					continue
				}
				rows = append(rows, newsRow{Slug: n.Slug, Date: n.Date.Format(time.DateOnly), Title: n.Title, Project: n.Project, Post: n.Post, Draft: n.Draft})
			}
			return map[string]any{"total": len(rows), "news": rows}, nil
		})
	add(srv, "get_news", "One news entry: file, front matter, Markdown body.",
		func(ctx context.Context, in slugIn) (any, error) {
			if err := checkNewsSlug(in.Slug); err != nil {
				return nil, err
			}
			var m site.NewsMatter
			body, _, err := t.read(newsFile(in.Slug), &m)
			return doc{File: newsFile(in.Slug), URL: "/news/#" + in.Slug, Front: m, Body: body}, err
		})
	add(srv, "create_news", "Create news/<date>-<name>.md. Draft by default (hidden on the site). Returns the commit.",
		func(ctx context.Context, in createNewsIn) (any, error) {
			if in.Date == "" {
				in.Date = t.now().In(postZone).Format(time.DateOnly)
			}
			if err := checkSlug("name", in.Name); err != nil {
				return nil, err
			}
			slug := in.Date + "-" + in.Name
			if err := checkNewsSlug(slug); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Body) == "" {
				return nil, errors.New("title and body are required")
			}
			draft := in.Draft == nil || *in.Draft
			m := site.NewsMatter{Title: in.Title, Date: in.Date, Project: in.Project, Post: in.Post, Draft: draft}
			return t.create(ctx, "create_news", newsFile(slug), "/news/#"+slug, &m, in.Body)
		})
	add(srv, "update_news", "Change a news entry's title, project, post or body; omitted fields stay. Date and slug are fixed (delete and create to move).",
		func(ctx context.Context, in updateNewsIn) (any, error) {
			if err := checkNewsSlug(in.Slug); err != nil {
				return nil, err
			}
			return t.edit(ctx, "update_news", newsFile(in.Slug), "/news/#"+in.Slug, func(fsys fs.FS) (any, string, []byte, error) {
				var m site.NewsMatter
				body, orig, err := readDoc(fsys, newsFile(in.Slug), &m)
				set(&m.Title, in.Title)
				set(&m.Project, in.Project)
				set(&m.Post, in.Post)
				set(&body, in.Body)
				return &m, body, orig, err
			})
		})
	add(srv, "set_draft", "Publish (draft=false) or hide (draft=true) a news entry.",
		func(ctx context.Context, in setDraftIn) (any, error) {
			if err := checkNewsSlug(in.Slug); err != nil {
				return nil, err
			}
			return t.edit(ctx, "set_draft", newsFile(in.Slug), "/news/#"+in.Slug, func(fsys fs.FS) (any, string, []byte, error) {
				var m site.NewsMatter
				body, orig, err := readDoc(fsys, newsFile(in.Slug), &m)
				if err == nil && m.Draft == in.Draft {
					err = fmt.Errorf("%s already has draft=%v", in.Slug, in.Draft)
				}
				m.Draft = in.Draft
				return &m, body, orig, err
			})
		})
	add(srv, "delete_news", "Delete a news entry.",
		func(ctx context.Context, in slugIn) (any, error) {
			if err := checkNewsSlug(in.Slug); err != nil {
				return nil, err
			}
			return t.remove(ctx, "delete_news", newsFile(in.Slug))
		})

	add(srv, "list_projects", "Projects: pinned ones (order) first, then by kind (1c, platform, service, tool, android). Rows: slug, kind, title, status, since, summary.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			rows := []projectRow{}
			for _, p := range t.Store.Site().Projects {
				rows = append(rows, projectRow{Slug: p.Slug, Kind: p.Kind, Title: p.Title, Status: p.Status, Since: p.Since, Summary: p.Summary})
			}
			return map[string]any{"projects": rows}, nil
		})
	add(srv, "get_project", "One project card: file, front matter, Markdown body.",
		func(ctx context.Context, in projectSlugIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			var m site.ProjectMatter
			body, _, err := t.read(projectFile(in.Slug), &m)
			return doc{File: projectFile(in.Slug), URL: "/projects/" + in.Slug + "/", Front: m, Body: body}, err
		})
	add(srv, "create_project", "Create projects/<slug>.md. Needs title, kind, summary, since, status, body; repos unless source is closed (android is always closed). Returns the commit.",
		func(ctx context.Context, in createProjectIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			var m site.ProjectMatter
			var body string
			in.apply(&m, &body)
			return t.create(ctx, "create_project", projectFile(in.Slug), "/projects/"+in.Slug+"/", &m, body)
		})
	add(srv, "update_project", "Change fields of a project card; omitted fields stay, lists are replaced whole. The slug changes only with rename_project.",
		func(ctx context.Context, in updateProjectIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			return t.edit(ctx, "update_project", projectFile(in.Slug), "/projects/"+in.Slug+"/", func(fsys fs.FS) (any, string, []byte, error) {
				var m site.ProjectMatter
				body, orig, err := readDoc(fsys, projectFile(in.Slug), &m)
				in.apply(&m, &body)
				return &m, body, orig, err
			})
		})
	add(srv, "rename_project", "Rename a project (slug) in one commit: projects/<slug>.md → projects/<to>.md with the old slug in moved_from "+
		"(/projects/<slug>/ and its feed answer 301), project: of its news rewritten, media/projects/<slug>/ moved (links to it in the card "+
		"rewritten, old image addresses answer 301). Links /projects/<slug>/ in texts are not changed: refs lists them. News slugs stay.",
		func(ctx context.Context, in renameProjectIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			if err := checkSlug("to", in.To); err != nil {
				return nil, err
			}
			if in.To == in.Slug {
				return nil, fmt.Errorf("%s: the new slug is the same", in.Slug)
			}
			var news, media []string
			res, err := t.write(ctx, "rename_project", in.Slug+" → "+in.To, func(fsys fs.FS) ([]store.Change, error) {
				news, media = []string{}, []string{}
				from, to := projectFile(in.Slug), projectFile(in.To)
				if exists(fsys, to) {
					return nil, fmt.Errorf("project %s already exists", in.To)
				}
				if p, ok := t.Store.Site().ProjectMovedFrom(in.To); ok && p.Slug != in.Slug {
					return nil, fmt.Errorf("%s is a former slug of project %s (its old address redirects there)", in.To, p.Slug)
				}
				var m site.ProjectMatter
				body, orig, err := readDoc(fsys, from, &m)
				if err != nil {
					return nil, err
				}
				m.MovedFrom = append(slices.DeleteFunc(slices.Clone(m.MovedFrom), func(s string) bool { return s == in.To }), in.Slug)
				body = strings.ReplaceAll(body, "/media/projects/"+in.Slug+"/", "/media/projects/"+in.To+"/")
				data, err := site.EncodeDoc(&m, body, orig)
				if err != nil {
					return nil, err
				}
				changes := []store.Change{{Path: to, Data: data}, {Path: from, Delete: true}}

				dir := "media/projects/" + in.Slug
				if exists(fsys, dir) {
					err := fs.WalkDir(fsys, dir, func(name string, d fs.DirEntry, err error) error {
						if err != nil || d.IsDir() {
							return err
						}
						b, err := fs.ReadFile(fsys, name)
						if err != nil {
							return err
						}
						dst := "media/projects/" + in.To + strings.TrimPrefix(name, dir)
						if exists(fsys, dst) {
							return fmt.Errorf("%s already exists", dst)
						}
						media = append(media, dst)
						changes = append(changes, store.Change{Path: dst, Data: b}, store.Change{Path: name, Delete: true})
						return nil
					})
					if err != nil {
						return nil, err
					}
				}

				names, err := fs.Glob(fsys, "news/*.md")
				if err != nil {
					return nil, err
				}
				for _, name := range names {
					var nm site.NewsMatter
					nb, norig, err := readDoc(fsys, name, &nm)
					if err != nil {
						return nil, err
					}
					if nm.Project != in.Slug {
						continue
					}
					nm.Project = in.To
					data, err := site.EncodeDoc(&nm, nb, norig)
					if err != nil {
						return nil, err
					}
					news = append(news, name)
					changes = append(changes, store.Change{Path: name, Data: data})
				}
				return changes, nil
			})
			if err != nil {
				return nil, err
			}
			refs := t.Store.Site().ProjectRefs(in.Slug)
			if refs == nil {
				refs = []string{}
			}
			return map[string]any{"commit": res.Commit, "pushed": res.Pushed, "push_error": res.PushError, "file": projectFile(in.To),
				"url": "/projects/" + in.To + "/", "redirect": "/projects/" + in.Slug + "/ → /projects/" + in.To + "/",
				"news": news, "media": media, "refs": refs}, nil
		})
	add(srv, "delete_project", "Delete a project card. Fails while news still point at it.",
		func(ctx context.Context, in projectSlugIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			return t.remove(ctx, "delete_project", projectFile(in.Slug))
		})

	add(srv, "list_posts", "Archive posts, newest first, 50 per page. Rows: path, date, title, categories.",
		func(ctx context.Context, in listPostsIn) (any, error) {
			rows := []postRow{}
			q := strings.ToLower(in.Search)
			for _, p := range t.Store.Site().Posts {
				if in.Year != 0 && p.Date.Year() != in.Year || in.Category != "" && !slices.Contains(p.Categories, in.Category) ||
					q != "" && !strings.Contains(strings.ToLower(p.Title), q) {
					continue
				}
				rows = append(rows, postRow{Path: p.OldPath(), Date: p.Date.Format(time.DateOnly), Title: p.Title, Categories: p.Categories})
			}
			total := len(rows)
			off := min(max(in.Offset, 0), total)
			return map[string]any{"total": total, "offset": off, "posts": rows[off:min(off+50, total)]}, nil
		})
	add(srv, "get_post", "One archive post: file, front matter, Markdown body.",
		func(ctx context.Context, in postPathIn) (any, error) {
			file, err := postFile(in.Path)
			if err != nil {
				return nil, err
			}
			var m site.PostMatter
			body, _, err := t.read(file, &m)
			return doc{File: file, URL: in.Path, Front: m, Body: body}, err
		})
	add(srv, "create_post", "Create an archive post posts/YYYY/MM/<slug>.md. Needs slug, title, categories, description, body.",
		func(ctx context.Context, in createPostIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			date := t.now().In(postZone).Truncate(time.Second)
			if in.Date != "" {
				d, err := time.Parse(time.RFC3339, in.Date)
				if err != nil {
					return nil, fmt.Errorf("date %q: RFC 3339, e.g. 2026-11-22T18:00:00+02:00", in.Date)
				}
				date = d
			}
			p := fmt.Sprintf("/%04d/%02d/%s/", date.Year(), date.Month(), in.Slug)
			file, _ := postFile(p)
			m := site.PostMatter{Date: date, Slug: in.Slug}
			var body string
			in.apply(&m, &body)
			if len(m.Categories) == 0 || m.Title == "" || m.Description == "" {
				return nil, errors.New("title, categories and description are required")
			}
			return t.create(ctx, "create_post", file, p, &m, body)
		})
	add(srv, "update_post", "Change fields of an archive post; omitted fields stay; modified is set to now. Date and slug are fixed.",
		func(ctx context.Context, in updatePostIn) (any, error) {
			file, err := postFile(in.Path)
			if err != nil {
				return nil, err
			}
			mod := t.now().UTC().Truncate(time.Second)
			return t.edit(ctx, "update_post", file, in.Path, func(fsys fs.FS) (any, string, []byte, error) {
				var m site.PostMatter
				body, orig, err := readDoc(fsys, file, &m)
				in.apply(&m, &body)
				m.Modified = &mod
				return &m, body, orig, err
			})
		})
	add(srv, "delete_post", "Delete an archive post. Fails while projects or news name it in front matter (posts:, post:). "+
		"With to, the post is taken off in one commit with a redirects.json record: /YYYY/MM/slug/ and its feed/ answer 301 to to "+
		"(a page of the site, an #anchor allowed; not another removed post), /?p=<wp_id> too; it leaves listings, feeds, sitemap, "+
		"search and counts. refs lists texts that still link to the old address (they keep working through the 301). "+
		"Without to the address answers 404.",
		t.deletePost)

	add(srv, "list_pages", "Standalone pages (pages/*.md: privacy policy …). Rows: path, title, lang, updated.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			rows := []pageRow{}
			for _, p := range t.Store.Site().Pages {
				rows = append(rows, pageRow{Path: p.Path, Title: p.Title, Lang: p.Lang, Updated: p.Updated().Format(time.DateOnly)})
			}
			return map[string]any{"pages": rows}, nil
		})
	add(srv, "get_page", "One standalone page: file, front matter, Markdown body.",
		func(ctx context.Context, in pagePathIn) (any, error) {
			file, err := pageFile(in.Path)
			if err != nil {
				return nil, err
			}
			var m site.PageMatter
			body, _, err := t.read(file, &m)
			return doc{File: file, URL: in.Path, Front: m, Body: body}, err
		})
	add(srv, "update_page", "Change the title, description or body of a standalone page; omitted fields stay; modified is set to now. Date, lang and address are fixed.",
		func(ctx context.Context, in updatePageIn) (any, error) {
			file, err := pageFile(in.Path)
			if err != nil {
				return nil, err
			}
			mod := t.now().UTC().Truncate(time.Second)
			return t.edit(ctx, "update_page", file, in.Path, func(fsys fs.FS) (any, string, []byte, error) {
				var m site.PageMatter
				body, orig, err := readDoc(fsys, file, &m)
				set(&m.Title, in.Title)
				set(&m.Description, in.Description)
				set(&body, in.Body)
				m.Modified = &mod
				return &m, body, orig, err
			})
		})
	add(srv, "upload_media", "Upload an image (png, jpg, gif, webp) to /media/<path>. Returns its URL for Markdown or project images.",
		func(ctx context.Context, in uploadMediaIn) (any, error) {
			if !site.ValidContentPath(in.Path) {
				return nil, fmt.Errorf("path %q: relative path under /media/", in.Path)
			}
			want, ok := imageTypes[strings.ToLower(path.Ext(in.Path))]
			if !ok {
				return nil, errors.New("only .png, .jpg, .jpeg, .gif, .webp")
			}
			data, err := decode(in.Data, t.Limits.MediaBytes)
			if err != nil {
				return nil, err
			}
			if got := http.DetectContentType(data); got != want {
				return nil, fmt.Errorf("content is %s, extension says %s", got, want)
			}
			file := "media/" + in.Path
			res, err := t.write(ctx, "upload_media", file, func(fsys fs.FS) ([]store.Change, error) {
				if exists(fsys, file) && !in.Overwrite {
					return nil, fmt.Errorf("%s exists; overwrite=true replaces it", file)
				}
				return []store.Change{{Path: file, Data: data}}, nil
			})
			if err != nil {
				return nil, err
			}
			return written{WriteResult: res, File: file, URL: "/media/" + in.Path}, nil
		})
	add(srv, "validate", "Load the whole content repo from disk with every check (references, images, files manifest). Returns counts or the first error with its file.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			s, err := t.Store.Validate()
			if err != nil {
				return map[string]any{"ok": false, "error": err.Error()}, nil
			}
			return map[string]any{"ok": true, "counts": counts(s)}, nil
		})
	add(srv, "reload", "Re-read the content repo into the site without a restart, optionally after pull --rebase.",
		func(ctx context.Context, in reloadIn) (any, error) {
			err := t.Store.Reload(ctx, in.Pull)
			t.audit(ctx, "reload", fmt.Sprintf("pull=%v", in.Pull), "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "counts": counts(t.Store.Site())}, nil
		})
}

func decode(b64 string, limit int64) ([]byte, error) {
	if limit > 0 && int64(base64.StdEncoding.DecodedLen(len(b64))) > limit+3 {
		return nil, fmt.Errorf("file is larger than %d bytes", limit)
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, errors.New("data is not valid base64")
	}
	if len(data) == 0 {
		return nil, errors.New("data is empty")
	}
	if limit > 0 && int64(len(data)) > limit {
		return nil, fmt.Errorf("file is larger than %d bytes", limit)
	}
	return data, nil
}

type contentCounts struct {
	Posts    int `json:"posts"`
	Projects int `json:"projects"`
	News     int `json:"news"`
	Drafts   int `json:"drafts"`
}

func counts(s *site.Site) contentCounts {
	c := contentCounts{Posts: len(s.Posts), Projects: len(s.Projects), News: len(s.AllNews)}
	for _, n := range s.AllNews {
		if n.Draft {
			c.Drafts++
		}
	}
	return c
}
