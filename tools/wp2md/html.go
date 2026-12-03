package main

import (
	"html"
	"regexp"
	"strings"
)

// node is an element or a text of the parsed post_content.
type node struct {
	tag      string // "" for text
	attrs    map[string]string
	text     string
	children []*node
	parent   *node
}

func (n *node) attr(k string) string { return n.attrs[k] }

var voidTags = map[string]bool{"br": true, "img": true, "hr": true, "input": true, "meta": true, "wbr": true, "source": true}

var blockTags = "table|thead|tfoot|caption|col|colgroup|tbody|tr|td|th|div|dl|dd|dt|ul|ol|li|pre|form|map|area|blockquote|address|math|style|p|h[1-6]|hr|fieldset|legend|section|article|aside|hgroup|header|footer|nav|figure|figcaption|details|menu|summary|script|noscript|iframe|ins"

var (
	tokenRe   = regexp.MustCompile(`(?s)<!--.*?-->|<(/?)([a-zA-Z][a-zA-Z0-9]*)((?:\s+[^\s=/>]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?)*)\s*/?>`)
	attrRe    = regexp.MustCompile(`([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?`)
	blockOpen = regexp.MustCompile(`(?i)(<(?:` + blockTags + `)[\s/>])`)
	blockEnd  = regexp.MustCompile(`(?i)(</(?:` + blockTags + `)>)`)
	blockLine = regexp.MustCompile(`(?i)^\s*</?(?:` + blockTags + `)[\s/>]`)
	paraSplit = regexp.MustCompile(`\n\s*\n`)
	preRawRe  = regexp.MustCompile(`(?is)<pre[^>]*>.*?</pre>`)
)

// autop is a simplified wpautop: paragraphs at blank lines, a single newline becomes <br>.
// <pre> is left alone. brs=false for Gutenberg posts (WP does not apply autop there).
func autop(s string, brs bool) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var pres []string
	s = preRawRe.ReplaceAllStringFunc(s, func(m string) string {
		pres = append(pres, m)
		return "\x00pre" + string(rune('A'+len(pres)-1)) + "\x00"
	})
	s = blockOpen.ReplaceAllString(s, "\n\n$1")
	s = blockEnd.ReplaceAllString(s, "$1\n\n")
	var out []string
	for _, chunk := range paraSplit.Split(s, -1) {
		chunk = strings.Trim(chunk, "\n ")
		if strings.TrimSpace(chunk) == "" {
			continue
		}
		if blockLine.MatchString(chunk) || strings.HasPrefix(chunk, "\x00pre") {
			out = append(out, chunk)
			continue
		}
		out = append(out, "<p>"+chunk+"</p>")
	}
	if brs {
		out = brLines(out)
	}
	s = strings.Join(out, "\n\n")
	for i, p := range pres {
		s = strings.Replace(s, "\x00pre"+string(rune('A'+i))+"\x00", p, 1)
	}
	return s
}

var (
	endsBlock   = regexp.MustCompile(`(?i)</?(?:` + blockTags + `)(?:\s[^>]*)?/?>\s*$`)
	startsBlock = regexp.MustCompile(`(?i)^\s*</?(?:` + blockTags + `)[\s/>]`)
)

// brLines works like wpautop: a newline not next to a block tag becomes <br />.
func brLines(chunks []string) []string {
	for i, ch := range chunks {
		if strings.HasPrefix(ch, "\x00pre") {
			continue
		}
		lines := strings.Split(ch, "\n")
		for j := 0; j+1 < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "" || strings.TrimSpace(lines[j+1]) == "" {
				continue
			}
			if endsBlock.MatchString(lines[j]) || startsBlock.MatchString(lines[j+1]) {
				continue
			}
			lines[j] += "<br />"
		}
		chunks[i] = strings.Join(lines, "\n")
	}
	return chunks
}

// closes lists the open elements a new opening tag closes (as a browser HTML parser does).
func closes(open, tag string) bool {
	switch tag {
	case "p", "div", "ul", "ol", "pre", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "figure", "hr", "table":
		return open == "p"
	case "li":
		return open == "li" || open == "p"
	case "dt", "dd":
		return open == "dt" || open == "dd" || open == "p"
	}
	return false
}

// parse builds the tree. <pre> and <script> are taken as raw text.
func parse(s string) *node {
	root := &node{tag: "#root"}
	cur := root
	pos := 0
	addText := func(t string) {
		if t == "" {
			return
		}
		cur.children = append(cur.children, &node{text: html.UnescapeString(t), parent: cur})
	}
	for pos < len(s) {
		loc := tokenRe.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			addText(s[pos:])
			break
		}
		addText(s[pos : pos+loc[0]])
		tok := s[pos+loc[0] : pos+loc[1]]
		pos += loc[1]
		if strings.HasPrefix(tok, "<!--") {
			continue
		}
		closing := s[pos-loc[1]+loc[2]:pos-loc[1]+loc[3]] == "/"
		tag := strings.ToLower(s[pos-loc[1]+loc[4] : pos-loc[1]+loc[5]])
		if closing {
			for n := cur; n != root; n = n.parent {
				if n.tag == tag {
					cur = n.parent
					break
				}
			}
			continue
		}
		for cur != root && closes(cur.tag, tag) {
			cur = cur.parent
		}
		el := &node{tag: tag, attrs: parseAttrs(s[pos-loc[1]+loc[6] : pos-loc[1]+loc[7]]), parent: cur}
		cur.children = append(cur.children, el)
		if tag == "pre" || tag == "script" || tag == "style" {
			end := strings.Index(strings.ToLower(s[pos:]), "</"+tag+">")
			if end < 0 {
				end = len(s) - pos
			}
			el.text = s[pos : pos+end]
			pos += end + len("</"+tag+">")
			if pos > len(s) {
				pos = len(s)
			}
			continue
		}
		if !voidTags[tag] && !strings.HasSuffix(tok, "/>") {
			cur = el
		}
	}
	return root
}

func parseAttrs(s string) map[string]string {
	m := map[string]string{}
	for _, a := range attrRe.FindAllStringSubmatch(s, -1) {
		m[strings.ToLower(a[1])] = html.UnescapeString(a[2] + a[3] + a[4])
	}
	return m
}

var (
	codeBrRe  = regexp.MustCompile(`(?i)<br\s*/?>\n?`)
	htmlTagRe = regexp.MustCompile(`(?i)</?(?:code|span|strong|b|em|i|u|a|font|p|div|small|sup|sub)(?:\s[^>]*)?>`)
)

// rawText is the code text of a <pre>: <br> becomes a newline, tags dropped, entities decoded.
func rawText(s string) string {
	s = codeBrRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	return html.UnescapeString(s)
}
