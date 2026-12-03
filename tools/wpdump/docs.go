package main

import (
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type rec = map[string]any

type dataset struct {
	posts, pages, media, cats, tags, comments []rec
	content                                   []rec
	stats, commentsIdx                        []rec
	yoastMeta, yoastIdx, aioseo, ngg          []rec
	live                                      liveCounts
	wxr                                       wxrCounts
	wxrComments                               map[int]string
	mediaMan                                  mediaManifest
	files                                     []*dlFile
	seo                                       map[int]string
}

func loadData(c *config) (*dataset, error) {
	d := &dataset{}
	lists := map[string]*[]rec{
		"dump/json/posts.json": &d.posts, "dump/json/pages.json": &d.pages, "dump/json/media.json": &d.media,
		"dump/json/categories.json": &d.cats, "dump/json/tags.json": &d.tags, "dump/json/comments.json": &d.comments,
		"dump/sql/posts_content.json": &d.content, "dump/sql/stats.json": &d.stats, "dump/sql/comments_index.json": &d.commentsIdx,
		"dump/sql/seo_yoast_meta.json": &d.yoastMeta, "dump/sql/seo_yoast_indexable.json": &d.yoastIdx,
		"dump/sql/seo_aioseo.json": &d.aioseo, "dump/sql/ngg_gallery.json": &d.ngg,
	}
	for p, dst := range lists {
		if err := readJSON(c.path(p), dst); err != nil {
			return nil, err
		}
	}
	for p, dst := range map[string]any{
		"dump/live/counts.json": &d.live, "dump/json/wxr_counts.json": &d.wxr,
		"dump/json/media_files.json": &d.mediaMan, "dump/json/files_check.json": &d.files,
	} {
		if err := readJSON(c.path(p), dst); err != nil {
			return nil, err
		}
	}
	var err error
	if d.wxrComments, err = wxrCommentIDs(c); err != nil {
		return nil, err
	}
	d.seo = seoTitles(d)
	return d, nil
}

func writeDocs(c *config) error {
	d, err := loadData(c)
	if err != nil {
		return err
	}
	rows := urlRows(c, d)
	if err := writeURLsCSV(c, rows); err != nil {
		return err
	}
	if err := os.WriteFile(c.path("docs", "urls.md"), []byte(urlsMD(d, rows)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(c.path("docs", "inventory.md"), []byte(inventoryMD(c, d)), 0o644)
}

// --- shared queries ---

func statN(d *dataset, what, typ, status string) int {
	n := 0
	for _, s := range d.stats {
		if str(s["what"]) == what && (typ == "" || str(s["type"]) == typ) && (status == "" || str(s["status"]) == status) {
			n += num(s["n"])
		}
	}
	return n
}

func statBreakdown(d *dataset, what, typ string) string {
	m := map[string]int{}
	for _, s := range d.stats {
		if str(s["what"]) == what && str(s["type"]) == typ {
			m[str(s["status"])] += num(s["n"])
		}
	}
	return joinCounts(m)
}

func countBy(items []rec, field string) map[string]int {
	m := map[string]int{}
	for _, it := range items {
		m[str(it[field])]++
	}
	return m
}

func rendered(v any) string {
	if m, ok := v.(map[string]any); ok {
		return str(m["rendered"])
	}
	return str(v)
}

func (c *config) live(u string) string {
	u = strings.Replace(u, c.wpPublic, liveBase, 1)
	return strings.Replace(u, "http://programmer.com.ua", liveBase, 1)
}

func publishedContent(d *dataset) []rec {
	var out []rec
	for _, r := range d.content {
		if str(r["post_status"]) == "publish" {
			out = append(out, r)
		}
	}
	return out
}

// --- inventory ---

func inventoryMD(c *config, d *dataset) string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }

	w("# Инвентаризация programmer.com.ua (этап 0)\n\n")
	w("Сгенерировано `go run ./tools/wpdump docs` из `dump/`. Источники: SQL-дамп `%s` (`wp_orig` на стенде), REST локального стенда,\n", sqlSource(c))
	w("публичный REST боевого сайта (%s), штатный экспорт `%s`. Контент анализируется по опубликованным статьям и страницам\n", d.live.At, d.wxr.File)
	w("из `dump/sql/posts_content.json` (исходный `post_content`, до search-replace).\n\n")

	// Cross-check.
	w("## Сверка чисел\n\n")
	w("| Что | Боевой (REST) | Стенд REST | БД (бэкап) | WXR | Итог |\n|---|---|---|---|---|---|\n")
	pubPosts := countBy(d.posts, "status")
	pubPages := countBy(d.pages, "status")
	type row struct {
		name             string
		live, stand, db  int
		wxr              int
		standAll, dbAll  string
		wxrAll, expected string
	}
	cmtApproved := 0
	for _, cm := range d.comments {
		if str(cm["type"]) == "comment" && str(cm["status"]) == "approved" {
			cmtApproved++
		}
	}
	rows := []row{
		{name: "Статьи (publish)", live: d.live.Counts["posts"], stand: pubPosts["publish"], db: statN(d, "posts", "post", "publish"),
			wxr: d.wxr.Items["post/publish"], standAll: joinCounts(pubPosts), dbAll: statBreakdown(d, "posts", "post"),
			expected: "в корзине 3 статьи и 1 auto-draft — на сайте не видны"},
		{name: "Страницы (publish)", live: d.live.Counts["pages"], stand: pubPages["publish"], db: statN(d, "posts", "page", "publish"),
			wxr: d.wxr.Items["page/publish"], standAll: joinCounts(pubPages), dbAll: statBreakdown(d, "posts", "page"),
			expected: "плюс 1 черновик страницы"},
		{name: "Медиа", live: d.live.Counts["media"], stand: len(d.media), db: statN(d, "posts", "attachment", ""),
			wxr: d.wxr.Items["attachment/inherit"], dbAll: statBreakdown(d, "posts", "attachment")},
		{name: "Рубрики", live: d.live.Counts["categories"], stand: len(d.cats), db: statN(d, "terms", "category", ""), wxr: d.wxr.Terms["category"]},
		{name: "Теги", live: d.live.Counts["tags"], stand: len(d.tags), db: statN(d, "terms", "post_tag", ""), wxr: d.wxr.Terms["tag"]},
		{name: "Комментарии (одобренные)", live: d.live.Counts["comments"], stand: cmtApproved, db: statN(d, "comments", "comment", "1"),
			wxr: d.wxr.Items["comment:comment/1"], dbAll: statBreakdown(d, "comments", "comment"),
			expected: "WXR на 1 меньше: комментарий без статьи (post_id = 0) в экспорт не попадает"},
	}
	for _, r := range rows {
		ok := "сошлось"
		if !(r.live == r.stand && r.stand == r.db && r.db == r.wxr) {
			ok = "расхождение объяснено: " + r.expected
			if r.expected == "" {
				ok = "РАСХОДИТСЯ, не объяснено"
			}
		} else if r.expected != "" {
			ok += "; " + r.expected
		}
		w("| %s | %d | %d | %d | %d | %s |\n", r.name, r.live, r.stand, r.db, r.wxr, ok)
	}

	w("\n### Что лежит в БД сверх опубликованного\n\n| Тип записи | БД (бэкап) | WXR | Стенд REST | Пояснение |\n|---|---|---|---|---|\n")
	explain := map[string]string{
		"post":              "trash — удалённые статьи, auto-draft — пустая заготовка редактора",
		"page":              "draft — неопубликованная страница",
		"attachment":        "медиатека",
		"nav_menu_item":     "пункты меню темы, в REST v2 не выгружаются",
		"oembed_cache":      "кэш oEmbed, служебное",
		"advanced_ads":      "черновик рекламного блока (плагин Advanced Ads удалён)",
		"taxopress_logs":    "журнал плагина TaxoPress (simple-tags), служебное",
		"wp_global_styles":  "стили темы блоков",
		"revision":          "ревизии статей и страниц, в WXR и REST-выгрузку не входят; при нужде — /wp/v2/posts/{id}/revisions",
		"wpsc-product":      "наследие WP e-Commerce: 1 товар",
		"wpsc-product-file": "наследие WP e-Commerce: файл товара",
	}
	types := map[string]bool{}
	for _, s := range d.stats {
		if str(s["what"]) == "posts" {
			types[str(s["type"])] = true
		}
	}
	for _, t := range sortedKeys(types) {
		wx := map[string]int{}
		for k, v := range d.wxr.Items {
			if pt, st, ok := strings.Cut(k, "/"); ok && pt == t {
				wx[st] = v
			}
		}
		stand := "—"
		switch t {
		case "post":
			stand = joinCounts(pubPosts)
		case "page":
			stand = joinCounts(pubPages)
		case "attachment":
			stand = fmt.Sprint(len(d.media))
		}
		w("| %s | %s | %s | %s | %s |\n", t, statBreakdown(d, "posts", t), orDash(joinCounts(wx)), stand, cell(explain[t]))
	}
	if statN(d, "posts", "revision", "") == 0 {
		w("\nРевизий (`revision`) в дампе нет.\n")
	}

	// Comments: DB vs WXR.
	w("\n### Комментарии: бэкап против WXR\n\n")
	dbC := map[string]int{}
	dbIDs := map[int]rec{}
	for _, r := range d.commentsIdx {
		dbC[str(r["comment_type"])+"/"+str(r["comment_approved"])]++
		dbIDs[num(r["comment_ID"])] = r
	}
	wxC := map[string]int{}
	for k, v := range d.wxr.Items {
		if strings.HasPrefix(k, "comment:") {
			wxC[strings.TrimPrefix(k, "comment:")] = v
		}
	}
	keys := map[string]bool{}
	for k := range dbC {
		keys[k] = true
	}
	for k := range wxC {
		keys[k] = true
	}
	w("| Тип / статус | БД (бэкап) | WXR | Стенд REST |\n|---|---|---|---|\n")
	restC := map[string]int{}
	for _, cm := range d.comments {
		st := str(cm["status"])
		if st == "approved" {
			st = "1"
		}
		restC[str(cm["type"])+"/"+st]++
	}
	for _, k := range sortedKeys(keys) {
		w("| %s | %d | %d | %d |\n", k, dbC[k], wxC[k], restC[k])
	}
	var onlyWXR, onlyDB []string
	for id, st := range d.wxrComments {
		if _, ok := dbIDs[id]; !ok {
			onlyWXR = append(onlyWXR, fmt.Sprintf("%d (%s)", id, st))
		}
	}
	for id, r := range dbIDs {
		if _, ok := d.wxrComments[id]; !ok {
			onlyDB = append(onlyDB, fmt.Sprintf("%d (%s, post %d)", id, str(r["comment_approved"]), num(r["comment_post_ID"])))
		}
	}
	sort.Strings(onlyWXR)
	sort.Strings(onlyDB)
	w("\n- Только в WXR: %s.\n", orDash(strings.Join(onlyWXR, ", ")))
	if len(onlyWXR) > 0 {
		w("  Если дамп сделан wp-db-backup: он выгружает таблицу порциями без ORDER BY, часть строк `wp_comments` попадает дважды\n  (ERROR 1062 при импорте), а часть пропускается.\n")
	}
	w("- Только в БД: %s — одобренный комментарий без статьи, в WXR не попадает (экспорт идёт по записям).\n", orDash(strings.Join(onlyDB, ", ")))
	w("- `post-trashed` в REST не отдаются ни с каким `status`; пингбэки и трекбэки выгружены отдельно (`type=pingback|trackback`).\n")
	w("- Disqus: %d из %d одобренных пришли из Disqus (user-agent `Disqus/…`) и уже лежат в WP. Комментарии, оставшиеся только в Disqus,\n  бэкап не покрывает — при нужде выгрузить из админки Disqus.\n",
		disqusN(d), statN(d, "comments", "comment", "1"))

	// Media.
	s := d.mediaMan.Summary
	w("\n## Медиа\n\n")
	w("| Вложений | Файлов (основной + оригинал до `-scaled`) | Из архива wp-content | Скачано с сайта | Нет | md5 сверено | md5 расходится |\n|---|---|---|---|---|---|---|\n")
	w("| %d | %d | %d | %d | %d | %d | %d |\n\n", s.Attachments, s.Files, s.FromArchive, s.Downloaded, s.Missing, s.MD5Compared, s.MD5Mismatch)
	if s.ArchivePresent {
		w("Архив сайта `dump/backup/site/wp-content/uploads` есть: файлы берутся из него, скачанные ранее сверяются по md5.\n")
	} else {
		w("Архива сайта `dump/backup/site/` ещё нет: оригиналы скачаны с боевого сайта в `dump/media/<год>/<месяц>/…` (пауза %d мс).\n", c.pause)
		w("Когда архив появится — `go run ./tools/wpdump media files docs`: файлы возьмутся из архива, md5 сверится со скачанным, повторно ничего не качается.\n")
	}
	w("Нарезки (`-300x200` и т. п.) с сайта не качались; сколько их упомянуто в контенте и сколько есть в архиве — ниже в «Ссылки».\n")
	if s.Missing > 0 {
		w("\nНет ни в архиве, ни на сайте:\n\n| id | Файл | HTTP |\n|---|---|---|\n")
		for _, f := range d.mediaMan.Files {
			if !f.Archive && !f.Downloaded {
				w("| %d | `%s` | %d |\n", f.ID, f.Rel, f.HTTPStatus)
			}
		}
	}
	w("\nNextGEN Gallery: %s — в медиатеку не входят; файлов в архиве сайта `wp-content/gallery/`: %d.\n", nggSummary(d), countFiles(c.path(siteRoot, "wp-content", "gallery")))

	contentInventory(&b, c, d)
	commentsByPost(&b, c, d)
	seoSummary(&b, d)
	return b.String()
}

func disqusN(d *dataset) int {
	n := 0
	for _, s := range d.stats {
		if str(s["what"]) == "comments" && str(s["type"]) == "comment" && str(s["status"]) == "1" && num(s["disqus"]) == 1 {
			n += num(s["n"])
		}
	}
	return n
}

func nggSummary(d *dataset) string {
	var parts []string
	for _, g := range d.ngg {
		parts = append(parts, fmt.Sprintf("`%s` (%d)", str(g["path"]), num(g["pictures"])))
	}
	return orDash(strings.Join(parts, ", "))
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// --- content ---

var (
	preRe       = regexp.MustCompile(`(?is)<pre[^>]*>.*?</pre>|<code[^>]*>.*?</code>`)
	shortcodeRe = regexp.MustCompile(`\[([a-zA-Z][a-zA-Z0-9_-]*)(\s[^\[\]]*)?/?\]`)
	blockRe     = regexp.MustCompile(`<!-- wp:([a-z0-9-]+(?:/[a-z0-9-]+)?)`)
	attrRe      = regexp.MustCompile(`(?i)\b(href|src)\s*=\s*["']([^"']+)["']`)
	iframeRe    = regexp.MustCompile(`(?i)<(iframe|object|embed|script)\b[^>]*>`)
	srcAttrRe   = regexp.MustCompile(`(?i)\b(?:src|data)\s*=\s*["']([^"']*)["']`)
	bareURLRe   = regexp.MustCompile(`(?m)^\s*(?:<p>)?\s*(https?://[^\s<]+)\s*(?:</p>)?\s*$`)
	embedURLRe  = regexp.MustCompile(`<!-- wp:embed \{"url":"([^"]+)"`)
	sizeRe      = regexp.MustCompile(`-\d+x\d+\.[a-zA-Z0-9]+$`)
	postPathRe  = regexp.MustCompile(`^/\d{4}/\d{2}/[^/]+/?`)
)

type hit struct {
	n   int
	ids map[int]bool
}

type hits map[string]*hit

func (h hits) add(key string, id int) {
	if h[key] == nil {
		h[key] = &hit{ids: map[int]bool{}}
	}
	h[key].n++
	h[key].ids[id] = true
}

func (h hits) table(b *strings.Builder, head string, examples int) {
	if len(h) == 0 {
		b.WriteString("Нет.\n")
		return
	}
	fmt.Fprintf(b, "| %s | Вхождений | Записей | Примеры id |\n|---|---|---|---|\n", head)
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return h[keys[i]].n > h[keys[j]].n || h[keys[i]].n == h[keys[j]].n && keys[i] < keys[j]
	})
	for _, k := range keys {
		ids := make([]int, 0, len(h[k].ids))
		for id := range h[k].ids {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		ex := ids
		if len(ex) > examples {
			ex = ex[:examples]
		}
		exs := strings.Trim(fmt.Sprint(ex), "[]")
		if len(ids) > examples {
			exs += " …"
		}
		fmt.Fprintf(b, "| %s | %d | %d | %s |\n", cell(k), h[k].n, len(ids), exs)
	}
}

func hostOf(u string) string {
	if strings.HasPrefix(u, "//") {
		u = "http:" + u
	}
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(p.Host), "www.")
}

