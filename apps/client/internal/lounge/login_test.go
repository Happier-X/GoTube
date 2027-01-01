package lounge

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

type loginEngine struct {
	tvbox.CompanionUIService
	events chan tvbox.CompanionUIEvent
	inputs chan map[string]any
}

func (e *loginEngine) CompanionUIEvents(ctx context.Context, cursor int64, wait int) (*tvbox.CompanionUIEventsResp, error) {
	if wait == 1 {
		return &tvbox.CompanionUIEventsResp{Cursor: 5}, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case ev := <-e.events:
		return &tvbox.CompanionUIEventsResp{Cursor: ev.Seq, Events: []tvbox.CompanionUIEvent{ev}}, nil
	}
}
func (e *loginEngine) SendCompanionUIInput(_ context.Context, in map[string]any) error {
	e.inputs <- in
	return nil
}

func TestLoginRelay(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 80, 80))); err != nil {
		t.Fatal(err)
	}
	picture := base64.StdEncoding.EncodeToString(buf.Bytes())
	for _, mode := range []string{"config", "cancel", "lost", "generic", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			cat := fixtureCatalog(t)
			synctest.Test(t, func(t *testing.T) {
				engine := &loginEngine{events: make(chan tvbox.CompanionUIEvent, 5), inputs: make(chan map[string]any, 5)}
				cat.Dialogs = engine
				show := func(seq int64, id int, node *tvbox.CompanionUINode) {
					engine.events <- tvbox.CompanionUIEvent{Type: "show", Seq: seq, Dialog: &tvbox.CompanionUIDialog{ID: id, Content: node}}
				}
				qr := &tvbox.CompanionUINode{Kind: "image", PNG: picture}
				calls := 0
				reader := tvbox.NewSpiderReader(func(ctx context.Context, op, value, flag string) (string, error) {
					switch op {
					case "home":
						return `{"list":[{"vod_id":"x","vod_name":"登入自己网盘","action":"LoginShow"}]}`, nil
					case "action":
						if value != "LoginShow" {
							return "", invalid
						}
						show(6, 2, &tvbox.CompanionUINode{ID: 11, Text: "我的优汐- 未登录", Clickable: true})
						return "{}", nil
					case "play":
						calls++
						if calls > 1 {
							return `{"url":"https://cdn.example/movie.mp4"}`, nil
						}
						if mode == "blocked" {
							show(6, 3, nil)
							engine.events <- tvbox.CompanionUIEvent{Type: "update", Seq: 7, Dialog: &tvbox.CompanionUIDialog{ID: 3, Content: qr}}
						} else if mode != "config" {
							show(7, 3, qr)
						}
						if mode == "blocked" {
							<-ctx.Done()
							return "", ctx.Err()
						}
						if mode == "generic" {
							return "", invalid
						}
						return `{"msg":"未扫码登录无法播放 private"}`, nil
					}
					return "", invalid
				})
				src := cat.Sources[0]
				src.Open = func(context.Context) (*tvbox.Client, error) { return reader, nil }
				center := src
				center.ID = "center"
				center.Site.API = "csp_MyDrive"
				cat.Sources = []Source{src, center}
				ep := episode{ID: "episode", Flag: "优汐智1", film: item{Site: src.ID}}
				cat.device("tv").episodes = map[string]episode{ep.ID: ep}
				ctx := context.Background()
				start, err := cat.call(ctx, "/v1/play", request{Site: src.ID, ID: ep.ID, Flag: ep.Flag, Scan: true}, "tv")
				if err != nil {
					t.Fatal(err)
				}
				q := request{Ticket: start.(map[string]any)["ticket"].(string)}
				if _, err = cat.call(ctx, "/v1/loginpoll", q, "other"); err == nil {
					t.Fatal("cross-device poll")
				}
				if _, err = cat.call(ctx, "/v1/logincancel", q, "other"); err == nil {
					t.Fatal("cross-device cancel")
				}
				synctest.Wait()
				if mode == "config" {
					time.Sleep(1100 * time.Millisecond)
					synctest.Wait()
					if len(engine.inputs) != 1 {
						t.Fatal("no click")
					}
					input := <-engine.inputs
					if input["type"] != "click" || input["view"] != 11 {
						t.Fatal(input)
					}
					show(7, 3, qr)
					synctest.Wait()
				}
				status, err := cat.call(ctx, "/v1/loginpoll", q, "tv")
				if err != nil || status.(map[string]any)["image"] != picture {
					t.Fatal("missing code", err, status)
				}
				switch mode {
				case "cancel", "blocked":
					if _, err = cat.call(ctx, "/v1/logincancel", q, "tv"); err != nil {
						t.Fatal(err)
					}
				case "lost":
					time.Sleep(21 * time.Second)
				default:
					time.Sleep(4 * time.Second)
					synctest.Wait()
					result, err := cat.call(ctx, "/v1/loginpoll", q, "tv")
					if err != nil || result.(map[string]any)["url"] != "https://cdn.example/movie.mp4" || calls != 2 {
						t.Fatal(result, err, calls)
					}
				}
				synctest.Wait()
				if cat.login != nil || len(engine.inputs) == 0 {
					t.Fatal("unfinished login")
				}
				if input := <-engine.inputs; input["type"] != "cancel" || input["dialog"] != 3 {
					t.Fatal(input)
				}
				if mode == "config" && (len(engine.inputs) != 1 || (<-engine.inputs)["dialog"] != 2) {
					t.Fatal("list left open")
				}
				if _, err = cat.call(ctx, "/v1/loginpoll", q, "tv"); err == nil {
					t.Fatal("ticket replay")
				}
			})
		})
	}
}
