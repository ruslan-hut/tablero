package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type statusIn struct {
	Fetch bool `json:"fetch,omitempty" jsonschema:"fetch the content remote first for an exact ahead/behind"`
}

type sinceIn struct {
	Since string `json:"since,omitempty" jsonschema:"period: 24h, 7d, 30d or YYYY-MM-DD; default 7d"`
	Limit int    `json:"limit,omitempty" jsonschema:"rows, default 50, max 500"`
}

type tailIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"rows, default 50, max 500"`
}

type auditIn struct {
	Login string `json:"login,omitempty" jsonschema:"only this admin"`
	Tool  string `json:"tool,omitempty" jsonschema:"only this tool"`
	Limit int    `json:"limit,omitempty" jsonschema:"rows, default 50, max 500"`
}

func (t *Tools) addDiagTools(srv *mcp.Server) {
	add(srv, "status", "Server state: version, uptime, content counts, content git (head, ahead/behind, last push and its error), errors in 24h.",
		func(ctx context.Context, in statusIn) (any, error) {
			errs, _ := t.DB.ErrorsSince(ctx, t.now().Add(-24*time.Hour))
			return map[string]any{
				"version":    t.Version,
				"started":    t.Started.UTC(),
				"uptime":     t.now().Sub(t.Started).Round(time.Second).String(),
				"counts":     counts(t.Store.Site()),
				"git":        t.Store.Status(ctx, in.Fetch),
				"errors_24h": errs,
			}, nil
		})
	add(srv, "not_found_top", "Most requested missing paths (404) for the period, with the top referer domain — candidates for 301 redirects.",
		func(ctx context.Context, in sinceIn) (any, error) {
			since, err := parseSince(in.Since, t.now())
			if err != nil {
				return nil, err
			}
			rows, err := t.DB.NotFoundTop(ctx, since, clamp(in.Limit, 50, 500))
			return map[string]any{"since": since.Format(time.DateOnly), "paths": rows}, err
		})
	add(srv, "request_stats", "Requests per site section and status code for the period: count, average and max time (ms).",
		func(ctx context.Context, in sinceIn) (any, error) {
			since, err := parseSince(in.Since, t.now())
			if err != nil {
				return nil, err
			}
			rows, err := t.DB.RequestStats(ctx, since)
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, len(rows))
			for i, r := range rows {
				out[i] = map[string]any{"section": r.Section, "status": r.Status, "count": r.Count,
					"avg_ms": r.TotalMs / max(r.Count, 1), "max_ms": r.MaxMs}
			}
			return map[string]any{"since": since.UTC().Format(time.RFC3339), "stats": out}, nil
		})
	add(srv, "errors_tail", "Latest server errors, newest first: time, source, message.",
		func(ctx context.Context, in tailIn) (any, error) {
			e, err := t.DB.Errors(ctx, clamp(in.Limit, 50, 500))
			return map[string]any{"errors": e}, err
		})
	add(srv, "broken_links", "Internal links and images in posts, projects and news (drafts included) that do not answer 200.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			l := t.Links()
			return map[string]any{"total": len(l), "links": l}, nil
		})
	add(srv, "audit_log", "Changes made through MCP, newest first: time, admin, client, tool, object, commit, error.",
		func(ctx context.Context, in auditIn) (any, error) {
			e, err := t.DB.AuditLog(ctx, in.Login, in.Tool, clamp(in.Limit, 50, 500))
			return map[string]any{"entries": e}, err
		})
}
