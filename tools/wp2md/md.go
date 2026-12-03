package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// conv turns the tree of one post into Markdown.
type conv struct {
	link  func(u string, img bool) string
	warn  func(format string, a ...any)
	gists int
}

var blockTag = map[string]bool{
	"p": true, "div": true, "section": true, "center": true, "figure": true, "figcaption": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true, "pre": true, "blockquote": true, "hr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "table": true,
	"script": true, "style": true, "noscript": true, "iframe": true, "object": true, "embed": true,
}

func (c *conv) isBlock(n *node) bool {
	if n.tag == "ins" {
		return strings.Contains(n.attr("class"), "adsbygoogle")
	}
	return blockTag[n.tag]
}

func hidden(n *node) bool {
	st := strings.ReplaceAll(strings.ToLower(n.attr("style")), " ", "")
	return n.attr("id") == "_mcePaste" || strings.Contains(st, "display:none") || strings.Contains(st, "left:-10000px")
}

// blocks renders the children of n as Markdown blocks; consecutive inline nodes form a paragraph.
func (c *conv) blocks(n *node) []string {
	var inl []*node
	var res []string
	flush := func() {
		if len(inl) == 0 {
			return
		}
		if p := paragraph(c.inlineAll(inl)); p != "" {
			res = append(res, p)
		}
		inl = nil
	}
	for _, ch := range n.children {
		if ch.tag == "" || !c.isBlock(ch) {
			inl = append(inl, ch)
			continue
		}
		flush()
		res = append(res, c.block(ch)...)
	}
	flush()
	return res
}

func (c *conv) block(n *node) []string {
	if hidden(n) {
		return nil
	}
	switch n.tag {
	case "p", "div", "section", "center", "figure", "dl", "dt", "dd", "li":
		return c.blocks(n)
	case "figcaption":
		if t := strings.TrimSpace(c.inline(n)); t != "" {
			return []string{"*" + t + "*"}
		}
		return nil
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := max(int(n.tag[1]-'0'), 2)
		t := strings.TrimSpace(strings.ReplaceAll(c.inline(n), "\\\n", " "))
		if t == "" {
			return nil
		}
		return []string{strings.Repeat("#", level) + " " + t}
	case "ul", "ol":
		if l := c.list(n); l != "" {
			return []string{l}
		}
		return nil
	case "blockquote":
		inner := strings.Join(c.blocks(n), "\n\n")
		if strings.TrimSpace(inner) == "" {
			return nil
		}
		lines := strings.Split(inner, "\n")
		for i, l := range lines {
			if l == "" {
				lines[i] = ">"
			} else {
				lines[i] = "> " + l
			}
		}
		return []string{strings.Join(lines, "\n")}
	case "pre":
		lang := ""
		if m := langRe.FindStringSubmatch(n.attr("class") + " " + n.attr("lang")); m != nil {
			lang = m[1]
		}
		return []string{fence(rawText(n.text), lang)}
	case "hr":
		return []string{"---"}
	case "script":
		src := n.attr("src")
		if m := gistRe.FindStringSubmatch(src); m != nil {
			c.gists++
			return []string{fmt.Sprintf("Код: [gist %s](https://gist.github.com/%s)", m[2], m[1]+"/"+m[2])}
		}
		return nil
	case "iframe", "embed", "object":
		src := n.attr("src")
		if src == "" {
			src = n.attr("data")
		}
		if src != "" {
			return []string{fmt.Sprintf("[%s](%s)", esc(src), dest(src))}
		}
		return nil
	case "ins", "style", "noscript":
		return nil
	case "table":
		c.warn("таблица оставлена HTML")
		return []string{renderHTML(n)}
	}
	return c.blocks(n)
}

var (
	langRe = regexp.MustCompile(`(?:language-|lang:|brush:\s*)([a-zA-Z0-9+#-]+)|^\s*([a-zA-Z0-9+#-]+)\s*$`)
	gistRe = regexp.MustCompile(`gist\.github\.com/([^/]+)/([0-9a-f]+)\.js`)
)

