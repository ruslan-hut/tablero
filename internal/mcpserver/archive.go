package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/site"
	"tablero/internal/store"
)

type categoryRow struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Posts       int    `json:"posts"`
}

type createCategoryIn struct {
	Slug        string `json:"slug" jsonschema:"latin slug; address /archive/<slug>/"`
	Name        string `json:"name" jsonschema:"display name"`
	Description string `json:"description,omitempty" jsonschema:"one line about the rubric"`
}

type updateCategoryIn struct {
	Slug        string  `json:"slug" jsonschema:"rubric slug, as list_categories shows"`
	Name        *string `json:"name,omitempty" jsonschema:"new display name"`
	Description *string `json:"description,omitempty" jsonschema:"new description; empty string clears"`
}

type deletePostIn struct {
	Path string `json:"path" jsonschema:"post address /YYYY/MM/slug/"`
	To   string `json:"to,omitempty" jsonschema:"where the old address answers 301: a page of the site, e.g. /archive/versions/ or /archive/versions/#simple-4-5; empty: the address answers 404"`
}

type createPageIn struct {
	Path        string `json:"path" jsonschema:"page address, e.g. /archive/versions/ (file pages/archive/versions.md)"`
	Title       string `json:"title" jsonschema:"title"`
	Description string `json:"description,omitempty" jsonschema:"meta description, ~160 chars; empty: the site default"`
	Lang        string `json:"lang,omitempty" jsonschema:"ru (default) | en"`
	Body        string `json:"body,omitempty" jsonschema:"Markdown body; may be filled later with update_page"`
}

// editTaxonomy rewrites taxonomy.json with what f makes of it.
func (t *Tools) editTaxonomy(ctx context.Context, tool, object string, f func(*site.Taxonomy) error) (any, error) {
	res, err := t.write(ctx, tool, object, func(fsys fs.FS) ([]store.Change, error) {
		b, err := fs.ReadFile(fsys, site.TaxonomyFile)
		if err != nil {
			return nil, err
		}
		var tx site.Taxonomy
		if err := json.Unmarshal(b, &tx); err != nil {
			return nil, fmt.Errorf("%s: %w", site.TaxonomyFile, err)
		}
		if err := f(&tx); err != nil {
			return nil, err
		}
		data, err := site.EncodeTaxonomy(tx)
		if err != nil {
			return nil, err
		}
		return []store.Change{{Path: site.TaxonomyFile, Data: data}}, nil
	})
	if err != nil {
		return nil, err
	}
	return written{WriteResult: res, File: site.TaxonomyFile, URL: "/archive/" + object + "/"}, nil
}

func (t *Tools) addArchiveTools(srv *mcp.Server) {
	add(srv, "list_categories", "Archive rubrics (taxonomy.json) with post counts, as /archive/ lists them.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			desc := map[string]string{}
			if b, err := fs.ReadFile(t.Store.FS(), site.TaxonomyFile); err == nil {
				var tx site.Taxonomy
				if json.Unmarshal(b, &tx) == nil {
					for _, c := range tx.Categories {
						desc[c.Slug] = c.Description
					}
				}
			}
			rows := []categoryRow{}
			for _, c := range t.Store.Site().Categories {
				rows = append(rows, categoryRow{Slug: c.Slug, Name: c.Name, Description: desc[c.Slug], Posts: c.Count})
			}
			return map[string]any{"categories": rows}, nil
		})
	add(srv, "create_category", "Add an archive rubric to taxonomy.json; posts join it with update_post categories.",
		func(ctx context.Context, in createCategoryIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Name) == "" {
				return nil, errors.New("name is required")
			}
			return t.editTaxonomy(ctx, "create_category", in.Slug, func(tx *site.Taxonomy) error {
				if slices.ContainsFunc(tx.Categories, func(c site.TaxCategory) bool { return c.Slug == in.Slug }) {
					return fmt.Errorf("rubric %s already exists", in.Slug)
				}
				if _, ok := t.Store.Site().Page("/archive/" + in.Slug + "/"); ok {
					return fmt.Errorf("/archive/%s/ is a page", in.Slug)
				}
				tx.Categories = append(tx.Categories, site.TaxCategory{Slug: in.Slug, Name: in.Name, Description: in.Description})
				return nil
			})
		})
	add(srv, "update_category", "Rename an archive rubric (display name) or change its description. The slug and address stay.",
		func(ctx context.Context, in updateCategoryIn) (any, error) {
			if err := checkSlug("slug", in.Slug); err != nil {
				return nil, err
			}
			if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
				return nil, errors.New("name must not be empty")
			}
			return t.editTaxonomy(ctx, "update_category", in.Slug, func(tx *site.Taxonomy) error {
				i := slices.IndexFunc(tx.Categories, func(c site.TaxCategory) bool { return c.Slug == in.Slug })
				if i < 0 {
					return fmt.Errorf("no rubric %s", in.Slug)
				}
				set(&tx.Categories[i].Name, in.Name)
				set(&tx.Categories[i].Description, in.Description)
				return nil
			})
		})

	add(srv, "list_redirects", "Removed archive posts (redirects.json): from (old address), to (where it answers 301), wp_id, title, date of removal.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			rows := t.Store.Site().Removed
			if rows == nil {
				rows = []site.Removed{}
			}
			return map[string]any{"total": len(rows), "redirects": rows}, nil
		})

	add(srv, "create_page", "Create a standalone page pages/<path>.md served at <path> (e.g. /archive/versions/). Date is now; edit later with update_page.",
		func(ctx context.Context, in createPageIn) (any, error) {
			file, err := pageFile(in.Path)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Title) == "" {
				return nil, errors.New("title is required")
			}
			if in.Lang == "ru" {
				in.Lang = ""
			}
			m := site.PageMatter{Title: in.Title, Date: t.now().In(postZone).Truncate(time.Second), Lang: in.Lang, Description: in.Description}
			return t.create(ctx, "create_page", file, in.Path, &m, in.Body)
		})
}

// deletePost removes an archive post; with to, its address goes to redirects.json and answers 301.
func (t *Tools) deletePost(ctx context.Context, in deletePostIn) (any, error) {
	file, err := postFile(in.Path)
	if err != nil {
		return nil, err
	}
	if in.To == "" {
		return t.remove(ctx, "delete_post", file)
	}
	res, err := t.write(ctx, "delete_post", in.Path+" → "+in.To, func(fsys fs.FS) ([]store.Change, error) {
		var m site.PostMatter
		if _, _, err := readDoc(fsys, file, &m); err != nil {
			return nil, err
		}
		r, err := site.ParseRedirects(fsys)
		if err != nil {
			return nil, err
		}
		r.Posts = append(r.Posts, site.Removed{From: in.Path, To: in.To, WPID: m.WPID, Title: m.Title,
			Date: t.now().In(postZone).Format(time.DateOnly)})
		data, err := site.EncodeRedirects(r)
		if err != nil {
			return nil, err
		}
		return []store.Change{{Path: file, Delete: true}, {Path: site.RedirectsFile, Data: data}}, nil
	})
	if err != nil {
		return nil, err
	}
	refs := t.Store.Site().PostRefs(in.Path)
	if refs == nil {
		refs = []string{}
	}
	return map[string]any{"commit": res.Commit, "pushed": res.Pushed, "push_error": res.PushError, "file": file,
		"redirect": in.Path + " → " + in.To, "refs": refs}, nil
}
