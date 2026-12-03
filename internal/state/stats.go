package state

import (
	"context"
	"time"
)

// ReqAgg is requests of one section and status within an hour (UTC, "2006-01-02T15").
type ReqAgg struct {
	Hour    string `json:"hour,omitempty"`
	Section string `json:"section"`
	Status  int    `json:"status"`
	Count   int64  `json:"count"`
	TotalMs int64  `json:"total_ms"`
	MaxMs   int64  `json:"max_ms"`
}

// NotFoundAgg is 404s of one path from one referer domain within a day (UTC, "2006-01-02").
type NotFoundAgg struct {
	Day     string `json:"day,omitempty"`
	Path    string `json:"path"`
	Referer string `json:"referer,omitempty"`
	Count   int64  `json:"count"`
}

// AddStats adds aggregated counters to the stored ones.
func (d *DB) AddStats(ctx context.Context, reqs []ReqAgg, nf []NotFoundAgg) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range reqs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO req_stats(hour, section, status, count, total_ms, max_ms) VALUES(?,?,?,?,?,?)
			ON CONFLICT(hour, section, status) DO UPDATE SET count=count+excluded.count, total_ms=total_ms+excluded.total_ms,
			max_ms=MAX(max_ms, excluded.max_ms)`, r.Hour, r.Section, r.Status, r.Count, r.TotalMs, r.MaxMs); err != nil {
			return err
		}
	}
	for _, n := range nf {
		if _, err := tx.ExecContext(ctx, `INSERT INTO not_found(day, path, referer, count) VALUES(?,?,?,?)
			ON CONFLICT(day, path, referer) DO UPDATE SET count=count+excluded.count`, n.Day, n.Path, n.Referer, n.Count); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NotFoundTop returns the most frequent 404 paths since t (whole days), with the top referer domain.
func (d *DB) NotFoundTop(ctx context.Context, since time.Time, limit int) ([]NotFoundAgg, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT path, SUM(count) AS n,
		(SELECT referer FROM not_found r WHERE r.path=nf.path AND r.day >= ? GROUP BY referer ORDER BY SUM(count) DESC LIMIT 1)
		FROM not_found nf WHERE day >= ? GROUP BY path ORDER BY n DESC, path LIMIT ?`,
		since.UTC().Format(time.DateOnly), since.UTC().Format(time.DateOnly), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotFoundAgg{}
	for rows.Next() {
		var n NotFoundAgg
		if err := rows.Scan(&n.Path, &n.Count, &n.Referer); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// RequestStats sums requests per section and status since t (whole hours).
func (d *DB) RequestStats(ctx context.Context, since time.Time) ([]ReqAgg, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT section, status, SUM(count), SUM(total_ms), MAX(max_ms) FROM req_stats
		WHERE hour >= ? GROUP BY section, status ORDER BY section, status`, since.UTC().Format("2006-01-02T15"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReqAgg{}
	for rows.Next() {
		var r ReqAgg
		if err := rows.Scan(&r.Section, &r.Status, &r.Count, &r.TotalMs, &r.MaxMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
