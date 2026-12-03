package main

import (
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// mediaFile is one attachment file: the main one (source_url) or the original before -scaled.
type mediaFile struct {
	ID          int    `json:"id"`
	Rel         string `json:"rel"`
	Role        string `json:"role"`
	Archive     bool   `json:"archive"`
	Downloaded  bool   `json:"downloaded"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	MD5Archive  string `json:"md5_archive,omitempty"`
	MD5Download string `json:"md5_download,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Match       *bool  `json:"md5_match,omitempty"`
}

type mediaSummary struct {
	Attachments      int  `json:"attachments"`
	Files            int  `json:"files"`
	FromArchive      int  `json:"from_archive"`
	Downloaded       int  `json:"downloaded"`
	Missing          int  `json:"missing"`
	MD5Compared      int  `json:"md5_compared"`
	MD5Mismatch      int  `json:"md5_mismatch"`
	ArchivePresent   bool `json:"archive_present"`
	AttachmentsWhole int  `json:"attachments_complete"`
}

type mediaManifest struct {
	Summary mediaSummary `json:"summary"`
	Files   []mediaFile  `json:"files"`
}

const uploadsPrefix = "/wp-content/uploads/"

func mediaRels(m map[string]any) [][2]string {
	src, _ := m["source_url"].(string)
	rel := ""
	if i := strings.Index(src, uploadsPrefix); i >= 0 {
		rel = src[i+len(uploadsPrefix):]
	}
	if det, ok := m["media_details"].(map[string]any); ok {
		// Old attachments have file as an absolute path on the old hosting.
		if f, ok := det["file"].(string); ok && f != "" && !strings.HasPrefix(f, "/") {
			rel = f
		}
	}
	if rel == "" {
		return nil
	}
	out := [][2]string{{rel, "main"}}
	if det, ok := m["media_details"].(map[string]any); ok {
		if orig, ok := det["original_image"].(string); ok && orig != "" {
			out = append(out, [2]string{path.Join(path.Dir(rel), orig), "original"})
		}
	}
	return out
}

func escapePath(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func syncMedia(c *config) error {
	var items []map[string]any
	if err := readJSON(c.path("dump", "json", "media.json"), &items); err != nil {
		return err
	}
	archiveDir := c.path(siteRoot, "wp-content", "uploads")
	// Known error answers (404) from a previous run are not requested again.
	prev := map[string]int{}
	var old mediaManifest
	if err := readJSON(c.path("dump", "json", "media_files.json"), &old); err == nil {
		for _, f := range old.Files {
			prev[f.Rel] = f.HTTPStatus
		}
	}
	man := mediaManifest{Summary: mediaSummary{Attachments: len(items), ArchivePresent: dirHasFiles(archiveDir)}}

	for _, it := range items {
		id := int(it["id"].(float64))
		complete := true
		for _, r := range mediaRels(it) {
			mf := mediaFile{ID: id, Rel: r[0], Role: r[1]}
			arch := archiveDir + "/" + r[0]
			dl := c.path("dump", "media", r[0])

			if fileExists(arch) {
				mf.Archive = true
				mf.MD5Archive, mf.Size, _ = md5File(arch)
			}
			if st := prev[r[0]]; st != 0 && st != http.StatusOK {
				mf.HTTPStatus = st
			} else if !mf.Archive && !fileExists(dl) {
				st, err := download(liveBase+uploadsPrefix+escapePath(r[0]), dl)
				if err != nil {
					log.Printf("media: %s: %v", r[0], err)
				}
				mf.HTTPStatus = st
				time.Sleep(time.Duration(c.pause) * time.Millisecond)
			}
			if fileExists(dl) {
				mf.Downloaded = true
				var n int64
				mf.MD5Download, n, _ = md5File(dl)
				if mf.Size == 0 {
					mf.Size = n
				}
			}
			if mf.MD5Archive != "" && mf.MD5Download != "" {
				ok := mf.MD5Archive == mf.MD5Download
				mf.Match = &ok
				man.Summary.MD5Compared++
				if !ok {
					man.Summary.MD5Mismatch++
				}
			}
			if mf.Archive {
				man.Summary.FromArchive++
			}
			if mf.Downloaded {
				man.Summary.Downloaded++
			}
			if !mf.Archive && !mf.Downloaded {
				man.Summary.Missing++
				complete = false
			}
			man.Files = append(man.Files, mf)
		}
		if complete {
			man.Summary.AttachmentsWhole++
		}
	}
	man.Summary.Files = len(man.Files)
	log.Printf("media: %+v", man.Summary)
	return writeJSON(c.path("dump", "json", "media_files.json"), man)
}
