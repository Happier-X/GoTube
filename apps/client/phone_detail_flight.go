package main

import "context"

// A new subscription snapshot must never join a request from an older one.
type detailRequest struct {
	plan *cmsPlan
	key  string
}

type detailFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	players int
	items   []searchResult
	err     error
}

func (d *directCatalog) cancelDetailsLocked() {
	for _, f := range d.pendingDetails {
		f.cancel()
	}
}

// Called with d.mu held after cache checks. Release it before waiting.
// Only foreground metadata is shared, never a plugin's resolved media URL.
func (d *directCatalog) joinDetailLocked(ctx context.Context, p *cmsPlan, s cmsSite, id, key string, play bool) ([]searchResult, error) {
	r := detailRequest{p, key}
	if d.pendingDetails == nil {
		d.pendingDetails = make(map[detailRequest]*detailFlight)
	}
	f := d.pendingDetails[r]
	if f == nil {
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &detailFlight{done: make(chan struct{}), cancel: cancel}
		d.pendingDetails[r] = f
		go func() {
			defer cancel()
			items, err := d.requestSource(work, p, s, "ids", id)
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.pendingDetails[r] == f {
				delete(d.pendingDetails, r)
				f.items, f.err = d.finishLookupLocked(work, p, s, "ids", key, f.players > 0, items, err)
			}
			close(f.done)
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
		if f.waiters == 0 && d.pendingDetails[r] == f {
			delete(d.pendingDetails, r)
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
