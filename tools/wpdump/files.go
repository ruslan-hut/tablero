package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// dlFile is a file from the WP-Filebase / drainhole / ahm catalogs and what is known about it.
type dlFile struct {
	Source      string `json:"source"`
	ID          int    `json:"id"`
	File        string `json:"file"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Version     string `json:"version,omitempty"`
	Roles       string `json:"roles,omitempty"`
	Hits        int    `json:"hits"`
	SizeDB      int64  `json:"size_db,omitempty"`
	MD5DB       string `json:"md5_db,omitempty"`
	OldURL      string `json:"old_url"`
	AltURL      string `json:"alt_url,omitempty"`

	HTTPStatus  int    `json:"http_status"`
	Location    string `json:"location,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Length      int64  `json:"content_length,omitempty"`
	Access      string `json:"access"`
	CheckedAt   string `json:"checked_at"`

	ArchivePath  string `json:"archive_path"`
	DownloadPath string `json:"download_path"`
	Have         string `json:"have"`
	Size         int64  `json:"size,omitempty"`
	MD5Archive   string `json:"md5_archive,omitempty"`
	MD5Download  string `json:"md5_download,omitempty"`
	MD5Check     string `json:"md5_check"`
}

func (f *dlFile) key() string { return fmt.Sprintf("%s:%d", f.Source, f.ID) }

