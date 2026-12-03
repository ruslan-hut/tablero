// Command wp2md converts the posts of the old WordPress site into posts/ of the content repo.
//
//	go run ./tools/wp2md -content ../tablero-content   # posts, media, taxonomy.json; docs/convert.md
//
// The source is dump/ from tools/wpdump: raw post_content (dump/sql), categories, tags,
// media (dump/json); media files come from dump/backup/site/wp-content (or dump/media).
// posts/ and media/ are recreated from scratch.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const liveBase = "https://programmer.com.ua"

type rec = map[string]any

func str(v any) string { s, _ := v.(string); return s }

func num(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

func ints(v any) []int {
	var out []int
	if a, ok := v.([]any); ok {
		for _, x := range a {
			out = append(out, num(x))
		}
	}
	return out
}

func load(root, p string, v any) {
	b, err := os.ReadFile(filepath.Join(root, p))
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		log.Fatalf("%s: %v", p, err)
	}
}

// post is the result of converting one post.
type post struct {
	ID       int
	Path     string
	File     string
	Title    string
	Warnings []string
	Gists    int
	Classic  bool
}

// contentDir is the content repo clone (tablero-content): posts/, media/, taxonomy.json.
var contentDir string

func main() {
	root := flag.String("root", ".", "tablero repo root (dump/, docs/)")
	flag.StringVar(&contentDir, "content", "../tablero-content", "content repo clone")
	pageList := flag.String("pages", "", "WP pages only: wp_id=file,… (e.g. 1921=privacy) → pages/<file>.md; posts/ and media/ untouched")
	flag.Parse()

	var content, posts, cats, tags, media, yoast, wpfb, drain, holes, pages []rec
	load(*root, "dump/sql/posts_content.json", &content)
	load(*root, "dump/json/posts.json", &posts)
	load(*root, "dump/json/pages.json", &pages)
	load(*root, "dump/json/categories.json", &cats)
	load(*root, "dump/json/tags.json", &tags)
	load(*root, "dump/json/media.json", &media)
	load(*root, "dump/sql/seo_yoast_meta.json", &yoast)
	load(*root, "dump/sql/wpfb_files.json", &wpfb)
	load(*root, "dump/sql/drainhole_files.json", &drain)
	load(*root, "dump/sql/drainhole_holes.json", &holes)

	l := &linker{root: *root, postByPath: map[string]string{}, postBySlug: map[string]string{}, postByID: map[int]string{},
		pageByPath: map[string]bool{}, attachment: map[string]string{}, attachByID: map[int]string{},
		wpfbByPath: map[string]int{}, drainByKey: map[string]int{}, drainByFile: map[string]int{}, media: map[string]bool{}, missing: map[string]bool{}}

	restByID := map[int]rec{}
	for _, p := range posts {
		if str(p["status"]) != "publish" {
			continue
		}
		id := num(p["id"])
		restByID[id] = p
		pp := cleanPath(str(p["link"]))
		l.postByPath[pp] = pp
		l.postBySlug[str(p["slug"])] = pp
		l.postByID[id] = pp
	}
	for _, p := range pages {
		l.pageByPath[cleanPath(str(p["link"]))] = true
	}
	for _, m := range media {
		rel := mediaRel(m)
		if rel == "" {
			continue
		}
		l.attachment[cleanPath(str(m["link"]))] = rel
		l.attachByID[num(m["id"])] = rel
	}
	wpfbTitle := map[int]string{}
	for _, f := range wpfb {
		l.wpfbByPath[str(f["file_path"])] = num(f["file_id"])
		wpfbTitle[num(f["file_id"])] = str(f["file_display_name"])
	}
	holeURL := map[int]string{}
	for _, h := range holes {
		holeURL[num(h["id"])] = str(h["url"])
	}
	drainName := map[int]string{}
	for _, f := range drain {
		l.drainByKey[holeURL[num(f["hole_id"])]+"/"+str(f["file"])] = num(f["id"])
		drainName[num(f["id"])] = str(f["file"])
		if _, dup := l.drainByFile[filepath.Base(str(f["file"]))]; dup {
			l.drainByFile[filepath.Base(str(f["file"]))] = -1
		} else {
			l.drainByFile[filepath.Base(str(f["file"]))] = num(f["id"])
		}
	}
	catSlug := map[int]string{}
	for _, c := range cats {
		catSlug[num(c["id"])] = str(c["slug"])
	}
	tagSlug := map[int]string{}
	for _, t := range tags {
		tagSlug[num(t["id"])] = str(t["slug"])
	}
	seo := map[int]map[string]string{}
	for _, y := range yoast {
		id := num(y["post_id"])
		if seo[id] == nil {
			seo[id] = map[string]string{}
		}
		seo[id][str(y["meta_key"])] = str(y["meta_value"])
	}

	sc := shortcodes{wpfb: wpfbTitle, drain: drainName}
	if *pageList != "" {
		if err := writePages(*pageList, content, sc, l); err != nil {
			log.Fatal(err)
		}
		return
	}
	for _, d := range []string{"posts", "media"} {
		if err := os.RemoveAll(filepath.Join(contentDir, d)); err != nil {
			log.Fatal(err)
		}
	}
	var done []*post
	for _, r := range content {
		if str(r["post_type"]) != "post" || str(r["post_status"]) != "publish" {
			continue
		}
		id := num(r["ID"])
		rp, ok := restByID[id]
		if !ok {
			log.Fatalf("post %d: нет в dump/json/posts.json", id)
		}
		p := &post{ID: id, Path: l.postByID[id], Title: html.UnescapeString(str(r["post_title"]))}
		warn := func(f string, a ...any) { p.Warnings = append(p.Warnings, fmt.Sprintf(f, a...)) }

		src := str(r["post_content"])
		p.Classic = !strings.Contains(src, "<!-- wp:")
		var body string
		body, p.Gists = toMarkdown(src, sc, func(u string, img bool) string { return l.rewrite(u, img, warn) }, warn)

		fm := frontMatter{}
		fm.add("title", p.Title)
		fm.add("date", wpDate(str(r["post_date"]), str(r["post_date_gmt"])))
		if m := str(r["post_modified_gmt"]); m != "" && !strings.HasPrefix(m, "0000") {
			fm.add("modified", strings.Replace(m, " ", "T", 1)+"Z")
		}
		fm.add("slug", str(rp["slug"]))
		fm.add("wp_id", id)
		fm.add("categories", slugs(ints(rp["categories"]), catSlug))
		if t := slugs(ints(rp["tags"]), tagSlug); len(t) > 0 {
			fm.add("tags", t)
		}
		if t := seo[id]["_yoast_wpseo_title"]; t != "" && !strings.Contains(t, "%%") {
			fm.add("seo_title", t)
		}
		fm.add("description", description(seo[id]["_yoast_wpseo_metadesc"], str(r["post_excerpt"]), str(r["post_content"])))
		if fid := num(rp["featured_media"]); fid != 0 {
			if rel, ok := l.attachByID[fid]; ok && l.copyMedia("uploads/"+rel) {
				fm.add("image", "/media/"+escapePath(rel))
			} else {
				warn("нет файла обложки %d", fid)
			}
		}

		p.File = filepath.Join("posts", strings.Trim(p.Path, "/")+".md")
		out := fm.String() + "\n" + body + "\n"
		dst := filepath.Join(contentDir, p.File)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(out), 0o644); err != nil {
			log.Fatal(err)
		}
		done = append(done, p)
	}
	sort.Slice(done, func(i, j int) bool { return done[i].Path > done[j].Path })

	if err := writeTaxonomy(*root, cats, tags); err != nil {
		log.Fatal(err)
	}
	log.Printf("wp2md: %d статей, медиа %d, нет %d", len(done), len(l.media), len(l.missing))
	if err := writeReport(*root, done, l, restByID); err != nil {
		log.Fatal(err)
	}
}

