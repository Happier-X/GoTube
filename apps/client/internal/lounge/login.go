package lounge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"image/png"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// The JVM has one global dialog stack. Only one paired TV may drive it.
// Catalog.mu protects the snapshot. The lease also covers a lost start reply.
type loginJob struct {
	dev, ticket, image string
	cancel             context.CancelFunc
	lease              *time.Timer
	result             any
	done, stopped      bool
}

func (c *Catalog) startLogin(src *Source, reader *tvbox.Client, s *session, dev string, ep episode) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.lists[dev] != s || c.login != nil {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	j := &loginJob{dev: dev, ticket: rand.Text(), cancel: cancel}
	c.login = j
	j.lease = time.AfterFunc(20*time.Second, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.login == j {
			c.cancelLocked(j)
		}
	})
	go func() {
		result := c.runLogin(ctx, j, src, reader, s, ep)
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		j.result, j.done = result, true
		if j.stopped {
			c.login = nil
		}
	}()
	return map[string]any{"ticket": j.ticket}, nil
}

func (c *Catalog) cancelLocked(j *loginJob) {
	j.lease.Stop()
	j.cancel()
	j.stopped = true
	if j.done {
		c.login = nil
	}
}

func (c *Catalog) stopLoginLocked(dev string) {
	if j := c.login; j != nil && (dev == "" || dev == j.dev) {
		c.cancelLocked(j)
	}
}

func (c *Catalog) loginStatus(dev, ticket string, cancel bool) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j := c.login
	if j == nil || j.stopped || dev != j.dev || ticket != j.ticket {
		return nil, invalid
	}
	if cancel || j.done {
		c.cancelLocked(j)
		if cancel {
			return struct{}{}, nil
		}
		if j.result == nil {
			return nil, invalid
		}
		return j.result, nil
	}
	j.lease.Reset(20 * time.Second)
	return map[string]any{"ticket": ticket, "image": j.image}, nil
}

// Adapted from MyDouyin 224818d0 mode_tvbox_qr.go (Apache-2.0).
// Snapshot the cursor before play to avoid replaying old desktop dialogs.
func (c *Catalog) runLogin(ctx context.Context, j *loginJob, src *Source, reader *tvbox.Client, s *session, ep episode) any {
	var cursor int64
	snapshot, release := context.WithTimeout(ctx, 2*time.Second)
	initial, err := c.Dialogs.CompanionUIEvents(snapshot, 0, 1)
	release()
	if initial != nil {
		cursor = initial.Cursor
	}
	scan, stop := context.WithCancel(ctx)
	defer stop()
	shown := make(chan struct{})
	config := make(chan struct{})
	if err == nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.watchLogin(scan, j, cursor, ep.Flag, config, shown)
		}()
		defer func() { stop(); <-done }()
	}
	play := func() any {
		if ctx.Err() != nil || (c.Current != nil && !c.Current()) {
			return nil
		}
		result, _ := c.play(ctx, src, reader, s, j.dev, ep)
		return result
	}
	result := play()
	if (result != nil && !needsLogin(result)) || err != nil {
		return result
	}
	select {
	case <-shown:
	case <-ctx.Done():
		return nil
	case <-time.After(time.Second):
		if result == nil || !c.openLogin(ctx, src, config) {
			return result
		}
		select {
		case <-shown:
		case <-ctx.Done():
			return nil
		case <-time.After(12 * time.Second):
			return result
		}
	}
	// LocalEngine may collapse a spider interaction error into a generic
	// failure. A code observed during this play is enough to keep polling.
	result = map[string]any{"loginRequired": true}
	for {
		select {
		case <-ctx.Done():
			return result
		case <-time.After(3 * time.Second):
			if next := play(); next != nil && !needsLogin(next) {
				return next
			}
		}
	}
}

func needsLogin(result any) bool {
	r, _ := result.(map[string]any)
	return r["loginRequired"] == true
}

func (c *Catalog) openLogin(ctx context.Context, src *Source, config chan struct{}) bool {
	for i := range c.Sources {
		center := &c.Sources[i]
		if center.SubscriptionID != src.SubscriptionID || center.Depot != src.Depot || center.Open == nil || !tvbox.IsConfigCenterSite(center.Site) || center.Site.IsJSSpider() {
			continue
		}
		reader, err := center.Open(ctx)
		if err != nil {
			continue
		}
		card, ok := tvbox.FindLoginCard(ctx, reader, center.Site)
		if !ok || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(card.Action)), "login") {
			continue
		}
		close(config)
		_, err = reader.SpiderAction(ctx, center.Site, card.Action)
		return err == nil
	}
	return false
}

func (c *Catalog) watchLogin(ctx context.Context, j *loginJob, cursor int64, flag string, config, shown chan struct{}) {
	var list, button, dialog, opened int
	var image string
	pressed := false
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, id := range []int{dialog, list} {
			if id != 0 {
				_ = c.Dialogs.SendCompanionUIInput(cleanup, map[string]any{"dialog": id, "type": "cancel"})
			}
		}
	}()
	for ctx.Err() == nil {
		batch, err := c.Dialogs.CompanionUIEvents(ctx, cursor, 1500)
		if err != nil || batch == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
				continue
			}
		}
		if batch.Reset {
			dialog, list = 0, 0
			j.cancel()
			return
		}
		for _, ev := range batch.Events {
			if ev.Seq <= cursor {
				continue
			}
			switch ev.Type {
			case "show", "update":
				d := ev.Dialog
				if d == nil || d.ID <= 0 {
					continue
				}
				// Some spiders show a blank dialog before loading its bitmap.
				// Never adopt updates to a pre-existing desktop dialog.
				if ev.Type == "show" {
					opened = d.ID
				} else if d.ID != opened && d.ID != dialog && d.ID != list {
					continue
				}
				if !pressed {
					select {
					case <-config:
						if n := tvbox.PanLoginNode(d.Content, flag); n != nil && n.ID > 0 {
							list, button = d.ID, n.ID
							continue
						}
					default:
					}
				}
				if picture := loginPNG(d.Content); picture != "" {
					dialog, image = d.ID, picture
				}
			case "dismiss":
				if ev.ID == 0 || ev.ID == opened {
					opened = 0
				}
				if ev.ID == 0 || ev.ID == dialog {
					dialog, image = 0, ""
				}
				if ev.ID == 0 || ev.ID == list {
					list = 0
				}
			}
		}
		cursor = max(cursor, batch.Cursor)
		if ctx.Err() == nil && list != 0 && !pressed && dialog == 0 {
			pressed = true
			_ = c.Dialogs.SendCompanionUIInput(ctx, map[string]any{"dialog": list, "type": "click", "view": button})
		}
		c.mu.Lock()
		j.image = image
		c.mu.Unlock()
		if image != "" && shown != nil {
			close(shown)
			shown = nil
		}
	}
}

func loginPNG(n *tvbox.CompanionUINode) string {
	if n == nil {
		return ""
	}
	if n.Kind == "image" && len(n.PNG) > 0 && len(n.PNG) <= 512<<10 {
		raw, err := base64.StdEncoding.DecodeString(n.PNG)
		if err == nil {
			cfg, err := png.DecodeConfig(bytes.NewReader(raw))
			if err == nil && cfg.Width == cfg.Height && cfg.Width >= 32 && cfg.Width <= 1536 {
				return n.PNG
			}
		}
	}
	for _, child := range n.Children {
		if v := loginPNG(child); v != "" {
			return v
		}
	}
	return ""
}
