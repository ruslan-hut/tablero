// Command wpdump exports the old WordPress site of programmer.com.ua:
// REST of the local stand, SQL tables from the backup, a cross-check with the live site,
// media and downloads, the address map and the inventory in docs/.
//
//	go run ./tools/wpdump all          # everything in order
//	go run ./tools/wpdump media files docs   # single steps: rest sql live media files docs
//
// A rerun downloads nothing twice: whatever is in dump/media,
// dump/files or the site archive dump/backup/site is taken from there.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

const liveBase = "https://programmer.com.ua"

type config struct {
	root     string
	wpURL    string
	wpPublic string
	auth     string
	compose  string
	pause    int
}

func (c *config) path(p ...string) string {
	return filepath.Join(append([]string{c.root}, p...)...)
}

func main() {
	var c config
	flag.StringVar(&c.root, "root", ".", "tablero repo root")
	flag.StringVar(&c.wpURL, "wp", "http://127.0.0.1:8081", "stand address for requests")
	flag.StringVar(&c.wpPublic, "wp-public", "http://localhost:8081", "stand address after search-replace")
	flag.StringVar(&c.auth, "auth", "dump/stand/auth", "login:app-password file")
	flag.StringVar(&c.compose, "compose", "compose.wp.yml", "compose file of the stand")
	flag.IntVar(&c.pause, "pause", 400, "pause between requests to the live site, ms")
	flag.Parse()

	steps := map[string]func(*config) error{
		"rest":  dumpREST,
		"sql":   dumpSQL,
		"live":  checkLive,
		"media": syncMedia,
		"files": syncFiles,
		"docs":  writeDocs,
	}
	order := []string{"rest", "sql", "live", "media", "files", "docs"}

	run := flag.Args()
	if len(run) == 1 && run[0] == "all" {
		run = order
	}
	for _, s := range run {
		if _, ok := steps[s]; !ok {
			run = nil
		}
	}
	if len(run) == 0 {
		fmt.Fprintf(os.Stderr, "usage: wpdump [flags] all | шаги из %v\n", order)
		os.Exit(2)
	}
	for _, s := range run {
		log.Printf("== %s", s)
		if err := steps[s](&c); err != nil {
			log.Fatalf("%s: %v", s, err)
		}
	}
}
