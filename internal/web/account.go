package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tablero/internal/state"
	"tablero/internal/users"
)

// Minimal fill times of the anonymous forms: a bot posts at once, a person types.
const (
	fillRegister = 3 * time.Second
	fillLogin    = time.Second
	fillReset    = 2 * time.Second
)

// authData is the data of the account pages.
type authData struct {
	Guard  users.FormGuard
	Notice string
	Err    string
	Email  string
	Next   string
	Token  string
}

// noticeData is a page of a few paragraphs after an action.
type noticeData struct {
	Cmd      string
	Text     []string
	Notice   string
	Err      string
	Back     string
	BackText string
	// Extra is a second link next to Back.
	Extra     string
	ExtraText string
}

func (s *Server) authRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /login/{$}", s.loginPage)
	m.HandleFunc("POST /login/{$}", smallForm(s.loginPost))
	m.HandleFunc("POST /logout/{$}", smallForm(s.logoutPost))
	m.HandleFunc("GET /register/{$}", s.registerPage)
	m.HandleFunc("POST /register/{$}", smallForm(s.registerPost))
	m.HandleFunc("GET /confirm/{$}", s.confirmPage)
	m.HandleFunc("POST /confirm/{$}", smallForm(s.confirmPost))
	m.HandleFunc("GET /reset/{$}", s.resetPage)
	m.HandleFunc("POST /reset/{$}", smallForm(s.resetPost))
	m.HandleFunc("GET /account/{$}", s.accountPage)
	m.HandleFunc("POST /account/password/{$}", smallForm(s.passwordPost))
	m.HandleFunc("POST /account/delete/{$}", smallForm(s.deletePost))
}

// maxForm is the largest account form body; the forms have a few short fields.
const maxForm = 8 << 10

// smallForm accepts only a small urlencoded body, before any handler parses it.
func smallForm(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
			http.Error(w, "unsupported form", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "form too large", http.StatusRequestEntityTooLarge)
			return
		}
		h(w, r)
	}
}

func (s *Server) authPage(w http.ResponseWriter, r *http.Request, status int, name, title string, d authData) {
	// The page sets the CSRF cookie and carries its token: never from a shared cache.
	w.Header().Set("Cache-Control", "no-store")
	d.Guard = s.users.Guard(w, r)
	s.render(w, r, status, name, page{Title: title, Path: "~/" + name, NoIndex: true, Data: d})
}

func (s *Server) notice(w http.ResponseWriter, r *http.Request, status int, title string, d noticeData) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, status, "notice", page{Title: title, Path: "~", NoIndex: true, Data: d})
}

