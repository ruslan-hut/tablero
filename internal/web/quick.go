package web

import (
	"cmp"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tablero/internal/site"
)

const (
	quickLimit    = 8
	quickMaxLimit = 50
	quickRecent   = 5
)

// quickResult is the answer of /search.json, the data of the Cmd/Ctrl+K dialog.
type quickResult struct {
	Q string `json:"q"`
	// Total is the number of matching documents; Items holds up to limit of them, best first.
	Total int `json:"total"`
	// Recent is set for an empty query: Items are the latest news and projects, not matches.
	Recent bool        `json:"recent,omitempty"`
	Items  []quickItem `json:"items"`
	// All is the full results page, /search?q=…; empty for an empty query.
	All string `json:"all,omitempty"`
}

// quickItem is one result. Title and Snippet are HTML: escaped, query terms in <mark>.
type quickItem struct {
	Kind    string        `json:"kind"`
	Title   template.HTML `json:"title"`
	URL     string        `json:"url"`
	Path    string        `json:"path"`
	Snippet template.HTML `json:"snippet,omitempty"`
	Date    string        `json:"date,omitempty"`
}

// searchJSON serves /search.json?q=&limit=: the search index for the Cmd/Ctrl+K dialog.
func (s *Server) searchJSON(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(q); len(rs) > 200 {
		q = string(rs[:200])
	}
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 {
		limit = quickLimit
	}
	limit = min(limit, quickMaxLimit)

	res := quickResult{Q: q, Items: []quickItem{}}
	if q == "" {
		res.Recent = true
		res.Items = s.recent(quickRecent)
		res.Total = len(res.Items)
	} else {
		found := s.index().Search(q, 1, limit)
		res.Total = found.Total
		res.All = "/search?q=" + url.QueryEscape(q)
		for _, h := range found.Hits {
			it := quickItem{Kind: h.Kind, Title: h.Title, URL: h.URL, Path: h.Path, Date: day(h.Date)}
			if len(h.Lines) > 0 {
				it.Snippet = h.Lines[0].Text
			}
			res.Items = append(res.Items, it)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Robots-Tag", "noindex")
	if err := json.NewEncoder(w).Encode(res); err != nil && s.onError != nil {
		s.onError("search.json", err.Error())
	}
}

// recent is what the dialog shows before anything is typed: the latest visible news, then the
// projects with the freshest news, up to n of each.
func (s *Server) recent(n int) []quickItem {
	st := s.site()
	var out []quickItem
	for _, e := range st.News[:min(n, len(st.News))] {
		out = append(out, quickItem{
			Kind: "news", Title: template.HTML(template.HTMLEscapeString(e.Title)), URL: e.URL(),
			Path: "news/" + e.Slug + ".md", Date: day(e.Date),
		})
	}
	last := func(p site.Project) time.Time {
		if ns := st.NewsOf(p.Slug); len(ns) > 0 {
			return ns[0].Date
		}
		return time.Date(p.Since, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	ps := slices.Clone(st.Projects)
	slices.SortStableFunc(ps, func(a, b site.Project) int { return cmp.Compare(last(b).Unix(), last(a).Unix()) })
	for _, p := range ps[:min(n, len(ps))] {
		out = append(out, quickItem{
			Kind: "project", Title: template.HTML(template.HTMLEscapeString(p.Title)), URL: p.URL(),
			Path: "projects/" + p.Slug + ".md", Snippet: template.HTML(template.HTMLEscapeString(p.Summary)),
		})
	}
	return out
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.DateOnly)
}
