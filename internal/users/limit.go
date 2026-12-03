package users

import (
	"sync"
	"time"
)

// window allows n events per key in a fixed window; keys are emails or client addresses.
type window struct {
	n   int
	per time.Duration
	mu  sync.Mutex
	m   map[string]windowSlot
}

type windowSlot struct {
	start time.Time
	n     int
}

func newWindow(n int, per time.Duration) *window {
	return &window{n: n, per: per, m: map[string]windowSlot{}}
}

// allow counts one event for key and reports whether it is within the limit.
func (w *window) allow(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.m) > 10000 {
		for k, s := range w.m {
			if now.Sub(s.start) >= w.per {
				delete(w.m, k)
			}
		}
	}
	s := w.m[key]
	if now.Sub(s.start) >= w.per {
		s = windowSlot{start: now}
	}
	if s.n >= w.n {
		w.m[key] = s
		return false
	}
	s.n++
	w.m[key] = s
	return true
}

// blocked reports whether key has used up its events without counting one.
func (w *window) blocked(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.m[key]
	return ok && now.Sub(s.start) < w.per && s.n >= w.n
}

// reset forgets key (a successful sign-in clears its failures).
func (w *window) reset(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.m, key)
}
