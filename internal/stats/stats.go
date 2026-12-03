// Package stats counts requests per site section and 404s per path in memory and flushes them to
// SQLite once a minute. No IP, no User-Agent: path, status, duration and the referer's domain only.
package stats

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"tablero/internal/state"
)

// maxKeys caps distinct 404 paths kept between flushes; the rest is counted as "(other)".
const maxKeys = 5000

type reqKey struct {
	hour, section string
	status        int
}

type nfKey struct{ day, path, referer string }

// Sink stores flushed counters.
type Sink interface {
	AddStats(ctx context.Context, reqs []state.ReqAgg, nf []state.NotFoundAgg) error
}

// Collector aggregates requests between flushes.
type Collector struct {
	sink    Sink
	onError func(source, msg string)
	now     func() time.Time

	mu  sync.Mutex
	req map[reqKey]*state.ReqAgg
	nf  map[nfKey]int64
}

// New returns a collector writing to sink; onError records 5xx responses.
func New(sink Sink, onError func(source, msg string)) *Collector {
	return &Collector{sink: sink, onError: onError, now: time.Now, req: map[reqKey]*state.ReqAgg{}, nf: map[nfKey]int64{}}
}

// Middleware counts every request passing through h.
func (c *Collector) Middleware(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := c.now()
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(rw, r)
		c.Record(r.URL.Path, rw.status, c.now().Sub(start), r.Referer())
		if rw.status >= 500 && c.onError != nil {
			c.onError("http", r.Method+" "+r.URL.Path+" → "+http.StatusText(rw.status))
		}
	})
}

// Record counts one request.
func (c *Collector) Record(path string, status int, d time.Duration, referer string) {
	t := c.now().UTC()
	ms := d.Milliseconds()
	k := reqKey{hour: t.Format("2006-01-02T15"), section: Section(path), status: status}
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.req[k]
	if a == nil {
		a = &state.ReqAgg{Hour: k.hour, Section: k.section, Status: status}
		c.req[k] = a
	}
	a.Count++
	a.TotalMs += ms
	a.MaxMs = max(a.MaxMs, ms)
	if status == http.StatusNotFound {
		if len(path) > 300 {
			path = path[:300]
		}
		nk := nfKey{day: t.Format(time.DateOnly), path: path, referer: refererDomain(referer)}
		if _, ok := c.nf[nk]; !ok && len(c.nf) >= maxKeys {
			nk.path, nk.referer = "(other)", ""
		}
		c.nf[nk]++
	}
}

// Flush writes and resets the counters.
func (c *Collector) Flush(ctx context.Context) error {
	c.mu.Lock()
	reqs := make([]state.ReqAgg, 0, len(c.req))
	for _, a := range c.req {
		reqs = append(reqs, *a)
	}
	nf := make([]state.NotFoundAgg, 0, len(c.nf))
	for k, n := range c.nf {
		nf = append(nf, state.NotFoundAgg{Day: k.day, Path: k.path, Referer: k.referer, Count: n})
	}
	c.req, c.nf = map[reqKey]*state.ReqAgg{}, map[nfKey]int64{}
	c.mu.Unlock()
	if len(reqs) == 0 && len(nf) == 0 {
		return nil
	}
	if err := c.sink.AddStats(ctx, reqs, nf); err != nil {
		c.restore(reqs, nf) // keep the counts for the next flush
		return err
	}
	return nil
}

func (c *Collector) restore(reqs []state.ReqAgg, nf []state.NotFoundAgg) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range reqs {
		k := reqKey{hour: r.Hour, section: r.Section, status: r.Status}
		a := c.req[k]
		if a == nil {
			a = &state.ReqAgg{Hour: r.Hour, Section: r.Section, Status: r.Status}
			c.req[k] = a
		}
		a.Count += r.Count
		a.TotalMs += r.TotalMs
		a.MaxMs = max(a.MaxMs, r.MaxMs)
	}
	for _, n := range nf {
		c.nf[nfKey{day: n.Day, path: n.Path, referer: n.Referer}] += n.Count
	}
}

// Run flushes every interval until ctx ends, then once more.
func (c *Collector) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := c.Flush(context.Background()); err != nil {
				log.Printf("stats flush: %v", err)
			}
			return
		case <-t.C:
			if err := c.Flush(ctx); err != nil {
				log.Printf("stats flush: %v", err)
			}
		}
	}
}

// Section names the part of the site a path belongs to.
func Section(path string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch {
	case first == "":
		return "home"
	case len(first) == 4 && strings.Trim(first, "0123456789") == "":
		return "post"
	case first == ".well-known":
		return "oauth"
	}
	switch first {
	case "projects", "news", "archive", "files", "whoami", "search", "static", "media", "mcp", "oauth", "healthz":
		return first
	}
	return "other"
}

func refererDomain(ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status, w.wroteHeader = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
