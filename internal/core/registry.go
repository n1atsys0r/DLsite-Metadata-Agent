package core

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// ResolveOptions carries per-request overrides that survive the trip from the
// HTTP layer down to a provider.
type ResolveOptions struct {
	// Description selects the long-form body: DescriptionFull, DescriptionSummary
	// or a provider-specific default when empty.
	Description string
	// IncludeRaw attaches the upstream payload the mapping was derived from.
	IncludeRaw bool
	// Refresh bypasses the cache and replaces the stored entry.
	Refresh bool
}

// Resolver turns an identifier into a Work, applying caching.
//
// It is declared here rather than in the HTTP package so both the HTTP layer and
// the cache-backed implementation can depend on the same contract without an
// import cycle.
type Resolver interface {
	// Resolve returns the work for id. cached reports whether the answer came
	// from the local cache rather than the source.
	Resolve(ctx context.Context, id string, opts ResolveOptions) (*Work, bool, error)
}

// Provider converts one site's catalogue entry into a Work.
//
// A provider is responsible for validating the identifiers it claims, doing its
// own upstream I/O, and translating upstream failures into *APIError values from
// this package. Returning an unclassified error is treated as an internal error.
type Provider interface {
	// Name is the stable source identifier exposed as work.source in responses.
	Name() string
	// Supports reports whether this provider can resolve the (already trimmed,
	// upper-cased) identifier. Providers must not do I/O here.
	Supports(id string) bool
	// Fetch resolves the identifier with default options. Implementations must
	// honour ctx.
	Fetch(ctx context.Context, id string) (*Work, error)
}

// Registry routes identifiers to providers in registration order.
//
// It is safe for concurrent reads after the initial registration, which is the
// only pattern the service uses (providers are wired in main and never added to
// afterwards).
type Registry struct {
	mu        sync.RWMutex
	providers []Provider
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Register appends a provider. Later providers only see identifiers that all
// earlier providers declined.
func (r *Registry) Register(p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers = append(r.providers, p)
}

// Providers returns a snapshot of the registered providers, in routing order.
func (r *Registry) Providers() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, len(r.providers))
	copy(out, r.providers)
	return out
}

// Resolve finds the provider that owns id.
//
// The identifier is normalised to upper case here so every provider can assume
// canonical input; per-provider validation still happens inside Supports.
func (r *Registry) Resolve(id string) (Provider, string, error) {
	norm := strings.ToUpper(strings.TrimSpace(id))
	if norm == "" {
		return nil, "", NewInvalidID(id, "identifier is empty")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.providers {
		if p.Supports(norm) {
			return p, norm, nil
		}
	}

	// A bare number is the most likely mistake: it is what a user copies out of a
	// folder name. Say so, rather than the generic "unrecognised format".
	if _, err := strconv.Atoi(norm); err == nil {
		return nil, "", NewInvalidID(id,
			"bare numbers are ambiguous; prefix it with the source (e.g. RJ01203791)")
	}
	return nil, "", NewInvalidID(id, "no provider recognises this identifier format")
}
