package mcpserver

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"tablero/internal/oauth"
)

// headCap is how much of a request body logRequests keeps to find the JSON-RPC methods; uploads
// carry megabytes of base64 after them.
const headCap = 4 << 10

var methodRe = regexp.MustCompile(`"method"\s*:\s*"([^"]{1,80})"`)

// logRequests logs every /mcp request: JSON-RPC methods, status, when the body was read to the end
// and the total time. A slow body points at the proxy or the client, a slow total at the handler.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		body := &headReader{r: r.Body, start: start}
		r.Body = body
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		id, _ := oauth.FromContext(r.Context())
		read := "-"
		if !body.done.IsZero() {
			read = body.done.Sub(start).Round(time.Millisecond).String()
		}
		log.Printf("mcp.http %s method=%s status=%d bytes=%d body=%s total=%s admin=%s client=%q canceled=%t",
			r.Method, body.methods(), sw.code(), body.n, read, time.Since(start).Round(time.Millisecond),
			id.Login, id.Client, r.Context().Err() != nil)
	})
}

type headReader struct {
	r     io.ReadCloser
	start time.Time
	head  bytes.Buffer
	n     int64
	done  time.Time
}

func (h *headReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.n += int64(n)
	if room := headCap - h.head.Len(); room > 0 {
		h.head.Write(p[:min(n, room)])
	}
	if err == io.EOF && h.done.IsZero() {
		h.done = time.Now()
	}
	return n, err
}

func (h *headReader) Close() error { return h.r.Close() }

func (h *headReader) methods() string {
	var out []string
	for _, m := range methodRe.FindAllSubmatch(h.head.Bytes(), 10) {
		out = append(out, string(m[1]))
	}
	if len(out) == 0 {
		return "-"
	}
	return strings.Join(out, ",")
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// code is the status sent, 0 when the handler wrote nothing (it gave up on a gone client).
func (w *statusWriter) code() int { return w.status }

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
