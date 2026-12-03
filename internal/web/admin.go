package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"tablero/internal/files"
	"tablero/internal/oauth"
	"tablero/internal/state"
	"tablero/internal/users"
)

// The web admin (/admin/): site users and the download archive in the browser, for the admins of
// the MCP endpoint. Sign-in is an admin login and password under the limits of /oauth/authorize
// (oauth.Admins) with a cookie session of its own; a visitor's session grants nothing here. The
// operations are those of the MCP tools (users.Service, files.Store) and go to the same audit log
// under the same tool names, client "web".

// AdminOptions configure the web admin.
type AdminOptions struct {
	Admins *oauth.Admins
	// DB keeps the audit log and the sessions.
	DB *state.DB
	// FileBytes limits an uploaded file.
	FileBytes int64
}

// uploadTime is how long an upload may take: the server's ReadTimeout is for ordinary requests.
const uploadTime = 15 * time.Minute

// adminFilters are the user list filters: value → label.
var adminFilters = [][2]string{
	{"", "все"}, {"active", "спецдоступ активен"}, {"expired", "спецдоступ закончился"},
	{"disabled", "отключены"}, {"unconfirmed", "не подтверждены"},
}

// adminNotices are the messages after a redirect, by the m parameter.
var adminNotices = map[string]string{
	"grant": "Доступ выдан.", "revoke": "Доступ отозван.", "disable": "Пользователь отключён, его сессии закрыты.",
	"enable": "Пользователь включён.", "resend": "Письмо подтверждения отправлено.", "deleted": "Пользователь удалён.",
	"uploaded": "Файл загружен.", "updated": "Описание сохранено.", "removed": "Файл удалён.",
	"renamed": "Файл переименован: прежний адрес отвечает 301.",
}

// movedPath is a former path of a file and the places of the content that still name it.
type movedPath struct {
	Path string
	Refs []string
}

type adminCtx struct {
	Admin   state.Admin
	Session state.Session
}

// adminUserRow is a user with the access state spelled out.
type adminUserRow struct {
	state.User
	Access string
}

// adminData is the data of the admin pages; each page fills its part.
type adminData struct {
	Guard  users.FormGuard
	Admin  string
	Notice string
	Err    string

	Login, Next string

	Q, F      string
	Filters   [][2]string
	Users     []adminUserRow
	User      adminUserRow
	Downloads []state.Download
	Tomorrow  string

	Files    []files.Entry
	File     files.Entry
	Moved    []movedPath
	Levels   []string
	MaxBytes int64
	Form     url.Values
}

func (s *Server) adminRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /admin/{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/users/", http.StatusSeeOther)
	})
	m.HandleFunc("GET /admin/login/{$}", s.adminLoginPage)
	m.HandleFunc("POST /admin/login/{$}", smallForm(s.adminLoginPost))
	m.HandleFunc("POST /admin/logout/{$}", smallForm(s.adminOnly(s.adminLogout)))
	m.HandleFunc("GET /admin/users/{$}", s.adminOnly(s.adminUsers))
	m.HandleFunc("GET /admin/users/{id}/{$}", s.adminOnly(s.adminUser))
	m.HandleFunc("POST /admin/users/{id}/{action}/{$}", smallForm(s.adminOnly(s.adminUserAction)))
	m.HandleFunc("GET /admin/files/{$}", s.adminOnly(s.adminFiles))
	m.HandleFunc("GET /admin/files/edit/{$}", s.adminOnly(s.adminFile))
	// The upload checks the session before it reads the body.
	m.HandleFunc("POST /admin/files/upload/{$}", s.adminOnly(s.adminUpload))
	m.HandleFunc("POST /admin/files/update/{$}", smallForm(s.adminOnly(s.adminFileUpdate)))
	m.HandleFunc("POST /admin/files/rename/{$}", smallForm(s.adminOnly(s.adminFileRename)))
	m.HandleFunc("POST /admin/files/delete/{$}", smallForm(s.adminOnly(s.adminFileDelete)))
}

func (s *Server) adminCookie() string {
	if strings.HasPrefix(s.publicURL, "https://") {
		return "__Host-adm"
	}
	return "adm"
}

func (s *Server) setAdminCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.adminCookie(), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(s.publicURL, "https://"), SameSite: http.SameSiteStrictMode})
}

func adminHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

// adminSession returns the admin of the request's cookie, if the session is active.
func (s *Server) adminSession(r *http.Request) (adminCtx, bool) {
	c, err := r.Cookie(s.adminCookie())
	if err != nil {
		return adminCtx{}, false
	}
	a, sess, err := s.admin.Admins.Web(r.Context(), c.Value)
	if err != nil {
		return adminCtx{}, false
	}
	return adminCtx{Admin: a, Session: sess}, true
}