// writePages converts the WP pages listed as "wp_id=name,…" to pages/<name>.md, text unchanged.
func writePages(list string, content []rec, sc shortcodes, l *linker) error {
	want := map[int]string{}
	for _, kv := range strings.Split(list, ",") {
		k, v, ok := strings.Cut(kv, "=")
		id, err := strconv.Atoi(k)
		if !ok || err != nil || v == "" {
			return fmt.Errorf("-pages: %q — нужно wp_id=файл", kv)
		}
		want[id] = v
	}
	for _, r := range content {
		name, ok := want[num(r["ID"])]
		if !ok || str(r["post_type"]) != "page" {
			continue
		}
		delete(want, num(r["ID"]))
		var warns []string
		warn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
		body, _ := toMarkdown(str(r["post_content"]), sc, func(u string, img bool) string { return l.rewrite(u, img, warn) }, warn)
		fm := frontMatter{}
		fm.add("title", html.UnescapeString(str(r["post_title"])))
		fm.add("date", wpDate(str(r["post_date"]), str(r["post_date_gmt"])))
		if m := str(r["post_modified_gmt"]); m != "" && !strings.HasPrefix(m, "0000") && m != str(r["post_date_gmt"]) {
			fm.add("modified", strings.Replace(m, " ", "T", 1)+"Z")
		}
		fm.add("wp_id", num(r["ID"]))
		if filepath.Base(name) == "en" {
			fm.add("lang", "en")
		}
		dst := filepath.Join(contentDir, "pages", name+".md")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(fm.String()+"\n"+body+"\n"), 0o644); err != nil {
			return err
		}
		log.Printf("wp2md: страница %d → %s, предупреждений %d %v", num(r["ID"]), dst, len(warns), warns)
	}
	for id := range want {
		return fmt.Errorf("-pages: нет страницы %d", id)
	}
	return nil
}

