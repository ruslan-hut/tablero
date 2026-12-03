package main

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

// shortcodes expands the WP shortcodes used in the posts.
type shortcodes struct {
	wpfb  map[int]string
	drain map[int]string
}

var (
	captionRe  = regexp.MustCompile(`(?s)\[caption([^\]]*)\](.*?)\[/caption\]`)
	captionImg = regexp.MustCompile(`(?s)^\s*((?:<a[^>]*>\s*)?<img[^>]*>(?:\s*</a>)?)(.*)$`)
	captionAt  = regexp.MustCompile(`caption="([^"]*)"`)
	drainRe    = regexp.MustCompile(`\[drain file (\d+)(?: (\w+))?\]`)
	wpfbRe     = regexp.MustCompile(`\[wpfilebase ([^\]]*?)/?\]`)
	wpfbAttr   = regexp.MustCompile(`(\w+)=(\S+)`)
	otherSC    = regexp.MustCompile(`\[(gallery|embed|video|audio|nggallery|singlepic|download)[\s\]]`)
)

func (sc shortcodes) expand(s string, warn func(string, ...any)) string {
	s = captionRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := captionRe.FindStringSubmatch(m)
		img, text := parts[2], ""
		if mm := captionImg.FindStringSubmatch(parts[2]); mm != nil {
			img, text = mm[1], strings.TrimSpace(mm[2])
		}
		if text == "" {
			if a := captionAt.FindStringSubmatch(parts[1]); a != nil {
				text = a[1]
			}
		}
		if text == "" {
			return "<figure>" + img + "</figure>"
		}
		return "<figure>" + img + "<figcaption>" + text + "</figcaption></figure>"
	})
	s = drainRe.ReplaceAllStringFunc(s, func(m string) string {
		p := drainRe.FindStringSubmatch(m)
		id, _ := strconv.Atoi(p[1])
		name, ok := sc.drain[id]
		if !ok {
			warn("drainhole %d не найден — файл удалён ещё на старом сайте", id)
			return "<em>файл не сохранился</em>"
		}
		if p[2] != "url" {
			warn("шорткод %s убран", m)
			return ""
		}
		return fmt.Sprintf(`<a href="/files/#drainhole-%d">%s</a>`, id, html.EscapeString(name))
	})
	s = wpfbRe.ReplaceAllStringFunc(s, func(m string) string {
		at := map[string]string{}
		for _, a := range wpfbAttr.FindAllStringSubmatch(wpfbRe.FindStringSubmatch(m)[1], -1) {
			at[a[1]] = strings.Trim(a[2], `"'`)
		}
		id, _ := strconv.Atoi(at["id"])
		switch at["tag"] {
		case "file":
			if t, ok := sc.wpfb[id]; ok {
				return fmt.Sprintf(`<p><a href="/files/#wpfb-%d">Скачать: %s</a></p>`, id, html.EscapeString(t))
			}
			warn("файл WP-Filebase %d не найден", id)
			return ""
		default:
			return `<a href="/files/">каталог файлов</a>`
		}
	})
	if m := otherSC.FindString(s); m != "" {
		warn("шорткод %s не раскрыт", m)
	}
	return s
}
