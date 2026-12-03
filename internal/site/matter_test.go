package site

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// contentDir is the content clone for tests over real data: $TABLERO_CONTENT or ../tablero-content
// next to the repo. Tests skip when it is missing.
func contentDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("TABLERO_CONTENT")
	if dir == "" {
		dir = filepath.Join("..", "..", "..", "tablero-content")
	}
	if _, err := os.Stat(filepath.Join(dir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s (git clone …/tablero-content.git ../tablero-content)", dir)
	}
	return dir
}

// TestEncodeRoundTrip re-encodes every content file: an edit through MCP must not churn untouched lines.
func TestEncodeRoundTrip(t *testing.T) {
	fsys := os.DirFS(contentDir(t))
	n := 0
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".md" {
			return err
		}
		var v any
		switch {
		case strings.HasPrefix(name, "posts/"):
			v = &PostMatter{}
		case strings.HasPrefix(name, "projects/"):
			v = &ProjectMatter{}
		case strings.HasPrefix(name, "news/"):
			v = &NewsMatter{}
		default:
			return nil
		}
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		body, err := ParseDoc(src, v)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return nil
		}
		got, err := EncodeDoc(v, string(body), src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return nil
		}
		if !bytes.Equal(got, src) {
			i := 0
			for i < len(got) && i < len(src) && got[i] == src[i] {
				i++
			}
			lo := max(0, i-40)
			t.Errorf("%s: differs at %d: got %q, want %q", name, i, got[lo:min(len(got), i+40)], src[lo:min(len(src), i+40)])
		}
		n++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 300 {
		t.Fatalf("only %d files", n)
	}
}

func TestEncodeDoc(t *testing.T) {
	orig := []byte("---\ntitle: \"Null \\u003c\\u003e\"\nkind: \"tool\"\nsummary: \"s\"\nstack: [\"a\",\"b\"]\nsince: 2020\nstatus: \"active\"\nrepos: [\"r\"]\nstore: \"\"\ncategory: \"\"\nposts: []\nimages: []\n---\n\nold\n")
	tests := []struct {
		name string
		edit func(*ProjectMatter)
		body string
		want string
	}{
		{"без изменений", func(*ProjectMatter) {}, "old\n", string(orig)},
		{"меняется только stack", func(m *ProjectMatter) { m.Stack = append(m.Stack, "<c>") }, "new",
			"---\ntitle: \"Null \\u003c\\u003e\"\nkind: \"tool\"\nsummary: \"s\"\nstack: [\"a\", \"b\", \"<c>\"]\nsince: 2020\nstatus: \"active\"\nrepos: [\"r\"]\nstore: \"\"\ncategory: \"\"\nposts: []\nimages: []\n---\n\nnew\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m ProjectMatter
			if _, err := ParseDoc(orig, &m); err != nil {
				t.Fatal(err)
			}
			tt.edit(&m)
			got, err := EncodeDoc(&m, tt.body, orig)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
	n, err := EncodeDoc(&NewsMatter{Title: "T", Date: "2026-01-02"}, "", nil)
	if err != nil || string(n) != "---\ntitle: \"T\"\ndate: \"2026-01-02\"\nproject: \"\"\n---\n" {
		t.Errorf("news: %q %v", n, err)
	}
}