// toMarkdown turns post_content into a Markdown body; the second value is how many gists became links.
func toMarkdown(src string, sc shortcodes, link func(string, bool) string, warn func(string, ...any)) (string, int) {
	classic := !strings.Contains(src, "<!-- wp:")
	src = multilineCode(sc.expand(src, warn))
	c := &conv{warn: warn, link: link}
	return strings.Join(c.blocks(parse(autop(src, classic))), "\n\n"), c.gists
}

func mediaRel(m rec) string {
	src := str(m["source_url"])
	if i := strings.Index(src, "/wp-content/uploads/"); i >= 0 {
		r, _ := url.PathUnescape(src[i+len("/wp-content/uploads/"):])
		return r
	}
	return ""
}

func slugs(ids []int, m map[int]string) []string {
	out := []string{}
	for _, id := range ids {
		if s, ok := m[id]; ok {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// wpDate is post_date (site local time) with the offset derived from post_date_gmt.
func wpDate(local, gmt string) string {
	lt, err1 := time.Parse(time.DateTime, local)
	gt, err2 := time.Parse(time.DateTime, gmt)
	if err1 != nil {
		log.Fatalf("дата %q: %v", local, err1)
	}
	off := 0
	if err2 == nil {
		off = int(lt.Sub(gt).Seconds())
	}
	return time.Date(lt.Year(), lt.Month(), lt.Day(), lt.Hour(), lt.Minute(), lt.Second(), 0, time.FixedZone("", off)).Format(time.RFC3339)
}

var (
	moreRe = regexp.MustCompile(`(?s)<!--more-->.*`)
	scRe   = regexp.MustCompile(`\[/?[a-zA-Z][^\]]*\]`)
)

func description(meta, excerpt, content string) string {
	for _, s := range []string{meta, excerpt} {
		if t := strings.TrimSpace(plain(s)); t != "" {
			return t
		}
	}
	return clip(plain(scRe.ReplaceAllString(moreRe.ReplaceAllString(content, ""), "")), 200)
}

var (
	scriptRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	mceRe    = regexp.MustCompile(`(?is)<div id="_mcePaste".*?</div>`)
	tagRe    = regexp.MustCompile(`<[^>]*>`)
)

func plain(s string) string {
	s = scriptRe.ReplaceAllString(s, " ")
	s = mceRe.ReplaceAllString(s, " ")
	s = tagRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:—-") + "…"
}

var codeBlockRe = regexp.MustCompile(`(?s)<code>(.*?)</code>`)

// multilineCode turns a multi-line <code> outside <pre> into <pre>: otherwise autop splits it into paragraphs.
func multilineCode(s string) string {
	var b strings.Builder
	last := 0
	for _, loc := range preRawRe.FindAllStringIndex(s, -1) {
		b.WriteString(multilineCodeOutside(s[last:loc[0]]))
		b.WriteString(s[loc[0]:loc[1]])
		last = loc[1]
	}
	b.WriteString(multilineCodeOutside(s[last:]))
	return b.String()
}

func multilineCodeOutside(s string) string {
	return codeBlockRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := codeBlockRe.FindStringSubmatch(m)[1]
		if !strings.Contains(strings.TrimSpace(inner), "\n") {
			return m
		}
		return "<pre>" + inner + "</pre>"
	})
}

// frontMatter writes `key: <JSON>` lines: valid YAML, readable without a library.
type frontMatter []string

func (f *frontMatter) add(k string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Fatal(err)
	}
	*f = append(*f, k+": "+strings.NewReplacer(`<`, "<", `>`, ">", `&`, "&").Replace(string(b)))
}

func (f frontMatter) String() string { return "---\n" + strings.Join(f, "\n") + "\n---\n" }

func writeTaxonomy(root string, cats, tags []rec) error {
	type term struct {
		Slug        string `json:"slug"`
		Name        string `json:"name"`
		Parent      string `json:"parent,omitempty"`
		Description string `json:"description,omitempty"`
	}
	bySlug := map[int]string{}
	for _, c := range cats {
		bySlug[num(c["id"])] = str(c["slug"])
	}
	var tx struct {
		Categories []term `json:"categories"`
		Tags       []term `json:"tags"`
	}
	for _, c := range cats {
		tx.Categories = append(tx.Categories, term{str(c["slug"]), html.UnescapeString(str(c["name"])), bySlug[num(c["parent"])], plain(str(c["description"]))})
	}
	for _, t := range tags {
		tx.Tags = append(tx.Tags, term{Slug: str(t["slug"]), Name: html.UnescapeString(str(t["name"]))})
	}
	b, err := json.MarshalIndent(tx, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(contentDir, "taxonomy.json"), append(b, '\n'), 0o644)
}