func contentInventory(b *strings.Builder, c *config, d *dataset) {
	w := func(f string, a ...any) { fmt.Fprintf(b, f, a...) }
	rows := publishedContent(d)

	known := map[string]bool{}
	for _, f := range d.mediaMan.Files {
		known[f.Rel] = true
	}

	missingUploads := map[string]map[int]bool{}
	sizes := map[string]bool{}
	shortcodes, blocks, code, embeds, links, wpContent, external, legacy := hits{}, hits{}, hits{}, hits{}, hits{}, hits{}, hits{}, hits{}
	codeRes := map[string]*regexp.Regexp{
		"`<pre class=\"wp-block-code\">` (блок code)":   regexp.MustCompile(`(?i)<pre class="wp-block-code"`),
		"`<pre>` без класса":                            regexp.MustCompile(`(?i)<pre>`),
		"`<pre class=\"brush:…\">` (SyntaxHighlighter)": regexp.MustCompile(`(?i)<pre[^>]*class="[^"]*brush:`),
		"`<pre lang=…>`":                                regexp.MustCompile(`(?i)<pre[^>]*\blang=`),
		"`<code>` в строке":                             regexp.MustCompile(`(?i)<code[\s>]`),
		"шорткоды `[code]`/`[sourcecode]`":              regexp.MustCompile(`(?i)\[(code|sourcecode|php|sql|js|bsl)[\s\]]`),
		"gist.github.com (скрипт)":                      regexp.MustCompile(`(?i)gist\.github\.com/[^"'\s]+\.js`),
		"блок `<!-- wp:html -->`":                       regexp.MustCompile(`<!-- wp:html`),
	}
	legacyRes := map[string]*regexp.Regexp{
		"NextGEN: шорткоды `[nggallery]`, `[singlepic]`, `[ngg…]`":              regexp.MustCompile(`(?i)\[(nggallery|singlepic|imagebrowser|nggtags|ngg[a-z_]*|album id)`),
		"NextGEN: ссылки на `/wp-content/gallery/`":                             regexp.MustCompile(`(?i)/wp-content/gallery/`),
		"bbPress: ссылки на `/forum…`, `/bbpress/`, `bb-`, `topic.php`":         regexp.MustCompile(`(?i)programmer\.com\.ua/(forums?|bbpress|bb-[a-z]+|topic\.php)|href="/(forums?|bbpress|bb-)`),
		"WP e-Commerce: шорткоды `[productspage]`, `[shoppingcart]`, `[wpsc…]`": regexp.MustCompile(`(?i)\[(productspage|shoppingcart|transactionresults|userlog|wpsc[a-z_]*)`),
		"WP e-Commerce: ссылки на `products-page`, `/store/`, `wpsc`":           regexp.MustCompile(`(?i)(products-page|programmer\.com\.ua/store/|wpsc)`),
		"drainhole: шорткоды `[drain …]`":                                       regexp.MustCompile(`(?i)\[drain\s`),
		"WP-Filebase: шорткоды `[wpfilebase …]`":                                regexp.MustCompile(`(?i)\[wpfilebase\s`),
		"Google AdSense в тексте (`adsbygoogle`)":                               regexp.MustCompile(`(?i)adsbygoogle\.js`),
	}

	for _, r := range rows {
		id := num(r["ID"])
		t := str(r["post_content"])
		for _, m := range shortcodeRe.FindAllStringSubmatch(preRe.ReplaceAllString(t, ""), -1) {
			shortcodes.add(m[1], id)
		}
		for _, m := range blockRe.FindAllStringSubmatch(t, -1) {
			blocks.add(m[1], id)
		}
		for k, re := range codeRes {
			for range re.FindAllStringIndex(t, -1) {
				code.add(k, id)
			}
		}
		for k, re := range legacyRes {
			for range re.FindAllStringIndex(t, -1) {
				legacy.add(k, id)
			}
		}
		for _, m := range iframeRe.FindAllString(t, -1) {
			tag := strings.ToLower(strings.Fields(strings.TrimPrefix(m, "<"))[0])
			tag = strings.TrimSuffix(tag, ">")
			src := ""
			if s := srcAttrRe.FindStringSubmatch(m); s != nil {
				src = hostOf(s[1])
			}
			if src == "" {
				src = "встроенный код"
			}
			embeds.add(fmt.Sprintf("`<%s>` %s", tag, src), id)
		}
		for _, m := range embedURLRe.FindAllStringSubmatch(t, -1) {
			embeds.add("блок wp:embed "+hostOf(m[1]), id)
		}
		for _, m := range bareURLRe.FindAllStringSubmatch(t, -1) {
			embeds.add("URL отдельной строкой (oEmbed) "+hostOf(m[1]), id)
		}
		for _, m := range attrRe.FindAllStringSubmatch(t, -1) {
			u := html.UnescapeString(m[2])
			h := hostOf(u)
			var p string
			switch {
			case h == "programmer.com.ua":
				pu, _ := url.Parse(strings.Replace(u, "//", "http://", btoi(strings.HasPrefix(u, "//"))))
				p = pu.EscapedPath()
				if pu.RawQuery != "" {
					p += "?" + pu.RawQuery
				}
			case h == "" && strings.HasPrefix(u, "/"):
				p = u
			case h != "":
				external.add(h, id)
				continue
			default:
				continue
			}
			links.add(linkKind(p, strings.ToLower(m[1])), id)
			if i := strings.Index(p, "/wp-content/"); i >= 0 {
				rest := p[i+len("/wp-content/"):]
				dir, file, _ := strings.Cut(rest, "/")
				key := "wp-content/" + dir
				full, _ := url.PathUnescape(rest)
				full, _, _ = strings.Cut(full, "?")
				offLib := func() {
					if missingUploads[full] == nil {
						missingUploads[full] = map[int]bool{}
					}
					missingUploads[full][id] = true
				}
				if dir == "uploads" {
					rel, _ := url.PathUnescape(file)
					switch {
					case known[rel]:
						key += " — файл из медиатеки"
					case sizeRe.MatchString(rel) && known[sizeRe.ReplaceAllStringFunc(rel, func(s string) string { return s[strings.LastIndex(s, "."):] })]:
						key += " — нарезка файла медиатеки"
						sizes[full] = fileExists(c.path(siteRoot, "wp-content", full))
					case strings.HasPrefix(rel, "filebase/"):
						key += "/filebase — WP-Filebase"
						offLib()
					default:
						key += " — нет в медиатеке"
						offLib()
					}
				} else {
					offLib()
				}
				wpContent.add(key, id)
			}
		}
	}

	w("\n## Шорткоды\n\nСчитаются вне `<pre>`/`<code>`.\n\n")
	other := hits{}
	for k, v := range shortcodes {
		if !knownShortcodes[k] {
			other[k] = v
			delete(shortcodes, k)
		}
	}
	shortcodes.table(b, "Шорткод", 8)
	if len(other) > 0 {
		var parts []string
		for _, k := range sortedKeys(other) {
			parts = append(parts, fmt.Sprintf("`[%s]` %d (id %s)", k, other[k].n, idList(other[k].ids, 5)))
		}
		w("\nНе шорткоды, а текст в квадратных скобках (SQL/1С-примеры вне `<pre>`): %s.\n", strings.Join(parts, ", "))
	}
	w("\n## Блоки Gutenberg\n\n")
	blocks.table(b, "Блок", 8)
	w("\n## Подсветка кода\n\nПлагинов подсветки на сайте нет — код в блоках `code`/`<pre>`, внешние вставки через gist.\n\n")
	code.table(b, "Разметка", 8)
	w("\n## iframe, embed, скрипты\n\n")
	embeds.table(b, "Что / откуда", 8)
	w("\n## Внутренние ссылки\n\n`href`/`src` на programmer.com.ua (абсолютные и от корня).\n\n")
	links.table(b, "Куда", 8)
	w("\n### Ссылки на wp-content\n\n")
	wpContent.table(b, "Каталог", 8)
	inArch := 0
	for _, ok := range sizes {
		if ok {
			inArch++
		}
	}
	w("\nНарезок, на которые ссылается контент: %d, есть в архиве сайта: %d.\n", len(sizes), inArch)
	if len(missingUploads) > 0 {
		w("\nФайлы wp-content вне медиатеки, на которые ссылается контент (архив — `%s/wp-content/`):\n\n| Путь | Записи | В архиве |\n|---|---|---|\n", siteRoot)
		for _, k := range sortedKeys(missingUploads) {
			have := "нет"
			if fileExists(c.path(siteRoot, "wp-content", k)) {
				have = "есть"
			}
			w("| `wp-content/%s` | %s | %s |\n", k, idList(missingUploads[k], 10), have)
		}
	}
	w("\n### Внешние хосты (топ 25)\n\n")
	top := hits{}
	keys := make([]string, 0, len(external))
	for k := range external {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return external[keys[i]].n > external[keys[j]].n || external[keys[i]].n == external[keys[j]].n && keys[i] < keys[j]
	})
	for i, k := range keys {
		if i == 25 {
			break
		}
		top[k] = external[k]
	}
	top.table(b, "Хост", 6)
	w("\nВсего внешних хостов: %d.\n", len(external))

	w("\n## Наследие плагинов\n\n")
	for k := range legacyRes {
		if legacy[k] == nil {
			legacy[k] = &hit{ids: map[int]bool{}}
		}
	}
	legacy.table(b, "Признак", 10)
	var bbTopics, bbPosts, wpscProducts, wpscOrders int
	for _, s := range d.stats {
		if str(s["what"]) != "table" {
			continue
		}
		switch str(s["type"]) {
		case "bb_topics":
			bbTopics = num(s["n"])
		case "bb_posts":
			bbPosts = num(s["n"])
		case "wp_wpsc_product_list":
			wpscProducts = num(s["n"])
		case "wp_wpsc_purchase_logs":
			wpscOrders = num(s["n"])
		}
	}
	w("\n| Плагин | Данные в БД | В tablero |\n|---|---|---|\n")
	w("| NextGEN Gallery | %s | картинки из архива сайта — по ссылкам из таблицы «вне медиатеки» |\n", nggSummary(d))
	w("| bbPress (bb_*) | тем: %d, сообщений: %d | форум не переносим |\n", bbTopics, bbPosts)
	w("| WP e-Commerce (wp_wpsc_*) | товаров: %d, заказов: %d | не переносим, заказы — персональные данные |\n", wpscProducts, wpscOrders)
	w("| drainhole, WP-Filebase, ahm | см. [files.md](files.md) | раздел files |\n")
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func linkKind(p, attr string) string {
	switch {
	case strings.Contains(p, "/wp-content/uploads/"):
		if attr == "src" {
			return "/wp-content/uploads/ (картинка src)"
		}
		return "/wp-content/uploads/ (ссылка href)"
	case strings.Contains(p, "/wp-content/"):
		return "/wp-content/ прочее"
	case strings.HasPrefix(p, "/wp-includes/"):
		return "/wp-includes/"
	case postPathRe.MatchString(p):
		return "статья /YYYY/MM/slug/"
	case strings.HasPrefix(p, "/category/"):
		return "/category/"
	case strings.HasPrefix(p, "/tag/"):
		return "/tag/"
	case strings.HasPrefix(p, "/download/"):
		return "/download/ (страницы и drainhole)"
	case strings.HasPrefix(p, "/files/") || strings.Contains(p, "wpfb_dl="):
		return "/files/ (WP-Filebase)"
	case strings.HasPrefix(p, "/dl/"):
		return "/dl/ (ahm)"
	case strings.Contains(p, "?p=") || strings.Contains(p, "page_id="):
		return "?p= / ?page_id="
	case p == "/" || p == "":
		return "главная"
	default:
		seg, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		if q, _, ok := strings.Cut(seg, "?"); ok {
			return "/" + q + "?… (прочее)"
		}
		return "/" + seg + "/ (прочее)"
	}
}

