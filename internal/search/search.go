// Package search is an in-memory full-text search over the site content: posts, projects
// and news, with grep-style results.
package search

import (
	"cmp"
	"fmt"
	"html/template"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tablero/internal/site"
)

// Score weights of one query term by the field it occurs in.
const (
	titleWeight = 100
	metaWeight  = 30
	bodyCap     = 10
	// freshWeight is the bonus of a document dated now; it halves every halfLife years.
	freshWeight = 8.0
	halfLife    = 3.0
	maxLines    = 3
	snippetLen  = 160
	defaultPer  = 20
)

// Index is an in-memory full-text index of one *site.Site; immutable, safe for concurrent use.
type Index struct {
	docs []doc
}

type doc struct {
	kind, url, path, title string
	date                   time.Time
	fresh                  float64
	titleF, metaF, bodyF   string
	lines, linesF          []string
}

// Result is one page of search results.
type Result struct {
	Query string
	// Total is the number of matching documents over all pages.
	Total int
	// Page is 1-based and Pages is the page count; both are 0 when nothing matched.
	Page, Pages int
	Hits        []Hit
}

// Hit is a matching document.
type Hit struct {
	// Kind is "post", "project" or "news".
	Kind string
	// URL is the page of the document: post OldPath(), project or news URL().
	URL string
	// Path is a grep-style display path: archive/2008/07/slug.md, projects/agent.md,
	// news/2026-11-22-slug.md.
	Path string
	// Title is escaped, query terms wrapped in <mark>.
	Title template.HTML
	// Date is the post's Updated() or the news date; zero for projects.
	Date time.Time
	// Lines are up to 3 matching lines of the plain text.
	Lines []Line
}

// Line is a matching line of a document's plain text.
type Line struct {
	// N is the 1-based line number in the plain text (the title is not a line).
	N int
	// Text is escaped, trimmed to about 160 runes around the first match, terms in <mark>.
	Text template.HTML
}

// Build indexes the posts, projects and visible news of s.
func Build(s *site.Site) *Index {
	return build(s, time.Now())
}

func build(s *site.Site, now time.Time) *Index {
	ix := &Index{docs: make([]doc, 0, len(s.Posts)+len(s.Projects)+len(s.News))}
	add := func(d doc, meta []string, body template.HTML) {
		d.lines = plainLines(string(body))
		d.linesF = make([]string, len(d.lines))
		for i, l := range d.lines {
			d.linesF[i] = fold(l)
		}
		d.titleF = fold(d.title)
		d.metaF = fold(strings.Join(meta, "\n"))
		d.bodyF = strings.Join(d.linesF, "\n")
		ix.docs = append(ix.docs, d)
	}
	for _, p := range s.Posts {
		meta := []string{p.SEOTitle, p.Description}
		for _, t := range p.Tags {
			meta = append(meta, s.TagName(t))
		}
		upd := p.Updated()
		add(doc{
			kind: "post", url: p.OldPath(), title: p.Title, date: upd, fresh: freshness(now, upd),
			path: fmt.Sprintf("archive/%04d/%02d/%s.md", p.Date.Year(), p.Date.Month(), p.Slug),
		}, meta, p.Body)
	}
	for _, p := range s.Projects {
		meta := append([]string{p.Summary}, p.Stack...)
		add(doc{
			kind: "project", url: p.URL(), title: p.Title, fresh: freshWeight,
			path: "projects/" + p.Slug + ".md",
		}, meta, p.Body)
	}
	for _, n := range s.News {
		add(doc{
			kind: "news", url: n.URL(), title: n.Title, date: n.Date, fresh: freshness(now, n.Date),
			path: "news/" + n.Slug + ".md",
		}, nil, n.Body)
	}
	return ix
}

// freshness is the ranking bonus of a document dated t.
func freshness(now, t time.Time) float64 {
	years := max(0, now.Sub(t).Hours()/(24*365.25))
	return freshWeight * math.Exp2(-years/halfLife)
}

type match struct {
	d     *doc
	score float64
}

// Search returns page (1-based) of the documents containing all query terms, best first,
// perPage per page (20 if perPage <= 0). Terms are whitespace-separated, matched as
// case-insensitive substrings with ё = е; terms shorter than 2 runes are ignored unless the
// query is a single term. A "quoted phrase" is one term. A blank query gives a zero Result.
func (ix *Index) Search(q string, page, perPage int) Result {
	if strings.TrimSpace(q) == "" {
		return Result{}
	}
	res := Result{Query: q}
	terms := parseQuery(q)
	if len(terms) == 0 {
		return res
	}
	var ms []match
	for i := range ix.docs {
		d := &ix.docs[i]
		if score, ok := d.score(terms); ok {
			ms = append(ms, match{d, score + d.fresh})
		}
	}
	slices.SortFunc(ms, func(a, b match) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := b.d.date.Compare(a.d.date); c != 0 {
			return c
		}
		return cmp.Compare(a.d.path, b.d.path)
	})
	if perPage <= 0 {
		perPage = defaultPer
	}
	res.Total = len(ms)
	if res.Total == 0 {
		return res
	}
	res.Pages = (res.Total + perPage - 1) / perPage
	res.Page = min(max(page, 1), res.Pages)
	from := (res.Page - 1) * perPage
	for _, m := range ms[from:min(from+perPage, len(ms))] {
		res.Hits = append(res.Hits, m.d.hit(terms))
	}
	return res
}

