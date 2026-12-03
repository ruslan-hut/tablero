package web

import (
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tablero/internal/site"
	"tablero/internal/store"
)

// removedPosts are two release notes taken off the real content; 2009/07 had only this post.
var removedPosts = []site.Removed{
	{From: "/2009/07/prostoj-uchet-479/", To: "/archive/versions/#v4-79", WPID: 330, Title: "Простой учет 4.79"},
	{From: "/2007/11/prostoj-uchet-7-44-9/", To: "/archive/versions/", WPID: 9, Title: "Простой учет 7.44.9"},
}

// newRemovedServer serves the real content with removedPosts applied and /archive/versions/ added.
func newRemovedServer(t *testing.T) (*Server, *site.Site) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(contentDir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s", contentDir)
	}
	data, err := site.EncodeRedirects(site.Redirects{Posts: removedPosts})
	if err != nil {
		t.Fatal(err)
	}
	changes := []store.Change{
		{Path: site.RedirectsFile, Data: data},
		{Path: "pages/archive/versions.md", Data: []byte("---\ntitle: \"История версий\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n\n## Простой учет\n")},
	}
	for _, r := range removedPosts {
		changes = append(changes, store.Change{Path: "posts" + strings.TrimSuffix(r.From, "/") + ".md", Delete: true})
	}
	s, err := site.LoadFS(store.Overlay(os.DirFS(contentDir), changes), contentDir, site.Options{})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(func() *site.Site { return s }, Options{Content: contentDir, PublicURL: testPublic, Files: testArchive(t)})
	if err != nil {
		t.Fatal(err)
	}
	return srv, s
}

func TestRemovedPosts(t *testing.T) {
	srv, st := newRemovedServer(t)
	full, err := site.Load(contentDir, site.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Posts) != len(full.Posts)-2 || st.Stats().Posts != full.Stats().Posts-2 {
		t.Errorf("posts %d, full %d", len(st.Posts), len(full.Posts))
	}
	for _, r := range removedPosts {
		p, _ := full.Post(r.From)
		for _, slug := range p.Categories {
			c, _ := st.Category(slug)
			fc, _ := full.Category(slug)
			if c.Count >= fc.Count {
				t.Errorf("%s count %d, full %d", slug, c.Count, fc.Count)
			}
		}
	}

	redirects := []struct{ target, loc string }{
		{"/2009/07/prostoj-uchet-479/", "/archive/versions/#v4-79"},
		{"/2009/07/prostoj-uchet-479/feed/", "/archive/versions/#v4-79"},
		{"/2009/07/prostoj-uchet-479/amp/", "/archive/versions/#v4-79"},
		{"/?p=330", "/archive/versions/#v4-79"},
		{"/?p=9", "/archive/versions/"},
		{"/2009/07/", "/2009/"},
		{"/2009/07/15/", "/2009/"},
		{"/2009/07/prostoj-uchet-479", "/2009/07/prostoj-uchet-479/"},
	}
	for _, r := range redirects {
		rec := do(srv, "GET", r.target)
		if rec.Code != 301 || rec.Header().Get("Location") != r.loc {
			t.Errorf("%s → %d %s, want 301 %s", r.target, rec.Code, rec.Header().Get("Location"), r.loc)
		}
	}
	if rec := do(srv, "GET", "/1999/07/"); rec.Code != 404 {
		t.Errorf("/1999/07/ → %d, want 404", rec.Code)
	}

	rec := do(srv, "GET", "/archive/versions/")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "История версий") || !strings.Contains(body, `<link rel="canonical" href="`+testPublic+`/archive/versions/"`) {
		t.Errorf("/archive/versions/ → %d\n%.600s", rec.Code, body)
	}
	if rec := do(srv, "GET", "/archive/versions"); rec.Code != 301 || rec.Header().Get("Location") != "/archive/versions/" {
		t.Errorf("/archive/versions → %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := do(srv, "GET", "/archive/"); !strings.Contains(rec.Body.String(), `<a href="/archive/versions/">История версий</a>`) {
		t.Error("/archive/ has no link to /archive/versions/")
	}
	if rec := do(srv, "GET", "/archive/nope/"); rec.Code != 404 {
		t.Errorf("/archive/nope/ → %d", rec.Code)
	}

	gone := func(where, text string) {
		t.Helper()
		for _, r := range removedPosts {
			if strings.Contains(text, r.From) {
				t.Errorf("%s lists %s", where, r.From)
			}
		}
	}
	sm := do(srv, "GET", "/sitemap.xml").Body.String()
	gone("sitemap", sm)
	if !strings.Contains(sm, testPublic+"/archive/versions/") || strings.Contains(sm, testPublic+"/2009/07/<") {
		t.Error("sitemap: /archive/versions/ missing or emptied month listed")
	}
	gone("feed", do(srv, "GET", "/feed/").Body.String())
	gone("rubric", do(srv, "GET", "/archive/bez-rubriki/").Body.String())
	gone("rubric feed", do(srv, "GET", "/archive/bez-rubriki/feed/").Body.String())
	gone("year", do(srv, "GET", "/2007/").Body.String())
	gone("month", do(srv, "GET", "/2007/11/").Body.String())
	for _, q := range []string{"479", "7.44.9", "Простой учет"} {
		res := do(srv, "GET", "/search.json?q="+url.QueryEscape(q)).Body.String()
		gone("search.json "+q, res)
		var v any
		if json.Unmarshal([]byte(res), &v) != nil {
			t.Errorf("search.json %s: %.200s", q, res)
		}
	}
	if y := do(srv, "GET", "/archive/").Body.String(); !strings.Contains(y, `<a href="/2009/">`) {
		t.Error("/archive/ lost 2009")
	}

	checkLegacyURLs(t, srv)
}

// TestRemovedNotInContent guards the fixture: the removed files exist in the real content.
func TestRemovedNotInContent(t *testing.T) {
	if _, err := os.Stat(filepath.Join(contentDir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s", contentDir)
	}
	for _, r := range removedPosts {
		if _, err := fs.Stat(os.DirFS(contentDir), "posts"+strings.TrimSuffix(r.From, "/")+".md"); err != nil {
			t.Errorf("%s: %v", r.From, err)
		}
	}
}
