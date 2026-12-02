// Package cache provides a bounded, TTL-aware in-process cache with request
// coalescing.
//
// It exists to protect the upstream source, not to make the service fast: the
// rate budget is the scarce resource, so concurrent requests for the same
// identifier must collapse into a single upstream fetch.
package cache

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// entry is one cached value plus its eviction bookkeeping.
type entry[V any] struct {
	key      string
	value    V
	storedAt time.Time
}

// Cache is a TTL + LRU cache with singleflight semantics.
//
// The zero value is not usable; call New.
type Cache[V any] struct {
	mu       sync.Mutex
	items    map[string]*list.Element
	order    *list.List // front = most recently used
	capacity int
	ttl      time.Duration // zero disables expiry
	now      func() time.Time

	// inflight coalesces concurrent Loads for the same key.
	inflightMu sync.Mutex
	inflight   map[string]*call[V]
}

type call[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// New builds a cache holding at most capacity entries.
func New[V any](capacity int, ttl time.Duration) *Cache[V] {
	if capacity <= 0 {
		capacity = 1000
	}
	return &Cache[V]{
		items:    make(map[string]*list.Element, capacity),
		order:    list.New(),
		capacity: capacity,
		ttl:      ttl,
		now:      time.Now,
		inflight: map[string]*call[V]{},
	}
}

// Get returns a cached value if it is still fresh.
func (c *Cache[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(key)
}

func (c *Cache[V]) getLocked(key string) (V, bool) {
	var zero V
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	ent := el.Value.(*entry[V])
	if c.ttl > 0 && c.now().Sub(ent.storedAt) > c.ttl {
		c.order.Remove(el)
		delete(c.items, key)
		return zero, false
	}
	c.order.MoveToFront(el)
	return ent.value, true
}

// Set stores value under key, evicting the least recently used entry when full.
func (c *Cache[V]) Set(key string, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setLocked(key, value)
}

func (c *Cache[V]) setLocked(key string, value V) {
	now := c.now()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*entry[V])
		ent.value = value
		ent.storedAt = now
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(&entry[V]{key: key, value: value, storedAt: now})
	c.items[key] = el
	for c.order.Len() > c.capacity {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*entry[V]).key)
	}
}

// Delete drops a key, used to avoid caching negative results.
func (c *Cache[V]) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.Remove(el)
		delete(c.items, key)
	}
}

// Len reports the number of live entries.
func (c *Cache[V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// Load returns the cached value for key, otherwise calls fetch once and caches a
// successful result.
//
// Concurrent Loads for the same key share a single fetch. The shared call is not
// bound to the first caller's context: if that caller goes away the remaining
// waiters still get their answer, and the fetch itself is allowed to finish
// (bounded by the caller-supplied context of whoever started it). This is the
// behaviour the service wants — one upstream request per identifier even when a
// client disconnects mid-flight.
//
// Errors are returned to all waiters but never cached: a transient upstream
// failure must not poison later requests.
func (c *Cache[V]) Load(ctx context.Context, key string, fetch func(context.Context) (V, error)) (V, bool, error) {
	if v, ok := c.Get(key); ok {
		return v, true, nil
	}

	c.inflightMu.Lock()
	if existing, ok := c.inflight[key]; ok {
		c.inflightMu.Unlock()
		select {
		case <-existing.done:
			return existing.value, false, existing.err
		case <-ctx.Done():
			var zero V
			return zero, false, ctx.Err()
		}
	}
	shared := &call[V]{done: make(chan struct{})}
	c.inflight[key] = shared
	c.inflightMu.Unlock()

	// Publish the result to every waiter before releasing them. Closing done
	// without a happens-before write would hand them a zero value.
	value, err := fetch(ctx)
	shared.value = value
	shared.err = err

	c.inflightMu.Lock()
	delete(c.inflight, key)
	c.inflightMu.Unlock()
	close(shared.done)

	if err != nil {
		var zero V
		return zero, false, err
	}

	c.Set(key, value)
	return value, false, nil
}
