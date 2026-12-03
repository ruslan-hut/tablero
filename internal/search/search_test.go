package search

import (
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tablero/internal/site"
)

var now = time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)

func date(y int) time.Time { return time.Date(y, 6, 1, 0, 0, 0, 0, time.UTC) }

func synthetic() *site.Site {
	return &site.Site{
		Posts: []site.Post{
			{Slug: "body-new", Title: "Заметки", Date: date(2024), Body: "<p>Здесь про Multipart запросы.</p>"},
			{Slug: "title-old", Title: "Multipart это просто", Date: date(2010), Body: "<p>Текст без слова.</p>"},
			{Slug: "same-old", Title: "Ёлка", Date: date(2009), Body: "<p>одинаковое</p>"},
			{Slug: "same-new", Title: "Елка", Date: date(2023), Body: "<p>одинаковое</p>"},
			{Slug: "tagged", Title: "Про теги", Date: date(2015), Tags: []string{"golang"}, Body: "<p>ничего</p>"},
			{Slug: "special", Title: "Спецсимволы", Date: date(2012),
				Body: "<p>Пример &lt;script&gt;alert(1)&lt;/script&gt; и шаблон .* и 100% готово</p>" +
					"<script>var hidden = 'скрытый';</script><style>.x{color:red}</style>" +
					"<pre><code>строка один\nстрока два\n\n\nстрока три</code></pre><p>Конец &amp; всё</p>"},
		},
		Projects: []site.Project{
			{Slug: "agent", Title: "Агент", Summary: "Обмен с 1С", Stack: []string{"Kotlin", "Room"}, Body: "<p>Android клиент</p>"},
		},
		News: []site.News{
			{Slug: "2026-11-22-novyj-sajt", Title: "Новый сайт", Date: now, Body: "<p>Запустили поиск по Multipart</p>"},
		},
	}
}

func paths(r Result) []string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

func TestSearchSynthetic(t *testing.T) {
	ix := build(synthetic(), now)
	tests := []struct {
		name  string
		q     string
		want  []string // exact hit paths in order; nil means no hits
		total int
	}{
		{"empty", "", nil, 0},
		{"blank", " \t\n ", nil, 0},
		{"title beats body and freshness", "multipart",
			[]string{"archive/2010/06/title-old.md", "news/2026-11-22-novyj-sajt.md", "archive/2024/06/body-new.md"}, 3},
		{"case insensitive cyrillic", "МУЛЬТИ", nil, 0},
		{"cyrillic upper", "ЗАМЕТКИ", []string{"archive/2024/06/body-new.md"}, 1},
		{"yo equals ye, newer wins", "ёлка", []string{"archive/2023/06/same-new.md", "archive/2009/06/same-old.md"}, 2},
		{"ye finds yo", "елка", []string{"archive/2023/06/same-new.md", "archive/2009/06/same-old.md"}, 2},
		{"all terms required", "multipart просто", []string{"archive/2010/06/title-old.md"}, 1},
		{"missing term", "multipart отсутствует", nil, 0},
		{"short terms ignored", "multipart я", []string{"archive/2010/06/title-old.md", "news/2026-11-22-novyj-sajt.md", "archive/2024/06/body-new.md"}, 3},
		{"only short terms", "я ы", nil, 0},
		{"single short term", "%", []string{"archive/2012/06/special.md"}, 1},
		{"script literal", "<script>", []string{"archive/2012/06/special.md"}, 1},
		{"regex metachars literal", ".*", []string{"archive/2012/06/special.md"}, 1},
		{"regex no wildcard", "s.*t", nil, 0},
		{"script contents dropped", "скрытый", nil, 0},
		{"style dropped", "color", nil, 0},
		{"entity decoded", "конец &", []string{"archive/2012/06/special.md"}, 1},
		{"phrase", `"Multipart это"`, []string{"archive/2010/06/title-old.md"}, 1},
		{"phrase no match", `"это multipart"`, nil, 0},
		{"unbalanced quote", `"multipart`, nil, 0},
		{"tag name", "golang", []string{"archive/2015/06/tagged.md"}, 1},
		{"project stack", "kotlin", []string{"projects/agent.md"}, 1},
		{"project summary", "1с", []string{"projects/agent.md"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := ix.Search(tt.q, 1, 0)
			if got := paths(r); !slices.Equal(got, tt.want) || r.Total != tt.total {
				t.Errorf("Search(%q) = %v total %d, want %v total %d", tt.q, got, r.Total, tt.want, tt.total)
			}
			if strings.TrimSpace(tt.q) == "" && (r.Query != "" || r.Page != 0 || r.Pages != 0) {
				t.Errorf("Search(%q) = %+v, want zero Result", tt.q, r)
			}
		})
	}
}

