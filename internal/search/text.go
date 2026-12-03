package search

import (
	"html"
	"strings"
	"unicode"
)

// blockTags break the text into lines.
var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true, "dd": true,
	"details": true, "div": true, "dl": true, "dt": true, "figcaption": true, "figure": true,
	"footer": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true, "p": true,
	"pre": true, "section": true, "summary": true, "table": true, "td": true, "th": true,
	"tr": true, "ul": true,
}

// plainLines converts rendered HTML to plain text lines: tags stripped, entities decoded,
// script/style/comments dropped, block elements on their own lines, whitespace collapsed
// and blank lines removed.
func plainLines(src string) []string {
	var b strings.Builder
	pre := 0
	text := func(s string) {
		s = html.UnescapeString(s)
		if pre == 0 {
			s = strings.ReplaceAll(s, "\n", " ")
		}
		b.WriteString(s)
	}
	for len(src) > 0 {
		i := strings.IndexByte(src, '<')
		if i < 0 {
			text(src)
			break
		}
		text(src[:i])
		src = src[i:]
		if strings.HasPrefix(src, "<!--") {
			end := strings.Index(src, "-->")
			if end < 0 {
				break
			}
			src = src[end+3:]
			continue
		}
		name, closing, ok := tagName(src)
		if !ok {
			text("<")
			src = src[1:]
			continue
		}
		end := strings.IndexByte(src, '>')
		if end < 0 {
			break
		}
		src = src[end+1:]
		if !closing && (name == "script" || name == "style") {
			j := indexFold(src, "</"+name)
			if j < 0 {
				break
			}
			src = src[j:]
			if k := strings.IndexByte(src, '>'); k >= 0 {
				src = src[k+1:]
			} else {
				break
			}
			continue
		}
		if name == "pre" {
			if closing {
				pre = max(0, pre-1)
			} else {
				pre++
			}
		}
		if blockTags[name] {
			b.WriteByte('\n')
		} else if name == "img" || name == "td" {
			b.WriteByte(' ')
		}
	}
	var out []string
	for line := range strings.SplitSeq(b.String(), "\n") {
		if f := strings.Join(strings.FieldsFunc(line, unicode.IsSpace), " "); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// tagName parses the tag name at the start of s ("<name" or "</name"); ok is false when
// the '<' does not open a tag and is literal text.
func tagName(s string) (name string, closing, ok bool) {
	s = s[1:]
	if strings.HasPrefix(s, "/") {
		closing = true
		s = s[1:]
	}
	if strings.HasPrefix(s, "!") || strings.HasPrefix(s, "?") {
		return "", false, true
	}
	n := 0
	for n < len(s) && (s[n] >= 'a' && s[n] <= 'z' || s[n] >= 'A' && s[n] <= 'Z' || n > 0 && s[n] >= '0' && s[n] <= '9') {
		n++
	}
	if n == 0 {
		return "", false, false
	}
	return strings.ToLower(s[:n]), closing, true
}

// indexFold is strings.Index for an ASCII needle, ignoring ASCII case.
func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

// foldRune maps a rune to its search form: lower case, ё as е.
func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	if r == 'ё' {
		return 'е'
	}
	return r
}

// fold returns the search form of s; it keeps the rune count of s.
func fold(s string) string { return strings.Map(foldRune, s) }