func commentsByPost(b *strings.Builder, c *config, d *dataset) {
	w := func(f string, a ...any) { fmt.Fprintf(b, f, a...) }
	cnt := map[int]map[string]int{}
	for _, cm := range d.comments {
		pid := num(cm["post"])
		if cnt[pid] == nil {
			cnt[pid] = map[string]int{}
		}
		cnt[pid][str(cm["type"])]++
	}
	title := map[int]string{}
	link := map[int]string{}
	for _, p := range append(append([]rec{}, d.posts...), d.pages...) {
		id := num(p["id"])
		title[id] = stripTags(rendered(p["title"]))
		link[id] = c.live(str(p["link"]))
	}
	ids := make([]int, 0, len(cnt))
	for id := range cnt {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := cnt[ids[i]]["comment"], cnt[ids[j]]["comment"]
		return a > b || a == b && ids[i] < ids[j]
	})
	total := 0
	for _, id := range ids {
		total += cnt[id]["comment"]
	}
	w("\n## Комментарии по статьям\n\nОдобренные из REST стенда (`dump/json/comments.json`, без email/IP): %d комментариев, записей с комментариями — %d.\n\n", total, len(ids))
	w("| id | Запись | Комментарии | Пингбэки | Трекбэки |\n|---|---|---|---|---|\n")
	for _, id := range ids {
		t := title[id]
		if id == 0 {
			t = "(без записи, post_id = 0)"
		} else if t == "" {
			t = "(нет в выгрузке)"
		} else {
			t = fmt.Sprintf("[%s](%s)", cell(t), link[id])
		}
		w("| %d | %s | %d | %d | %d |\n", id, t, cnt[id]["comment"], cnt[id]["pingback"], cnt[id]["trackback"])
	}
}

