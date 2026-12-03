package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"strings"
)

// SQL is read from wp_orig: the backup as is, without the stand's search-replace.
const origDB = "wp_orig"

type sqlExport struct {
	file  string
	query string
}

func jsonObj(cols ...string) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		name := c
		if i := strings.LastIndex(c, "."); i >= 0 {
			name = c[i+1:]
		}
		parts = append(parts, fmt.Sprintf("'%s',%s", name, c))
	}
	return "JSON_OBJECT(" + strings.Join(parts, ",") + ")"
}

func sqlExports() []sqlExport {
	return []sqlExport{
		{"posts_content.json", "SELECT " + jsonObj("ID", "post_type", "post_status", "post_name", "post_date", "post_date_gmt",
			"post_modified_gmt", "post_title", "post_parent", "menu_order", "post_content", "post_excerpt", "comment_count") +
			" FROM wp_posts WHERE post_type IN ('post','page') ORDER BY ID"},
		{"seo_yoast_meta.json", "SELECT " + jsonObj("post_id", "meta_key", "meta_value") +
			" FROM wp_postmeta WHERE meta_key IN ('_yoast_wpseo_title','_yoast_wpseo_metadesc','_yoast_wpseo_canonical'," +
			"'_yoast_wpseo_meta-robots-noindex','_yoast_wpseo_focuskw','_yoast_wpseo_primary_category') ORDER BY post_id, meta_key"},
		{"seo_yoast_indexable.json", "SELECT " + jsonObj("object_id", "object_type", "object_sub_type", "permalink", "title",
			"description", "breadcrumb_title", "canonical", "is_robots_noindex", "open_graph_title", "open_graph_description",
			"primary_focus_keyword") + " FROM wp_yoast_indexable WHERE object_type IN ('post','term') ORDER BY object_type, object_id"},
		{"seo_aioseo.json", "SELECT " + jsonObj("post_id", "title", "description", "keywords", "canonical_url", "og_title",
			"og_description", "robots_default", "robots_noindex") + " FROM wp_aioseo_posts ORDER BY post_id"},
		{"wpfb_files.json", "SELECT " + jsonObj("file_id", "file_name", "file_name_original", "file_path", "file_size", "file_date",
			"file_mtime", "file_hash", "file_remote_uri", "file_thumbnail", "file_display_name", "file_description", "file_tags",
			"file_requirement", "file_version", "file_author", "file_language", "file_platform", "file_license", "file_user_roles",
			"file_offline", "file_direct_linking", "file_force_download", "file_category", "file_category_name", "file_update_of",
			"file_post_id", "file_wpattach_id", "file_hits") + " FROM wp_wpfb_files ORDER BY file_id"},
		{"wpfb_cats.json", "SELECT " + jsonObj("cat_id", "cat_name", "cat_description", "cat_folder", "cat_path", "cat_parent",
			"cat_num_files", "cat_num_files_total", "cat_user_roles", "cat_icon", "cat_exclude_browser", "cat_order", "cat_wp_term_id") +
			" FROM wp_wpfb_cats ORDER BY cat_id"},
		{"drainhole_files.json", "SELECT " + jsonObj("f.id", "f.hole_id", "f.version_id", "f.file", "f.name", "f.mime", "f.description",
			"f.hits", "f.updated_at", "f.svn", "f.download_as", "v.version") +
			" FROM wp_drainhole_files f LEFT JOIN wp_drainhole_version v ON v.id = f.version_id ORDER BY f.id"},
		{"drainhole_holes.json", "SELECT " + jsonObj("id", "url", "directory", "role", "role_error_url", "hotlink") +
			" FROM wp_drainhole_holes ORDER BY id"},
		{"drainhole_version.json", "SELECT " + jsonObj("id", "file_id", "version", "hits", "created_at", "reason") +
			" FROM wp_drainhole_version ORDER BY id"},
		{"ahm_files.json", "SELECT " + jsonObj("id", "title", "description", "category", "file", "access", "download_count", "link_label") +
			" FROM ahm_files ORDER BY id"},
		{"ngg_gallery.json", "SELECT JSON_OBJECT('gid',g.gid,'name',g.name,'path',g.path,'title',g.title,'pageid',g.pageid," +
			"'pictures',COUNT(p.pid)) FROM wp_ngg_gallery g LEFT JOIN wp_ngg_pictures p ON p.galleryid = g.gid GROUP BY g.gid ORDER BY g.gid"},
		{"comments_index.json", "SELECT " + jsonObj("comment_ID", "comment_post_ID", "comment_approved", "comment_type", "comment_parent") +
			" FROM wp_comments ORDER BY comment_ID"},
		{"stats.json", `SELECT JSON_OBJECT('what','posts','type',post_type,'status',post_status,'n',COUNT(*)) FROM wp_posts GROUP BY post_type, post_status
UNION ALL SELECT JSON_OBJECT('what','comments','type',comment_type,'status',comment_approved,'disqus',comment_agent LIKE 'Disqus%','n',COUNT(*)) FROM wp_comments GROUP BY comment_type, comment_approved, comment_agent LIKE 'Disqus%'
UNION ALL SELECT JSON_OBJECT('what','terms','type',taxonomy,'n',COUNT(*)) FROM wp_term_taxonomy GROUP BY taxonomy
UNION ALL SELECT JSON_OBJECT('what','table','type','wp_ngg_pictures','n',COUNT(*)) FROM wp_ngg_pictures
UNION ALL SELECT JSON_OBJECT('what','table','type','bb_topics','n',COUNT(*)) FROM bb_topics
UNION ALL SELECT JSON_OBJECT('what','table','type','bb_posts','n',COUNT(*)) FROM bb_posts
UNION ALL SELECT JSON_OBJECT('what','table','type','wp_wpsc_product_list','n',COUNT(*)) FROM wp_wpsc_product_list
UNION ALL SELECT JSON_OBJECT('what','table','type','wp_wpsc_purchase_logs','n',COUNT(*)) FROM wp_wpsc_purchase_logs
UNION ALL SELECT JSON_OBJECT('what','table','type','wp_users','n',COUNT(*)) FROM wp_users`},
	}
}

func dumpSQL(c *config) error {
	for _, e := range sqlExports() {
		rows, err := sqlRows(c, e.query)
		if err != nil {
			return fmt.Errorf("%s: %w", e.file, err)
		}
		if err := writeJSON(c.path("dump", "sql", e.file), rows); err != nil {
			return err
		}
		log.Printf("sql: %s %d", e.file, len(rows))
	}
	return nil
}

// sqlRows runs a query in the db container; every result row is one JSON object.
func sqlRows(c *config, query string) ([]json.RawMessage, error) {
	cmd := exec.Command("docker", "compose", "-f", c.path(c.compose), "exec", "-T", "db",
		"mariadb", "--default-character-set=utf8mb4", "-uwp", "-pwp", "-N", "-B", "--raw", origDB, "-e", query)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("mariadb: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	rows := []json.RawMessage{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			return nil, fmt.Errorf("невалидная строка JSON: %.80s", line)
		}
		rows = append(rows, json.RawMessage(append([]byte(nil), line...)))
	}
	return rows, sc.Err()
}
