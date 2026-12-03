// Package store is the content repository: a git clone of tablero-content that the site is read
// from and that admin tools write to. A write is validated on an in-memory overlay first, then
// committed (author — the admin) and pushed; the site in memory is swapped without a restart.
package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tablero/internal/site"
)

var (
	// ErrInvalid wraps a validation failure: the change would break site.Load.
	ErrInvalid = errors.New("invalid content")
	// ErrConflict is a pull --rebase that does not apply cleanly; nothing is merged automatically.
	ErrConflict = errors.New("content repo conflict")
	// ErrNoChange is a write that leaves every file as it was.
	ErrNoChange = errors.New("nothing changed")
)

// Config locates the clone and its upstream.
type Config struct {
	Dir    string
	Remote string // empty: no pull, no push
	Branch string
	Push   bool
	Site   site.Options
	// OnError records push failures, both on write and in the background pusher.
	OnError func(source, msg string)
}

// Author is who makes a change: the admin's login and display name.
type Author struct {
	Login string
	Name  string
}

// Change replaces or deletes one file, path relative to the content root.
type Change struct {
	Path   string
	Data   []byte
	Delete bool
}

// WriteResult is the commit a write produced and whether it reached the remote.
type WriteResult struct {
	Commit    string `json:"commit"`
	Pushed    bool   `json:"pushed"`
	PushError string `json:"push_error,omitempty"`
}

// GitStatus is the clone's state for diagnostics.
type GitStatus struct {
	Head           string    `json:"head"`
	Branch         string    `json:"branch"`
	Remote         string    `json:"remote,omitempty"`
	Ahead          int       `json:"ahead"`
	Behind         int       `json:"behind"`
	Dirty          bool      `json:"dirty"`
	PushEnabled    bool      `json:"push_enabled"`
	LastFetch      time.Time `json:"last_fetch,omitzero"`
	LastFetchError string    `json:"last_fetch_error,omitempty"`
	LastPush       time.Time `json:"last_push,omitzero"`
	LastPushError  string    `json:"last_push_error,omitempty"`
}

// Store serializes writes to the clone and holds the current site.
type Store struct {
	cfg Config
	cur atomic.Pointer[site.Site]

	mu        sync.Mutex // git operations
	lastFetch time.Time
	fetchErr  string
	lastPush  time.Time
	pushErr   string
}

// Open loads the site from the clone at cfg.Dir.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	if cfg.Branch == "" {
		cfg.Branch = "main"
	}
	s := &Store{cfg: cfg}
	if _, err := s.git(ctx, "rev-parse", "--git-dir"); err != nil {
		return nil, fmt.Errorf("content %s is not a git clone: %w", cfg.Dir, err)
	}
	s.removeStrayTemp()
	st, err := site.Load(cfg.Dir, cfg.Site)
	if err != nil {
		return nil, err
	}
	s.cur.Store(st)
	return s, nil
}

// removeStrayTemp deletes .name.tmp files a crash in the middle of a write left behind.
func (s *Store) removeStrayTemp() {
	_ = filepath.WalkDir(s.cfg.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if n := d.Name(); !d.IsDir() && strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".tmp") {
			_ = os.Remove(p)
		}
		return nil
	})
}

// Site is the current content; it is replaced as a whole after each write or reload.
func (s *Store) Site() *site.Site { return s.cur.Load() }

// Dir is the clone's path.
func (s *Store) Dir() string { return s.cfg.Dir }

// FS reads the clone's files as they are on disk.
func (s *Store) FS() fs.FS { return os.DirFS(s.cfg.Dir) }

// Write applies changes: pull --rebase, validate the result in memory, write, commit as author with
// msg, push, swap the site. A failed push leaves the commit local; RunPusher retries it.
func (s *Store) Write(ctx context.Context, a Author, msg string, changes []Change) (WriteResult, error) {
	return s.Update(ctx, a, msg, func(fs.FS) ([]Change, error) { return changes, nil })
}

