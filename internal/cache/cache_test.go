package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGetSet(t *testing.T) {
	c := New[string](10, time.Minute)
	if _, ok := c.Get("missing"); ok {
		t.Fatal("empty cache returned a value")
	}

	c.Set("a", "1")
	got, ok := c.Get("a")
	if !ok || got != "1" {
		t.Fatalf("Get(a) = %q, %v", got, ok)
	}
}

func TestSetOverwrites(t *testing.T) {
	c := New[string](10, time.Minute)
	c.Set("a", "1")
	c.Set("a", "2")

	if got, _ := c.Get("a"); got != "2" {
		t.Fatalf("Get(a) = %q, want 2", got)
	}
	if c.Len() != 1 {
		t.Fatalf("Len = %d, want 1", c.Len())
	}
}

func TestExpiry(t *testing.T) {
	c := New[string](10, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.Set("a", "1")
	if _, ok := c.Get("a"); !ok {
		t.Fatal("value should be live immediately after Set")
	}

	now = now.Add(61 * time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("value should have expired")
	}
	if c.Len() != 0 {
		t.Fatalf("an expired entry should be removed, Len = %d", c.Len())
	}
}

func TestZeroTTLNeverExpires(t *testing.T) {
	c := New[string](10, 0)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.Set("a", "1")
	now = now.Add(365 * 24 * time.Hour)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a zero TTL should never expire")
	}
}

func TestLRUEviction(t *testing.T) {
	c := New[string](2, time.Minute)
	c.Set("a", "1")
	c.Set("b", "2")

	// Touch "a" so "b" becomes the least recently used entry.
	c.Get("a")

	c.Set("c", "3")

	if _, ok := c.Get("b"); ok {
		t.Error("b should have been evicted")
	}
	if _, ok := c.Get("a"); !ok {
		t.Error("a should have survived")
	}
	if _, ok := c.Get("c"); !ok {
		t.Error("c should be present")
	}
}

func TestDelete(t *testing.T) {
	c := New[string](10, time.Minute)
	c.Set("a", "1")
	c.Delete("a")
	if _, ok := c.Get("a"); ok {
		t.Fatal("deleted key is still present")
	}
	// Deleting a missing key is a no-op.
	c.Delete("nope")
}

func TestLoadCachesSuccess(t *testing.T) {
	c := New[string](10, time.Minute)
	var calls atomic.Int32

	fetch := func(context.Context) (string, error) {
		calls.Add(1)
		return "v", nil
	}

	v, cached, err := c.Load(context.Background(), "k", fetch)
	if err != nil || v != "v" || cached {
		t.Fatalf("Load = %q, %v, %v", v, cached, err)
	}
	v, cached, err = c.Load(context.Background(), "k", fetch)
	if err != nil || v != "v" || !cached {
		t.Fatalf("second Load = %q, %v, %v", v, cached, err)
	}
	if calls.Load() != 1 {
		t.Errorf("fetch called %d times, want 1", calls.Load())
	}
}

func TestLoadDoesNotCacheErrors(t *testing.T) {
	c := New[string](10, time.Minute)
	var calls atomic.Int32
	wantErr := errors.New("boom")

	fetch := func(context.Context) (string, error) {
		if calls.Add(1) == 1 {
			return "", wantErr
		}
		return "ok", nil
	}

	if _, _, err := c.Load(context.Background(), "k", fetch); !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want boom", err)
	}
	// A failed fetch must not be remembered: the next call retries.
	v, cached, err := c.Load(context.Background(), "k", fetch)
	if err != nil || v != "ok" || cached {
		t.Fatalf("second Load = %q, %v, %v", v, cached, err)
	}
	if calls.Load() != 2 {
		t.Errorf("fetch called %d times, want 2", calls.Load())
	}
	if _, ok := c.Get("k"); !ok {
		t.Error("the successful result should now be cached")
	}
}

func TestLoadCoalescesConcurrentMisses(t *testing.T) {
	c := New[string](10, time.Minute)
	var calls atomic.Int32
	release := make(chan struct{})

	fetch := func(context.Context) (string, error) {
		calls.Add(1)
		<-release // hold the first fetch open so the others pile up behind it
		return "v", nil
	}

	const goroutines = 8
	var wg sync.WaitGroup
	results := make([]string, goroutines)
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			v, _, err := c.Load(context.Background(), "k", fetch)
			if err != nil {
				t.Errorf("Load: %v", err)
				return
			}
			results[idx] = v
		}(i)
	}

	// Give the goroutines time to arrive at the inflight barrier, then let the
	// single fetch complete.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Errorf("fetch called %d times, want 1 (requests should coalesce)", calls.Load())
	}
	for i, v := range results {
		if v != "v" {
			t.Errorf("goroutine %d got %q", i, v)
		}
	}
}

func TestLoadRespectsContextCancellation(t *testing.T) {
	c := New[string](10, time.Minute)
	release := make(chan struct{})
	defer close(release)

	go func() {
		_, _, _ = c.Load(context.Background(), "k", func(context.Context) (string, error) {
			<-release
			return "v", nil
		})
	}()
	time.Sleep(20 * time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := c.Load(ctx, "k", func(context.Context) (string, error) {
		t.Error("the waiter must not start its own fetch")
		return "", nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestConcurrentAccessIsRaceFree(t *testing.T) {
	c := New[int](64, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				key := "k"
				c.Set(key, n)
				c.Get(key)
				c.Len()
			}
		}(i)
	}
	wg.Wait()
}
