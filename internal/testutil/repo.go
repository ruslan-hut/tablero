// Package testutil builds throwaway content repositories for tests: a bare remote and its clone.
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Files is the minimal valid content: one rubric, one post, one project, one draft news entry.
var Files = map[string]string{
	"taxonomy.json":      `{"categories":[{"slug":"raznoe","name":"Разное"}],"tags":[]}`,
	"posts/2025/03/a.md": "---\ntitle: \"A\"\ndate: \"2025-03-01T10:00:00+02:00\"\nslug: \"a\"\nwp_id: 1\ncategories: [\"raznoe\"]\ndescription: \"d\"\n---\n\nтекст\n",
	"projects/x.md": "---\ntitle: \"X\"\nkind: \"service\"\nsummary: \"s\"\nstack: [\"Go\"]\nsince: 2024\nstatus: \"active\"\n" +
		"repos: [\"https://github.com/ruslan-hut/x\"]\nstore: \"\"\ncategory: \"\"\nposts: [\"/2025/03/a/\"]\nimages: []\n---\n\n## Что делает\n\nX.\n",
	"news/2026-01-02-x-v1.md": "---\ntitle: \"X 1.0\"\ndate: \"2026-01-02\"\nproject: \"x\"\ndraft: true\n---\n\nВышла 1.0.\n",
	"pages/about/en.md":       "---\ntitle: \"About\"\ndate: \"2024-01-01T10:00:00+02:00\"\nlang: \"en\"\n---\n\nAbout text.\n",
}

// Repo is a bare remote and a working clone of it.
type Repo struct {
	Bare  string
	Clone string
	t     testing.TB
}

// NewRepo commits Files to a bare repo and clones it.
func NewRepo(t testing.TB) *Repo {
	t.Helper()
	root := t.TempDir()
	r := &Repo{Bare: filepath.Join(root, "remote.git"), Clone: filepath.Join(root, "clone"), t: t}
	seed := filepath.Join(root, "seed")
	for name, body := range Files {
		Write(t, seed, name, body)
	}
	r.Git(seed, "init", "-q", "-b", "main")
	r.Git(seed, "add", "-A")
	r.Git(seed, "commit", "-q", "-m", "seed")
	r.Git(root, "clone", "-q", "--bare", seed, r.Bare)
	r.Git(root, "clone", "-q", r.Bare, r.Clone)
	return r
}

// Git runs git in dir and returns trimmed stdout.
func (r *Repo) Git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test", "GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@test", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// RemoteLog is the subjects of the remote's main branch, newest first.
func (r *Repo) RemoteLog() []string {
	return strings.Split(r.Git(r.Bare, "log", "--format=%s", "main"), "\n")
}

// RemoteAuthor is the author of the remote's last commit, "Name <email>".
func (r *Repo) RemoteAuthor() string { return r.Git(r.Bare, "log", "-1", "--format=%an <%ae>", "main") }

// Write creates dir/name with body.
func Write(t testing.TB, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Read returns dir/name, or "" when it is missing.
func Read(t testing.TB, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return ""
	}
	return string(b)
}
