package httpx

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"time"
)

const maxBodyBytes = 8 << 20 // 8 MiB: work pages have been observed at ~780 KB

func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, limit))
}

func snippet(b []byte) string {
	const max = 200
	if len(b) > max {
		return string(b[:max])
	}
	return string(b)
}

func itoa(n int) string { return strconv.Itoa(n) }

// LimiterConfig configures the upstream rate budget.
type LimiterConfig struct {
	// PerSecond is the sustained request rate. Zero disables the second-level
	// gate (used by tests that do not exercise rate limiting).
	PerSecond float64
	// Burst is how many requests may start back-to-back.
	Burst int
	// PerMinute is the rolling-window cap. Zero disables it.
	PerMinute int
}

// Limiter enforces both a token-bucket rate and a per-minute window.
//
// Both gates must grant a slot before a request proceeds: DLsite publishes two
// separate limits and a single token bucket tuned to the per-second figure alone
// can exceed the per-minute one during a burst of cached-then-uncached work.
//
// A Limiter is shared by every handler in the process, so all state is guarded by
// mu. Wait() drops the lock before sleeping.
type Limiter struct {
	perSecond float64
	burst     int
	perMinute int

	mu          sync.Mutex
	tokens      float64
	lastRefill  time.Time
	windowStart time.Time
	windowCount int

	// now is injectable so tests can drive the clock without sleeping. It is
	// only read while mu is held, except during construction.
	now func() time.Time
}

// NewLimiter builds a limiter. A zero PerSecond or PerMinute disables that gate,
// which keeps test setups free of artificial delays.
func NewLimiter(cfg LimiterConfig) *Limiter {
	burst := cfg.Burst
	if burst <= 0 {
		burst = 2
	}
	l := &Limiter{
		perSecond: cfg.PerSecond,
		burst:     burst,
		perMinute: cfg.PerMinute,
		now:       time.Now,
	}
	l.tokens = float64(burst)
	l.lastRefill = l.now()
	l.windowStart = l.now()
	return l
}

// ErrBudgetExceeded is returned by Wait when the context ends before a slot
// frees up.
var ErrBudgetExceeded = errors.New("rate budget not available before deadline")

// Wait blocks until a request slot is available or ctx ends.
func (l *Limiter) Wait(ctx context.Context) error {
	if l.perSecond <= 0 && l.perMinute <= 0 {
		return nil
	}
	for {
		wait, ok := l.reserve()
		if ok {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// reserve attempts to take one slot. When it cannot, it reports how long the
// caller should wait before trying again.
func (l *Limiter) reserve() (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	// Refill the token bucket.
	if l.perSecond > 0 {
		elapsed := now.Sub(l.lastRefill).Seconds()
		if elapsed > 0 {
			l.tokens += elapsed * l.perSecond
			if l.tokens > float64(l.burst) {
				l.tokens = float64(l.burst)
			}
			l.lastRefill = now
		}
	}

	// Roll the per-minute window.
	if l.perMinute > 0 && now.Sub(l.windowStart) >= time.Minute {
		l.windowStart = now
		l.windowCount = 0
	}

	if l.perSecond > 0 && l.tokens < 1 {
		needed := (1 - l.tokens) / l.perSecond
		return time.Duration(needed * float64(time.Second)), false
	}
	if l.perMinute > 0 && l.windowCount >= l.perMinute {
		return l.windowStart.Add(time.Minute).Sub(now), false
	}

	if l.perSecond > 0 {
		l.tokens--
	}
	if l.perMinute > 0 {
		l.windowCount++
	}
	return 0, true
}