// adminOnly runs h for a signed-in admin; anyone else goes to the sign-in page.
func (s *Server) adminOnly(h func(http.ResponseWriter, *http.Request, adminCtx)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		adminHeaders(w)
		a, ok := s.adminSession(r)
		if !ok {
			next := ""
			if r.Method == http.MethodGet {
				next = "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, "/admin/login/"+next, http.StatusSeeOther)
			return
		}
		h(w, r, a)
	}
}

func (s *Server) adminRender(w http.ResponseWriter, r *http.Request, status int, name, title, p string, a adminCtx, d adminData) {
	d.Guard = s.users.Guard(w, r)
	d.Admin = a.Admin.Login
	if d.Notice == "" {
		d.Notice = adminNotices[r.URL.Query().Get("m")]
	}
	s.render(w, r, status, name, page{Title: "admin · " + title, Path: "~/admin" + p, Section: "admin", NoIndex: true, Data: d})
}

// adminAudit records an operation of the web admin like the MCP tools do.
func (s *Server) adminAudit(r *http.Request, a adminCtx, tool, object string, err error) {
	s.admin.DB.Record(r.Context(), state.AuditEntry{Admin: a.Admin.Login, Client: oauth.WebClient, Tool: tool, Object: object}, err)
}

// adminNext keeps a redirect target only inside the admin.
func adminNext(next string) string {
	if n := localNext(next); strings.HasPrefix(n, "/admin/") {
		return n
	}
	return "/admin/users/"
}

// --- sign-in ---

func (s *Server) adminLoginPage(w http.ResponseWriter, r *http.Request) {
	adminHeaders(w)
	if _, ok := s.adminSession(r); ok {
		http.Redirect(w, r, adminNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	d := adminData{Next: r.URL.Query().Get("next")}
	if r.URL.Query().Get("m") == "out" {
		d.Notice = "Вы вышли."
	}
	s.adminRender(w, r, http.StatusOK, "admin-login", "login", "/login", adminCtx{}, d)
}

func (s *Server) adminLoginPost(w http.ResponseWriter, r *http.Request) {
	adminHeaders(w)
	d := adminData{Login: r.PostFormValue("login"), Next: r.PostFormValue("next")}
	if err := s.users.Check(r, 0); err != nil {
		d.Err = err.Error()
		s.adminRender(w, r, http.StatusBadRequest, "admin-login", "login", "/login", adminCtx{}, d)
		return
	}
	a, err := s.admin.Admins.Check(r.Context(), d.Login, r.PostFormValue("password"))
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, oauth.ErrTooMany) {
			status = http.StatusTooManyRequests
		}
		d.Err = err.Error()
		s.adminRender(w, r, status, "admin-login", "login", "/login", adminCtx{}, d)
		return
	}
	token, err := s.admin.Admins.StartWeb(r.Context(), a.Login)
	if err != nil {
		s.fail(w, "admin-login", err)
		return
	}
	s.setAdminCookie(w, token, int(oauth.WebSessionTTL.Seconds()))
	http.Redirect(w, r, adminNext(d.Next), http.StatusSeeOther)
}

func (s *Server) adminLogout(w http.ResponseWriter, r *http.Request, a adminCtx) {
	if err := s.users.Check(r, 0); err == nil {
		s.admin.DB.RevokeSession(r.Context(), a.Session.ID)
		s.setAdminCookie(w, "", -1)
	}
	http.Redirect(w, r, "/admin/login/?m=out", http.StatusSeeOther)
}

// --- users ---

func (s *Server) userRow(u state.User) adminUserRow {
	return adminUserRow{User: u, Access: u.AccessState(time.Now())}
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request, a adminCtx) {
	q := r.URL.Query()
	d := adminData{Q: strings.TrimSpace(q.Get("q")), F: q.Get("f"), Filters: adminFilters}
	f := state.UserFilter{Query: d.Q, Limit: 500}
	switch d.F {
	case "active", "expired":
		f.Access = d.F
	case "disabled", "unconfirmed":
		f.Status = d.F
	default:
		d.F = ""
	}
	us, err := s.users.Service().Users(r.Context(), f)
	if err != nil {
		s.fail(w, "admin-users", err)
		return
	}
	for _, u := range us {
		d.Users = append(d.Users, s.userRow(u))
	}
	s.adminRender(w, r, http.StatusOK, "admin-users", "users", "/users", a, d)
}

