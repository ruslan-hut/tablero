package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"tablero/internal/state"
)

// clock is a settable time source shared with the server's handlers.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// tryRegister posts a valid registration and returns the status, the error code and the client id.
func (f *flow) tryRegister() (*http.Response, string, string) {
	f.t.Helper()
	res, err := f.client.Post(f.ts.URL+"/oauth/register", "application/json",
		strings.NewReader(`{"client_name":"x","redirect_uris":["`+redirect+`"]}`))
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Error    string `json:"error"`
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out.Error, out.ClientID
}

func TestRegisterRateLimit(t *testing.T) {
	clk := &clock{t: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)}
	f := newFlowWith(t, func(c *Config) { c.RegisterLimit, c.RegisterWindow = 3, time.Hour })
	f.s.now = clk.Now
	steps := []struct {
		advance time.Duration
		status  int
	}{
		{0, http.StatusCreated},
		{0, http.StatusCreated},
		{10 * time.Minute, http.StatusCreated},
		{0, http.StatusTooManyRequests},
		{49 * time.Minute, http.StatusTooManyRequests},
		{time.Minute, http.StatusCreated}, // new window
	}
	for i, st := range steps {
		clk.add(st.advance)
		res, code, _ := f.tryRegister()
		if res.StatusCode != st.status {
			t.Fatalf("step %d: %d, want %d", i, res.StatusCode, st.status)
		}
		if st.status == http.StatusTooManyRequests {
			if code != "temporarily_unavailable" || res.Header.Get("Retry-After") == "" {
				t.Errorf("step %d: error %q, Retry-After %q", i, code, res.Header.Get("Retry-After"))
			}
		}
	}
	if got := f.s.regs.retryAfter(clk.Now()); got != time.Hour {
		t.Errorf("retryAfter at window start = %v, want 1h", got)
	}
}

func TestRegisterMaxClients(t *testing.T) {
	ctx := context.Background()
	clk := &clock{t: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)}
	f := newFlowWith(t, func(c *Config) { c.MaxClients = 2 })
	f.s.now = clk.Now

	_, _, used := f.tryRegister()
	_, _, unused := f.tryRegister()
	if used == "" || unused == "" {
		t.Fatal("first registrations failed")
	}
	// used completed a sign-in: its session keeps it through the purge.
	if err := f.db.CreateSession(ctx, state.Session{ID: "s1", Admin: "ruslan", ClientID: used,
		CreatedAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}, "h1"); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		name    string
		advance time.Duration
		status  int
		clients int
	}{
		{"full, nothing stale yet", time.Hour, http.StatusServiceUnavailable, 2},
		{"unused one is stale and purged", state.UnusedClientAge, http.StatusCreated, 2},
		{"full again, new one is fresh", 0, http.StatusServiceUnavailable, 2},
	}
	for _, st := range steps {
		clk.add(st.advance)
		res, code, _ := f.tryRegister()
		if res.StatusCode != st.status {
			t.Fatalf("%s: %d %s, want %d", st.name, res.StatusCode, code, st.status)
		}
		if st.status == http.StatusServiceUnavailable && (code != "temporarily_unavailable" || res.Header.Get("Retry-After") == "") {
			t.Errorf("%s: error %q, Retry-After %q", st.name, code, res.Header.Get("Retry-After"))
		}
		if n, _ := f.db.CountClients(ctx); n != st.clients {
			t.Errorf("%s: %d clients, want %d", st.name, n, st.clients)
		}
	}
	if _, err := f.db.Client(ctx, used); err != nil {
		t.Errorf("client with a session was purged: %v", err)
	}
	if _, err := f.db.Client(ctx, unused); err != state.ErrNotFound {
		t.Errorf("unused client: %v, want ErrNotFound", err)
	}
}
