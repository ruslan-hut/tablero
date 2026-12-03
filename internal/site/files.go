package site

import (
	"html/template"
	"io/fs"
	"slices"
	"strings"
)

// ValidContentPath reports whether p is a clean relative path whose segments do not start with a dot.
func ValidContentPath(p string) bool {
	if p == "" || p == "." || !fs.ValidPath(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// FileRefs lists the places of the content that name the download archive path p: the files of
// a project's front matter and /files/<p> links in posts, projects, news (drafts included) and
// pages. A renamed file stays reachable by its old path (301), so these are only to tidy up.
func (s *Site) FileRefs(p string) []string {
	var out []string
	for _, pr := range s.Projects {
		if slices.Contains(pr.Files, p) {
			out = append(out, "projects/"+pr.Slug+".md: files")
		}
	}
	return append(out, s.textRefs(func(html string) bool { return linksFile(html, p) })...)
}

// ProjectRefs lists the texts (posts, projects, news with drafts, pages) that link to
// /projects/<slug>/ or below it.
func (s *Site) ProjectRefs(slug string) []string {
	return s.textRefs(func(html string) bool { return refersTo(html, "/projects/"+slug, pathChars) })
}

func (s *Site) textRefs(match func(html string) bool) []string {
	var out []string
	link := func(src string, body template.HTML) {
		if match(string(body)) {
			out = append(out, src)
		}
	}
	for _, pr := range s.Projects {
		link(pr.URL(), pr.Body)
	}
	for _, n := range s.AllNews {
		link(n.URL(), n.Body)
	}
	for _, po := range s.Posts {
		link(po.OldPath(), po.Body)
	}
	for _, pg := range s.Pages {
		link(pg.Path, pg.Body)
	}
	return out
}

const pathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-%"

// linksFile reports whether html has /files/<p> not followed by more of a path.
func linksFile(html, p string) bool { return refersTo(html, "/files/"+p, pathChars+"/") }

// refersTo reports whether html has ref not followed by one of the characters in cont.
func refersTo(html, ref, cont string) bool {
	for i := 0; ; {
		j := strings.Index(html[i:], ref)
		if j < 0 {
			return false
		}
		end := i + j + len(ref)
		if end == len(html) || !strings.ContainsRune(cont, rune(html[end])) {
			return true
		}
		i = end
	}
}
