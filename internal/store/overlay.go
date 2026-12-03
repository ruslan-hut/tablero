package store

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// overlay is base with pending changes applied in memory: what the content directory would look
// like after a write. site.LoadFS validates it before anything touches the disk.
type overlay struct {
	base    fs.FS
	files   map[string][]byte
	deleted map[string]bool
}

func newOverlay(base fs.FS, changes []Change) *overlay {
	o := &overlay{base: base, files: map[string][]byte{}, deleted: map[string]bool{}}
	for _, c := range changes {
		if c.Delete {
			delete(o.files, c.Path)
			o.deleted[c.Path] = true
			continue
		}
		delete(o.deleted, c.Path)
		o.files[c.Path] = c.Data
	}
	return o
}

// impliedDir reports whether an added file lives under dir.
func (o *overlay) impliedDir(dir string) bool {
	if dir == "." {
		return true
	}
	for p := range o.files {
		if strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

func (o *overlay) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if b, ok := o.files[name]; ok {
		return &memFile{Reader: bytes.NewReader(b), info: memInfo{name: path.Base(name), size: int64(len(b))}}, nil
	}
	if o.deleted[name] {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	f, err := o.base.Open(name)
	if errors.Is(err, fs.ErrNotExist) && o.impliedDir(name) {
		return &memDir{o: o, name: name}, nil
	}
	return f, err
}

func (o *overlay) ReadFile(name string) ([]byte, error) {
	if b, ok := o.files[name]; ok {
		return bytes.Clone(b), nil
	}
	if o.deleted[name] {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return fs.ReadFile(o.base, name)
}

func (o *overlay) Stat(name string) (fs.FileInfo, error) {
	if b, ok := o.files[name]; ok {
		return memInfo{name: path.Base(name), size: int64(len(b))}, nil
	}
	if o.deleted[name] {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	fi, err := fs.Stat(o.base, name)
	if errors.Is(err, fs.ErrNotExist) && o.impliedDir(name) {
		return memInfo{name: path.Base(name), dir: true}, nil
	}
	return fi, err
}

func (o *overlay) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(o.base, name)
	if err != nil && !(errors.Is(err, fs.ErrNotExist) && o.impliedDir(name)) {
		return nil, err
	}
	byName := map[string]fs.DirEntry{}
	for _, e := range entries {
		if !o.deleted[path.Join(name, e.Name())] {
			byName[e.Name()] = e
		}
	}
	prefix := name + "/"
	if name == "." {
		prefix = ""
	}
	for p, b := range o.files {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if first, _, isDir := strings.Cut(rest, "/"); isDir {
			if _, ok := byName[first]; !ok {
				byName[first] = fs.FileInfoToDirEntry(memInfo{name: first, dir: true})
			}
		} else {
			byName[rest] = fs.FileInfoToDirEntry(memInfo{name: rest, size: int64(len(b))})
		}
	}
	out := make([]fs.DirEntry, 0, len(byName))
	for _, e := range byName {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out, nil
}

type memInfo struct {
	name string
	size int64
	dir  bool
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return i.dir }
func (i memInfo) Sys() any           { return nil }
func (i memInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

type memFile struct {
	*bytes.Reader
	info memInfo
}

func (f *memFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *memFile) Close() error               { return nil }

type memDir struct {
	o    *overlay
	name string
	read bool
}

func (d *memDir) Stat() (fs.FileInfo, error) { return memInfo{name: path.Base(d.name), dir: true}, nil }
func (d *memDir) Read([]byte) (int, error)   { return 0, io.EOF }
func (d *memDir) Close() error               { return nil }
func (d *memDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.read {
		if n > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	d.read = true
	return d.o.ReadDir(d.name)
}

// Overlay returns base with changes applied in memory, for loading a site as it would be after them.
func Overlay(base fs.FS, changes []Change) fs.FS { return newOverlay(base, changes) }