// parseQuery folds q and splits it into unique terms.
func parseQuery(q string) []string {
	q = fold(q)
	var raw []string
	for {
		i := strings.IndexByte(q, '"')
		j := -1
		if i >= 0 {
			j = strings.IndexByte(q[i+1:], '"')
		}
		if j < 0 {
			raw = append(raw, strings.Fields(q)...)
			break
		}
		raw = append(raw, strings.Fields(q[:i])...)
		if ph := strings.Join(strings.Fields(q[i+1:i+1+j]), " "); ph != "" {
			raw = append(raw, ph)
		}
		q = q[i+j+2:]
	}
	if len(raw) == 1 {
		return raw
	}
	var terms []string
	for _, t := range raw {
		if utf8.RuneCountInString(t) >= 2 && !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	return terms
}

// score is the relevance of d to all terms; ok is false if some term does not occur.
func (d *doc) score(terms []string) (float64, bool) {
	var s float64
	for _, t := range terms {
		found := false
		if strings.Contains(d.titleF, t) {
			s += titleWeight
			found = true
		}
		if strings.Contains(d.metaF, t) {
			s += metaWeight
			found = true
		}
		if n := countUpTo(d.bodyF, t, bodyCap); n > 0 {
			s += float64(n)
			found = true
		}
		if !found {
			return 0, false
		}
	}
	return s, true
}

// countUpTo counts non-overlapping occurrences of sub in s, stopping at limit.
func countUpTo(s, sub string, limit int) int {
	n := 0
	for n < limit {
		i := strings.Index(s, sub)
		if i < 0 {
			break
		}
		n++
		s = s[i+len(sub):]
	}
	return n
}

func (d *doc) hit(terms []string) Hit {
	h := Hit{Kind: d.kind, URL: d.url, Path: d.path, Date: d.date, Title: highlight(d.title, terms, 0)}
	for i, l := range d.linesF {
		if len(h.Lines) == maxLines {
			break
		}
		if slices.ContainsFunc(terms, func(t string) bool { return strings.Contains(l, t) }) {
			h.Lines = append(h.Lines, Line{N: i + 1, Text: highlight(d.lines[i], terms, snippetLen)})
		}
	}
	return h
}

// highlight escapes s and wraps the term occurrences in <mark>; with width > 0 it cuts s to
// about width runes around the first occurrence, marking cuts with "…".
func highlight(s string, terms []string, width int) template.HTML {
	rs := []rune(s)
	fs := make([]rune, len(rs))
	for i, r := range rs {
		fs[i] = foldRune(r)
	}
	marked := make([]bool, len(rs))
	first := -1
	for _, t := range terms {
		tr := []rune(t)
		for i := 0; i+len(tr) <= len(fs); {
			if slices.Equal(fs[i:i+len(tr)], tr) {
				if first < 0 || i < first {
					first = i
				}
				for k := i; k < i+len(tr); k++ {
					marked[k] = true
				}
				i += len(tr)
			} else {
				i++
			}
		}
	}
	lo, hi := 0, len(rs)
	if width > 0 && len(rs) > width {
		lo = max(0, first-width/3)
		hi = min(len(rs), lo+width)
		lo = max(0, hi-width)
		lo = wordStart(rs, lo)
	}
	var b strings.Builder
	if lo > 0 {
		b.WriteString("…")
	}
	for i := lo; i < hi; {
		j := i
		for j < hi && marked[j] == marked[i] {
			j++
		}
		seg := template.HTMLEscapeString(string(rs[i:j]))
		if marked[i] {
			b.WriteString("<mark>" + seg + "</mark>")
		} else {
			b.WriteString(seg)
		}
		i = j
	}
	if hi < len(rs) {
		b.WriteString("…")
	}
	return template.HTML(b.String())
}

// wordStart moves i forward to the start of the next word if it is inside one, by at most
// 15 runes.
func wordStart(rs []rune, i int) int {
	if i == 0 || unicode.IsSpace(rs[i-1]) {
		return i
	}
	for k := i; k < len(rs) && k < i+15; k++ {
		if unicode.IsSpace(rs[k]) {
			return k + 1
		}
	}
	return i
}
