package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const aiCommentTimeout = 3 * time.Minute

func (cfg androidHomeConfig) recommendationPaths(d *searchResult) []string {
	var paths []string
	if cfg.RecommendationDataSource != "TMDB" && cfg.EnableComments && d.DoubanID > 0 {
		paths = append(paths, fmt.Sprintf("/api/douban-recommendations?id=%d", d.DoubanID))
	}
	if cfg.RecommendationDataSource != "Douban" && d.Title != "" {
		paths = append(paths, "/api/tmdb-recommendations?title="+url.QueryEscape(d.Title))
	}
	return paths
}

func (c *apiClient) watchRecommendations(ctx context.Context, paths []string) ([]string, error) {
	items, err := c.watchPosters(ctx, paths)
	var titles []string
	for _, v := range items {
		titles = append(titles, v.Title)
	}
	return titles, err
}

func (c *apiClient) watchPosters(ctx context.Context, paths []string) ([]recommendation, error) {
	var err error
	for _, path := range paths {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		type response struct {
			Recommendations []struct{ Title, Poster, Rating, DoubanID string }
			Error           string
		}
		var result response
		result, err = requestJSON[response](ctx, c, path)
		if err != nil {
			continue
		}
		if result.Error != "" {
			err = errors.New(result.Error)
			continue
		}
		var items []recommendation
		for _, item := range result.Recommendations {
			if title := strings.TrimSpace(item.Title); title != "" {
				items = append(items, recommendation{ID: item.DoubanID, Title: title, Poster: item.Poster, Rate: item.Rating})
			}
		}
		if len(items) > 0 {
			return items, nil
		}
	}
	return nil, err
}

type aiComment struct {
	UserName, Time, Content string
	Rating                  *float64
	Votes                   int
}

func (c *apiClient) aiComments(ctx context.Context, title string) ([]aiComment, error) {
	result, err := requestJSON[struct {
		Comments []aiComment
		Error    string
	}](ctx, c, "/api/ai-comments?name="+url.QueryEscape(title)+"&count=10")
	if err != nil {
		return nil, err
	}
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	return result.Comments, nil
}

func (a *app) watchExtras(d *searchResult) {
	ui.Dynamic(func() {
		paths := a.mobileConfig.Get().recommendationPaths(d)
		if len(paths) == 0 {
			return
		}
		watchList(a, "更多推荐", "刷新推荐", 45*time.Second, func(ctx context.Context, c *apiClient) ([]string, error) {
			return c.watchRecommendations(ctx, paths)
		}, func(title string) {
			ui.Button(title).Style(touchStyle).OnClick(func() { a.searchFromHome(title) })
		})
	})
	ui.Show(func() bool { cfg := a.mobileConfig.Get(); return cfg.AIEnabled && cfg.AIEnableComments }, func() {
		watchList(a, "AI生成评论", "重新生成", aiCommentTimeout, func(ctx context.Context, c *apiClient) ([]aiComment, error) {
			return c.aiComments(ctx, d.Title)
		}, func(item aiComment) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(item.UserName + " · " + item.Time).Style(mutedStyle)
				ui.Text(item.Content)
				meta := fmt.Sprintf("%d 人觉得有用", item.Votes)
				if item.Rating != nil {
					meta = fmt.Sprintf("评分 %g/5 · %s", *item.Rating, meta)
				}
				ui.Text(meta).Style(mutedStyle)
			})
		})
	})
}

func watchList[T any](a *app, label, refresh string, timeout time.Duration, fetch func(context.Context, *apiClient) ([]T, error), render func(T)) {
	t := a.task()
	items := ui.NewSignalFunc([]T(nil), nil)
	ui.Button(func() string {
		if items.Get() != nil {
			return refresh
		}
		return label
	}).Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, timeout)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			data, err := fetch(ctx, c)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set(humanError(err))
					return
				}
				if len(data) == 0 {
					t.status.Set("暂无结果")
					data = []T{}
				}
				items.Set(data)
			}
		})
	})
	t.feedback()
	ui.Dynamic(func() {
		for _, item := range items.Get() {
			render(item)
		}
	})
}
