package provider

import (
	"context"
	"encoding/json"
	"sync"
)

// listEntry is one fetch of a list endpoint. done closes once data or err is
// set.
type listEntry struct {
	done chan struct{}
	data json.RawMessage
	err  error
}

// listCache shares list-endpoint responses between natural-key lookups.
// pfSense serves a full rule list in about 9 s, and tofu looks rules up in
// parallel, so per-lookup fetches queue on the box until the client times out.
// Concurrent lookups of one path wait on a single request, and the response
// serves later lookups until a write to the endpoint invalidates it.
//
// A cached list only suggests an id; callers confirm it with a read by id.
// The zero value is ready to use.
type listCache struct {
	mu      sync.Mutex
	entries map[string]*listEntry
}

// get returns the list at path, fetching it when no entry exists. cached
// reports that the entry was already complete, so it may predate the caller.
// stale, when non-nil, is an entry the caller found out of date: it is
// dropped before the lookup, so the call fetches again (or joins a fetch
// another caller started after the drop). Errors are not cached.
func (c *listCache) get(ctx context.Context, path string, stale *listEntry, fetch func(context.Context) (json.RawMessage, error)) (entry *listEntry, cached bool, err error) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]*listEntry{}
	}
	if stale != nil && c.entries[path] == stale {
		delete(c.entries, path)
	}
	e, ok := c.entries[path]
	if ok {
		select {
		case <-e.done:
			cached = true
		default:
		}
	} else {
		e = &listEntry{done: make(chan struct{})}
		c.entries[path] = e
		// The fetch outlives the caller that started it, which other
		// callers may be waiting on; the client's timeout bounds it.
		go func(ctx context.Context) {
			data, err := fetch(ctx)
			c.mu.Lock()
			e.data, e.err = data, err
			if err != nil && c.entries[path] == e {
				delete(c.entries, path)
			}
			c.mu.Unlock()
			close(e.done)
		}(context.WithoutCancel(ctx))
	}
	c.mu.Unlock()

	select {
	case <-e.done:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	if e.err != nil {
		return nil, false, e.err
	}
	return e, cached, nil
}

// invalidate drops the entry for path, finished or in flight, so the next
// lookup fetches a list that includes the write that just happened.
func (c *listCache) invalidate(path string) {
	c.mu.Lock()
	delete(c.entries, path)
	c.mu.Unlock()
}
