package web

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tablero/internal/site"
	"tablero/internal/store"
)

// removedFixture takes two live posts off the real content: lone is the only post of its month (the
// month empties, its year stays even if other is in it), other shares its month with other posts.
type removedFixture struct {
	lone, other site.Post
	posts       []site.Removed
}

func pickRemoved(t *testing.T, full *site.Site) removedFixture {
	t.Helper()
	month := func(p site.Post) string { return p.OldPath()[:9] }
	perMonth, perYear := map[string]int{}, map[string]int{}
	for _, p := range full.Posts {
		perMonth[month(p)]++
		perYear[month(p)[:6]]++
	}
	// A project's posts: or a news item's post: may not point to a removed post.
	linked := map[string]bool{}
	for _, p := range full.Projects {
		for _, u := range p.Posts {
			linked[u] = true
		}
	}
	for _, n := range full.News {
		linked[n.Post] = true
	}
	var f removedFixture
	for _, p := range full.Posts {
		switch {
		case linked[p.OldPath()]:
		case f.lone.Slug == "" && perMonth[month(p)] == 1 && perYear[month(p)[:6]] > 2:
			f.lone = p
		case f.other.Slug == "" && perMonth[month(p)] > 1:
			f.other = p
		}
	}
	if f.lone.Slug == "" || f.other.Slug == "" {
		t.Fatalf("content has no posts for the fixture: lone %q, other %q", f.lone.OldPath(), f.other.OldPath())
	}
	f.posts = []site.Removed{
		{From: f.lone.OldPath(), To: "/archive/versions/#lone", WPID: f.lone.ID, Title: f.lone.Title},
		{From: f.other.OldPath(), To: "/archive/versions/", WPID: f.other.ID, Title: f.other.Title},
	}
	return f
}

// newRemovedServer serves the real content with two more posts removed and /archive/versions/ replaced.
func newRemovedServer(t *testing.T) (*Server, *site.Site, *site.Site, removedFixture) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(contentDir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s", contentDir)
	}
	full, err := site.Load(contentDir, site.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f := pickRemoved(t, full)
	real, err := site.ParseRedirects(os.DirFS(contentDir))
	if err != nil {
		t.Fatal(err)
	}
	data, err := site.EncodeRedirects(site.Redirects{Posts: append(real.Posts, f.posts...)})
	if err != nil {
		t.Fatal(err)
	}
	changes := []store.Change{
		{Path: site.RedirectsFile, Data: data},
		{Path: "pages/archive/versions.md", Data: []byte("---\ntitle: \"История версий\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n\n## Простой учет\n")},
	}
	for _, r := range f.posts {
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
	return srv, s, full, f
}

func TestRemovedPosts(t *testing.T) {
	srv, st, full, f := newRemovedServer(t)
	lone, other := f.posts[0], f.posts[1]
	loneMonth, loneYear := lone.From[:9], lone.From[:6]
	otherMonth, otherYear := other.From[:9], other.From[:6]
	if len(st.Posts) != len(full.Posts)-2 || st.Stats().Posts != full.Stats().Posts-2 {
		t.Errorf("posts %d, full %d", len(st.Posts), len(full.Posts))
	}
	for _, r := range f.posts {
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
		{lone.From, lone.To},
		{lone.From + "feed/", lone.To},
		{lone.From + "amp/", lone.To},
		{"/?p=" + strconv.Itoa(lone.WPID), lone.To},
		{"/?p=" + strconv.Itoa(other.WPID), other.To},
		{loneMonth, loneYear},
		{loneMonth + "15/", loneYear},
		{strings.TrimSuffix(lone.From, "/"), lone.From},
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
		for _, r := range f.posts {
			if strings.Contains(text, r.From) {
				t.Errorf("%s lists %s", where, r.From)
			}
		}
	}
	sm := do(srv, "GET", "/sitemap.xml").Body.String()
	gone("sitemap", sm)
	if !strings.Contains(sm, testPublic+"/archive/versions/") || strings.Contains(sm, testPublic+loneMonth+"<") {
		t.Error("sitemap: /archive/versions/ missing or emptied month listed")
	}
	gone("feed", do(srv, "GET", "/feed/").Body.String())
	for _, slug := range f.other.Categories {
		gone("rubric", do(srv, "GET", "/archive/"+slug+"/").Body.String())
		gone("rubric feed", do(srv, "GET", "/archive/"+slug+"/feed/").Body.String())
	}
	gone("year", do(srv, "GET", otherYear).Body.String())
	gone("month", do(srv, "GET", otherMonth).Body.String())
	for _, q := range []string{lone.Title, other.Title} {
		res := do(srv, "GET", "/search.json?q="+url.QueryEscape(q)).Body.String()
		gone("search.json "+q, res)
		var v any
		if json.Unmarshal([]byte(res), &v) != nil {
			t.Errorf("search.json %s: %.200s", q, res)
		}
	}
	if y := do(srv, "GET", "/archive/").Body.String(); !strings.Contains(y, `<a href="`+loneYear+`">`) {
		t.Error("/archive/ lost " + loneYear)
	}

	checkLegacyURLs(t, srv)
}
