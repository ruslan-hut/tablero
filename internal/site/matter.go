package site

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// PostMatter is the front matter of posts/YYYY/MM/slug.md, in the order tools/wp2md writes it.
type PostMatter struct {
	Title       string     `json:"title"`
	Date        time.Time  `json:"date"`
	Modified    *time.Time `json:"modified,omitempty"`
	Slug        string     `json:"slug"`
	WPID        int        `json:"wp_id,omitempty"`
	Categories  []string   `json:"categories"`
	Tags        []string   `json:"tags,omitempty"`
	SEOTitle    string     `json:"seo_title,omitempty"`
	Description string     `json:"description"`
	Image       string     `json:"image,omitempty"`
}

func (m PostMatter) modified() time.Time {
	if m.Modified == nil {
		return time.Time{}
	}
	return *m.Modified
}

// ProjectMatter is the front matter of projects/<slug>.md.
type ProjectMatter struct {
	Title    string   `json:"title"`
	Kind     string   `json:"kind"`
	Summary  string   `json:"summary"`
	Stack    []string `json:"stack"`
	Since    int      `json:"since"`
	Status   string   `json:"status"`
	Repos    []string `json:"repos"`
	Store    string   `json:"store"`
	Category string   `json:"category"`
	Posts    []string `json:"posts"`
	Images   []string `json:"images"`
	// Order puts the project ahead of the catalog: 1 first, then 2…; 0 keeps the kind order.
	Order int `json:"order,omitempty"`
	// Source is "open" or "closed" (no repos, no links to code); empty: closed for android, else open.
	Source string `json:"source,omitempty"`
	// Files are paths in the download archive shown as a block on the project page.
	Files []string `json:"files,omitempty"`
	// MovedFrom are the project's former slugs: /projects/<old>/ answers 301 (rename_project).
	MovedFrom []string `json:"moved_from,omitempty"`
}

// NewsMatter is the front matter of news/YYYY-MM-DD-slug.md.
type NewsMatter struct {
	Title   string `json:"title"`
	Date    string `json:"date"`
	Project string `json:"project"`
	Post    string `json:"post,omitempty"`
	Draft   bool   `json:"draft,omitempty"`
}

// ParseDoc splits a content file into its front matter, decoded into v, and the Markdown body.
func ParseDoc(src []byte, v any) (body []byte, err error) { return parseFrontMatter(src, v) }

// EncodeDoc writes v (a *Matter struct) as `key: <JSON>` lines in field order, then the body.
// A field whose value equals the one in orig (the file being replaced) keeps its original line, so an
// edit touches only what changed. New values: arrays as ["a", "b"], HTML characters unescaped;
// omitempty fields are dropped when zero.
func EncodeDoc(v any, body string, orig []byte) ([]byte, error) {
	rv := reflect.Indirect(reflect.ValueOf(v))
	if rv.Kind() != reflect.Struct {
		return nil, fmt.Errorf("EncodeDoc: %T is not a struct", v)
	}
	old := origLines(orig)
	var b bytes.Buffer
	b.WriteString("---\n")
	rt := rv.Type()
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fv := rv.Field(i)
		if opts == "omitempty" && fv.IsZero() {
			continue
		}
		if raw, ok := old[name]; ok && sameValue(raw, fv) {
			b.WriteString(name + ": " + raw + "\n")
			continue
		}
		val, err := encodeValue(fv)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		b.WriteString(name + ": " + val + "\n")
	}
	b.WriteString("---\n")
	if body = strings.TrimLeft(body, "\n"); body != "" {
		b.WriteByte('\n')
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.Bytes(), nil
}

func origLines(src []byte) map[string]string {
	out := map[string]string{}
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	head, _, ok := bytes.Cut(bytes.TrimPrefix(src, []byte("---\n")), []byte("\n---\n"))
	if !ok {
		return out
	}
	for _, line := range strings.Split(string(head), "\n") {
		if k, v, ok := strings.Cut(line, ": "); ok {
			out[k] = v
		}
	}
	return out
}

func sameValue(raw string, fv reflect.Value) bool {
	p := reflect.New(fv.Type())
	if err := json.Unmarshal([]byte(raw), p.Interface()); err != nil {
		return false
	}
	return reflect.DeepEqual(p.Elem().Interface(), fv.Interface())
}

func encodeValue(fv reflect.Value) (string, error) {
	if fv.Kind() == reflect.Slice {
		parts := make([]string, fv.Len())
		for i := range fv.Len() {
			s, err := encodeValue(fv.Index(i))
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fv.Interface()); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}
