package site

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	s, err := Load(contentDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Posts != 319 || st.Projects != 14 || st.FirstYear != 2007 || st.LastYear != 2025 {
		t.Fatalf("stats %+v", st)
	}

	want := map[string]int{"bez-rubriki": 214, "podderzhka": 33, "1s-8-3": 30, "android": 14, "zoloto": 1}
	for slug, n := range want {
		c, ok := s.Category(slug)
		if !ok || c.Count != n {
			t.Errorf("category %s: %+v, want count %d", slug, c, n)
		}
	}
	if last := s.Categories[len(s.Categories)-1]; last.Slug != uncategorized {
		t.Errorf("last category %s, want %s", last.Slug, uncategorized)
	}

	kinds := map[string]int{}
	for _, p := range s.Projects {
		kinds[p.Kind]++
		if p.Body == "" {
			t.Errorf("project %s: пустое тело", p.Slug)
		}
		if p.Kind == "android" && !p.Closed() {
			t.Errorf("project %s: android с открытым кодом", p.Slug)
		}
		if p.Closed() && (len(p.Repos) > 0 || strings.Contains(string(p.Body), "github.com")) {
			t.Errorf("project %s: ссылки на код у закрытого проекта", p.Slug)
		}
	}
	if s.Projects[0].Slug != "prostoy-uchet" || !s.Projects[0].Closed() || s.Projects[0].Kind != "1c" {
		t.Errorf("first project %s (kind %s, source %s), want prostoy-uchet, 1c, closed", s.Projects[0].Slug, s.Projects[0].Kind, s.Projects[0].Source)
	}
	if kinds["android"] != 5 || kinds["platform"] != 2 || kinds["1c"] != 1 {
		t.Errorf("kinds %v", kinds)
	}
	for _, n := range s.News {
		if n.Draft {
			t.Errorf("news %s: draft без Options.Drafts", n.Slug)
		}
	}
	all, err := Load(contentDir(t), Options{Drafts: true})
	if err != nil {
		t.Fatal(err)
	}
	drafts := 0
	for _, n := range all.News {
		if n.Draft {
			drafts++
		}
	}
	if drafts == 0 || len(all.News)-drafts != len(s.News) {
		t.Errorf("news: %d всего, %d draft, %d без draft", len(all.News), drafts, len(s.News))
	}
	if got := s.Posts[0].OldPath(); got != "/2025/03/opencart-api/" {
		t.Errorf("OldPath %s", got)
	}
	for _, p := range s.Posts {
		if p.Body == "" || p.Description == "" || len(p.Categories) == 0 {
			t.Errorf("%s: пустое тело, описание или рубрики", p.OldPath())
		}
	}
	p, ok := s.Post("/2009/05/1s-rabotaet-v-windows-7/")
	if !ok || p.ID != 293 || p.Date.Format("2006-01-02T15:04:05Z07:00") != "2009-05-10T21:12:46+02:00" {
		t.Fatalf("post: %+v", p.Date)
	}
	if s.TagName("antivirus") != "антивирус" {
		t.Errorf("tag name %q", s.TagName("antivirus"))
	}
}

