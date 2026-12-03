package web

import (
	"mime"
	"net/http"
	"net/url"
	"path"
	"time"

	"tablero/internal/files"
	"tablero/internal/state"
	"tablero/internal/users"
)

// fileRow is an archive file as a listing shows it to the current visitor.
type fileRow struct {
	files.Entry
	// Can: the visitor may download it; otherwise Need says what is missing: "login" or "access".
	Can  bool
	Need string
}

// viewer is the signed-in visitor of the request, nil for anonymous ones.
func viewer(r *http.Request) *state.User {
	if c, ok := users.FromContext(r.Context()); ok {
		return &c.User
	}
	return nil
}

func (s *Server) fileRow(r *http.Request, e files.Entry) fileRow {
	u := viewer(r)
	row := fileRow{Entry: e, Can: files.Allowed(e.Access, u, time.Now())}
	switch {
	case row.Can:
	case u == nil:
		row.Need = "login"
	default:
		row.Need = "access"
	}
	return row
}

// fileGroup is a group of fileRows.
type fileGroup struct {
	Name  string
	Files []fileRow
}

func (s *Server) fileGroups(r *http.Request) []fileGroup {
	if s.fileStore == nil {
		return nil
	}
	var out []fileGroup
	for _, g := range s.fileStore.Groups() {
		fg := fileGroup{Name: g.Name}
		for _, e := range g.Files {
			fg.Files = append(fg.Files, s.fileRow(r, e))
		}
		out = append(out, fg)
	}
	return out
}

// projectFiles are the archive files listed in a project's front matter, in that order; paths
// missing from the archive are left out.
func (s *Server) projectFiles(r *http.Request, paths []string) []fileRow {
	if s.fileStore == nil {
		return nil
	}
	var out []fileRow
	for _, p := range paths {
		if e, ok := s.fileEntry(p); ok {
			out = append(out, s.fileRow(r, e))
		}
	}
	return out
}

// fileEntry is the archive file of path p, also by a former path of a renamed file.
func (s *Server) fileEntry(p string) (files.Entry, bool) {
	if e, ok := s.fileStore.Get(p); ok {
		return e, true
	}
	return s.fileStore.Resolve(p)
}

func (s *Server) fileCount() int {
	if s.fileStore == nil {
		return 0
	}
	return len(s.fileStore.List())
}

func (s *Server) filesPage(w http.ResponseWriter, r *http.Request) {
	groups := s.fileGroups(r)
	s.render(w, r, http.StatusOK, "files", page{Title: "files", Description: "Файлы для загрузки: конфигурация «Простой учет» и обработки 1С.",
		Section: "files", Path: "~/files", Data: map[string]any{"Groups": groups, "Total": s.fileCount(), "Accounts": s.users != nil}})
}

// download serves /files/<path>: an archive file by its access level, a former path of a renamed
// file with 301 to the current one, the old site's addresses of removed files with 410, anything
// else 404. A file the visitor may not take gets a page that
// says what is needed (sign-in or the special access), not a 404.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	if s.fileStore != nil {
		if e, ok := s.fileStore.Get(p); ok {
			s.serveFile(w, r, e)
			return
		}
		if e, ok := s.fileStore.Resolve(p); ok {
			http.Redirect(w, r, e.Href(), http.StatusMovedPermanently)
			return
		}
	}
	if t, ok := s.resolve("/files/" + p); ok {
		s.serveTarget(w, r, t, false)
		return
	}
	s.notFound(w, r)
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, e files.Entry) {
	row := s.fileRow(r, e)
	if !row.Can {
		s.needAccess(w, r, row)
		return
	}
	f, err := s.fileStore.Open(e)
	if err != nil {
		s.fail(w, "download", err)
		return
	}
	defer f.Close()
	if e.Access == files.Public {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
		if u := viewer(r); u != nil && r.Method == http.MethodGet && r.Header.Get("Range") == "" && s.users != nil {
			if err := s.users.Service().LogDownload(r.Context(), u.ID, e.Path); err != nil && s.onError != nil {
				s.onError("downloads", err.Error())
			}
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(e.Path)}))
	w.Header().Set("X-Robots-Tag", "noindex")
	http.ServeContent(w, r, "", e.Day(), f)
}

// needAccess is the page instead of a protected file: 401 with sign-in links for anonymous
// visitors, 403 for a signed-in visitor without the special access.
func (s *Server) needAccess(w http.ResponseWriter, r *http.Request, row fileRow) {
	w.Header().Set("Cache-Control", "private, no-store")
	next := url.QueryEscape(row.Href())
	d := noticeData{Cmd: "wget " + row.Href()}
	status := http.StatusForbidden
	switch {
	case row.Need == "login" && s.users != nil:
		status = http.StatusUnauthorized
		d.Err = "нужен вход: файл «" + row.Title + "» доступен зарегистрированным пользователям"
		if row.Access == files.Simple {
			d.Err = "нужен вход: файл «" + row.Title + "» доступен пользователям со специальным доступом"
		}
		d.Text = []string{"Войдите или зарегистрируйтесь — регистрация бесплатная, нужен только email."}
		d.Back, d.BackText = "/login/?m=need&next="+next, "login"
		d.Extra, d.ExtraText = "/register/", "регистрация"
	case row.Need == "access":
		d.Err = "нужен специальный доступ: файл «" + row.Title + "» — полная версия «Простого учета»"
		d.Text = []string{"Доступ выдаёт администратор на срок, онлайн-оплаты на сайте нет. Напишите: support собачка programmer.com.ua.",
			"Демо-версия доступна всем зарегистрированным — на странице /files/."}
		d.Back, d.BackText = "/files/", "cd /files/"
	default:
		d.Err = "файл недоступен"
		d.Back, d.BackText = "/files/", "cd /files/"
	}
	s.render(w, r, status, "notice", page{Title: row.Title, Path: "~/files", NoIndex: true, Data: d})
}
