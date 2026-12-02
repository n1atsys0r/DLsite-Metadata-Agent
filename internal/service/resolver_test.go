package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
)

// countingProvider counts fetches and can vary its modes.
type countingProvider struct {
	calls     atomic.Int32
	modeCalls sync.Map // mode -> *atomic.Int32
	delay     time.Duration
	err       error
	lastID    string
	mu        sync.Mutex
	lastMode  string
}

func (p *countingProvider) Name() string { return "test" }

func (p *countingProvider) Supports(id string) bool { return len(id) > 1 && id[:2] == "RJ" }

func (p *countingProvider) Fetch(ctx context.Context, id string) (*core.Work, error) {
	return p.FetchWithOptions(ctx, id, core.FetchOptions{Description: "default"})
}

func (p *countingProvider) FetchWithOptions(ctx context.Context, id string, opts core.FetchOptions) (*core.Work, error) {
	mode := opts.Description
	p.calls.Add(1)
	p.mu.Lock()
	p.lastID = id
	p.lastMode = mode
	p.mu.Unlock()

	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.err != nil {
		return nil, p.err
	}
	counter, _ := p.modeCalls.LoadOrStore(mode, &atomic.Int32{})
	counter.(*atomic.Int32).Add(1)
	return &core.Work{Source: "test", SourceID: id, Title: "w", Extra: map[string]any{}}, nil
}

func newResolver(p core.Provider, ttl time.Duration) *Resolver {
	reg := core.NewRegistry()
	reg.Register(p)
	return New(Options{Registry: reg, CacheSize: 100, CacheTTL: ttl})
}

func TestResolveCachesByMode(t *testing.T) {
	p := &countingProvider{}
	r := newResolver(p, time.Minute)
	ctx := context.Background()

	_, cached, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{Description: "full"})
	if err != nil || cached {
		t.Fatalf("first resolve: cached=%v err=%v", cached, err)
	}

	_, cached, err = r.Resolve(ctx, "RJ1", core.ResolveOptions{Description: "full"})
	if err != nil || !cached {
		t.Fatalf("second resolve should be cached: cached=%v err=%v", cached, err)
	}

	// A different description mode is a different payload, so it must miss.
	_, cached, err = r.Resolve(ctx, "RJ1", core.ResolveOptions{Description: "summary"})
	if err != nil || cached {
		t.Fatalf("summary should be a cache miss: cached=%v err=%v", cached, err)
	}

	if got := p.calls.Load(); got != 2 {
		t.Errorf("provider calls = %d, want 2 (one per mode)", got)
	}

	p.mu.Lock()
	if p.lastMode != "summary" {
		t.Errorf("last mode = %q, want summary", p.lastMode)
	}
	p.mu.Unlock()
}

func TestResolveDoesNotCacheNotFound(t *testing.T) {
	p := &countingProvider{err: core.NewNotFound("test", "RJ1")}
	r := newResolver(p, time.Minute)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, _, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{}); err == nil {
			t.Fatal("expected an error")
		}
	}
	// A work published later must become visible immediately.
	if got := p.calls.Load(); got != 3 {
		t.Errorf("provider calls = %d, want 3 (not-found must not be cached)", got)
	}
	if r.CacheLen() != 0 {
		t.Errorf("cache length = %d, want 0", r.CacheLen())
	}
}

func TestResolveRefreshBypassesCache(t *testing.T) {
	p := &countingProvider{}
	r := newResolver(p, time.Minute)
	ctx := context.Background()

	if _, _, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, _, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}

	// refresh=1 must hit the source again and report cached=false.
	_, cached, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{Refresh: true})
	if err != nil {
		t.Fatalf("refresh resolve: %v", err)
	}
	if cached {
		t.Error("a refreshed response must not be reported as cached")
	}
	if got := p.calls.Load(); got != 2 {
		t.Errorf("provider calls = %d, want 2", got)
	}
}

func TestResolveRejectsUnknownIDsBeforeFetching(t *testing.T) {
	p := &countingProvider{}
	r := newResolver(p, time.Minute)

	_, _, err := r.Resolve(context.Background(), "ZZ1", core.ResolveOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	apiErr := core.AsAPIError(err)
	if apiErr.Status != 400 {
		t.Errorf("status = %d, want 400", apiErr.Status)
	}
	if p.calls.Load() != 0 {
		t.Error("no provider call should happen for an unroutable id")
	}
}

func TestResolveCoalescesConcurrentMisses(t *testing.T) {
	p := &countingProvider{delay: 50 * time.Millisecond}
	r := newResolver(p, time.Minute)

	const goroutines = 6
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			if _, _, err := r.Resolve(context.Background(), "RJ1", core.ResolveOptions{}); err != nil {
				t.Errorf("resolve: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := p.calls.Load(); got != 1 {
		t.Errorf("provider calls = %d, want 1 (requests should coalesce)", got)
	}
}

func TestResolveDefaultModeIsFull(t *testing.T) {
	p := &countingProvider{}
	r := newResolver(p, time.Minute)

	if _, _, err := r.Resolve(context.Background(), "RJ1", core.ResolveOptions{}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastMode != "full" {
		t.Errorf("default mode = %q, want full", p.lastMode)
	}
}

func TestResolveFallsBackForProvidersWithoutModes(t *testing.T) {
	// A provider that only implements core.Provider must still work.
	plain := &plainProvider{}
	reg := core.NewRegistry()
	reg.Register(plain)
	r := New(Options{Registry: reg, CacheSize: 10, CacheTTL: time.Minute})

	work, _, err := r.Resolve(context.Background(), "RJ1", core.ResolveOptions{Description: "summary"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if work.SourceID != "RJ1" {
		t.Errorf("source_id = %q", work.SourceID)
	}
	if plain.calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", plain.calls.Load())
	}
}

type plainProvider struct{ calls atomic.Int32 }

func (p *plainProvider) Name() string            { return "plain" }
func (p *plainProvider) Supports(id string) bool { return id == "RJ1" }
func (p *plainProvider) Fetch(_ context.Context, id string) (*core.Work, error) {
	p.calls.Add(1)
	return &core.Work{Source: "plain", SourceID: id, Extra: map[string]any{}}, nil
}

func TestResolvePropagatesUpstreamErrors(t *testing.T) {
	wantErr := core.NewUpstream("test", errors.New("boom"))
	p := &countingProvider{err: wantErr}
	r := newResolver(p, time.Minute)

	_, _, err := r.Resolve(context.Background(), "RJ1", core.ResolveOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	if core.AsAPIError(err).Code != core.CodeUpstreamError {
		t.Errorf("code = %q", core.AsAPIError(err).Code)
	}
}

func TestRawRequestsBypassTheCache(t *testing.T) {
	p := &countingProvider{}
	r := newResolver(p, time.Minute)
	ctx := context.Background()

	// A normal request populates the cache.
	if _, _, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}

	// A raw request must hit the provider again rather than serving the cached
	// (raw-less) entry, and must not be reported as cached.
	_, cached, err := r.Resolve(ctx, "RJ1", core.ResolveOptions{IncludeRaw: true})
	if err != nil {
		t.Fatalf("raw resolve: %v", err)
	}
	if cached {
		t.Error("a raw request must not be reported as cached")
	}
	if got := p.calls.Load(); got != 2 {
		t.Errorf("calls = %d, want 2 (raw must bypass the cache)", got)
	}
	if r.CacheLen() != 1 {
		t.Errorf("cache length = %d, want 1 (raw must not be stored)", r.CacheLen())
	}
}
