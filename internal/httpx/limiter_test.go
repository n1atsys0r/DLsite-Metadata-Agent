package httpx

import (
	"context"
	"testing"
	"time"
)

func TestLimiterDisabledWithoutLimits(t *testing.T) {
	l := NewLimiter(LimiterConfig{})
	start := time.Now()
	for i := 0; i < 100; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("a limiter with no limits should not block, took %v", elapsed)
	}
}

func TestLimiterAllowsBurst(t *testing.T) {
	l := NewLimiter(LimiterConfig{PerSecond: 1, Burst: 3})
	l.now = fixedClock(time.Now())

	for i := 0; i < 3; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatalf("burst request %d: %v", i, err)
		}
	}
}

func TestLimiterBlocksAfterBurst(t *testing.T) {
	now := time.Now()
	l := NewLimiter(LimiterConfig{PerSecond: 1, Burst: 2})
	l.now = func() time.Time { return now }

	// Drain the burst.
	if _, ok := l.reserve(); !ok {
		t.Fatal("first slot should be granted")
	}
	if _, ok := l.reserve(); !ok {
		t.Fatal("second slot should be granted")
	}

	// The third must be refused, with a hint about how long to wait.
	wait, ok := l.reserve()
	if ok {
		t.Fatal("third slot should be refused")
	}
	if wait <= 0 || wait > time.Second {
		t.Errorf("wait = %v, want a positive duration up to 1s", wait)
	}
}

func TestLimiterRefills(t *testing.T) {
	now := time.Now()
	l := NewLimiter(LimiterConfig{PerSecond: 2, Burst: 1})
	l.now = func() time.Time { return now }

	if _, ok := l.reserve(); !ok {
		t.Fatal("first slot should be granted")
	}
	if _, ok := l.reserve(); ok {
		t.Fatal("second slot should be refused")
	}

	// One second later, two tokens have accrued (capped at the burst of 1).
	now = now.Add(time.Second)
	if _, ok := l.reserve(); !ok {
		t.Fatal("a slot should be available after refilling")
	}
}

func TestLimiterPerMinuteWindow(t *testing.T) {
	now := time.Now()
	l := NewLimiter(LimiterConfig{PerMinute: 2, Burst: 10})
	l.now = func() time.Time { return now }

	if _, ok := l.reserve(); !ok {
		t.Fatal("first slot should be granted")
	}
	if _, ok := l.reserve(); !ok {
		t.Fatal("second slot should be granted")
	}

	wait, ok := l.reserve()
	if ok {
		t.Fatal("the per-minute cap should refuse the third slot")
	}
	if wait <= 0 {
		t.Errorf("wait = %v, want a positive duration", wait)
	}

	// After the window rolls, the budget resets.
	now = now.Add(61 * time.Second)
	if _, ok := l.reserve(); !ok {
		t.Fatal("the budget should reset after a minute")
	}
}

func TestLimiterRespectsContext(t *testing.T) {
	now := time.Now()
	l := NewLimiter(LimiterConfig{PerSecond: 0.001, Burst: 1})
	l.now = func() time.Time { return now }

	if _, ok := l.reserve(); !ok {
		t.Fatal("first slot should be granted")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	if err := l.Wait(ctx); err == nil {
		t.Fatal("Wait should fail when the context expires")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("Wait took %v, want it to return when the context ends", elapsed)
	}
}

func TestLimiterConcurrentAccessIsRaceFree(t *testing.T) {
	l := NewLimiter(LimiterConfig{PerSecond: 1000, Burst: 100})
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 50; j++ {
				_ = l.Wait(context.Background())
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}

func fixedClock(base time.Time) func() time.Time {
	return func() time.Time { return base }
}