// Update is Write whose changes are built by build from the clone as it is after the pull, under
// the store's lock: read-modify-write tools cannot lose each other's edits.
func (s *Store) Update(ctx context.Context, a Author, msg string, build func(fs.FS) ([]Change, error)) (WriteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.clean(ctx); err != nil {
		return WriteResult{}, err
	}
	head, _ := s.git(ctx, "rev-parse", "HEAD")
	if err := s.sync(ctx); err != nil {
		return WriteResult{}, err
	}
	if moved, _ := s.git(ctx, "rev-parse", "HEAD"); moved != head {
		// The pull brought remote changes: show them even if this write fails.
		if st, err := site.Load(s.cfg.Dir, s.cfg.Site); err == nil {
			s.cur.Store(st)
		}
	}
	changes, err := build(s.FS())
	if err != nil {
		return WriteResult{}, err
	}
	for _, c := range changes {
		if err := checkPath(c.Path); err != nil {
			return WriteResult{}, err
		}
	}
	next, err := site.LoadFS(newOverlay(s.FS(), changes), filepath.ToSlash(s.cfg.Dir), s.cfg.Site)
	if err != nil {
		return WriteResult{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	// From here on the clone is being changed: a dropped client must not stop git half-way.
	ctx = context.WithoutCancel(ctx)
	if err := s.apply(changes); err != nil {
		s.rollback(ctx)
		return WriteResult{}, err
	}
	commit, err := s.commit(ctx, a, msg, changes)
	if err != nil {
		s.rollback(ctx)
		return WriteResult{}, err
	}
	s.cur.Store(next)
	res := WriteResult{Commit: commit}
	if s.cfg.Push && s.cfg.Remote != "" {
		if err := s.push(ctx); err != nil {
			res.PushError = err.Error()
		} else {
			res.Pushed = true
		}
	}
	return res, nil
}

// checkPath admits clean relative paths without a .git segment in any case.
func checkPath(p string) error {
	if !fs.ValidPath(p) || p == "." {
		return fmt.Errorf("%w: bad path %q", ErrInvalid, p)
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.EqualFold(seg, ".git") {
			return fmt.Errorf("%w: bad path %q", ErrInvalid, p)
		}
	}
	return nil
}

// Reload re-reads the clone, after pull --rebase when pull is set.
func (s *Store) Reload(ctx context.Context, pull bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pull {
		if err := s.sync(ctx); err != nil {
			return err
		}
	}
	st, err := site.Load(s.cfg.Dir, s.cfg.Site)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	s.cur.Store(st)
	return nil
}

// Validate loads the clone from disk without replacing the current site.
func (s *Store) Validate() (*site.Site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return site.Load(s.cfg.Dir, s.cfg.Site)
}

// Status reports the clone's state; fetch refreshes the remote-tracking branch first.
func (s *Store) Status(ctx context.Context, fetch bool) GitStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fetch {
		s.fetch(ctx)
	}
	st := GitStatus{Branch: s.cfg.Branch, Remote: s.cfg.Remote, PushEnabled: s.cfg.Push && s.cfg.Remote != "",
		LastFetch: s.lastFetch, LastFetchError: s.fetchErr, LastPush: s.lastPush, LastPushError: s.pushErr}
	st.Head, _ = s.git(ctx, "rev-parse", "--short", "HEAD")
	if out, err := s.git(ctx, "status", "--porcelain"); err == nil {
		st.Dirty = out != ""
	}
	st.Ahead, st.Behind = s.aheadBehind(ctx)
	return st
}

// RunPusher retries unpushed commits every interval until ctx ends.
func (s *Store) RunPusher(ctx context.Context, every time.Duration) {
	if !s.cfg.Push || s.cfg.Remote == "" {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		if ahead, _ := s.aheadBehind(ctx); ahead > 0 {
			// A rejected push needs the remote's commits first; push reports its own failure.
			if err := s.sync(ctx); err != nil {
				s.report("store.push", err.Error())
			} else {
				_ = s.push(ctx)
			}
		}
		s.mu.Unlock()
	}
}

func (s *Store) clean(ctx context.Context) error {
	out, err := s.git(ctx, "status", "--porcelain")
	if err != nil {
		return err
	}
	if out != "" {
		return fmt.Errorf("content repo has uncommitted changes, fix the clone by hand:\n%s", out)
	}
	return nil
}

// sync is pull --rebase: fetch, then rebase local commits onto the remote branch. An unreachable
// remote is not fatal (the write stays local and is pushed later); a conflict is.
func (s *Store) sync(ctx context.Context) error {
	if s.cfg.Remote == "" || !s.fetch(ctx) {
		return nil
	}
	if _, behind := s.aheadBehind(ctx); behind == 0 {
		return nil
	}
	if out, err := s.git(ctx, "rebase", "-q", s.upstream()); err != nil {
		_, _ = s.git(ctx, "rebase", "--abort")
		return fmt.Errorf("%w: local commits do not rebase onto %s, resolve in %s: %v %s", ErrConflict, s.upstream(), s.cfg.Dir, err, out)
	}
	return nil
}

func (s *Store) fetch(ctx context.Context) bool {
	if s.cfg.Remote == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	s.lastFetch = time.Now().UTC()
	if _, err := s.git(ctx, "fetch", "-q", s.cfg.Remote, s.cfg.Branch); err != nil {
		s.fetchErr = err.Error()
		return false
	}
	s.fetchErr = ""
	return true
}

func (s *Store) push(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s.lastPush = time.Now().UTC()
	if _, err := s.git(ctx, "push", "-q", s.cfg.Remote, "HEAD:refs/heads/"+s.cfg.Branch); err != nil {
		s.pushErr = err.Error()
		s.report("store.push", s.pushErr)
		return err
	}
	s.pushErr = ""
	return nil
}

func (s *Store) report(source, msg string) {
	if s.cfg.OnError != nil {
		s.cfg.OnError(source, msg)
	}
}

func (s *Store) upstream() string { return s.cfg.Remote + "/" + s.cfg.Branch }

func (s *Store) aheadBehind(ctx context.Context) (ahead, behind int) {
	if s.cfg.Remote == "" {
		return 0, 0
	}
	out, err := s.git(ctx, "rev-list", "--left-right", "--count", "HEAD..."+s.upstream())
	if err != nil {
		// No remote-tracking branch yet (empty remote): everything local is ahead.
		if n, err := s.git(ctx, "rev-list", "--count", "HEAD"); err == nil {
			ahead, _ = strconv.Atoi(n)
		}
		return ahead, 0
	}
	f := strings.Fields(out)
	if len(f) == 2 {
		ahead, _ = strconv.Atoi(f[0])
		behind, _ = strconv.Atoi(f[1])
	}
	return ahead, behind
}

func (s *Store) apply(changes []Change) error {
	for _, c := range changes {
		p := filepath.Join(s.cfg.Dir, filepath.FromSlash(c.Path))
		if c.Delete {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		tmp := filepath.Join(filepath.Dir(p), "."+path.Base(c.Path)+".tmp")
		if err := os.WriteFile(tmp, c.Data, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, p); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

func (s *Store) commit(ctx context.Context, a Author, msg string, changes []Change) (string, error) {
	args := []string{"add", "-A", "--"}
	for _, c := range changes {
		args = append(args, c.Path)
	}
	if _, err := s.git(ctx, args...); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, "diff", "--cached", "--quiet"); err == nil {
		return "", ErrNoChange
	}
	name := a.Name
	if name == "" {
		name = a.Login
	}
	if _, err := s.git(ctx, "commit", "-q", "--author", fmt.Sprintf("%s <%s@tablero>", name, a.Login), "-m", msg); err != nil {
		return "", err
	}
	return s.git(ctx, "rev-parse", "--short", "HEAD")
}

// rollback drops whatever a failed write left in the working tree.
func (s *Store) rollback(ctx context.Context) {
	_, _ = s.git(ctx, "reset", "-q", "--hard", "HEAD")
	_, _ = s.git(ctx, "clean", "-fdq")
}

func (s *Store) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = s.cfg.Dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_COMMITTER_NAME=tablero", "GIT_COMMITTER_EMAIL=tablero@tablero")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=15")
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return strings.TrimSpace(out.String()), fmt.Errorf("git %s: %v: %s", args[0], err, msg)
	}
	return strings.TrimSpace(out.String()), nil
}
