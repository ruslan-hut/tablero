package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"tablero/internal/site"
)

var (
	warnKeyRe = regexp.MustCompile(`\s(/\S*|\d+|"[^"]*"|\S+\.\S+)`)
	wpNoiseRe = regexp.MustCompile(`(?is)<ins class="adsbygoogle".*?</ins>|<div id="_mcePaste".*?</div>|\[/?(caption|drain|wpfilebase)[^\]]*\]`)
)

// similarity is the share of WP text words found in our rendering (repeats counted).
type similarity struct {
	Words, Missing, Extra int
	MissingSample         []string
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func compare(wp, ours string) similarity {
	have := map[string]int{}
	for _, w := range words(ours) {
		have[w]++
	}
	var s similarity
	seen := map[string]bool{}
	for _, w := range words(wp) {
		s.Words++
		if have[w] > 0 {
			have[w]--
			continue
		}
		s.Missing++
		if !seen[w] && len(s.MissingSample) < 8 {
			seen[w] = true
			s.MissingSample = append(s.MissingSample, w)
		}
	}
	for _, n := range have {
		s.Extra += n
	}
	return s
}

func (s similarity) score() float64 {
	if s.Words == 0 {
		return 1
	}
	return 1 - float64(s.Missing)/float64(s.Words)
}

func writeReport(root string, done []*post, l *linker, rest map[int]rec) error {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }

	type low struct {
		p *post
		s similarity
	}
	var lows []low
	var total similarity
	for _, p := range done {
		src, err := os.ReadFile(filepath.Join(contentDir, p.File))
		if err != nil {
			return err
		}
		_, body, _ := strings.Cut(strings.TrimPrefix(string(src), "---\n"), "\n---\n")
		h, err := site.RenderMarkdown([]byte(body))
		if err != nil {
			return err
		}
		wp := plain(wpNoiseRe.ReplaceAllString(str(rest[p.ID]["content"].(map[string]any)["rendered"]), " "))
		s := compare(wp, plain(string(h)))
		total.Words += s.Words
		total.Missing += s.Missing
		if s.score() < 0.99 || s.Missing > 5 {
			lows = append(lows, low{p, s})
		}
	}
	sort.Slice(lows, func(i, j int) bool { return lows[i].s.score() < lows[j].s.score() })

	classic, gists := 0, 0
	for _, p := range done {
		if p.Classic {
			classic++
		}
		gists += p.Gists
	}
	var mediaSize int64
	filepath.Walk(filepath.Join(contentDir, "media"), func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			mediaSize += fi.Size()
		}
		return nil
	})

	w("# Конвертация WP → Markdown (этап 2)\n\n")
	w("Сгенерировано `go run ./tools/wp2md`. Источник — исходный `post_content` из `dump/sql/posts_content.json`;\n")
	w("статьи — `content/posts/YYYY/MM/slug.md` (адрес статьи тот же, что в WP), медиа — `content/media/` (`/media/…`).\n")
	w("Комментарии не переносятся (система комментариев — отдельно).\n\n")
	w("| Статей | Классический редактор | Gutenberg | Медиа скопировано | Объём медиа | Медиа не найдено | gist → ссылка |\n|---|---|---|---|---|---|---|\n")
	w("| %d | %d | %d | %d | %.1f MB | %d | %d |\n\n", len(done), classic, len(done)-classic, len(l.media), float64(mediaSize)/(1<<20), len(l.missing), gists)

	w("## Сверка текста с WordPress\n\n")
	w("Слова из `content.rendered` стенда (без рекламы, скрытых `_mcePaste` и нераскрытых шорткодов) ищутся в HTML,\n")
	w("который сервер tablero получит из Markdown (тот же goldmark). Всего слов %d, не найдено %d (%.2f%%).\n\n",
		total.Words, total.Missing, 100*float64(total.Missing)/float64(max(total.Words, 1)))
	if len(lows) == 0 {
		w("Статей с потерями текста нет.\n")
	} else {
		w("Статьи, где не найдено больше 5 слов или 1%%:\n\n| Статья | Слов | Не найдено | Примеры |\n|---|---|---|---|\n")
		for _, x := range lows {
			w("| [%s](%s) | %d | %d | %s |\n", cell(x.p.Title), x.p.Path, x.s.Words, x.s.Missing, strings.Join(x.s.MissingSample, " "))
		}
	}

	kinds := map[string]map[int]bool{}
	details := map[string]map[string]bool{}
	for _, p := range done {
		for _, wr := range p.Warnings {
			k := strings.TrimSpace(warnKeyRe.ReplaceAllString(wr, " …"))
			if kinds[k] == nil {
				kinds[k], details[k] = map[int]bool{}, map[string]bool{}
			}
			kinds[k][p.ID] = true
			details[k][wr] = true
		}
	}
	w("\n## Предупреждения\n\n")
	if len(kinds) == 0 {
		w("Нет.\n")
	}
	keys := make([]string, 0, len(kinds))
	for k := range kinds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ids := make([]int, 0, len(kinds[k]))
		for id := range kinds[k] {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		ds := make([]string, 0, len(details[k]))
		for d := range details[k] {
			ds = append(ds, d)
		}
		sort.Strings(ds)
		w("### %s — %d %s\n\nid: %s\n\n", k, len(ids), plural(len(ids)), strings.Trim(fmt.Sprint(ids), "[]"))
		for i, d := range ds {
			if i == 30 {
				w("- … ещё %d\n", len(ds)-30)
				break
			}
			w("- %s\n", d)
		}
		w("\n")
	}
	if len(l.missing) > 0 {
		w("## Медиа, которых нет ни в архиве, ни в скачанном\n\n")
		var ms []string
		for m := range l.missing {
			ms = append(ms, m)
		}
		sort.Strings(ms)
		for _, m := range ms {
			w("- `wp-content/%s`\n", m)
		}
	}
	return os.WriteFile(filepath.Join(root, "docs", "convert.md"), []byte(b.String()), 0o644)
}

func plural(n int) string {
	n %= 100
	if n >= 11 && n <= 14 {
		return "статей"
	}
	switch n % 10 {
	case 1:
		return "статья"
	case 2, 3, 4:
		return "статьи"
	}
	return "статей"
}

func cell(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
