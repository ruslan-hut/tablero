package main

import (
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// liveCounts reads X-WP-Total from the public REST API of the live site (no auth).
type liveCounts struct {
	At     string         `json:"at"`
	Counts map[string]int `json:"counts"`
}

func checkLive(c *config) error {
	routes := []string{"posts", "pages", "media", "categories", "tags", "comments"}
	lc := liveCounts{At: time.Now().UTC().Format(time.RFC3339), Counts: map[string]int{}}
	for _, r := range routes {
		req, err := newRequest(http.MethodHead, liveBase+"/wp-json/wp/v2/"+r+"?per_page=1")
		if err != nil {
			return err
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		n, err := strconv.Atoi(resp.Header.Get("X-WP-Total"))
		if err != nil {
			return fmt.Errorf("%s: %s, нет X-WP-Total", r, resp.Status)
		}
		lc.Counts[r] = n
		log.Printf("live: %s %d", r, n)
		time.Sleep(time.Duration(c.pause) * time.Millisecond)
	}
	if err := writeJSON(c.path("dump", "live", "counts.json"), lc); err != nil {
		return err
	}

	wxr, err := countWXR(c)
	if err != nil {
		return err
	}
	return writeJSON(c.path("dump", "json", "wxr_counts.json"), wxr)
}

const wpNS = "http://wordpress.org/export/1.2/"

type wxrItem struct {
	PostType string `xml:"http://wordpress.org/export/1.2/ post_type"`
	Status   string `xml:"http://wordpress.org/export/1.2/ status"`
	Comments []struct {
		ID       int    `xml:"http://wordpress.org/export/1.2/ comment_id"`
		Approved string `xml:"http://wordpress.org/export/1.2/ comment_approved"`
		Type     string `xml:"http://wordpress.org/export/1.2/ comment_type"`
	} `xml:"http://wordpress.org/export/1.2/ comment"`
}

// wxrCounts counts items in the standard WP export: "type/status" and "comment:type/approved".
type wxrCounts struct {
	File  string         `json:"file"`
	Items map[string]int `json:"items"`
	Terms map[string]int `json:"terms"`
}

func countWXR(c *config) (*wxrCounts, error) {
	res, _, err := parseWXR(c)
	if err == nil {
		log.Printf("wxr: %v %v", res.Items, res.Terms)
	}
	return res, err
}

// wxrCommentIDs maps comment_id → comment_approved from the WXR.
func wxrCommentIDs(c *config) (map[int]string, error) {
	_, ids, err := parseWXR(c)
	return ids, err
}

func parseWXR(c *config) (*wxrCounts, map[int]string, error) {
	files, _ := filepath.Glob(c.path("dump", "backup", "*.xml"))
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("нет dump/backup/*.xml")
	}
	f, err := os.Open(files[0])
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	ids := map[int]string{}
	res := &wxrCounts{File: filepath.Base(files[0]), Items: map[string]int{}, Terms: map[string]int{}}
	dec := xml.NewDecoder(f)
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case se.Name.Local == "item":
			var it wxrItem
			if err := dec.DecodeElement(&it, &se); err != nil {
				return nil, nil, err
			}
			res.Items[it.PostType+"/"+it.Status]++
			for _, cm := range it.Comments {
				typ := cm.Type
				if typ == "" {
					typ = "comment"
				}
				res.Items["comment:"+typ+"/"+cm.Approved]++
				ids[cm.ID] = cm.Approved
			}
		case se.Name.Space == wpNS && (se.Name.Local == "category" || se.Name.Local == "tag" || se.Name.Local == "term"):
			res.Terms[se.Name.Local]++
		}
	}
	return res, ids, nil
}
