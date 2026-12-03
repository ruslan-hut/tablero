// Command wpfiles moves the WP-Filebase files kept after the stage 4 review into the download
// archive (<data_dir>/files): content from the site archive dump/backup/site (md5 checked against
// the plugin's table), title, group, version, description and date from dump/sql/wpfb_files.json,
// the access level from -keep. The rest of the old files are left out; their addresses answer 410.
//
//	go run ./tools/wpfiles -data data      # the stage 4 decision is the default -keep
package main

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tablero/internal/files"
)

type wpfb struct {
	ID          json.Number `json:"file_id"`
	Path        string      `json:"file_path"`
	Title       string      `json:"file_display_name"`
	Version     string      `json:"file_version"`
	Description string      `json:"file_description"`
	Date        string      `json:"file_date"`
	Hash        string      `json:"file_hash"`
	Category    string      `json:"file_category_name"`
}

var (
	tagRe   = regexp.MustCompile(`<[^>]*>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// clean turns the plugin's HTML description into one line of text.
func clean(s string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(tagRe.ReplaceAllString(s, "")), " "))
}

func main() {
	root := flag.String("root", ".", "tablero repo (dump/)")
	data := flag.String("data", "data", "tablero data_dir")
	keep := flag.String("keep", "2=registered,6=registered,8=registered,10=simple", "id=access of the WP-Filebase files to keep")
	flag.Parse()

	want := map[int]string{}
	for _, kv := range strings.Split(*keep, ",") {
		k, v, _ := strings.Cut(kv, "=")
		id, err := strconv.Atoi(k)
		if err != nil {
			log.Fatalf("-keep %q", kv)
		}
		want[id] = v
	}
	b, err := os.ReadFile(filepath.Join(*root, "dump/sql/wpfb_files.json"))
	if err != nil {
		log.Fatal(err)
	}
	var rows []wpfb
	if err := json.Unmarshal(b, &rows); err != nil {
		log.Fatal(err)
	}
	store, err := files.Open(filepath.Join(*data, "files"))
	if err != nil {
		log.Fatal(err)
	}
	done := 0
	for _, r := range rows {
		id, _ := strconv.Atoi(r.ID.String())
		access, ok := want[id]
		if !ok {
			continue
		}
		delete(want, id)
		src := filepath.Join(*root, "dump/backup/site/wp-content/uploads/filebase", filepath.FromSlash(r.Path))
		content, err := os.ReadFile(src)
		if err != nil {
			log.Fatalf("wpfb %d: %v", id, err)
		}
		if sum := md5.Sum(content); r.Hash != "" && hex.EncodeToString(sum[:]) != r.Hash {
			log.Fatalf("wpfb %d: md5 differs from wp_wpfb_files", id)
		}
		e := files.Entry{Path: r.Path, Title: clean(r.Title), Group: clean(r.Category), Version: r.Version,
			Description: clean(r.Description), Date: r.Date[:10], Access: access, WPID: id}
		e, err = store.Put(e, content, true)
		if err != nil {
			log.Fatalf("wpfb %d: %v", id, err)
		}
		done++
		fmt.Printf("wpfiles: %-8s %-40s %9d  sha256 %s…\n", e.Access, e.Path, e.Size, e.SHA256[:12])
	}
	for id := range want {
		log.Fatalf("wpfb %d: not in wpfb_files.json", id)
	}
	fmt.Printf("wpfiles: %d files in %s\n", done, filepath.Join(*data, "files"))
}
