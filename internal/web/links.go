package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
)

// BrokenLink is an internal link or image that does not answer 200.
type BrokenLink struct {
	Source string `json:"source"`
	Href   string `json:"href"`
	Status int    `json:"status"`
}

var refRe = regexp.MustCompile(`(?:href|src)="(/[^"#?]*)`)

// BrokenLinks requests every internal address found in posts, projects, news (drafts included) and pages
// through the handler itself and reports those that do not answer 200 (redirects count as working).
func (s *Server) BrokenLinks() []BrokenLink {
	st := s.site()
	type src struct {
		name string
		body template.HTML
		refs []string
	}
	var srcs []src
	for _, p := range st.Posts {
		var refs []string
		if p.Image != "" {
			refs = append(refs, p.Image)
		}
		srcs = append(srcs, src{p.OldPath(), p.Body, refs})
	}
	for _, p := range st.Projects {
		srcs = append(srcs, src{"/projects/" + p.Slug + "/", p.Body, append(slices.Clone(p.Images), p.Posts...)})
	}
	for _, n := range st.AllNews {
		var refs []string
		if n.Post != "" {
			refs = append(refs, n.Post)
		}
		srcs = append(srcs, src{"/news/#" + n.Slug, n.Body, refs})
	}
	for _, pg := range st.Pages {
		srcs = append(srcs, src{pg.Path, pg.Body, nil})
	}
	status := map[string]int{}
	out := []BrokenLink{}
	for _, sr := range srcs {
		refs := sr.refs
		for _, m := range refRe.FindAllStringSubmatch(string(sr.body), -1) {
			if !strings.HasPrefix(m[1], "//") {
				refs = append(refs, m[1])
			}
		}
		for _, ref := range refs {
			code, ok := status[ref]
			if !ok {
				rec := httptest.NewRecorder()
				s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ref, nil))
				code = rec.Code
				status[ref] = code
			}
			if code >= 400 {
				out = append(out, BrokenLink{Source: sr.name, Href: ref, Status: code})
			}
		}
	}
	return out
}