func seoSummary(b *strings.Builder, d *dataset) {
	keys := map[string]int{}
	for _, m := range d.yoastMeta {
		if str(m["meta_value"]) != "" {
			keys[str(m["meta_key"])]++
		}
	}
	idxT, idxD := 0, 0
	for _, r := range d.yoastIdx {
		if str(r["object_type"]) != "post" {
			continue
		}
		if str(r["title"]) != "" {
			idxT++
		}
		if str(r["description"]) != "" {
			idxD++
		}
	}
	aT, aD := 0, 0
	for _, r := range d.aioseo {
		if str(r["title"]) != "" {
			aT++
		}
		if str(r["description"]) != "" {
			aD++
		}
	}
	fmt.Fprintf(b, "\n## SEO-поля\n\n| Источник | title | description | Прочее |\n|---|---|---|---|\n")
	fmt.Fprintf(b, "| Yoast postmeta | %d | %d | focuskw %d, canonical %d, noindex %d |\n", keys["_yoast_wpseo_title"], keys["_yoast_wpseo_metadesc"],
		keys["_yoast_wpseo_focuskw"], keys["_yoast_wpseo_canonical"], keys["_yoast_wpseo_meta-robots-noindex"])
	fmt.Fprintf(b, "| Yoast indexable (записи) | %d | %d | кэш Yoast, совпадает с postmeta |\n", idxT, idxD)
	fmt.Fprintf(b, "| AIOSEO (`wp_aioseo_posts`) | %d | %d | %d строк, поля пустые |\n", aT, aD, len(d.aioseo))
	b.WriteString("\nОба SEO-плагина уже удалены с сайта; в `docs/urls.csv` seo_title — свой title из Yoast, если задан, иначе заголовок записи.\n")
}

