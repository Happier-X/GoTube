package main

import "context"

// A new subscription snapshot must never join a request from an older one.
type catalogRequest struct {
	plan *cmsPlan
	key  string
}

type catalogFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	players int
	items   []searchResult
	err     error
}

func (d *directCatalog) cancelLookupsLocked() {
	for _, f := range d.pendingLookups {
		f.cancel()
	}
}

// Called with d.mu held after cache checks. Release it before waiting.
// The key includes the source, operation and input. Only share metadata,
// never resolved media URLs. Each caller keeps its own cancellation.
func (d *directCatalog) joinLookupLocked(ctx context.Context, p *cmsPlan, s cmsSite, field, value, key string, play bool) ([]searchResult, error) {
	r := catalogRequest{p, key}
	if d.pendingLookups == nil {
		d.pendingLookups = make(map[catalogRequest]*catalogFlight)
	}
	f := d.pendingLookups[r]
	if f == nil {
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &catalogFlight{done: make(chan struct{}), cancel: cancel}
		d.pendingLookups[r] = f
		go func() {
			defer cancel()
			items, err := d.requestSource(work, p, s, field, value)
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.pendingLookups[r] == f {
				delete(d.pendingLookups, r)
				f.items, f.err = d.finishLookupLocked(work, p, s, field, key, f.players > 0, items, err)
				close(f.done)
			}
		}()
	}
	f.waiters++
	if play {
		f.players++
	}
	d.mu.Unlock()

	select {
	case <-ctx.Done():
		d.mu.Lock()
		f.waiters--
		if play {
			f.players--
		}
		if f.waiters == 0 && d.pendingLookups[r] == f {
			delete(d.pendingLookups, r)
			f.cancel()
		}
		d.mu.Unlock()
		return nil, ctx.Err()
	case <-f.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return cloneCMS(f.items), f.err
	}
}