func (s *Server) adminUserPage(w http.ResponseWriter, r *http.Request, a adminCtx, status int, id int64, d adminData) {
	svc := s.users.Service()
	u, err := svc.Find(r.Context(), strconv.FormatInt(id, 10))
	if err != nil {
		s.notFound(w, r)
		return
	}
	dl, err := svc.Downloads(r.Context(), u.ID, "", 50)
	if err != nil {
		s.fail(w, "admin-user", err)
		return
	}
	d.User, d.Downloads = s.userRow(u), dl
	d.Tomorrow = time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	if !u.AccessUntil.IsZero() && u.AccessUntil.After(time.Now()) {
		d.Tomorrow = u.AccessUntil.Format(time.DateOnly)
	}
	s.adminRender(w, r, status, "admin-user", u.Email, "/users/"+strconv.FormatInt(u.ID, 10), a, d)
}

func (s *Server) adminUser(w http.ResponseWriter, r *http.Request, a adminCtx) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	s.adminUserPage(w, r, a, http.StatusOK, id, adminData{})
}

func (s *Server) adminUserAction(w http.ResponseWriter, r *http.Request, a adminCtx) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	if err := s.users.Check(r, 0); err != nil {
		s.adminUserPage(w, r, a, http.StatusBadRequest, id, adminData{Err: err.Error()})
		return
	}
	svc, ctx := s.users.Service(), r.Context()
	action := r.PathValue("action")
	object := strconv.FormatInt(id, 10)
	var tool string
	switch action {
	case "grant":
		until := r.PostFormValue("until")
		tool, object = "grant_access", object+" until "+until
		_, err = svc.GrantAccess(ctx, id, until)
	case "revoke":
		tool = "revoke_access"
		_, err = svc.RevokeAccess(ctx, id)
	case "disable", "enable":
		tool = action + "_user"
		_, err = svc.SetDisabled(ctx, id, action == "disable")
	case "resend":
		tool = "resend_confirmation"
		err = svc.ResendConfirmation(ctx, id)
	case "delete":
		tool = "delete_user"
		err = svc.Delete(ctx, id, r.PostFormValue("confirm"))
	default:
		s.notFound(w, r)
		return
	}
	s.adminAudit(r, a, tool, object, err)
	if err != nil {
		s.adminUserPage(w, r, a, http.StatusBadRequest, id, adminData{Err: err.Error()})
		return
	}
	if action == "delete" {
		http.Redirect(w, r, "/admin/users/?m=deleted", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/users/"+strconv.FormatInt(id, 10)+"/?m="+action, http.StatusSeeOther)
}

// --- files ---

func (s *Server) adminFilesPage(w http.ResponseWriter, r *http.Request, a adminCtx, status int, d adminData) {
	d.Files, d.Levels, d.MaxBytes = s.fileStore.List(), files.Levels, s.admin.FileBytes
	s.adminRender(w, r, status, "admin-files", "files", "/files", a, d)
}

func (s *Server) adminFiles(w http.ResponseWriter, r *http.Request, a adminCtx) {
	s.adminFilesPage(w, r, a, http.StatusOK, adminData{})
}

func (s *Server) adminFilePage(w http.ResponseWriter, r *http.Request, a adminCtx, status int, p string, d adminData) {
	e, ok := s.fileStore.Get(p)
	if !ok {
		s.notFound(w, r)
		return
	}
	dl, err := s.users.Service().Downloads(r.Context(), 0, e.Path, 50)
	if err != nil {
		s.fail(w, "admin-file", err)
		return
	}
	for _, old := range e.MovedFrom {
		d.Moved = append(d.Moved, movedPath{old, s.site().FileRefs(old)})
	}
	d.File, d.Downloads, d.Levels, d.MaxBytes = e, dl, files.Levels, s.admin.FileBytes
	s.adminRender(w, r, status, "admin-file", e.Path, "/files", a, d)
}

func (s *Server) adminFile(w http.ResponseWriter, r *http.Request, a adminCtx) {
	s.adminFilePage(w, r, a, http.StatusOK, r.URL.Query().Get("p"), adminData{})
}

// maxField bounds a text field of the upload form.
const maxField = 4 << 10

// adminUpload adds a file or replaces the content of one (overwrite=1). The form is read as a
// stream: the text fields (the CSRF ones first) before the file, which goes straight to the
// archive's temporary file.
func (s *Server) adminUpload(w http.ResponseWriter, r *http.Request, a adminCtx) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		http.Error(w, "unsupported form", http.StatusUnsupportedMediaType)
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(uploadTime))
	rc.SetWriteDeadline(time.Now().Add(uploadTime + time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, s.admin.FileBytes+1<<20)

	fail := func(status int, form url.Values, msg string) {
		d := adminData{Err: msg, Form: form}
		if form.Get("overwrite") == "1" {
			s.adminFilePage(w, r, a, status, form.Get("path"), d)
			return
		}
		s.adminFilesPage(w, r, a, status, d)
	}
	mr, err := r.MultipartReader()
	if err != nil {
		fail(http.StatusBadRequest, url.Values{}, "форма не прочитана: "+err.Error())
		return
	}
	form := url.Values{}
	var file io.Reader
	var name string
	for file == nil {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(bodyStatus(err), form, "форма не прочитана: "+err.Error())
			return
		}
		if part.FormName() == "file" {
			file, name = part, part.FileName()
			break
		}
		b, err := io.ReadAll(io.LimitReader(part, maxField+1))
		if err != nil || len(b) > maxField || len(form) > 20 {
			fail(http.StatusBadRequest, form, "форма не прочитана")
			return
		}
		form.Add(part.FormName(), string(b))
	}
	r.Form, r.PostForm = form, form
	if err := s.users.Check(r, 0); err != nil {
		fail(http.StatusBadRequest, form, err.Error())
		return
	}
	if file == nil || name == "" {
		fail(http.StatusBadRequest, form, "выберите файл")
		return
	}
	p := strings.TrimSpace(form.Get("path"))
	if p == "" {
		p = name
		form.Set("path", p)
	}
	e, err := s.fileStore.Upload(p, file, s.admin.FileBytes, form.Get("overwrite") == "1", files.Today(time.Now()), func(e *files.Entry) {
		for _, f := range []struct {
			dst *string
			key string
		}{{&e.Title, "title"}, {&e.Group, "group"}, {&e.Version, "version"}, {&e.Description, "description"}, {&e.Access, "access"}} {
			if v := strings.TrimSpace(form.Get(f.key)); v != "" {
				*f.dst = v
			}
		}
		if e.Title == "" {
			e.Title = path.Base(e.Path)
		}
	})
	s.adminAudit(r, a, "add_file", p, err)
	if err != nil {
		var mb *http.MaxBytesError
		status := http.StatusBadRequest
		if errors.Is(err, files.ErrTooLarge) || errors.As(err, &mb) {
			status = http.StatusRequestEntityTooLarge
		}
		fail(status, form, err.Error())
		return
	}
	http.Redirect(w, r, "/admin/files/edit/?p="+url.QueryEscape(e.Path)+"&m=uploaded", http.StatusSeeOther)
}

