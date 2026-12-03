package main

import (
	"encoding/csv"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

type urlRow struct {
	Type, Path, Slug, Title string
	ID                      int
}

func sitePath(c *config, u string) string {
	p, err := url.Parse(c.live(u))
	if err != nil {
		return u
	}
	s := p.EscapedPath()
	if p.RawQuery != "" {
		s += "?" + p.RawQuery
	}
	return s
}

func urlRows(c *config, d *dataset) []urlRow {
	var rows []urlRow
	add := func(typ, u string, id int, slug, title string) {
		rows = append(rows, urlRow{Type: typ, Path: sitePath(c, u), ID: id, Slug: slug, Title: title})
	}
	title := func(id int, r rec) string {
		if t := d.seo[id]; t != "" {
			return t
		}
		return stripTags(rendered(r["title"]))
	}

	rows = append(rows, urlRow{Type: "home", Path: "/", Title: "главная"})
	months := map[string]bool{}
	years := map[string]bool{}
	for _, p := range d.posts {
		if str(p["status"]) != "publish" {
			continue
		}
		id := num(p["id"])
		add("post", str(p["link"]), id, str(p["slug"]), title(id, p))
		date := str(p["date"])
		years[date[:4]] = true
		months[date[:4]+"/"+date[5:7]] = true
		add("post-feed", strings.TrimSuffix(str(p["link"]), "/")+"/feed/", id, str(p["slug"]), "")
	}
	for _, p := range d.pages {
		if str(p["status"]) != "publish" {
			continue
		}
		id := num(p["id"])
		add("page", str(p["link"]), id, str(p["slug"]), title(id, p))
	}
	for _, t := range d.cats {
		add("category", str(t["link"]), num(t["id"]), str(t["slug"]), stripTags(str(t["name"])))
		add("category-feed", str(t["link"])+"feed/", num(t["id"]), str(t["slug"]), "")
	}
	for _, t := range d.tags {
		add("tag", str(t["link"]), num(t["id"]), str(t["slug"]), stripTags(str(t["name"])))
		add("tag-feed", str(t["link"])+"feed/", num(t["id"]), str(t["slug"]), "")
	}
	for _, y := range sortedKeys(years) {
		rows = append(rows, urlRow{Type: "archive-year", Path: "/" + y + "/"})
	}
	for _, m := range sortedKeys(months) {
		rows = append(rows, urlRow{Type: "archive-month", Path: "/" + m + "/"})
	}
	for _, f := range []string{"/feed/", "/feed/rss/", "/feed/rss2/", "/feed/atom/", "/feed/rdf/", "/comments/feed/"} {
		rows = append(rows, urlRow{Type: "feed", Path: f})
	}
	for _, m := range d.media {
		id := num(m["id"])
		add("attachment", str(m["link"]), id, str(m["slug"]), stripTags(rendered(m["title"])))
		for _, r := range mediaRels(m) {
			rows = append(rows, urlRow{Type: "upload", Path: uploadsPrefix + escapePath(r[0]), ID: id, Slug: str(m["slug"]), Title: r[1]})
		}
	}
	for _, f := range d.files {
		add("download-"+f.Source, f.OldURL, f.ID, f.File, f.Name)
		if f.AltURL != "" {
			add("download-"+f.Source, f.AltURL, f.ID, f.File, f.Name)
		}
	}
	return rows
}

func writeURLsCSV(c *config, rows []urlRow) error {
	f, err := os.Create(c.path("docs", "urls.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.Write([]string{"type", "old_url", "id", "slug", "seo_title"})
	for _, r := range rows {
		id := ""
		if r.ID != 0 {
			id = fmt.Sprint(r.ID)
		}
		w.Write([]string{r.Type, r.Path, id, r.Slug, r.Title})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func urlsMD(d *dataset, rows []urlRow) string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	byType := map[string][]urlRow{}
	for _, r := range rows {
		byType[r.Type] = append(byType[r.Type], r)
	}

	w("# Карта старых адресов programmer.com.ua\n\n")
	w("Сгенерировано `go run ./tools/wpdump docs`. Полный список — [urls.csv](urls.csv) (`type,old_url,id,slug,seo_title`),\n")
	w("адреса от корня `%s`. Это вход для 301 на этапе 5: каждый адрес должен открыться в tablero или перенаправиться.\n\n", liveBase)
	w("Структура: `permalink_structure = /%%year%%/%%monthnum%%/%%postname%%/`, `category_base = /category`, `tag_base` пустой (→ `/tag/`).\n")
	w("Slug'и латиницей (плагин cyr-to-lat). Черновики, корзина и auto-draft в карту не входят — на сайте их нет.\n\n")

	w("## Сводка\n\n| Тип | Адресов | Пример |\n|---|---|---|\n")
	for _, t := range sortedKeys(byType) {
		w("| %s | %d | `%s` |\n", t, len(byType[t]), byType[t][0].Path)
	}

	w("\n## Шаблоны, которые WordPress тоже отдаёт\n\n| Шаблон | Что | Что делать в tablero |\n|---|---|---|\n")
	patterns := [][3]string{
		{"/YYYY/MM/slug/", "статья", "открыть или 301 на новый адрес"},
		{"/YYYY/MM/slug/feed/", "RSS комментариев статьи", "301 на статью"},
		{"/YYYY/MM/slug/amp/, /YYYY/MM/slug/N/", "AMP, страницы статьи (`<!--nextpage-->`)", "301 на статью"},
		{"/YYYY/MM/slug/<attachment>/", "страница вложения", "301 на статью-родителя или файл"},
		{"/YYYY/, /YYYY/MM/, /YYYY/MM/DD/", "архивы по датам", "архив / 301 на архив года"},
		{"/page/N/, /category/x/page/N/, /tag/x/page/N/", "пагинация", "301 на первую страницу раздела"},
		{"/category/x/, /category/x/y/", "рубрики (иерархия)", "раздел / 301"},
		{"/tag/x/", "теги", "фильтр / 301"},
		{"/author/<login>/", "архив автора (логин в URL)", "301 на главную; логины не выгружались"},
		{"/?p=ID, /?page_id=ID, /?attachment_id=ID", "короткие ссылки", "301 по id из urls.csv"},
		{"/?s=…, /search/…", "поиск", "свой поиск"},
		{"/feed/, /feed/rss2/, /feed/atom/, /comments/feed/", "ленты", "/feed/ — новая лента, прочие 301"},
		{"/wp-content/uploads/YYYY/MM/file(-WxH).ext", "медиа и нарезки", "отдать файл или 301 на новый путь"},
		{"/wp-content/gallery/…", "NextGEN", "отдать файл, если найдётся в архиве"},
		{"/files/<path>, /?wpfb_dl=ID", "WP-Filebase", "раздел files"},
		{"/download/<file>, /download/vip/<file>", "drainhole (уже 404 на боевом)", "раздел files или 410"},
		{"/dl/ert/<file>", "ahm", "раздел files"},
		{"/wp-login.php, /wp-admin/, /xmlrpc.php, /wp-json/", "служебное", "404/410"},
		{"/sitemap.xml, /sitemap_index.xml, /robots.txt", "Yoast/Site Kit", "свои sitemap и robots"},
	}
	for _, p := range patterns {
		w("| `%s` | %s | %s |\n", p[0], p[1], p[2])
	}

	section := func(t, head string) {
		rs := byType[t]
		if len(rs) == 0 {
			return
		}
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Path < rs[j].Path })
		w("\n## %s (%d)\n\n| Адрес | id | seo title |\n|---|---|---|\n", head, len(rs))
		for _, r := range rs {
			w("| `%s` | %d | %s |\n", r.Path, r.ID, cell(r.Title))
		}
	}
	section("page", "Страницы")
	section("category", "Рубрики")
	section("tag", "Теги")
	section("post", "Статьи")
	section("download-wpfb", "WP-Filebase")
	section("download-drainhole", "drainhole")
	section("download-ahm", "ahm")
	w("\nВложения (`attachment`, `upload`) и ленты — только в [urls.csv](urls.csv).\n")
	return b.String()
}
