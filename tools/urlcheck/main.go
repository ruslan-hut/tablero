// Command urlcheck requests every old address of docs/urls.csv from a running tablero and prints
// what they answer, per address type: 200, 301→200, 302→200, 401/403 (a protected file: the page
// asks to sign in or for the special access), 410, 404 or anything else.
// Redirects are followed (up to 5) on the same server. Exit status 1 if any address ends in 404
// or in an unexpected status.
//
//	go run ./tools/urlcheck -base http://localhost:8091
//	go run ./tools/urlcheck -base https://programmer.com.ua
//	go run ./tools/urlcheck -base https://<other-host> -host programmer.com.ua   # a copy before a DNS switch
//
// -content reads redirects.json of a content clone: a removed post (and its feed/) must answer 301
// and land on its target, else it counts as "other".
//
//	go run ./tools/urlcheck -base https://programmer.com.ua -content ../tablero-content
//
// -host sends that Host header to the -base server (TLS still checks the -base name, -k skips the
// check), and redirects to the -host name are followed on the same server.
package main

import (
	"crypto/tls"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"tablero/internal/site"
)

type result struct {
	kind, url, outcome, final string
}

func main() {
	base := flag.String("base", "http://localhost:8080", "server to check")
	file := flag.String("csv", "docs/urls.csv", "address map")
	workers := flag.Int("n", 8, "parallel requests")
	verbose := flag.Bool("v", false, "list every address that answers 401/403 or 410")
	host := flag.String("host", "", "Host header for every request (the production name served by -base); redirects to it stay on -base")
	insecure := flag.Bool("k", false, "do not verify the TLS certificate of -base")
	content := flag.String("content", "", "content clone whose redirects.json lists the removed posts")
	flag.Parse()

	removed := map[string]string{}
	if *content != "" {
		r, err := site.ParseRedirects(os.DirFS(*content))
		if err != nil {
			log.Fatal(err)
		}
		for _, p := range r.Posts {
			to, _, _ := strings.Cut(p.To, "#")
			removed[p.From] = to
		}
	}

	f, err := os.Open(*file)
	if err != nil {
		log.Fatal(err)
	}
	rows, err := csv.NewReader(f).ReadAll()
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	b, err := url.Parse(strings.TrimRight(*base, "/"))
	if err != nil {
		log.Fatal(err)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if *insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	jobs := make(chan []string)
	results := make(chan result)
	var wg sync.WaitGroup
	for range *workers {
		wg.Go(func() {
			for row := range jobs {
				outcome, final := check(client, b, *host, row[1])
				from := row[1]
				if row[0] == "post-feed" {
					from = strings.TrimSuffix(from, "feed/")
				}
				if to, ok := removed[from]; ok && (row[0] == "post" || row[0] == "post-feed") &&
					(outcome != "301→200" || final != to) {
					outcome, final = "other", final+", want 301 → "+to
				}
				results <- result{kind: row[0], url: row[1], outcome: outcome, final: final}
			}
		})
	}
	go func() {
		for _, row := range rows[1:] {
			jobs <- row
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()

	counts := map[string]map[string]int{}
	var all []result
	for r := range results {
		if counts[r.kind] == nil {
			counts[r.kind] = map[string]int{}
		}
		counts[r.kind][r.outcome]++
		all = append(all, r)
	}

	cols := []string{"200", "301→200", "302→200", "401/403", "410", "404", "other"}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "type\t"+strings.Join(cols, "\t")+"\ttotal\t")
	total := map[string]int{}
	kinds := make([]string, 0, len(counts))
	for k := range counts {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	for _, k := range kinds {
		line, n := k, 0
		for _, c := range cols {
			line += fmt.Sprintf("\t%d", counts[k][c])
			n += counts[k][c]
			total[c] += counts[k][c]
		}
		fmt.Fprintf(tw, "%s\t%d\t\n", line, n)
	}
	line, n := "всего", 0
	for _, c := range cols {
		line += fmt.Sprintf("\t%d", total[c])
		n += total[c]
	}
	fmt.Fprintf(tw, "%s\t%d\t\n", line, n)
	tw.Flush()

	slices.SortFunc(all, func(a, b result) int { return strings.Compare(a.kind+a.url, b.kind+b.url) })
	bad := 0
	for _, r := range all {
		switch r.outcome {
		case "404", "other":
			bad++
			fmt.Printf("%s %s %s → %s\n", r.outcome, r.kind, r.url, r.final)
		case "410", "401/403":
			if *verbose {
				fmt.Printf("%s %s %s\n", r.outcome, r.kind, r.url)
			}
		}
	}
	if bad > 0 {
		os.Exit(1)
	}
}

// check requests u on base and follows redirects; outcome is one of the table columns.
func check(c *http.Client, base *url.URL, host, u string) (outcome, final string) {
	ref, err := url.Parse(u)
	if err != nil {
		return "other", err.Error()
	}
	cur := base.ResolveReference(ref)
	var first int
	for range 6 {
		req, err := http.NewRequest(http.MethodGet, cur.String(), nil)
		if err != nil {
			return "other", err.Error()
		}
		if host != "" {
			req.Host = host
		}
		res, err := c.Do(req)
		if err != nil {
			return "other", err.Error()
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if first == 0 {
			first = res.StatusCode
		}
		switch res.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound:
			loc, err := cur.Parse(res.Header.Get("Location"))
			if err == nil && host != "" && loc.Host == host {
				// An absolute redirect to the production name: same server, keep checking on -base.
				loc.Scheme, loc.Host = base.Scheme, base.Host
			}
			if err != nil || loc.Host != base.Host {
				return "other", res.Header.Get("Location")
			}
			cur = loc
			continue
		case http.StatusOK:
			switch first {
			case http.StatusOK:
				return "200", cur.RequestURI()
			case http.StatusMovedPermanently:
				return "301→200", cur.RequestURI()
			case http.StatusFound:
				return "302→200", cur.RequestURI()
			}
		case http.StatusGone:
			if first == http.StatusGone || first == http.StatusMovedPermanently {
				return "410", cur.RequestURI()
			}
		case http.StatusUnauthorized, http.StatusForbidden:
			if first == res.StatusCode || first == http.StatusMovedPermanently {
				return "401/403", cur.RequestURI()
			}
		case http.StatusNotFound:
			return "404", cur.RequestURI()
		}
		return "other", fmt.Sprintf("%d (first %d) %s", res.StatusCode, first, cur.RequestURI())
	}
	return "other", "redirect loop"
}