// seoTitles is the custom SEO title of a post (Yoast meta → indexable → AIOSEO), without %%…%% templates.
func seoTitles(d *dataset) map[int]string {
	out := map[int]string{}
	set := func(id int, t string) {
		if t == "" || strings.Contains(t, "%%") || out[id] != "" {
			return
		}
		out[id] = t
	}
	for _, m := range d.yoastMeta {
		if str(m["meta_key"]) == "_yoast_wpseo_title" {
			set(num(m["post_id"]), str(m["meta_value"]))
		}
	}
	for _, r := range d.yoastIdx {
		if str(r["object_type"]) == "post" {
			set(num(r["object_id"]), str(r["title"]))
		}
	}
	for _, r := range d.aioseo {
		set(num(r["post_id"]), str(r["title"]))
	}
	return out
}

var knownShortcodes = map[string]bool{
	"drain": true, "wpfilebase": true, "caption": true, "wp_caption": true, "gallery": true, "embed": true, "audio": true,
	"video": true, "playlist": true, "nggallery": true, "singlepic": true, "imagebrowser": true, "slideshow": true,
	"album": true, "code": true, "sourcecode": true, "download": true, "productspage": true, "shoppingcart": true,
}

func idList(ids map[int]bool, max int) string {
	list := make([]int, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	sort.Ints(list)
	more := ""
	if len(list) > max {
		list, more = list[:max], " …"
	}
	return strings.Trim(fmt.Sprint(list), "[]") + more
}

func countFiles(dir string) int {
	n := 0
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			n++
		}
		return nil
	})
	return n
}

// sqlSource is the dump tools/wpstand/setup.sh imports: WP_SQL or the newest *.sql[.gz].
func sqlSource(c *config) string {
	if v := os.Getenv("WP_SQL"); v != "" {
		return v
	}
	var best string
	var bestT int64
	for _, pat := range []string{"*.sql", "*.sql.gz"} {
		files, _ := filepath.Glob(c.path("dump", "backup", pat))
		for _, f := range files {
			if st, err := os.Stat(f); err == nil && st.ModTime().UnixNano() > bestT {
				best, bestT = filepath.Base(f), st.ModTime().UnixNano()
			}
		}
	}
	return best
}
