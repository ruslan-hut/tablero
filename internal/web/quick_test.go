package web

import (
	"encoding/json"
	"strings"
	"testing"

	"tablero/internal/site"
)

func quick(t *testing.T, srv *Server, target string) quickResult {
	t.Helper()
	rec := do(srv, "GET", target)
	if rec.Code != 200 {
		t.Fatalf("%s: code %d", target, rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("%s: Content-Type %q", target, ct)
	}
	if rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Errorf("%s: no X-Robots-Tag noindex", target)
	}
	var res quickResult
	dec := json.NewDecoder(rec.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		t.Fatalf("%s: %v", target, err)
	}
	return res
}

func TestSearchJSON(t *testing.T) {
	srv := newSEOServer(t)
	tests := []struct {
		name, target string
		items        int // exact number of items; -1: at least one
		total        int // minimal total
	}{
		{"default limit", "/search.json?q=%D0%B4%D0%BB%D1%8F", quickLimit, quickLimit + 1},
		{"limit", "/search.json?q=%D0%B4%D0%BB%D1%8F&limit=3", 3, 4},
		{"limit capped", "/search.json?q=%D0%B4%D0%BB%D1%8F&limit=1000", quickMaxLimit, quickMaxLimit + 1},
		{"bad limit", "/search.json?q=%D0%B4%D0%BB%D1%8F&limit=-5", quickLimit, quickLimit + 1},
		{"nothing", "/search.json?q=zzqqxxnotaword", 0, 0},
		{"special characters", "/search.json?q=%3Cscript%3E%22%27%26", -1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := quick(t, srv, tt.target)
			if res.Items == nil {
				t.Fatal("items is null, want []")
			}
			if tt.items >= 0 && len(res.Items) != tt.items {
				t.Errorf("items %d, want %d", len(res.Items), tt.items)
			}
			if res.Total < tt.total || res.Total < len(res.Items) {
				t.Errorf("total %d, items %d, want ≥ %d", res.Total, len(res.Items), tt.total)
			}
			if res.Recent || !strings.HasPrefix(res.All, "/search?q=") {
				t.Errorf("recent %v, all %q", res.Recent, res.All)
			}
			for _, it := range res.Items {
				if it.Kind != "post" && it.Kind != "project" && it.Kind != "news" {
					t.Errorf("kind %q", it.Kind)
				}
				if it.URL == "" || !strings.HasPrefix(it.URL, "/") || it.Path == "" || it.Title == "" {
					t.Errorf("incomplete item %+v", it)
				}
				for _, h := range []string{string(it.Title), string(it.Snippet)} {
					if strings.Contains(strings.NewReplacer("<mark>", "", "</mark>", "").Replace(h), "<") {
						t.Errorf("unescaped markup in %q", h)
					}
				}
			}
		})
	}

	t.Run("highlight", func(t *testing.T) {
		res := quick(t, srv, "/search.json?q=multipart")
		if len(res.Items) == 0 || !strings.Contains(string(res.Items[0].Title)+string(res.Items[0].Snippet), "<mark>") {
			t.Fatalf("no <mark> in the first hit: %+v", res.Items)
		}
	})
}

func TestSearchJSONEmpty(t *testing.T) {
	for _, drafts := range []bool{false, true} {
		srv := newServerWith(t, site.Options{Drafts: drafts}, Options{Content: contentDir, PublicURL: testPublic})
		st := srv.site()
		for _, target := range []string{"/search.json", "/search.json?q=", "/search.json?q=%20%20"} {
			res := quick(t, srv, target)
			if !res.Recent || res.All != "" || res.Q != "" {
				t.Errorf("drafts %v %s: recent %v, all %q, q %q", drafts, target, res.Recent, res.All, res.Q)
			}
			kinds := map[string]int{}
			for _, it := range res.Items {
				kinds[it.Kind]++
			}
			if want := min(quickRecent, len(st.News)); kinds["news"] != want {
				t.Errorf("drafts %v: news %d, want %d", drafts, kinds["news"], want)
			}
			if want := min(quickRecent, len(st.Projects)); kinds["project"] != want {
				t.Errorf("drafts %v: projects %d, want %d", drafts, kinds["project"], want)
			}
			if kinds["post"] != 0 || res.Total != len(res.Items) {
				t.Errorf("drafts %v: posts %d, total %d of %d", drafts, kinds["post"], res.Total, len(res.Items))
			}
			if len(st.News) > 0 && res.Items[0].URL != st.News[0].URL() {
				t.Errorf("drafts %v: first %s, want the latest news %s", drafts, res.Items[0].URL, st.News[0].URL())
			}
		}
	}
}

func TestQuickDialogMarkup(t *testing.T) {
	srv := newSEOServer(t)
	_, body := get(t, srv, "/archive/")
	for _, want := range []string{
		`<a class="qk" id="qk" href="/search"`, // without JS, a plain link to /search
		`<dialog class="qs" id="qs"`,
		`role="combobox"`, `aria-controls="qs-list"`, `role="listbox"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
}