func TestHighlight(t *testing.T) {
	ix := build(synthetic(), now)
	tests := []struct {
		q         string
		title     template.HTML
		lineN     int
		lineText  template.HTML
		forbidden string
	}{
		{"<script>", "Спецсимволы", 1, "Пример <mark>&lt;script&gt;</mark>alert(1)&lt;/script&gt; и шаблон .* и 100% готово", "<script>"},
		{"ёлка", "<mark>Елка</mark>", 0, "", ""},
		{"ЁЛКА ЕЛ", "<mark>Елка</mark>", 0, "", ""},
		{"СТРОКА три", "Спецсимволы", 2, "<mark>строка</mark> один", ""},
		{"multipart", "<mark>Multipart</mark> это просто", 0, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			r := ix.Search(tt.q, 1, 0)
			if len(r.Hits) == 0 {
				t.Fatalf("Search(%q): no hits", tt.q)
			}
			h := r.Hits[0]
			if h.Title != tt.title {
				t.Errorf("title = %q, want %q", h.Title, tt.title)
			}
			if tt.lineN > 0 {
				if len(h.Lines) == 0 || h.Lines[0].N != tt.lineN || h.Lines[0].Text != tt.lineText {
					t.Errorf("lines = %+v, want first %d %q", h.Lines, tt.lineN, tt.lineText)
				}
			}
			for _, l := range h.Lines {
				if tt.forbidden != "" && strings.Contains(string(l.Text), tt.forbidden) {
					t.Errorf("line %d not escaped: %q", l.N, l.Text)
				}
			}
		})
	}
}

