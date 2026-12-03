package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// linker rewrites addresses inside posts and copies the media they use to content/media.
type linker struct {
	root        string
	postByPath  map[string]string // /YYYY/MM/slug/ → itself
	postBySlug  map[string]string
	postByID    map[int]string
	pageByPath  map[string]bool
	attachment  map[string]string // attachment page path → file rel
	attachByID  map[int]string
	wpfbByPath  map[string]int
	drainByKey  map[string]int  // hole url + "/" + file → id
	drainByFile map[string]int  // file name → id, when unambiguous
	media       map[string]bool // copied rels (uploads/… or gallery/…)
	missing     map[string]bool
}

var (
	postPathRe = regexp.MustCompile(`^/(\d{4})/(\d{2})/(?:\d{2}/)?([^/]+)/?(?:([^/]+)/?)?$`)
	siteHosts  = map[string]bool{"programmer.com.ua": true, "localhost:8081": true}
)

// rewrite returns the new address; "" drops the link and keeps its text.
func (l *linker) rewrite(raw string, img bool, warn func(string, ...any)) string {
	u := strings.TrimSpace(raw)
	if u == "" || strings.HasPrefix(u, "#") || strings.HasPrefix(u, "mailto:") || strings.HasPrefix(u, "javascript:") {
		if strings.HasPrefix(u, "javascript:") {
			return ""
		}
		return u
	}
	if strings.HasPrefix(u, "//") {
		u = "http:" + u
	}
	p, err := url.Parse(u)
	if err != nil {
		warn("битый адрес %q", raw)
		return raw
	}
	host := strings.TrimPrefix(strings.ToLower(p.Host), "www.")
	if p.Scheme != "" && p.Scheme != "http" && p.Scheme != "https" {
		return raw
	}
	if host != "" && !siteHosts[host] {
		return raw
	}
	if host == "" && strings.HasPrefix(u, "www.") {
		return "http://" + u
	}
	if host == "" && !strings.HasPrefix(u, "/") {
		warn("относительный адрес %q оставлен", raw)
		return raw
	}

	pth, _ := url.PathUnescape(p.EscapedPath())
	frag := ""
	if p.Fragment != "" {
		frag = "#" + p.Fragment
	}
	q := p.Query()

	switch {
	case pth == "/files/" && frag != "":
		return pth + frag
	case strings.HasPrefix(pth, "/wp-content/uploads/"):
		rel := strings.TrimPrefix(pth, "/wp-content/")
		if l.copyMedia(rel) {
			return "/media/" + escapePath(strings.TrimPrefix(rel, "uploads/"))
		}
		warn("нет файла %s", pth)
		return liveBase + escapePath(pth)
	case strings.HasPrefix(pth, "/wp-content/gallery/"):
		rel := strings.TrimPrefix(pth, "/wp-content/")
		if l.copyMedia(rel) {
			return "/media/" + escapePath(rel)
		}
		warn("нет файла %s", pth)
		return liveBase + escapePath(pth)
	case strings.HasPrefix(pth, "/wp-content/"), strings.HasPrefix(pth, "/wp-includes/"):
		warn("ссылка на %s оставлена", pth)
		return liveBase + escapePath(pth)
	case strings.HasPrefix(pth, "/wp-login.php"), strings.HasPrefix(pth, "/wp-admin"):
		return ""
	case q.Get("p") != "":
		var id int
		fmt.Sscan(q.Get("p"), &id)
		if pp, ok := l.postByID[id]; ok {
			return pp + frag
		}
		warn("?p=%s не найден", q.Get("p"))
		return pth + "?" + p.RawQuery
	case q.Get("attachment_id") != "":
		var id int
		fmt.Sscan(q.Get("attachment_id"), &id)
		if rel, ok := l.attachByID[id]; ok && l.copyMedia("uploads/"+rel) {
			return "/media/" + escapePath(rel)
		}
		warn("?attachment_id=%s не найден", q.Get("attachment_id"))
		return pth + "?" + p.RawQuery
	case q.Get("wpfb_dl") != "":
		return "/files/#wpfb-" + q.Get("wpfb_dl")
	case strings.HasPrefix(pth, "/files/"):
		if id, ok := l.wpfbByPath[strings.TrimPrefix(pth, "/files/")]; ok {
			return fmt.Sprintf("/files/#wpfb-%d", id)
		}
	case strings.HasPrefix(pth, "/download/") || strings.HasPrefix(pth, "/dl/"):
		if id, ok := l.drainByKey[pth]; ok {
			return fmt.Sprintf("/files/#drainhole-%d", id)
		}
		if id, ok := l.drainByFile[path.Base(pth)]; ok && id > 0 {
			return fmt.Sprintf("/files/#drainhole-%d", id)
		}
	case strings.HasPrefix(pth, "/category/"):
		segs := strings.Split(strings.Trim(pth, "/"), "/")
		return "/archive/" + segs[len(segs)-1] + "/" + frag
	}

	if m := postPathRe.FindStringSubmatch(pth); m != nil {
		key := "/" + m[1] + "/" + m[2] + "/" + m[3] + "/"
		if m[4] == "" || m[4] == "feed" || isPageNum(m[4]) {
			if pp, ok := l.postByPath[key]; ok {
				return pp + frag
			}
			if pp, ok := l.postBySlug[m[3]]; ok || func() bool { pp, ok = l.postBySlug[strings.ReplaceAll(m[3], ".", "-")]; return ok }() {
				warn("ссылка %s ведёт на статью с другой датой %s", pth, pp)
				return pp + frag
			}
		} else if rel, ok := l.attachment[strings.TrimSuffix(pth, "/")+"/"]; ok && l.copyMedia("uploads/"+rel) {
			return "/media/" + escapePath(rel)
		}
		if !l.pageByPath[key] {
			warn("статья %s не найдена", pth)
		}
	}
	if pth == "" {
		pth = "/"
	}
	if l.pageByPath[strings.TrimSuffix(pth, "/")+"/"] {
		warn("ссылка на страницу WP %s", pth)
	} else if pth != "/" && postPathRe.FindStringSubmatch(pth) == nil {
		warn("внутренний адрес %s оставлен", pth)
	}
	out := escapePath(pth)
	if p.RawQuery != "" {
		out += "?" + p.RawQuery
	}
	return out + frag
}

func isPageNum(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// copyMedia copies wp-content/<rel> from the site archive (or the downloaded copy) to content/media.
func (l *linker) copyMedia(rel string) bool {
	if l.media[rel] {
		return true
	}
	if l.missing[rel] {
		return false
	}
	srcs := []string{filepath.Join(l.root, "dump", "backup", "site", "wp-content", rel)}
	if r, ok := strings.CutPrefix(rel, "uploads/"); ok {
		srcs = append(srcs, filepath.Join(l.root, "dump", "media", r))
	}
	dst := filepath.Join(contentDir, "media", strings.TrimPrefix(rel, "uploads/"))
	for _, src := range srcs {
		if err := copyFile(src, dst); err == nil {
			l.media[rel] = true
			return true
		}
	}
	l.missing[rel] = true
	return false
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if st, err := in.Stat(); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("not a file: %s", src)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func cleanPath(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	s, _ := url.PathUnescape(p.EscapedPath())
	return path.Clean(s) + "/"
}