func bodyStatus(err error) int {
	var mb *http.MaxBytesError
	if errors.As(err, &mb) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func (s *Server) adminFileUpdate(w http.ResponseWriter, r *http.Request, a adminCtx) {
	p := r.PostFormValue("path")
	if err := s.users.Check(r, 0); err != nil {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error()})
		return
	}
	_, err := s.fileStore.Update(p, func(e *files.Entry) {
		e.Title = strings.TrimSpace(r.PostFormValue("title"))
		e.Group = strings.TrimSpace(r.PostFormValue("group"))
		e.Version = strings.TrimSpace(r.PostFormValue("version"))
		e.Description = strings.TrimSpace(r.PostFormValue("description"))
		e.Access = r.PostFormValue("access")
	})
	s.adminAudit(r, a, "update_file", p, err)
	if err != nil {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error()})
		return
	}
	http.Redirect(w, r, "/admin/files/edit/?p="+url.QueryEscape(p)+"&m=updated", http.StatusSeeOther)
}

func (s *Server) adminFileRename(w http.ResponseWriter, r *http.Request, a adminCtx) {
	p, to := r.PostFormValue("path"), strings.TrimSpace(r.PostFormValue("to"))
	if err := s.users.Check(r, 0); err != nil {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error()})
		return
	}
	_, err := s.fileStore.Rename(p, to)
	if err == nil {
		if derr := s.users.Service().RenameDownloads(r.Context(), p, to); derr != nil {
			err = fmt.Errorf("переименован, но журнал скачиваний остался под прежним путём: %w", derr)
		}
	}
	s.adminAudit(r, a, "rename_file", p+" → "+to, err)
	if err != nil {
		if _, ok := s.fileStore.Get(to); ok {
			p = to
		}
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error(), Form: url.Values{"to": {to}}})
		return
	}
	http.Redirect(w, r, "/admin/files/edit/?p="+url.QueryEscape(to)+"&m=renamed", http.StatusSeeOther)
}

func (s *Server) adminFileDelete(w http.ResponseWriter, r *http.Request, a adminCtx) {
	p := r.PostFormValue("path")
	if err := s.users.Check(r, 0); err != nil {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error()})
		return
	}
	if r.PostFormValue("sure") != "1" {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: "отметьте «да, удалить файл»"})
		return
	}
	err := s.fileStore.Delete(p)
	s.adminAudit(r, a, "delete_file", p, err)
	if err != nil {
		s.adminFilePage(w, r, a, http.StatusBadRequest, p, adminData{Err: err.Error()})
		return
	}
	http.Redirect(w, r, "/admin/files/?m=removed", http.StatusSeeOther)
}
