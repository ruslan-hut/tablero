package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"tablero/internal/oauth"
)

// TestListenStream: Claude Code holds subscriptions/listen open for its session and waits for the
// acknowledgement; the response must tell nginx not to buffer it and the call must be logged.
func TestListenStream(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	h := NewHandler(&Tools{Version: "test", Started: time.Now()})
	id := oauth.Identity{Login: "ruslan", Client: "test"}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(oauth.WithIdentity(r.Context(), id)))
	}))
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	body := `{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"claude-code","version":"2"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}},"notifications":{"toolsListChanged":true}}}`
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got := res.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Errorf("X-Accel-Buffering %q, want no", got)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type %q", ct)
	}
	sc := bufio.NewScanner(res.Body)
	acked := false
	for !acked && sc.Scan() {
		acked = strings.Contains(sc.Text(), "notifications/subscriptions/acknowledged")
	}
	if !acked {
		t.Fatalf("no acknowledgement before the stream ended: %v", sc.Err())
	}
	// The stream stays open until the client leaves.
	cancel()
	res.Body.Close()
	ts.Close()
	if !strings.Contains(logs.String(), "mcp.http POST method=subscriptions/listen") {
		t.Errorf("log: %s", logs.String())
	}
}

func TestLoggedMethods(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "tools/list"},
		{`{"jsonrpc":"2.0", "method" : "notifications/initialized"}`, "notifications/initialized"},
		{`[{"id":1,"method":"ping"},{"id":2,"method":"tools/list"}]`, "ping,tools/list"},
		{`{"jsonrpc":"2.0","id":1,"result":{}}`, "-"},
		{`{"id":1,"params":{"data":"` + strings.Repeat("A", headCap) + `"},"method":"tools/call"}`, "-"},
	} {
		h := &headReader{}
		h.head.WriteString(tc.body[:min(len(tc.body), headCap)])
		if got := h.methods(); got != tc.want {
			t.Errorf("%.40s: %q, want %q", tc.body, got, tc.want)
		}
	}
}