// localNext keeps a redirect target only if it is a path of this site.
func localNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, `/\`) {
		return ""
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return ""
	}
	return next
}

func (s *Server) signedIn(r *http.Request) (users.Current, bool) {
	return users.FromContext(r.Context())
}

// formError maps a form check failure: spam gets a neutral page, an expired form is redrawn.
func formStatus(err error) int {
	if errors.Is(err, users.ErrSpam) {
		return http.StatusOK
	}
	return http.StatusBadRequest
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	next := localNext(r.URL.Query().Get("next"))
	if _, ok := s.signedIn(r); ok {
		http.Redirect(w, r, cmpOr(next, "/account/"), http.StatusSeeOther)
		return
	}
	d := authData{Next: next}
	switch r.URL.Query().Get("m") {
	case "need":
		d.Notice = "Чтобы скачать файл, войдите или зарегистрируйтесь."
	case "deleted":
		d.Notice = "Учётная запись удалена."
	case "out":
		d.Notice = "Вы вышли."
	}
	s.authPage(w, r, http.StatusOK, "login", "login", d)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	d := authData{Email: r.PostFormValue("email"), Next: localNext(r.PostFormValue("next"))}
	if err := s.users.Check(r, fillLogin); err != nil {
		d.Err = err.Error()
		s.authPage(w, r, formStatus(err), "login", "login", d)
		return
	}
	u, err := s.users.Service().Login(r.Context(), d.Email, r.PostFormValue("password"), s.users.Client(r))
	if err != nil {
		d.Err = s.userError(err)
		status := http.StatusUnauthorized
		if errors.Is(err, users.ErrTooMany) {
			status = http.StatusTooManyRequests
		}
		s.authPage(w, r, status, "login", "login", d)
		return
	}
	if err := s.users.SignIn(w, r, u); err != nil {
		s.fail(w, "login", err)
		return
	}
	http.Redirect(w, r, cmpOr(d.Next, "/account/"), http.StatusSeeOther)
}

// userError is the text for the visitor: known errors as is, anything else generic (and logged).
func (s *Server) userError(err error) string {
	for _, known := range []error{users.ErrBadCredentials, users.ErrUnconfirmed, users.ErrTooMany, users.ErrBadEmail,
		users.ErrBadLink, users.ErrWeakPassword, users.ErrForm, users.ErrSpam, users.ErrWrongPassword} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if s.onError != nil {
		s.onError("users", err.Error())
	}
	return "что-то пошло не так, попробуйте позже"
}

func (s *Server) logoutPost(w http.ResponseWriter, r *http.Request) {
	if err := s.users.Check(r, 0); err != nil {
		http.Redirect(w, r, "/account/", http.StatusSeeOther)
		return
	}
	s.users.SignOut(w, r)
	http.Redirect(w, r, "/login/?m=out", http.StatusSeeOther)
}

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.signedIn(r); ok {
		http.Redirect(w, r, "/account/", http.StatusSeeOther)
		return
	}
	s.authPage(w, r, http.StatusOK, "register", "регистрация", authData{})
}

var sentText = []string{
	"Если адрес верный, на него придёт письмо со ссылкой. Ссылка срабатывает один раз.",
	"Письма нет несколько минут — проверьте папку «Спам».",
}

func (s *Server) registerPost(w http.ResponseWriter, r *http.Request) {
	d := authData{Email: r.PostFormValue("email")}
	if err := s.users.Check(r, fillRegister); err != nil {
		if errors.Is(err, users.ErrSpam) {
			s.notice(w, r, http.StatusOK, "регистрация", noticeData{Cmd: "useradd", Text: sentText})
			return
		}
		d.Err = err.Error()
		s.authPage(w, r, http.StatusBadRequest, "register", "регистрация", d)
		return
	}
	err := s.users.Service().Register(r.Context(), d.Email, r.PostFormValue("password"), s.users.Client(r))
	if err != nil {
		d.Err = s.userError(err)
		status := http.StatusBadRequest
		if errors.Is(err, users.ErrTooMany) {
			status = http.StatusTooManyRequests
		}
		s.authPage(w, r, status, "register", "регистрация", d)
		return
	}
	s.notice(w, r, http.StatusOK, "регистрация", noticeData{Cmd: "useradd", Text: sentText, Back: "/login/", BackText: "login"})
}

// confirmPage shows a button instead of confirming on GET: mail scanners open links in letters
// and would spend the one-time link.
func (s *Server) confirmPage(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	if t == "" {
		s.notFound(w, r)
		return
	}
	s.authPage(w, r, http.StatusOK, "confirm", "подтверждение", authData{Token: t})
}

func (s *Server) confirmPost(w http.ResponseWriter, r *http.Request) {
	t := r.PostFormValue("t")
	if err := s.users.Check(r, 0); err != nil {
		s.authPage(w, r, http.StatusBadRequest, "confirm", "подтверждение", authData{Token: t, Err: err.Error()})
		return
	}
	u, err := s.users.Service().Confirm(r.Context(), t)
	if err != nil {
		s.notice(w, r, http.StatusBadRequest, "подтверждение", noticeData{Cmd: "confirm", Err: s.userError(err),
			Text: []string{"Войдите — если email ещё не подтверждён, придёт новая ссылка."}, Back: "/login/", BackText: "login"})
		return
	}
	if err := s.users.SignIn(w, r, u); err != nil {
		s.fail(w, "confirm", err)
		return
	}
	http.Redirect(w, r, "/account/?m=confirmed", http.StatusSeeOther)
}

func (s *Server) resetPage(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	if t != "" && !s.users.Service().CheckReset(r.Context(), t) {
		s.notice(w, r, http.StatusBadRequest, "сброс пароля", noticeData{Cmd: "passwd", Err: users.ErrBadLink.Error(),
			Back: "/reset/", BackText: "запросить новую ссылку"})
		return
	}
	s.authPage(w, r, http.StatusOK, "reset", "сброс пароля", authData{Token: t})
}

func (s *Server) resetPost(w http.ResponseWriter, r *http.Request) {
	t := r.PostFormValue("t")
	d := authData{Token: t, Email: r.PostFormValue("email")}
	min := fillReset
	if t != "" {
		min = 0
	}
	if err := s.users.Check(r, min); err != nil {
		if errors.Is(err, users.ErrSpam) {
			s.notice(w, r, http.StatusOK, "сброс пароля", noticeData{Cmd: "passwd", Text: sentText})
			return
		}
		d.Err = err.Error()
		s.authPage(w, r, http.StatusBadRequest, "reset", "сброс пароля", d)
		return
	}
	svc := s.users.Service()
	if t == "" {
		if err := svc.RequestReset(r.Context(), d.Email, s.users.Client(r)); err != nil {
			d.Err = s.userError(err)
			s.authPage(w, r, http.StatusBadRequest, "reset", "сброс пароля", d)
			return
		}
		s.notice(w, r, http.StatusOK, "сброс пароля", noticeData{Cmd: "passwd", Text: sentText, Back: "/login/", BackText: "login"})
		return
	}
	u, err := svc.Reset(r.Context(), t, r.PostFormValue("password"), s.users.Client(r))
	if err != nil {
		if errors.Is(err, users.ErrWeakPassword) {
			d.Err = err.Error()
			s.authPage(w, r, http.StatusBadRequest, "reset", "сброс пароля", d)
			return
		}
		s.notice(w, r, http.StatusBadRequest, "сброс пароля", noticeData{Cmd: "passwd", Err: s.userError(err), Back: "/reset/", BackText: "запросить новую ссылку"})
		return
	}
	if err := s.users.SignIn(w, r, u); err != nil {
		s.fail(w, "reset", err)
		return
	}
	http.Redirect(w, r, "/account/?m=reset", http.StatusSeeOther)
}

// accountData is the data of /account/.
type accountData struct {
	Guard  users.FormGuard
	User   state.User
	Access bool
	Notice string
	Err    string
}

func (s *Server) account(w http.ResponseWriter, r *http.Request, status int, d accountData) {
	c, _ := s.signedIn(r)
	d.User = c.User
	d.Access = c.User.HasAccess(time.Now())
	d.Guard = s.users.Guard(w, r)
	s.render(w, r, status, "account", page{Title: "~" + c.User.Name(), Path: "~/account", NoIndex: true, Data: d})
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.signedIn(r); !ok {
		http.Redirect(w, r, "/login/?next=/account/", http.StatusSeeOther)
		return
	}
	var d accountData
	switch r.URL.Query().Get("m") {
	case "confirmed":
		d.Notice = "Email подтверждён."
	case "reset":
		d.Notice = "Пароль изменён."
	case "password":
		d.Notice = "Пароль изменён, другие входы закрыты."
	}
	s.account(w, r, http.StatusOK, d)
}

func (s *Server) passwordPost(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.signedIn(r); !ok {
		http.Redirect(w, r, "/login/?next=/account/", http.StatusSeeOther)
		return
	}
	if err := s.users.Check(r, 0); err != nil {
		s.account(w, r, http.StatusBadRequest, accountData{Err: err.Error()})
		return
	}
	if err := s.users.ChangePassword(r, r.PostFormValue("old"), r.PostFormValue("password")); err != nil {
		s.account(w, r, http.StatusBadRequest, accountData{Err: s.userError(err)})
		return
	}
	http.Redirect(w, r, "/account/?m=password", http.StatusSeeOther)
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request) {
	c, ok := s.signedIn(r)
	if !ok {
		http.Redirect(w, r, "/login/?next=/account/", http.StatusSeeOther)
		return
	}
	if err := s.users.Check(r, 0); err != nil {
		s.account(w, r, http.StatusBadRequest, accountData{Err: err.Error()})
		return
	}
	if r.PostFormValue("sure") != "1" {
		s.account(w, r, http.StatusBadRequest, accountData{Err: "отметьте «да, удалить учётную запись»"})
		return
	}
	if err := s.users.Service().DeleteAccount(r.Context(), c.User, r.PostFormValue("password")); err != nil {
		s.account(w, r, http.StatusBadRequest, accountData{Err: s.userError(err)})
		return
	}
	s.users.SignOut(w, r)
	http.Redirect(w, r, "/login/?m=deleted", http.StatusSeeOther)
}
