// Command tablero serves programmer.com.ua; `tablero admin …` manages the admins of its MCP endpoint,
// `tablero users export|import` moves site users between servers, `tablero files verify` checks the archive.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"
	_ "time/tzdata"

	"tablero/internal/config"
	"tablero/internal/files"
	"tablero/internal/mail"
	"tablero/internal/mcpserver"
	"tablero/internal/oauth"
	"tablero/internal/site"
	"tablero/internal/state"
	"tablero/internal/stats"
	"tablero/internal/store"
	"tablero/internal/users"
	"tablero/internal/web"
)

// version is set with -ldflags "-X main.version=…"; otherwise the VCS revision of the build.
var version = ""

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(adminCmd(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "users" {
		os.Exit(usersCmd(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "files" {
		os.Exit(filesCmd(os.Args[2:], os.Stdout, os.Stderr))
	}
	conf := flag.String("conf", "", "config.yml (see config.example.yml); empty: environment and defaults")
	logDir := flag.String("log", "", "write the log to <dir>/tablero.log instead of stderr")
	addr := flag.String("addr", "", "listen address (overrides listen)")
	content := flag.String("content", "", "content clone (overrides content.dir)")
	drafts := flag.Bool("drafts", false, "show news marked draft: true (overrides content.drafts)")
	telegram := flag.String("telegram", "", "discussion link (overrides telegram)")
	flag.Parse()

	cfg, err := config.Load(*conf)
	if err != nil {
		log.Fatal(err)
	}
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "addr":
			cfg.Listen = *addr
		case "content":
			cfg.Content.Dir = *content
		case "drafts":
			cfg.Content.Drafts = *drafts
		case "telegram":
			cfg.Telegram = *telegram
		}
	})
	if *logDir != "" {
		f, err := os.OpenFile(filepath.Join(*logDir, "tablero.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		log.SetOutput(f)
	}
	if err := serve(cfg); err != nil {
		log.Fatal(err)
	}
}

func serve(cfg *config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := state.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	onError := func(source, msg string) {
		log.Printf("error %s: %s", source, msg)
		db.LogError(context.Background(), source, msg)
	}

	st, err := store.Open(ctx, store.Config{
		Dir: cfg.Content.Dir, Remote: cfg.Content.Remote, Branch: cfg.Content.Branch, Push: cfg.Content.Push,
		Site: site.Options{Drafts: cfg.Content.Drafts}, OnError: onError,
	})
	if err != nil {
		return err
	}
	var sender mail.Sender
	if cfg.Mail.SMTP.Host != "" {
		sender = &mail.SMTP{Host: cfg.Mail.SMTP.Host, Port: cfg.Mail.SMTP.Port, User: cfg.Mail.SMTP.User,
			Password: cfg.Mail.SMTP.Password, From: cfg.Mail.From, TLS: cfg.Mail.SMTP.TLS}
		log.Printf("mail via %s:%d", cfg.Mail.SMTP.Host, cfg.Mail.SMTP.Port)
	} else {
		dir := cfg.Mail.Dir
		if dir == "" {
			dir = filepath.Join(cfg.DataDir, "mail")
		}
		sender = &mail.Dir{Path: dir, From: cfg.Mail.From}
		log.Printf("mail: no smtp.host, letters go to %s", dir)
	}
	queue := mail.NewQueue(sender, 100, func(err error) { onError("mail", err.Error()) })
	go queue.Run(ctx)
	key, err := db.Key(ctx, "forms", 32)
	if err != nil {
		return err
	}
	accounts := users.NewWeb(users.New(db, queue, users.Config{PublicURL: cfg.PublicURL}),
		users.WebConfig{PublicURL: cfg.PublicURL, Key: key, TrustProxy: cfg.TrustProxy})

	archive, err := files.Open(filepath.Join(cfg.DataDir, "files"))
	if err != nil {
		return err
	}
	log.Printf("files: %d in %s", len(archive.List()), filepath.Join(cfg.DataDir, "files"))

	admins := oauth.NewAdmins(db)
	pages, err := web.New(st.Site, web.Options{Content: cfg.Content.Dir, Telegram: cfg.Telegram, OnError: onError,
		PublicURL: cfg.PublicURL, Users: accounts, Files: archive, Version: buildVersion(),
		Admin: &web.AdminOptions{Admins: admins, DB: db, FileBytes: cfg.Limits.FileBytes},
		GA4:   cfg.Analytics.GA4ID, GSCVerification: cfg.Analytics.GSCVerification})
	if err != nil {
		return err
	}

	root := http.NewServeMux()
	if cfg.MCPEnabled() {
		oa := oauth.New(oauth.Config{PublicURL: cfg.PublicURL, Secret: []byte(cfg.Auth.JWTSecret),
			AccessTTL: cfg.Auth.AccessTTL, RefreshTTL: cfg.Auth.RefreshTTL, Admins: admins}, db)
		tools := &mcpserver.Tools{Store: st, DB: db, Links: pages.BrokenLinks, Version: buildVersion(), Started: time.Now(), Users: accounts.Service(), Files: archive,
			Limits: mcpserver.Limits{MediaBytes: cfg.Limits.MediaBytes, FileBytes: cfg.Limits.FileBytes}}
		oa.Register(root, mcpserver.NewHandler(tools))
		log.Printf("mcp on %s/mcp", cfg.PublicURL)
	} else {
		log.Print("mcp off: auth.jwt_secret is empty")
	}
	root.Handle("/", pages)

	col := stats.New(db, onError)
	go col.Run(ctx, time.Minute)
	go st.RunPusher(ctx, time.Minute)
	go db.RunPrune(ctx, 6*time.Hour, func(err error) { onError("prune", err.Error()) })

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           recoverer(col.Middleware(web.Secure(accounts.Middleware(root), cfg.HSTS)), onError),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	errc := make(chan error, 1)
	go func() {
		log.Printf("tablero %s listening on %s (content %s)", buildVersion(), cfg.Listen, cfg.Content.Dir)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Print("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("shutdown: %v", err)
	}
	return nil
}

// recoverer turns a handler panic into a 500 and an error record.
func recoverer(h http.Handler, onError func(source, msg string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				onError("panic", fmt.Sprintf("%s %s: %v", r.Method, r.URL.Path, v))
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		h.ServeHTTP(w, r)
	})
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(rev) > 7 {
			rev = rev[:7]
		}
		if rev != "" && dirty {
			rev += "-dirty"
		}
		if rev != "" {
			return rev
		}
	}
	return "dev"
}
