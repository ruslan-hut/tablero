// Package files is the download archive (stage 4): files in <data_dir>/files/ with manifest.json
// (title, group, version, size, sha256, access level, the WordPress id they replaced). Not in the
// content git: the archive holds paid configurations, and the server hands them out only after
// checking the visitor's rights.
package files

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tablero/internal/state"
)

// Manifest is the file name of the manifest in the archive directory.
const Manifest = "manifest.json"

// Access levels.
const (
	Public     = "public"     // anyone
	Registered = "registered" // a signed-in visitor (email confirmed: sign-in requires it)
	Simple     = "simple"     // a visitor with the active special access to «Простой учет»
)

// Levels lists the access levels from open to closed.
var Levels = []string{Public, Registered, Simple}

// zone is the time zone of the archive's dates (the blog's).
var zone = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Kyiv"); err == nil {
		return l
	}
	return time.UTC
}()

// Today is the date of an entry added at now.
func Today(now time.Time) string { return now.In(zone).Format(time.DateOnly) }

// Entry is one file of the archive.
type Entry struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Group       string `json:"group,omitempty"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Date        string `json:"date"`
	Access      string `json:"access"`
	// WPID is the WP-Filebase id of the old site's file: /?wpfb_dl=<id> leads here.
	WPID int `json:"wp_id,omitempty"`
	// MovedFrom are the file's former paths: /files/<old> answers 301 to Href.
	MovedFrom []string `json:"moved_from,omitempty"`
}

// Href is the download address.
func (e Entry) Href() string { return "/files/" + e.Path }

// Day is Date as a time.
func (e Entry) Day() time.Time {
	t, _ := time.Parse(time.DateOnly, e.Date)
	return t
}

// Anchor is the id of the file's row on /files/; old links of the archive point at #wpfb-<id>.
func (e Entry) Anchor() string {
	if e.WPID != 0 {
		return fmt.Sprintf("wpfb-%d", e.WPID)
	}
	return "f-" + strings.NewReplacer("/", "-", ".", "-").Replace(e.Path)
}

// Allowed reports whether a visitor (nil: anonymous) may download a file of this level at now.
func Allowed(access string, u *state.User, now time.Time) bool {
	switch access {
	case Public:
		return true
	case Registered:
		return u != nil && !u.Disabled
	case Simple:
		return u != nil && u.HasAccess(now)
	}
	return false
}

// ValidPath reports whether p is a clean relative path, not the manifest, without dot segments.
func ValidPath(p string) bool {
	if p == "" || p == Manifest || !fs.ValidPath(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// Store is the archive directory. Reads take a snapshot of the manifest; changes rewrite it.
type Store struct {
	dir string
	mu  sync.RWMutex
	m   []Entry
}

// Open reads dir/manifest.json (missing: an empty archive) and checks every entry against its
// file: present, same size. Hashes are checked by Verify.
func Open(dir string) (*Store, error) {
	s := &Store{dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, Manifest))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var m []Entry
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, Manifest), err)
	}
	seen := map[string]bool{}
	wp := map[int]bool{}
	for _, e := range m {
		for _, p := range e.MovedFrom {
			if seen[p] {
				return nil, fmt.Errorf("%s: moved_from %s twice", filepath.Join(dir, Manifest), p)
			}
			seen[p] = true
		}
	}
	for i, e := range m {
		if err := s.check(e); err != nil {
			return nil, fmt.Errorf("%s: entry %d: %w", filepath.Join(dir, Manifest), i+1, err)
		}
		if seen[e.Path] {
			return nil, fmt.Errorf("%s: %s twice (path or moved_from)", filepath.Join(dir, Manifest), e.Path)
		}
		if e.WPID != 0 && wp[e.WPID] {
			return nil, fmt.Errorf("%s: wp_id %d twice", filepath.Join(dir, Manifest), e.WPID)
		}
		seen[e.Path], wp[e.WPID] = true, true
		fi, err := os.Stat(s.file(e.Path))
		if err != nil {
			return nil, fmt.Errorf("%s: no file %s", filepath.Join(dir, Manifest), e.Path)
		}
		if fi.Size() != e.Size {
			return nil, fmt.Errorf("%s: %s: size %d, manifest %d", filepath.Join(dir, Manifest), e.Path, fi.Size(), e.Size)
		}
	}
	s.m = m
	return s, nil
}

func (s *Store) file(p string) string { return filepath.Join(s.dir, filepath.FromSlash(p)) }

func (s *Store) check(e Entry) error {
	switch {
	case !ValidPath(e.Path):
		return fmt.Errorf("path %q", e.Path)
	case strings.TrimSpace(e.Title) == "":
		return fmt.Errorf("%s: title is required", e.Path)
	case len(e.SHA256) != 64:
		return fmt.Errorf("%s: sha256", e.Path)
	case !slices.Contains(Levels, e.Access):
		return fmt.Errorf("%s: access %q, expected %s", e.Path, e.Access, strings.Join(Levels, "|"))
	case e.WPID < 0:
		return fmt.Errorf("%s: wp_id %d", e.Path, e.WPID)
	}
	if _, err := time.Parse(time.DateOnly, e.Date); err != nil {
		return fmt.Errorf("%s: date: %w", e.Path, err)
	}
	for _, p := range e.MovedFrom {
		if !ValidPath(p) || p == e.Path {
			return fmt.Errorf("%s: moved_from %q", e.Path, p)
		}
	}
	return nil
}

// movedTo is the index of the entry that has p among its former paths, -1 if none.
func movedTo(m []Entry, p string) int {
	return slices.IndexFunc(m, func(e Entry) bool { return slices.Contains(e.MovedFrom, p) })
}

// List returns the entries sorted by group, then title.
func (s *Store) List() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := slices.Clone(s.m)
	slices.SortStableFunc(out, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Title, b.Title), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// Get returns the entry of path.
func (s *Store) Get(p string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := slices.IndexFunc(s.m, func(e Entry) bool { return e.Path == p })
	if i < 0 {
		return Entry{}, false
	}
	return s.m[i], true
}

// ByWPID returns the entry that replaced the old site's file id.
func (s *Store) ByWPID(id int) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := slices.IndexFunc(s.m, func(e Entry) bool { return id != 0 && e.WPID == id })
	if i < 0 {
		return Entry{}, false
	}
	return s.m[i], true
}

// Resolve returns the entry that was moved from path p by Rename.
func (s *Store) Resolve(p string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := movedTo(s.m, p)
	if i < 0 {
		return Entry{}, false
	}
	return s.m[i], true
}

// Open opens the file of an entry for reading.
func (s *Store) Open(e Entry) (*os.File, error) { return os.Open(s.file(e.Path)) }

// ErrTooLarge is an upload over the size limit.
var ErrTooLarge = errors.New("file is larger than the limit")

// Put stores data as the file of e (size, sha256 filled in) and writes the manifest. With
// overwrite an existing path is replaced; otherwise it is an error.
func (s *Store) Put(e Entry, data []byte, overwrite bool) (Entry, error) {
	return s.put(e, bytes.NewReader(data), 0, overwrite, nil)
}

// Upload stores the content of r, at most max bytes (0: no limit), as the file p dated date. A new
// file is Registered; a replaced one (overwrite) keeps the fields of its entry. apply, if not nil,
// changes the fields last. The content goes to a temporary file first: the archive stays locked
// only for the rename and the manifest.
func (s *Store) Upload(p string, r io.Reader, max int64, overwrite bool, date string, apply func(*Entry)) (Entry, error) {
	if !ValidPath(p) {
		return Entry{}, fmt.Errorf("path %q: relative path, not manifest.json, no dot segments", p)
	}
	if _, ok := s.Get(p); ok && !overwrite {
		return Entry{}, fmt.Errorf("%s is already in the archive; overwrite replaces it", p)
	}
	return s.put(Entry{Path: p}, r, max, overwrite, func(e *Entry, old *Entry) {
		if old != nil {
			*e = *old
		} else {
			e.Access = Registered
		}
		e.Date = date
		if apply != nil {
			apply(e)
		}
	})
}

// put writes the content of r next to the target, then, under the lock, fills e (fill gets the
// current entry of the path, nil for a new one), checks it and moves the file in place.
func (s *Store) put(e Entry, r io.Reader, max int64, overwrite bool, fill func(e, old *Entry)) (Entry, error) {
	if !ValidPath(e.Path) {
		return Entry{}, fmt.Errorf("path %q", e.Path)
	}
	name := s.file(e.Path)
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return Entry{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return Entry{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	src := r
	if max > 0 {
		src = io.LimitReader(r, max+1)
	}
	n, err := io.Copy(io.MultiWriter(tmp, h), src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Entry{}, err
	}
	if max > 0 && n > max {
		return Entry{}, fmt.Errorf("%w (%d bytes)", ErrTooLarge, max)
	}
	if n == 0 && fill != nil {
		return Entry{}, errors.New("file is empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	m := slices.Clone(s.m)
	i := slices.IndexFunc(m, func(x Entry) bool { return x.Path == e.Path })
	if i >= 0 && !overwrite {
		return Entry{}, fmt.Errorf("%s is already in the archive; overwrite replaces it", e.Path)
	}
	if j := movedTo(m, e.Path); i < 0 && j >= 0 {
		return Entry{}, fmt.Errorf("%s redirects to %s (renamed); choose another path", e.Path, m[j].Path)
	}
	if fill != nil {
		var old *Entry
		if i >= 0 {
			old = &m[i]
		}
		p := e.Path
		fill(&e, old)
		e.Path = p
	}
	e.Size, e.SHA256 = n, hex.EncodeToString(h.Sum(nil))
	if err := s.check(e); err != nil {
		return Entry{}, err
	}
	if e.WPID != 0 && slices.ContainsFunc(m, func(x Entry) bool { return x.WPID == e.WPID && x.Path != e.Path }) {
		return Entry{}, fmt.Errorf("wp_id %d belongs to another file", e.WPID)
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		return Entry{}, err
	}
	if i >= 0 {
		m[i] = e
	} else {
		m = append(m, e)
	}
	if err := s.save(m); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Update replaces the description fields and the access level of path; content stays.
func (s *Store) Update(p string, f func(*Entry)) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := slices.Clone(s.m)
	i := slices.IndexFunc(m, func(x Entry) bool { return x.Path == p })
	if i < 0 {
		return Entry{}, fmt.Errorf("no file %q", p)
	}
	e := m[i]
	f(&e)
	e.Path, e.Size, e.SHA256, e.MovedFrom = m[i].Path, m[i].Size, m[i].SHA256, m[i].MovedFrom
	if err := s.check(e); err != nil {
		return Entry{}, err
	}
	if e.WPID != 0 && slices.ContainsFunc(m, func(x Entry) bool { return x.WPID == e.WPID && x.Path != e.Path }) {
		return Entry{}, fmt.Errorf("wp_id %d belongs to another file", e.WPID)
	}
	m[i] = e
	return e, s.save(m)
}

// Rename moves the file of path old to path to, on disk and in the manifest; the entry keeps its
// fields and remembers old in MovedFrom, so /files/<old> keeps leading to the file. The new path
// must be free: no file of the archive, no former path of another file, nothing on disk.
func (s *Store) Rename(old, to string) (Entry, error) {
	if !ValidPath(to) {
		return Entry{}, fmt.Errorf("path %q: relative path, not manifest.json, no dot segments", to)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := slices.Clone(s.m)
	i := slices.IndexFunc(m, func(x Entry) bool { return x.Path == old })
	switch {
	case i < 0:
		return Entry{}, fmt.Errorf("no file %q", old)
	case to == old:
		return Entry{}, fmt.Errorf("%s: the new path is the same", old)
	case slices.ContainsFunc(m, func(x Entry) bool { return x.Path == to }):
		return Entry{}, fmt.Errorf("%s is already in the archive", to)
	}
	if j := movedTo(m, to); j >= 0 && j != i {
		return Entry{}, fmt.Errorf("%s redirects to %s (renamed); choose another path", to, m[j].Path)
	}
	name := s.file(to)
	if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return Entry{}, fmt.Errorf("%s exists on disk outside the manifest", to)
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return Entry{}, err
	}
	e := m[i]
	e.MovedFrom = append(slices.DeleteFunc(slices.Clone(e.MovedFrom), func(p string) bool { return p == to }), old)
	e.Path = to
	if err := os.Rename(s.file(old), name); err != nil {
		return Entry{}, err
	}
	m[i] = e
	if err := s.save(m); err != nil {
		os.Rename(name, s.file(old))
		return Entry{}, err
	}
	s.removeEmpty(filepath.Dir(s.file(old)))
	return e, nil
}

// removeEmpty removes dir and its parents up to the archive root while they are empty.
func (s *Store) removeEmpty(dir string) {
	for dir != s.dir && strings.HasPrefix(dir, s.dir+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// Delete removes path from the manifest and the disk.
func (s *Store) Delete(p string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.m, func(x Entry) bool { return x.Path == p })
	if i < 0 {
		return fmt.Errorf("no file %q", p)
	}
	m := slices.Delete(slices.Clone(s.m), i, i+1)
	if err := s.save(m); err != nil {
		return err
	}
	if err := os.Remove(s.file(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// save writes the manifest and makes it current; the caller holds mu.
func (s *Store) save(m []Entry) error {
	slices.SortFunc(m, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(s.dir, Manifest), append(b, '\n')); err != nil {
		return err
	}
	s.m = m
	return nil
}

func writeAtomic(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// Check is the result of Verify for one file.
type Check struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Verify recomputes size and sha256 of every entry and lists files on disk missing from the
// manifest.
func (s *Store) Verify() []Check {
	entries := s.List()
	out := []Check{}
	listed := map[string]bool{}
	for _, e := range entries {
		listed[e.Path] = true
		out = append(out, s.verify(e))
	}
	filepath.WalkDir(s.dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, name)
		rel = filepath.ToSlash(rel)
		if rel != Manifest && !listed[rel] && ValidPath(rel) {
			out = append(out, Check{Path: rel, Status: "unlisted", Detail: "not in the manifest"})
		}
		return nil
	})
	return out
}

func (s *Store) verify(e Entry) Check {
	f, err := s.Open(e)
	if err != nil {
		return Check{Path: e.Path, Status: "missing"}
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	switch {
	case err != nil:
		return Check{Path: e.Path, Status: "unreadable", Detail: err.Error()}
	case n != e.Size:
		return Check{Path: e.Path, Status: "size_mismatch", Detail: fmt.Sprintf("%d on disk, %d in manifest", n, e.Size)}
	case hex.EncodeToString(h.Sum(nil)) != e.SHA256:
		return Check{Path: e.Path, Status: "sha256_mismatch"}
	}
	return Check{Path: e.Path, Status: "ok"}
}

// Group is the files of one group, for listings.
type Group struct {
	Name  string
	Files []Entry
}

// Groups returns the entries grouped, groups in the order of their first appearance in List.
func (s *Store) Groups() []Group {
	var out []Group
	for _, e := range s.List() {
		name := cmp.Or(e.Group, "Разное")
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, Group{Name: name})
		}
		out[len(out)-1].Files = append(out[len(out)-1].Files, e)
	}
	return out
}