func (c *conv) list(n *node) string {
	ordered := n.tag == "ol"
	var items []string
	loose := false
	i := 0
	for _, ch := range n.children {
		if ch.tag == "" && strings.TrimSpace(ch.text) == "" {
			continue
		}
		var bs []string
		if ch.tag == "li" {
			bs = c.blocks(ch)
		} else {
			bs = c.block(&node{tag: "li", children: []*node{ch}})
		}
		if len(bs) == 0 {
			continue
		}
		i++
		body := bs[0]
		for _, b := range bs[1:] {
			if listItemRe.MatchString(b) {
				body += "\n" + b
			} else {
				body += "\n\n" + b
				loose = true
			}
		}
		marker := "- "
		if ordered {
			marker = fmt.Sprintf("%d. ", i)
		}
		pad := strings.Repeat(" ", len(marker))
		lines := strings.Split(body, "\n")
		for j := range lines {
			if j == 0 {
				lines[j] = marker + lines[j]
			} else if lines[j] != "" {
				lines[j] = pad + lines[j]
			}
		}
		items = append(items, strings.Join(lines, "\n"))
	}
	sep := "\n"
	if loose {
		sep = "\n\n"
	}
	return strings.Join(items, sep)
}

func (c *conv) inlineAll(ns []*node) string {
	var b strings.Builder
	for _, n := range ns {
		b.WriteString(c.inlineNode(n))
	}
	return b.String()
}

func (c *conv) inline(n *node) string { return c.inlineAll(n.children) }

var spaceRe = regexp.MustCompile(`[\s\x{00a0}]+`)

func (c *conv) inlineNode(n *node) string {
	if n.tag == "" {
		return esc(spaceRe.ReplaceAllString(n.text, " "))
	}
	if hidden(n) {
		return ""
	}
	switch n.tag {
	case "br":
		return "\\\n"
	case "strong", "b":
		return wrap(c.inline(n), "**")
	case "em", "i":
		return wrap(c.inline(n), "*")
	case "del", "s", "strike":
		return wrap(c.inline(n), "~~")
	case "code", "kbd", "tt":
		return code(textOf(n))
	case "sup", "sub":
		return "<" + n.tag + ">" + c.inline(n) + "</" + n.tag + ">"
	case "img":
		if n.attr("width") == "1" && n.attr("height") == "1" {
			return ""
		}
		src := c.link(n.attr("src"), true)
		if src == "" {
			return ""
		}
		alt := n.attr("alt")
		if alt == "" {
			alt = n.attr("title")
		}
		return "![" + escAlt(alt) + "](" + dest(src) + ")"
	case "a":
		inner := c.inline(n)
		href := n.attr("href")
		if href == "" {
			return inner
		}
		u := c.link(href, false)
		if strings.TrimSpace(inner) == "" {
			if u == "" {
				return ""
			}
			inner = esc(u)
		}
		if u == "" {
			return inner
		}
		lead, core, trail := splitSpace(inner)
		return lead + "[" + core + "](" + dest(u) + ")" + trail
	case "span", "font", "small", "big", "u", "abbr", "acronym", "label", "cite", "q", "ins", "mark", "var", "samp", "nobr":
		return c.inline(n)
	}
	if c.isBlock(n) {
		bs := c.block(n)
		return strings.Join(bs, " ")
	}
	c.warn("неизвестный тег <%s> развёрнут", n.tag)
	return c.inline(n)
}

func textOf(n *node) string {
	if n.tag == "" {
		return n.text
	}
	if n.tag == "br" {
		return "\n"
	}
	var b strings.Builder
	for _, ch := range n.children {
		b.WriteString(textOf(ch))
	}
	if n.text != "" {
		b.WriteString(rawText(n.text))
	}
	return b.String()
}

