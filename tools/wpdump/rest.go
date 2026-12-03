package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
)

// commentFields leaves out email, IP, user agent and avatars (an email hash).
const commentFields = "id,post,parent,author_name,author_url,date,date_gmt,content,link,status,type"

type restQuery struct {
	file   string
	route  string
	params []url.Values
}

func dumpREST(c *config) error {
	auth, err := os.ReadFile(c.path(c.auth))
	if err != nil {
		return fmt.Errorf("нет %s — поднять стенд: docker compose -f compose.wp.yml up -d: %w", c.auth, err)
	}
	login, pass, ok := strings.Cut(strings.TrimSpace(string(auth)), ":")
	if !ok {
		return fmt.Errorf("%s: ожидается login:password", c.auth)
	}

	q := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	var comments []url.Values
	for _, st := range []string{"approve", "hold", "spam", "trash"} {
		for _, typ := range []string{"comment", "pingback", "trackback"} {
			comments = append(comments, q("status", st, "type", typ, "_fields", commentFields))
		}
	}
	queries := []restQuery{
		{"posts.json", "posts", []url.Values{q("status", "any"), q("status", "trash")}},
		{"pages.json", "pages", []url.Values{q("status", "any"), q("status", "trash")}},
		{"media.json", "media", []url.Values{q(), q("status", "private,trash")}},
		{"categories.json", "categories", []url.Values{q()}},
		{"tags.json", "tags", []url.Values{q()}},
		{"comments.json", "comments", comments},
	}

	for _, rq := range queries {
		seen := map[float64]bool{}
		var all []map[string]any
		for _, p := range rq.params {
			items, err := fetchAll(c.wpURL, rq.route, p, login, pass)
			if err != nil {
				return err
			}
			for _, it := range items {
				id, _ := it["id"].(float64)
				if seen[id] {
					continue
				}
				seen[id] = true
				delete(it, "_links")
				all = append(all, it)
			}
		}
		sort.Slice(all, func(i, j int) bool { return all[i]["id"].(float64) < all[j]["id"].(float64) })
		if err := writeJSON(c.path("dump", "json", rq.file), all); err != nil {
			return err
		}
		log.Printf("rest: %s %d", rq.file, len(all))
	}
	return nil
}

func fetchAll(base, route string, params url.Values, login, pass string) ([]map[string]any, error) {
	var out []map[string]any
	for page, pages := 1, 1; page <= pages; page++ {
		p := url.Values{}
		for k, v := range params {
			p[k] = v
		}
		p.Set("per_page", "100")
		p.Set("page", strconv.Itoa(page))
		p.Set("orderby", "id")
		p.Set("order", "asc")
		u := base + "/wp-json/wp/v2/" + route + "?" + p.Encode()

		req, err := newRequest(http.MethodGet, u)
		if err != nil {
			return nil, err
		}
		req.SetBasicAuth(login, pass)
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		var items []map[string]any
		err = json.NewDecoder(resp.Body).Decode(&items)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
		}
		if err != nil {
			return nil, fmt.Errorf("GET %s: %w", u, err)
		}
		if n, err := strconv.Atoi(resp.Header.Get("X-WP-TotalPages")); err == nil {
			pages = n
		}
		out = append(out, items...)
	}
	return out, nil
}
