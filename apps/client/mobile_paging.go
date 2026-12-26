package main

import (
	"context"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mobileFeed[T any] struct {
	items         []T
	next          int
	loading, done bool
}

func (f *mobileFeed[T]) begin() bool {
	if f.loading || f.done {
		return false
	}
	f.loading = true
	return true
}
func (f *mobileFeed[T]) complete(items []T, more bool, err error) {
	f.loading = false
	if err != nil {
		return
	}
	f.done = !more || len(items) == 0
	f.items = append(f.items, items...)
	f.next++
}

type feedRow[T any] struct {
	start int
	items []T
}

func scrollFeed[T any](a *app, scroll *ui.ScrollState, fetch func(context.Context, *apiClient, int) ([]T, bool, error), card func(T)) {
	progressiveFeed(a, scroll, func(ctx context.Context, c *apiClient, page int, _ func([]T)) ([]T, bool, error) {
		return fetch(ctx, c, page)
	}, card)
}

func progressiveFeed[T any](a *app, scroll *ui.ScrollState, fetch func(context.Context, *apiClient, int, func([]T)) ([]T, bool, error), card func(T)) {
	request := &latestRequest{}
	ui.OnCleanup(request.stop)
	f := mobileFeed[T]{next: 1}
	rows := ui.NewSignalFunc([]feedRow[T](nil), nil)
	status := ui.NewSignal("")
	failed := ui.NewSignal(false)
	loading := ui.NewSignal(false)
	draw := func(items []T) {
		result := make([]feedRow[T], 0, (len(items)+2)/3)
		for row := range slices.Chunk(items, 3) {
			result = append(result, feedRow[T]{len(result) * 3, row})
		}
		rows.Set(result)
	}
	load := func() {
		if !f.begin() {
			return
		}
		loading.Set(true)
		failed.Set(false)
		status.Set("正在加载…")
		page := f.next
		ctx, cancel, token := request.start(sourceSearchTimeout)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			items, more, err := fetch(ctx, c, page, func(partial []T) {
				a.win.Update(func() {
					if ctx.Err() != nil || a.api != c || !request.current(token) || !f.loading || f.next != page {
						return
					}
					draw(append(slices.Clone(f.items), partial...))
					status.Set("其余内容加载中…")
				})
			})
			return func() {
				if !request.current(token) {
					return
				}
				f.complete(items, more, err)
				loading.Set(false)
				if err != nil {
					failed.Set(true)
					if len(items) > 0 {
						draw(append(slices.Clone(f.items), items...))
						status.Set("部分内容加载失败，请重试")
					} else {
						status.Set(humanError(err))
					}
					return
				}
				draw(f.items)
				switch {
				case len(f.items) == 0:
					status.Set("暂无内容")
				case f.done:
					status.Set("已全部加载")
				default:
					status.Set("")
				}
			}
		})
	}
	ui.For(rows, func(row feedRow[T]) int { return row.start }, func(row feedRow[T]) { mobileGrid(row.items, 12, card) })
	ui.Show(func() bool { return status.Get() != "" }, func() { ui.Text(status).Style(mutedStyle, s.AlignSelf(s.Center)) })
	ui.Show(func() bool { return !loading.Get() && (failed.Get() || status.Get() == "") }, func() {
		ui.Button(func() string {
			if failed.Get() {
				return "重试"
			}
			return "加载更多"
		}).Style(touchStyle, s.AlignSelf(s.Center)).OnClick(load)
	})
	if scroll != nil {
		ui.Watch(func() bool { return scroll.Y() > 0 && scroll.MaxY()-scroll.Y() < 180 }, func(near, _ bool) {
			if near && !failed.Peek() {
				load()
			}
		})
	}
	load()
}
func (a *app) doubanFeed(scroll *ui.ScrollState, path func(offset int) string) {
	scrollFeed(a, scroll, func(ctx context.Context, c *apiClient, page int) ([]recommendation, bool, error) {
		out, err := requestJSON[struct{ List []recommendation }](ctx, c, path((page-1)*25))
		return out.List, len(out.List) >= 25, err
	}, a.recommendationCard)
}