func TestLoadErrors(t *testing.T) {
	const tax = `{"categories":[{"slug":"raznoe","name":"Разное"}],"tags":[]}`
	post := func(date, slug, cat string, id int) string {
		return "---\ntitle: \"T\"\ndate: \"" + date + "\"\nslug: \"" + slug + "\"\nwp_id: " + fmt.Sprint(id) +
			"\ncategories: [\"" + cat + "\"]\ndescription: \"d\"\n---\n\nтекст\n"
	}
	okPost := post("2025-03-01T10:00:00+02:00", "a", "raznoe", 1)
	project := func(kind, extra, body string) string {
		return "---\ntitle: \"P\"\nkind: \"" + kind + "\"\nsummary: \"s\"\nsince: 2021\nstatus: \"active\"\n" + extra + "---\n\n" + body + "\n"
	}
	const repos = "repos: [\"https://github.com/ruslan-hut/x\"]\n"
	news := func(date, proj, extra string) string {
		return "---\ntitle: \"N\"\ndate: \"" + date + "\"\nproject: \"" + proj + "\"\n" + extra + "---\n\nтекст\n"
	}
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"ok, CRLF", map[string]string{"posts/2025/03/a.md": strings.ReplaceAll(okPost, "\n", "\r\n")}, ""},
		{"адрес не совпадает с путём", map[string]string{"posts/2025/04/a.md": okPost}, "не совпадает"},
		{"неизвестная рубрика", map[string]string{"posts/2025/03/a.md": post("2025-03-01T10:00:00+02:00", "a", "nope", 1)}, "нет рубрики"},
		{"повтор wp_id", map[string]string{"posts/2025/03/a.md": okPost, "posts/2025/03/b.md": post("2025-03-02T10:00:00+02:00", "b", "raznoe", 1)}, "wp_id 1"},
		{"нет front matter", map[string]string{"posts/2025/03/a.md": "просто текст"}, "нет front matter"},
		{"битый JSON", map[string]string{"posts/2025/03/a.md": "---\ntitle: T\n---\n"}, "front matter"},
		{"проект и новость ok", map[string]string{
			"posts/2025/03/a.md":       okPost,
			"projects/x.md":            project("service", repos+"posts: [\"/2025/03/a/\"]\n", "[статья](/2025/03/a/)"),
			"projects/app.md":          project("android", "images: [\"s.png\"]\n", "текст"),
			"media/projects/app/s.png": "png",
			"news/2026-01-02-x-v1.md":  news("2026-01-02", "x", "post: \"/2025/03/a/\"\ndraft: true\n"),
		}, ""},
		{"неизвестное поле", map[string]string{"projects/x.md": project("service", repos+"tags: []\n", "")}, "unknown field"},
		{"неизвестный kind", map[string]string{"projects/x.md": project("web", repos, "")}, "projects/x.md: kind"},
		{"нет repos", map[string]string{"projects/x.md": project("tool", "", "")}, "нужны repos"},
		{"android с repos", map[string]string{"projects/app.md": project("android", repos, "")}, "не должно быть repos"},
		{"android со ссылкой на github", map[string]string{"projects/app.md": project("android", "", "[код](https://github.com/ruslan-hut/app)")}, "projects/app.md: у проекта с закрытым кодом в тексте"},
		{"android с открытым кодом", map[string]string{"projects/app.md": project("android", "source: \"open\"\n", "")}, "только source: closed"},
		{"неизвестный source", map[string]string{"projects/x.md": project("service", repos+"source: \"shared\"\n", "")}, "source \"shared\""},
		{"закрытый с repos", map[string]string{"projects/x.md": project("1c", repos+"source: \"closed\"\n", "")}, "не должно быть repos"},
		{"закрытый со ссылкой на github", map[string]string{"projects/x.md": project("1c", "source: \"closed\"\n", "https://github.com/x/y")}, "в тексте ссылка на github.com"},
		{"отрицательный order", map[string]string{"projects/x.md": project("service", repos+"order: -1\n", "")}, "order -1"},
		{"закрытый 1c без repos ok", map[string]string{"projects/x.md": project("1c", "source: \"closed\"\norder: 1\n", "текст")}, ""},
		{"битая статья в posts", map[string]string{"projects/x.md": project("service", repos+"posts: [\"/2025/03/nope/\"]\n", "")}, "projects/x.md: нет статьи /2025/03/nope/"},
		{"битая статья в тексте", map[string]string{"projects/x.md": project("service", repos, "[см.](/2020/01/nope/)")}, "нет статьи /2020/01/nope/"},
		{"нет картинки из images", map[string]string{"projects/app.md": project("android", "images: [\"s.png\"]\n", "")}, "projects/app.md: нет картинки /media/projects/app/s.png"},
		{"нет картинки в тексте", map[string]string{"projects/x.md": project("service", repos, "![](/media/2020/01/x.png)")}, "нет картинки /media/2020/01/x.png"},
		{"moved_from ok", map[string]string{"projects/simple.md": project("1c", "source: \"closed\"\nmoved_from: [\"prostoy-uchet\"]\n", "т")}, ""},
		{"moved_from — slug другого проекта", map[string]string{
			"projects/x.md": project("1c", "source: \"closed\"\nmoved_from: [\"y\"]\n", "т"),
			"projects/y.md": project("1c", "source: \"closed\"\n", "т"),
		}, "moved_from y — это slug проекта y"},
		{"moved_from у двух проектов", map[string]string{
			"projects/x.md": project("1c", "source: \"closed\"\nmoved_from: [\"old\"]\n", "т"),
			"projects/y.md": project("1c", "source: \"closed\"\nmoved_from: [\"old\"]\n", "т"),
		}, "moved_from old уже у проекта x"},
		{"moved_from не slug", map[string]string{"projects/x.md": project("1c", "source: \"closed\"\nmoved_from: [\"Old\"]\n", "т")}, "не slug"},
		{"неизвестный project в новости", map[string]string{"news/2026-01-02-x.md": news("2026-01-02", "nope", "")}, "news/2026-01-02-x.md: нет проекта nope"},
		{"битая статья в новости", map[string]string{"news/2026-01-02-x.md": news("2026-01-02", "", "post: \"/2025/03/nope/\"\n")}, "news/2026-01-02-x.md: нет статьи"},
		{"дата новости не как в имени", map[string]string{"news/2026-01-02-x.md": news("2026-01-03", "", "")}, "не совпадает с именем файла"},
		{"страница без date", map[string]string{"pages/x.md": "---\ntitle: \"X\"\n---\n"}, "pages/x.md: front matter: нужны title, date"},
		{"страница с плохим именем", map[string]string{"pages/X_y.md": "---\ntitle: \"X\"\ndate: \"2020-01-01T00:00:00Z\"\n---\n"}, "только a-z"},
		{"страница с неизвестным lang", map[string]string{"pages/x.md": "---\ntitle: \"X\"\ndate: \"2020-01-01T00:00:00Z\"\nlang: \"de\"\n---\n"}, "lang \"de\""},
		{"страница с битой картинкой", map[string]string{"pages/x.md": "---\ntitle: \"X\"\ndate: \"2020-01-01T00:00:00Z\"\n---\n![](/media/nope.png)"}, "нет картинки /media/nope.png"},
		{"имя файла новости", map[string]string{"news/x.md": news("2026-01-02", "", "")}, "news/x.md: имя файла"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"taxonomy.json": tax, "posts/2025/03/a.md": okPost}
			maps.Copy(files, tt.files)
			for name, body := range files {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Load(dir, Options{})
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(filepath.ToSlash(err.Error()), tt.want)):
				t.Fatalf("error %v, want %q", err, tt.want)
			}
		})
	}
}

func TestDrafts(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"taxonomy.json":        `{"categories":[],"tags":[]}`,
		"posts/.keep":          "",
		"news/2026-01-01-a.md": "---\ntitle: \"A\"\ndate: \"2026-01-01\"\n---\n\nа\n",
		"news/2026-02-01-b.md": "---\ntitle: \"B\"\ndate: \"2026-02-01\"\ndraft: true\n---\n\nб\n",
		"news/2026-02-01-c.md": "---\ntitle: \"C\"\ndate: \"2026-02-01\"\ndraft: false\n---\n\nв\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		drafts bool
		want   []string
	}{
		{false, []string{"2026-02-01-c", "2026-01-01-a"}},
		{true, []string{"2026-02-01-b", "2026-02-01-c", "2026-01-01-a"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint("drafts=", tt.drafts), func(t *testing.T) {
			s, err := Load(dir, Options{Drafts: tt.drafts})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range s.News {
				got = append(got, n.Slug)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("news %v, want %v", got, tt.want)
			}
		})
	}
}
