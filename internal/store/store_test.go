package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"tablero/internal/site"
	"tablero/internal/testutil"
)

func open(t *testing.T, r *testutil.Repo) *Store {
	t.Helper()
	s, err := Open(context.Background(), Config{Dir: r.Clone, Remote: "origin", Branch: "main", Push: true, Site: site.Options{}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var me = Author{Login: "ruslan", Name: "Руслан"}

const news = "news/2026-01-02-x-v1.md"

func TestWrite(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n0000"
	tests := []struct {
		name    string
		changes []Change
		wantErr error
		check   func(t *testing.T, s *Store)
	}{
		{"правка новости", []Change{{Path: news, Data: []byte("---\ntitle: \"X 1.0\"\ndate: \"2026-01-02\"\nproject: \"x\"\n---\n\nОпубликовано.\n")}}, nil,
			func(t *testing.T, s *Store) {
				if n := s.Site().News; len(n) != 1 || !strings.Contains(string(n[0].Body), "Опубликовано") {
					t.Errorf("site not reloaded: %+v", n)
				}
			}},
		{"новые каталоги", []Change{
			{Path: "media/projects/x/s.png", Data: []byte(png)},
			{Path: "projects/x.md", Data: []byte(strings.Replace(testutil.Files["projects/x.md"], "images: []", `images: ["s.png"]`, 1))},
		}, nil, func(t *testing.T, s *Store) {
			if p, _ := s.Site().Project("x"); len(p.Images) != 1 {
				t.Errorf("images %v", p.Images)
			}
		}},
		{"удаление", []Change{{Path: news, Delete: true}}, nil, func(t *testing.T, s *Store) {
			if len(s.Site().AllNews) != 0 {
				t.Error("news still loaded")
			}
		}},
		{"неизвестный проект", []Change{{Path: news, Data: []byte("---\ntitle: \"X\"\ndate: \"2026-01-02\"\nproject: \"nope\"\n---\n\nт\n")}}, ErrInvalid, nil},
		{"удаление статьи, на которую ссылается проект", []Change{{Path: "posts/2025/03/a.md", Delete: true}}, ErrInvalid, nil},
		{"картинка без файла", []Change{{Path: "projects/x.md", Data: []byte(testutil.Files["projects/x.md"] + "\n![](/media/nope.png)\n")}}, ErrInvalid, nil},
		{"путь наружу", []Change{{Path: "../evil.md", Data: []byte("x")}}, ErrInvalid, nil},
		{"путь в .git", []Change{{Path: ".git/config", Data: []byte("x")}}, ErrInvalid, nil},
		{"без изменений", []Change{{Path: news, Data: []byte(testutil.Files[news])}}, ErrNoChange, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := testutil.NewRepo(t)
			s := open(t, r)
			before := r.Git(r.Clone, "rev-parse", "HEAD")
			res, err := s.Write(context.Background(), me, "test: "+tt.name, tt.changes)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error %v, want %v", err, tt.wantErr)
				}
				if head := r.Git(r.Clone, "rev-parse", "HEAD"); head != before {
					t.Error("a commit was made")
				}
				if st := r.Git(r.Clone, "status", "--porcelain"); st != "" {
					t.Errorf("working tree changed:\n%s", st)
				}
				for name, body := range testutil.Files {
					if got := testutil.Read(t, r.Clone, name); got != body {
						t.Errorf("%s changed", name)
					}
				}
				if len(r.RemoteLog()) != 1 {
					t.Error("remote changed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !res.Pushed || res.Commit == "" {
				t.Fatalf("result %+v", res)
			}
			if got := r.RemoteLog()[0]; got != "test: "+tt.name {
				t.Errorf("remote head %q", got)
			}
			if got := r.RemoteAuthor(); got != "Руслан <ruslan@tablero>" {
				t.Errorf("author %q", got)
			}
			if st := s.Status(context.Background(), true); st.Ahead != 0 || st.Behind != 0 || st.Dirty || st.LastPushError != "" {
				t.Errorf("status %+v", st)
			}
			tt.check(t, s)
		})
	}
}

func TestConflict(t *testing.T) {
	r := testutil.NewRepo(t)
	s := open(t, r)
	// A local commit the remote does not have (as after a failed push)…
	testutil.Write(t, r.Clone, news, strings.Replace(testutil.Files[news], "Вышла", "Локально", 1))
	r.Git(r.Clone, "commit", "-qam", "local")
	// …and someone else changes the same line on the remote.
	other := r.Bare + "-other"
	r.Git(r.Clone, "clone", "-q", r.Bare, other)
	testutil.Write(t, other, news, strings.Replace(testutil.Files[news], "Вышла", "Удалённо", 1))
	r.Git(other, "commit", "-qam", "remote")
	r.Git(other, "push", "-q")

	head := r.Git(r.Clone, "rev-parse", "HEAD")
	_, err := s.Write(context.Background(), me, "test", []Change{{Path: "projects/x.md", Data: []byte(testutil.Files["projects/x.md"] + "\nещё\n")}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("error %v, want conflict", err)
	}
	if got := r.Git(r.Clone, "rev-parse", "HEAD"); got != head {
		t.Error("HEAD moved")
	}
	if st := r.Git(r.Clone, "status", "--porcelain"); st != "" {
		t.Errorf("rebase left changes:\n%s", st)
	}
	if strings.Contains(testutil.Read(t, r.Clone, "projects/x.md"), "ещё") {
		t.Error("change was written")
	}
}

func TestPushFailure(t *testing.T) {
	r := testutil.NewRepo(t)
	s := open(t, r)
	var reported []string
	s.cfg.OnError = func(source, msg string) { reported = append(reported, source) }
	if err := os.Rename(r.Bare, r.Bare+".away"); err != nil {
		t.Fatal(err)
	}
	res, err := s.Write(context.Background(), me, "offline", []Change{{Path: news, Delete: true}})
	if err != nil {
		t.Fatalf("write must succeed locally: %v", err)
	}
	if res.Pushed || res.PushError == "" || res.Commit == "" {
		t.Fatalf("result %+v", res)
	}
	st := s.Status(context.Background(), false)
	if st.Ahead != 1 || st.LastPushError == "" {
		t.Errorf("status %+v", st)
	}
	if len(reported) != 1 || reported[0] != "store.push" {
		t.Errorf("OnError calls %v, want one store.push", reported)
	}
	if err := os.Rename(r.Bare+".away", r.Bare); err != nil {
		t.Fatal(err)
	}
	// The next write pushes both commits.
	if _, err := s.Write(context.Background(), me, "online", []Change{{Path: "projects/x.md", Data: []byte(testutil.Files["projects/x.md"] + "\nещё\n")}}); err != nil {
		t.Fatal(err)
	}
	if log := r.RemoteLog(); len(log) != 3 || log[0] != "online" || log[1] != "offline" {
		t.Errorf("remote log %v", log)
	}
	if st := s.Status(context.Background(), true); st.Ahead != 0 || st.LastPushError != "" {
		t.Errorf("status %+v", st)
	}
}

func TestReload(t *testing.T) {
	r := testutil.NewRepo(t)
	s := open(t, r)
	other := r.Bare + "-other"
	r.Git(r.Clone, "clone", "-q", r.Bare, other)
	r.Git(other, "rm", "-q", news)
	r.Git(other, "commit", "-qm", "rm news")
	r.Git(other, "push", "-q")
	if err := s.Reload(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(s.Site().AllNews) != 0 {
		t.Error("pulled change not loaded")
	}
}