func TestPlainLines(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"<p>a\nb</p><p>c</p>", []string{"a b", "c"}},
		{"<pre><code>x\n\n\n  y</code></pre>", []string{"x", "y"}},
		{"<p>1 &lt; 2 &amp;&amp; <b>bold</b></p><!-- c --><br>z", []string{"1 < 2 && bold", "z"}},
		{"<SCRIPT type=x>no</SCRIPT>ok", []string{"ok"}},
		{"a < b", []string{"a < b"}},
		{"<script>unterminated", nil},
	}
	for _, tt := range tests {
		if got := plainLines(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("plainLines(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSnippetTrim(t *testing.T) {
	long := strings.Repeat("слово ", 100) + "Цель " + strings.Repeat("хвост ", 100)
	s := &site.Site{Posts: []site.Post{{Slug: "long", Title: "x", Date: date(2020), Body: template.HTML("<p>" + long + "</p>")}}}
	r := build(s, now).Search("цель", 1, 0)
	if len(r.Hits) != 1 || len(r.Hits[0].Lines) != 1 {
		t.Fatalf("hits = %+v", r.Hits)
	}
	txt := string(r.Hits[0].Lines[0].Text)
	if !strings.Contains(txt, "<mark>Цель</mark>") || !strings.HasPrefix(txt, "…") || !strings.HasSuffix(txt, "…") {
		t.Errorf("snippet = %q", txt)
	}
	if n := len([]rune(strings.NewReplacer("<mark>", "", "</mark>", "").Replace(txt))); n > snippetLen+2 {
		t.Errorf("snippet is %d runes", n)
	}
}

func TestPagination(t *testing.T) {
	s := &site.Site{}
	for i := range 45 {
		s.Posts = append(s.Posts, site.Post{Slug: fmt.Sprintf("p%02d", i), Title: "общий", Date: date(2000 + i%20), Body: "<p>текст</p>"})
	}
	ix := build(s, now)
	tests := []struct {
		page, per       int
		wantPage, pages int
		hits            int
	}{
		{1, 20, 1, 3, 20},
		{3, 20, 3, 3, 5},
		{0, 20, 1, 3, 20},
		{-5, 20, 1, 3, 20},
		{99, 20, 3, 3, 5},
		{1, 0, 1, 3, 20},
		{1, -1, 1, 3, 20},
		{2, 45, 1, 1, 45},
		{1, 100, 1, 1, 45},
		{5, 10, 5, 5, 5},
	}
	for _, tt := range tests {
		r := ix.Search("общий", tt.page, tt.per)
		if r.Total != 45 || r.Page != tt.wantPage || r.Pages != tt.pages || len(r.Hits) != tt.hits {
			t.Errorf("page %d per %d: total %d page %d/%d hits %d, want page %d/%d hits %d",
				tt.page, tt.per, r.Total, r.Page, r.Pages, len(r.Hits), tt.wantPage, tt.pages, tt.hits)
		}
	}
	if r := ix.Search("нет такого", 3, 10); r.Total != 0 || r.Page != 0 || r.Pages != 0 || r.Hits != nil {
		t.Errorf("no match = %+v", r)
	}
	all := ix.Search("общий", 1, 100).Hits
	for i := 1; i < len(all); i++ {
		if all[i].Date.After(all[i-1].Date) {
			t.Fatalf("hit %d (%s) newer than %d (%s)", i, all[i].Date, i-1, all[i-1].Date)
		}
	}
}

// contentDir is the content clone: $TABLERO_CONTENT or ../tablero-content next to the repo.
var contentDir = func() string {
	if d := os.Getenv("TABLERO_CONTENT"); d != "" {
		return d
	}
	return filepath.Join("..", "..", "..", "tablero-content")
}()

func loadContent(t testing.TB) *site.Site {
	t.Helper()
	if _, err := os.Stat(filepath.Join(contentDir, "taxonomy.json")); err != nil {
		t.Skipf("no content clone at %s", contentDir)
	}
	s, err := site.Load(contentDir, site.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRealContent(t *testing.T) {
	s := loadContent(t)
	start := time.Now()
	ix := Build(s)
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("Build took %s", d)
	}
	tests := []struct {
		q         string
		firstURL  string
		firstKind string
	}{
		{"multipart", "/2025/01/multipart-eto-prosto/", "post"},
		{"MULTIPART это", "/2025/01/multipart-eto-prosto/", "post"},
		{`"multipart это"`, "/2025/01/multipart-eto-prosto/", "post"},
	}
	for _, tt := range tests {
		r := ix.Search(tt.q, 1, 0)
		if len(r.Hits) == 0 || r.Hits[0].URL != tt.firstURL || r.Hits[0].Kind != tt.firstKind {
			t.Errorf("Search(%q) first = %v, want %s", tt.q, paths(r), tt.firstURL)
			continue
		}
		if h := r.Hits[0]; h.Path != "archive/2025/01/multipart-eto-prosto.md" || tt.q == "multipart" && len(h.Lines) == 0 {
			t.Errorf("hit = %+v", h)
		}
	}
	for _, q := range []string{"1С", "<script>", ".*", "%", "android"} {
		r := ix.Search(q, 1, 0)
		for _, h := range r.Hits {
			for _, l := range h.Lines {
				if strings.Contains(string(l.Text), "<script") || l.N < 1 {
					t.Errorf("Search(%q) %s line %d = %q", q, h.Path, l.N, l.Text)
				}
			}
		}
		t.Logf("%q: %d hits", q, r.Total)
	}
}

func BenchmarkBuild(b *testing.B) {
	s := loadContent(b)
	for b.Loop() {
		Build(s)
	}
}

func BenchmarkSearch(b *testing.B) {
	ix := Build(loadContent(b))
	for b.Loop() {
		ix.Search("1с запрос", 1, 20)
	}
}
