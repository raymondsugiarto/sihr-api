// Package ratelimit is a small fixed-window counter used to throttle login, signup and password
// reset attempts. The in-memory implementation is per process; behind several replicas swap it for
// a shared store (Redis) implementing the same Limiter interface.
package ratelimit

import (
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
)

// Limiter decides whether one more attempt for key is allowed.
type Limiter interface {
	// Allow records an attempt for key and reports whether it is within the limit.
	Allow(key string) bool
	// Reset clears key (e.g. after a successful login).
	Reset(key string)
}

// Rule is "Max attempts per Window".
type Rule struct {
	Max    int
	Window time.Duration
}

type window struct {
	start time.Time
	count int
}

// Memory is a thread-safe fixed-window limiter. Expired windows are swept lazily on access, so it
// needs no background goroutine.
type Memory struct {
	mu        sync.Mutex
	rule      Rule
	now       func() time.Time
	windows   map[string]*window
	lastSweep time.Time
}

// NewMemory builds a limiter for rule. A non-positive Max disables limiting.
func NewMemory(rule Rule) *Memory {
	return &Memory{rule: rule, now: time.Now, windows: make(map[string]*window)}
}

// WithClock overrides the clock (tests).
func (m *Memory) WithClock(now func() time.Time) *Memory { m.now = now; return m }

// Allow implements Limiter.
func (m *Memory) Allow(key string) bool {
	if m.rule.Max <= 0 {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweep(now)
	w, ok := m.windows[key]
	if !ok || now.Sub(w.start) >= m.rule.Window {
		m.windows[key] = &window{start: now, count: 1}
		return true
	}
	w.count++
	return w.count <= m.rule.Max
}

// Reset implements Limiter.
func (m *Memory) Reset(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.windows, key)
}

func (m *Memory) sweep(now time.Time) {
	if now.Sub(m.lastSweep) < m.rule.Window {
		return
	}
	m.lastSweep = now
	for k, w := range m.windows {
		if now.Sub(w.start) >= m.rule.Window {
			delete(m.windows, k)
		}
	}
}

// ByIP is Fiber middleware that limits requests per client IP with l (429 when exceeded).
func ByIP(l Limiter, prefix string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !l.Allow(prefix + ":" + c.IP()) {
			return apperror.TooMany("too many requests; please try again later")
		}
		return c.Next()
	}
}