var noRedirect = &http.Client{
	Timeout:       time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Root of the old hosting: drainhole directories lived outside the site root.
const oldHostRoot = "/var/www/leo/data/www/"

// siteRoot is the unpacked archive of the site root (only wp-content/uploads, wp-content/gallery, dl).
const siteRoot = "dump/backup/site"

func loadCatalog(c *config) ([]*dlFile, error) {
	var (
		wpfb   []map[string]any
		dhf    []map[string]any
		holes  []map[string]any
		ahm    []map[string]any
		result []*dlFile
	)
	for name, dst := range map[string]*[]map[string]any{
		"wpfb_files.json": &wpfb, "drainhole_files.json": &dhf, "drainhole_holes.json": &holes, "ahm_files.json": &ahm,
	} {
		if err := readJSON(c.path("dump", "sql", name), dst); err != nil {
			return nil, err
		}
	}

	for _, r := range wpfb {
		p := str(r["file_path"])
		result = append(result, &dlFile{
			Source: "wpfb", ID: num(r["file_id"]), File: p, Name: str(r["file_display_name"]),
			Category: str(r["file_category_name"]), Description: str(r["file_description"]), Version: str(r["file_version"]),
			Roles: str(r["file_user_roles"]), Hits: num(r["file_hits"]), SizeDB: int64(num(r["file_size"])), MD5DB: str(r["file_hash"]),
			OldURL:       liveBase + "/files/" + escapePath(p),
			AltURL:       fmt.Sprintf("%s/?wpfb_dl=%d", liveBase, num(r["file_id"])),
			ArchivePath:  filepath.Join(siteRoot, "wp-content", "uploads", "filebase", p),
			DownloadPath: filepath.Join("dump", "files", "wpfb", p),
		})
	}

	holeByID := map[int]map[string]any{}
	for _, h := range holes {
		holeByID[num(h["id"])] = h
	}
	for _, r := range dhf {
		h := holeByID[num(r["hole_id"])]
		dir := strings.TrimPrefix(str(h["directory"]), oldHostRoot)
		file := str(r["file"])
		name := str(r["name"])
		if name == "" {
			name = file
		}
		result = append(result, &dlFile{
			Source: "drainhole", ID: num(r["id"]), File: file, Name: name,
			Category: fmt.Sprintf("%s (%s)", str(h["url"]), str(h["role"])), Description: str(r["description"]),
			Version: str(r["version"]), Roles: str(h["role"]), Hits: num(r["hits"]),
			OldURL:       liveBase + str(h["url"]) + "/" + escapePath(file),
			ArchivePath:  filepath.Join("dump", "backup", dir, file),
			DownloadPath: filepath.Join("dump", "files", "drainhole", dir, file),
		})
	}

	for _, r := range ahm {
		p := str(r["file"])
		rel := strings.TrimLeft(strings.TrimPrefix(p, oldHostRoot+"programmer.com.ua"), "/")
		result = append(result, &dlFile{
			Source: "ahm", ID: num(r["id"]), File: rel, Name: str(r["title"]), Category: "ahm (" + str(r["access"]) + ")",
			Description: str(r["description"]), Roles: str(r["access"]), Hits: num(r["download_count"]),
			OldURL:       liveBase + "/" + escapePath(rel),
			ArchivePath:  filepath.Join(siteRoot, rel),
			DownloadPath: filepath.Join("dump", "files", "ahm", rel),
		})
	}
	return result, nil
}

func syncFiles(c *config) error {
	files, err := loadCatalog(c)
	if err != nil {
		return err
	}
	prev := map[string]*dlFile{}
	var old []*dlFile
	if err := readJSON(c.path("dump", "json", "files_check.json"), &old); err == nil {
		for _, f := range old {
			prev[f.key()] = f
		}
	}

	for _, f := range files {
		if p, ok := prev[f.key()]; ok && p.HTTPStatus != 0 {
			f.HTTPStatus, f.Location, f.ContentType, f.Length, f.Access, f.CheckedAt =
				p.HTTPStatus, p.Location, p.ContentType, p.Length, p.Access, p.CheckedAt
		} else {
			if err := headCheck(f); err != nil {
				return err
			}
			time.Sleep(time.Duration(c.pause) * time.Millisecond)
		}

		arch, dl := c.path(f.ArchivePath), c.path(f.DownloadPath)
		if fileExists(arch) {
			f.MD5Archive, f.Size, _ = md5File(arch)
		}
		if f.Access == "публично" && f.MD5Archive == "" && !fileExists(dl) {
			if _, err := download(f.OldURL, dl); err != nil {
				log.Printf("files: %s: %v", f.OldURL, err)
			}
			time.Sleep(time.Duration(c.pause) * time.Millisecond)
		}
		if fileExists(dl) {
			var n int64
			f.MD5Download, n, _ = md5File(dl)
			if f.Size == 0 {
				f.Size = n
			}
		}
		f.Have, f.MD5Check = haveAndCheck(f)
	}

	if err := writeJSON(c.path("dump", "json", "files_check.json"), files); err != nil {
		return err
	}
	log.Printf("files: %d записей", len(files))
	return writeFilesMD(c, files)
}

func headCheck(f *dlFile) error {
	req, err := newRequest(http.MethodHead, f.OldURL)
	if err != nil {
		return err
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		var ue interface{ Timeout() bool }
		if errors.As(err, &ue) {
			f.Access = "таймаут"
			return nil
		}
		return err
	}
	resp.Body.Close()
	f.HTTPStatus = resp.StatusCode
	f.Location = resp.Header.Get("Location")
	f.ContentType = resp.Header.Get("Content-Type")
	f.Length = resp.ContentLength
	f.CheckedAt = time.Now().UTC().Format(time.RFC3339)

	switch {
	case resp.StatusCode == http.StatusOK && !strings.HasPrefix(f.ContentType, "text/html"):
		f.Access = "публично"
	case resp.StatusCode == http.StatusOK:
		f.Access = "HTML вместо файла"
	case resp.StatusCode >= 300 && resp.StatusCode < 400 &&
		(strings.Contains(f.Location, "download-err") || strings.Contains(f.Location, "error-vip") || strings.Contains(f.Location, "wp-login")):
		f.Access = "нужна регистрация"
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		f.Access = "редирект"
	case resp.StatusCode == http.StatusNotFound:
		f.Access = "404"
	default:
		f.Access = resp.Status
	}
	return nil
}

func haveAndCheck(f *dlFile) (string, string) {
	have := "нет"
	switch {
	case f.MD5Archive != "" && f.MD5Download != "":
		have = "архив + скачан"
	case f.MD5Archive != "":
		have = "архив"
	case f.MD5Download != "":
		have = "скачан"
	}
	local := f.MD5Archive
	if local == "" {
		local = f.MD5Download
	}
	switch {
	case local == "":
		return have, "—"
	case f.MD5Archive != "" && f.MD5Download != "" && f.MD5Archive != f.MD5Download:
		return have, "архив ≠ скачанный"
	case f.MD5DB != "" && local != f.MD5DB:
		return have, "≠ БД"
	case f.MD5DB != "":
		return have, "= БД"
	case f.MD5Archive != "" && f.MD5Download != "":
		return have, "архив = скачанный"
	default:
		return have, "нет эталона"
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		var n int
		fmt.Sscan(x, &n)
		return n
	}
	return 0
}

func writeFilesMD(c *config, files []*dlFile) error {
	var b strings.Builder
	counts := map[string]map[string]int{}
	haveN := map[string]map[string]int{}
	for _, f := range files {
		if counts[f.Source] == nil {
			counts[f.Source], haveN[f.Source] = map[string]int{}, map[string]int{}
		}
		counts[f.Source][f.Access]++
		haveN[f.Source][f.Have]++
	}

	b.WriteString("# Файлы для скачивания\n\n")
	b.WriteString("Сгенерировано `go run ./tools/wpdump files` из `dump/sql/{wpfb_files,wpfb_cats,drainhole_files,drainhole_holes,ahm_files}.json`.\n")
	b.WriteString("Доступность — HEAD без перехода по редиректам; закрытое регистрацией не обходилось, скачивалось только публичное.\n")
	b.WriteString("Файлы берутся из архива корня сайта `dump/backup/site/` и каталогов drainhole `dump/backup/files{,_vip}/` (если положены): повторный запуск\n")
	b.WriteString("сверяет md5 с БД и со скачанным и дополняет эту таблицу; заново ничего не скачивается (`dump/json/files_check.json` — кэш проверок).\n\n")

	b.WriteString("## Итог\n\n| Каталог | Файлов | Доступ | Есть файл |\n|---|---|---|---|\n")
	for _, src := range []string{"wpfb", "drainhole", "ahm"} {
		n := 0
		for _, v := range counts[src] {
			n += v
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", src, n, joinCounts(counts[src]), joinCounts(haveN[src]))
	}

	b.WriteString("\n## Где лежали файлы\n\n| Каталог | Путь на старом хостинге | Ожидается локально |\n|---|---|---|\n")
	b.WriteString("| WP-Filebase | `wp-content/uploads/filebase/<file_path>` | `dump/backup/site/wp-content/uploads/filebase/` |\n")
	b.WriteString("| drainhole `/download` | `/var/www/leo/data/www/files/` (вне wp-content) | `dump/backup/files/` |\n")
	b.WriteString("| drainhole `/download/vip` | `/var/www/leo/data/www/files_vip/` | `dump/backup/files_vip/` |\n")
	b.WriteString("| drainhole `/download/simple` | `/var/www/leo/data/www/files/simple/` | `dump/backup/files/simple/` |\n")
	b.WriteString("| ahm | `/var/www/leo/data/www/programmer.com.ua/dl/` (корень сайта) | `dump/backup/site/dl/` |\n")

	sections := []struct{ src, title, urls string }{
		{"wpfb", "WP-Filebase", "Старый адрес — `/files/<file_path>` (download_base = files), он же `/?wpfb_dl=<id>`. md5 и размер из `wp_wpfb_files`."},
		{"drainhole", "drainhole", "Старый адрес — `<hole url>/<file>`, шорткод `[drain file N url]`. Плагин на боевом сайте не активен — адреса отдают 404. Размера и md5 в БД нет."},
		{"ahm", "ahm (WP Download Manager, старый)", "Прямой путь в корне сайта."},
	}
	for _, s := range sections {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n\n", s.title, s.urls)
		b.WriteString("| id | Файл | Название | Категория | Версия | Описание | Размер | md5 (БД) | Старый URL | HTTP | Доступ | Есть файл | md5 |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, f := range files {
			if f.Source != s.src {
				continue
			}
			size := f.SizeDB
			if size == 0 {
				size = f.Size
			}
			if size == 0 && f.Length > 0 {
				size = f.Length
			}
			md5db := f.MD5DB
			if md5db == "" {
				md5db = "—"
			} else {
				md5db = "`" + md5db + "`"
			}
			fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				f.ID, f.File, cell(f.Name), cell(f.Category), cell(f.Version), cell(shorten(stripTags(f.Description), 140)),
				humanSize(size), md5db, f.OldURL, statusCell(f), f.Access, f.Have, f.MD5Check)
		}
	}
	return os.WriteFile(c.path("docs", "files.md"), []byte(b.String()), 0o644)
}

func statusCell(f *dlFile) string {
	if f.Location != "" {
		return fmt.Sprintf("%d → %s", f.HTTPStatus, strings.TrimPrefix(strings.TrimPrefix(f.Location, "http://programmer.com.ua"), liveBase))
	}
	return fmt.Sprint(f.HTTPStatus)
}

func humanSize(n int64) string {
	switch {
	case n <= 0:
		return "—"
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
}
