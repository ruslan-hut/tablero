package mcpserver

import (
	"bytes"
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/files"
)

type listFilesIn struct {
	Access string `json:"access,omitempty" jsonschema:"only this level: public | registered | simple"`
}

type fileFields struct {
	Title       *string `json:"title,omitempty" jsonschema:"display name"`
	Group       *string `json:"group,omitempty" jsonschema:"listing group, e.g. Конфигурации"`
	Version     *string `json:"version,omitempty" jsonschema:"version string"`
	Description *string `json:"description,omitempty" jsonschema:"one or two sentences, Russian"`
	Access      *string `json:"access,omitempty" jsonschema:"public | registered (signed-in visitors) | simple (active special access)"`
	WPID        *int    `json:"wp_id,omitempty" jsonschema:"WP-Filebase id of the old site's file this one replaces (/?wpfb_dl=<id> redirects here)"`
}

type addFileIn struct {
	Path string `json:"path" jsonschema:"path in the archive, e.g. conf/simple.cf; the download address is /files/<path>"`
	Data string `json:"data" jsonschema:"file content, base64"`
	fileFields
	Overwrite bool `json:"overwrite,omitempty" jsonschema:"replace the content of a file already in the archive"`
}

type updateFileIn struct {
	Path string `json:"path" jsonschema:"path in the archive"`
	fileFields
}

type renameFileIn struct {
	Path string `json:"path" jsonschema:"current path in the archive"`
	To   string `json:"to" jsonschema:"new path, e.g. conf/simple.cf"`
}

type filePathIn struct {
	Path string `json:"path" jsonschema:"path in the archive"`
}

func (f fileFields) apply(e *files.Entry) {
	set(&e.Title, f.Title)
	set(&e.Group, f.Group)
	set(&e.Version, f.Version)
	set(&e.Description, f.Description)
	set(&e.Access, f.Access)
	set(&e.WPID, f.WPID)
}

func (t *Tools) addFileTools(srv *mcp.Server) {
	if t.Files == nil {
		return
	}
	add(srv, "list_files", "The download archive (<data_dir>/files, not in git): path, title, group, version, size, sha256, date, access level, wp_id, href.",
		func(ctx context.Context, in listFilesIn) (any, error) {
			rows := []files.Entry{}
			for _, e := range t.Files.List() {
				if in.Access == "" || e.Access == in.Access {
					rows = append(rows, e)
				}
			}
			return map[string]any{"total": len(rows), "files": rows}, nil
		})
	add(srv, "add_file", "Upload a file to the archive with its access level (default registered); size and sha256 are computed. Files are not in git: the server keeps them in its data directory.",
		func(ctx context.Context, in addFileIn) (any, error) {
			if !files.ValidPath(in.Path) {
				return nil, fmt.Errorf("path %q: relative path, not manifest.json, no dot segments", in.Path)
			}
			data, err := decode(in.Data, t.Limits.FileBytes)
			if err != nil {
				return nil, err
			}
			e, err := t.Files.Upload(in.Path, bytes.NewReader(data), 0, in.Overwrite, files.Today(t.now()), in.fileFields.apply)
			t.audit(ctx, "add_file", in.Path, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"file": e, "href": e.Href()}, nil
		})
	add(srv, "update_file", "Change the title, group, version, description, access level or wp_id of an archive file; the content stays.",
		func(ctx context.Context, in updateFileIn) (any, error) {
			e, err := t.Files.Update(in.Path, func(e *files.Entry) { in.fileFields.apply(e) })
			t.audit(ctx, "update_file", in.Path, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"file": e}, nil
		})
	add(srv, "rename_file", "Move an archive file to a new path; fields, access and wp_id stay, the download log follows. The old address "+
		"/files/<path> answers 301 to the new one (moved_from in the manifest). Content is not changed: refs lists the places that "+
		"still name the old path (project files:, links in texts) — update them with update_project/update_post/update_news.",
		func(ctx context.Context, in renameFileIn) (any, error) {
			e, err := t.Files.Rename(in.Path, in.To)
			if err == nil && t.Users != nil {
				if derr := t.Users.RenameDownloads(ctx, in.Path, in.To); derr != nil {
					err = fmt.Errorf("renamed, but the download log stays under the old path: %w", derr)
				}
			}
			t.audit(ctx, "rename_file", in.Path+" → "+in.To, "", err)
			if err != nil {
				return nil, err
			}
			refs := t.Store.Site().FileRefs(in.Path)
			if refs == nil {
				refs = []string{}
			}
			return map[string]any{"file": e, "href": e.Href(), "redirect": "/files/" + in.Path + " → " + e.Href(), "refs": refs}, nil
		})
	add(srv, "delete_file", "Remove a file from the archive and the disk. Its address then answers 404 (the old site's addresses of removed files answer 410 by their own rules).",
		func(ctx context.Context, in filePathIn) (any, error) {
			err := t.Files.Delete(in.Path)
			t.audit(ctx, "delete_file", in.Path, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"deleted": in.Path}, nil
		})
	add(srv, "verify_files", "Recompute size and sha256 of every archive file; list files on disk missing from the manifest.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			rows := t.Files.Verify()
			bad := 0
			for _, r := range rows {
				if r.Status != "ok" {
					bad++
				}
			}
			return map[string]any{"ok": bad == 0, "checked": len(t.Files.List()), "problems": bad, "files": rows}, nil
		})
}