func splitSpace(s string) (lead, core, trail string) {
	core = strings.TrimLeft(s, " ")
	lead = s[:len(s)-len(core)]
	t := strings.TrimRight(core, " ")
	trail = core[len(t):]
	return lead, t, trail
}

func wrap(s, mark string) string {
	lead, core, trail := splitSpace(s)
	core = strings.TrimSuffix(core, "\\\n")
	if core == "" {
		return s
	}
	return lead + mark + core + mark + trail
}

func code(s string) string {
	s = spaceRe.ReplaceAllString(s, " ")
	if strings.TrimSpace(s) == "" {
		return s
	}
	ticks := "`"
	for strings.Contains(s, ticks) {
		ticks += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return ticks + s + ticks
}

func fence(s, lang string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Trim(s, "\n")
	s = strings.TrimRight(s, " \t\n")
	f := "```"
	for strings.Contains(s, f) {
		f += "`"
	}
	return f + lang + "\n" + s + "\n" + f
}

// dest is a Markdown link target: with spaces or parentheses it goes in angle brackets.
func dest(u string) string {
	if strings.ContainsAny(u, " ()<>") {
		return "<" + strings.NewReplacer("<", "%3C", ">", "%3E").Replace(u) + ">"
	}
	return u
}

func esc(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i, ch := range r {
		switch ch {
		case '\\', '*', '`', '[', ']', '<', '~':
			b.WriteRune('\\')
		case '_':
			prev, next := ' ', ' '
			if i > 0 {
				prev = r[i-1]
			}
			if i+1 < len(r) {
				next = r[i+1]
			}
			if !isWord(prev) || !isWord(next) {
				b.WriteRune('\\')
			}
		case '&':
			if entityRe.MatchString(string(r[i:min(len(r), i+12)])) {
				b.WriteString("&amp;")
				continue
			}
		}
		b.WriteRune(ch)
	}
	return b.String()
}

var entityRe = regexp.MustCompile(`^&(?:[a-zA-Z][a-zA-Z0-9]*|#[0-9]+|#x[0-9a-fA-F]+);`)

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func escAlt(s string) string {
	return strings.NewReplacer("[", `\[`, "]", `\]`, "\\", `\\`, "\n", " ").Replace(strings.TrimSpace(s))
}

var (
	lineStartRe = regexp.MustCompile(`^(#|>|[-+=]\s|[-+=]$|[-=]{2,}\s*$|\|)`)
	orderedRe   = regexp.MustCompile(`^(\d+)[.)](\s|$)`)
	listItemRe  = regexp.MustCompile(`^(- |\d+\. )`)
)

// paragraph cleans the inline text of a paragraph: edges, double spaces, risky line starts.
func paragraph(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	for _, l := range lines {
		l = strings.TrimLeft(l, " ")
		l = strings.TrimRight(l, " ")
		if l == "" || l == "\\" {
			continue
		}
		if m := orderedRe.FindStringSubmatchIndex(l); m != nil {
			l = l[:m[3]] + "\\" + l[m[3]:]
		} else if lineStartRe.MatchString(l) {
			l = "\\" + l
		}
		out = append(out, l)
	}
	for len(out) > 0 && strings.HasSuffix(out[len(out)-1], "\\") {
		last := strings.TrimSpace(strings.TrimSuffix(out[len(out)-1], "\\"))
		if last == "" {
			out = out[:len(out)-1]
			continue
		}
		out[len(out)-1] = last
		break
	}
	return strings.Join(out, "\n")
}

// renderHTML is the fallback for what Markdown cannot express.
func renderHTML(n *node) string {
	if n.tag == "" {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(n.text)
	}
	var b strings.Builder
	b.WriteString("<" + n.tag + ">")
	for _, ch := range n.children {
		b.WriteString(renderHTML(ch))
	}
	if !voidTags[n.tag] {
		b.WriteString("</" + n.tag + ">")
	}
	return b.String()
}
