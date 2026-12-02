// Package service wires providers to the cache and exposes a Resolver for the
// HTTP layer.
//
// The separation exists so the HTTP package depends on an interface it defines
// the needs of, while this package owns the caching policy. Neither imports the
// other.
package service

import (
	"context"
	"time"

	"github.com/rosystain/dlma-api/internal/cache"
	"github.com/rosystain/dlma-api/internal/core"
)

// OptionProvider is a provider that can vary its output per request.
//
// Plain core.Provider cannot, because the description body is an optional second
// upstream call that is expensive to fetch. Providers that support the choice
// implement this; others are called through Fetch with their own defaults.
type OptionProvider interface {
	core.Provider
	FetchWithOptions(ctx context.Context, id string, opts core.FetchOptions) (*core.Work, error)
}

// Resolver resolves identifiers through the provider registry, memoising results
// for cacheTTL.
type Resolver struct {
	registry *core.Registry
	cache    *cache.Cache[*core.Work]
	ttl      time.Duration
}

// Options configures a Resolver.
type Options struct {
	Registry  *core.Registry
	CacheSize int
	CacheTTL  time.Duration
}

// New builds a Resolver. A zero or negative CacheTTL keeps entries forever and a
// zero CacheSize falls back to the cache package's default.
func New(opts Options) *Resolver {
	return &Resolver{
		registry: opts.Registry,
		cache:    cache.New[*core.Work](opts.CacheSize, opts.CacheTTL),
		ttl:      opts.CacheTTL,
	}
}

// Resolve implements core.Resolver.
//
// Cache semantics:
//   - the key includes the description mode, because "full" and "summary" are
//     different payloads for the same identifier;
//   - not-found is never cached, so a work published later becomes visible
//     immediately instead of after the TTL;
//   - refresh forces a re-fetch and overwrites the entry;
//   - concurrent misses coalesce, so a burst of identical requests costs one
//     upstream round trip.
func (r *Resolver) Resolve(ctx context.Context, id string, opts core.ResolveOptions) (*core.Work, bool, error) {
	provider, canonical, err := r.registry.Resolve(id)
	if err != nil {
		return nil, false, err
	}

	mode := opts.Description
	if mode == "" {
		mode = core.DescriptionFull
	}

	// The cache key must include every knob that changes the payload.
	key := provider.Name() + ":" + canonical + ":" + mode

	fetch := func(ctx context.Context, includeRaw bool) (*core.Work, error) {
		if op, ok := provider.(OptionProvider); ok {
			return op.FetchWithOptions(ctx, canonical, core.FetchOptions{
				Description: mode,
				IncludeRaw:  includeRaw,
			})
		}
		return provider.Fetch(ctx, canonical)
	}

	// Raw payloads are a debugging aid and would otherwise double every cache
	// entry for a feature almost nobody uses, so a raw request bypasses the cache
	// in both directions: it never reads a stored entry and never stores one.
	if opts.IncludeRaw {
		work, err := fetch(ctx, true)
		if err != nil {
			return nil, false, err
		}
		return work, false, nil
	}

	if opts.Refresh {
		work, err := fetch(ctx, false)
		if err != nil {
			return nil, false, err
		}
		r.cache.Set(key, work)
		return work, false, nil
	}

	work, cached, err := r.cache.Load(ctx, key, func(ctx context.Context) (*core.Work, error) {
		return fetch(ctx, false)
	})
	if err != nil {
		return nil, false, err
	}
	return work, cached, nil
}

// CacheLen exposes the number of cached entries for diagnostics.
func (r *Resolver) CacheLen() int { return r.cache.Len() }
