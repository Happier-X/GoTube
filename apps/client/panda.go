package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Snapshot of PandaTv resources/play-sources.json. See PANDATV-LICENSE.txt.
//
//go:embed panda_sources.json
var pandaManifest []byte

//go:embed PANDATV-LICENSE.txt
var pandaLicense string

const pandaIkanAPI = "builtin://panda/ikanpp"

var pandaGroups = []tvbox.Subscription{
	{ID: "builtin-panda-official", Name: "爱看官方", URL: "builtin://panda/official"},
	{ID: "builtin-panda-cms", Name: "第三方片源", URL: "builtin://panda/cms"},
}

func pandaGroup(id string) (tvbox.Subscription, bool) {
	for _, sub := range pandaGroups {
		if sub.ID == id {
			return sub, true
		}
	}
	return tvbox.Subscription{}, false
}

func pandaBuiltin(sub tvbox.Subscription) bool {
	known, ok := pandaGroup(sub.ID)
	return ok && known.URL == sub.URL
}

// Use the same readers as the PandaTV page, without the account's HTTP
// transport, history or any of the user's local subscriptions.
func (p vodProfile) searchBuiltins(ctx context.Context, word string, publish func([]searchResult)) {
	var blocked []string
	if p.api != nil {
		if plan := p.api.directPlan(ctx); plan != nil {
			blocked = plan.Blocked
		}
	}
	if ctx.Err() != nil {
		return
	}
	last := 0
	update := func(r *vodSearchResult) {
		if r == nil || len(r.sources) == last || ctx.Err() != nil {
			return
		}
		last = len(r.sources)
		var items []searchResult
		for _, g := range r.groups {
			for _, item := range g.items {
				if slices.ContainsFunc(blocked, func(word string) bool {
					return word != "" && strings.Contains(item.TypeName, word)
				}) {
					continue
				}
				src := r.sources[item.Source]
				if src.sel == nil || !pandaBuiltin(src.sel.sub) {
					continue
				}
				item.builtin = &src
				item.Source = "panda:" + src.sel.sub.ID + ":" + src.page.site.Key
				item.SourceName = "PandaTV · " + src.page.site.Name
				if !allowedVOD(item.Poster) {
					item.Poster = ""
				}
				items = append(items, item)
			}
		}
		// An undated hit can appear in several year groups.
		publish(mergeSearchResults(nil, items))
	}
	r, _ := p.searchStream(ctx, tvbox.State{Subscriptions: pandaGroups}, word, nil, update)
	update(r)
}

func hasBuiltin(items []searchResult) bool {
	return slices.ContainsFunc(items, func(v searchResult) bool { return v.builtin != nil })
}

func pandaHit(item searchResult) vodHit {
	src := *item.builtin
	item.builtin = nil
	return vodHit{src, item}
}

func (p vodProfile) pandaEpisode(ctx context.Context, anchor searchResult, index int) (vodCursor, bool) {
	search, stop := context.WithCancel(ctx)
	defer stop()
	var cursor vodCursor
	// Each search update includes the hits from earlier batches.
	tried := map[string]bool{}
	p.searchBuiltins(search, anchor.Title, func(items []searchResult) {
		for _, item := range items {
			key := detailPath(item.Source, item.ID)
			if tried[key] || !compatibleTitle(anchor, item) {
				continue
			}
			tried[key] = true
			film, err := p.film(search, pandaHit(item))
			if err != nil || !sameAndroidTitle(anchor, film.hit.item) {
				continue
			}
			for i, line := range film.detail.Routes {
				slot := sourceEpisodeIndex(anchor, localEpisodeData(film.detail.Vod, line), index)
				if slot >= 0 && slot < len(line.Episodes) {
					cursor = vodCursor{film, i, slot}
					stop()
					return
				}
			}
		}
	})
	return cursor, cursor.film != nil
}

func (a *app) openSearchChoice(item searchResult, items []searchResult) {
	if item.builtin == nil {
		if a.mobileConfig != nil {
			a.openWatch(item, true)
		} else {
			a.openDetail(item.Source, item.ID)
		}
		return
	}
	location := a.router.Location()
	proxy := a.store.loadSettings().VODProxy
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	a.runRequest(ctx, cancel, func(ctx context.Context, client *apiClient) func() {
		p := vodProfile{http: vodHTTP(proxy, false), api: client}
		defer p.http.CloseIdleConnections()
		film, err := p.film(ctx, pandaHit(item))
		return func() {
			if a.router.Location() != location {
				return
			}
			if err != nil {
				a.notice.Set(err.Error())
				return
			}
			a.playPandaChoice(film, items)
		}
	})
}

func (a *app) playPandaChoice(film *vodFilm, items []searchResult) {
	if !film.hasEpisodes() {
		a.notice.Set("该源无可用分集")
		return
	}
	for _, v := range items {
		if v.builtin != nil {
			film.alternatives = append(film.alternatives, pandaHit(v))
		}
	}
	a.playLocal(vodCursor{film: film, route: tvbox.PickDefaultRoute(film.detail.Routes, "")}, 0)
}

func (a *app) desktopSearchGroups(groups []searchGroup, selected *ui.Signal[string]) {
	key := selected.Get()
	for _, g := range groups {
		if g.key == key && len(g.items) > 1 && hasBuiltin(g.items) {
			ui.Button("返回搜索结果").Style(touchStyle).OnClick(func() { selected.Set("") })
			ui.Text(g.items[0].Title).Style(titleStyle)
			vodRows(g.items, func(v searchResult) {
				ui.Button(searchSource(v)).Style(touchStyle).OnClick(func() { a.openSearchChoice(v, g.items) })
			})
			return
		}
	}
	mediaGrid(groups, func(g searchGroup) {
		item := g.items[0]
		if len(g.items) > 1 && hasBuiltin(g.items) {
			meta := strings.Join(compactPlaybackMeta(fmt.Sprintf("%d 个片源", len(g.items)), item.Year), " · ")
			posterCard(item.Title, meta, item.Poster, func() { selected.Set(g.key) })
			return
		}
		a.resultCard(item)
	})
}

func pandaConfig(sub tvbox.Subscription) *tvbox.LoadedConfig {
	cfg := &tvbox.LoadedConfig{}
	if !pandaBuiltin(sub) {
		return cfg
	}
	if sub.ID == pandaGroups[0].ID {
		cfg.Sites = []tvbox.Site{{Key: "ikanpp-official", Name: "爱看（官方）", Type: tvbox.SiteSpider, API: pandaIkanAPI, Searchable: 1, Changeable: 1}}
		return cfg
	}
	type source struct {
		Key, Name, API string
		Enabled        bool
		Priority       int
	}
	var rules struct{ Sources []source }
	if json.Unmarshal(pandaManifest, &rules) != nil {
		return cfg
	}
	slices.SortStableFunc(rules.Sources, func(a, b source) int { return b.Priority - a.Priority })
	for _, row := range rules.Sources {
		if row.Enabled && allowedVOD(row.API) && row.Key != "" && row.Name != "" {
			cfg.Sites = append(cfg.Sites, tvbox.Site{Key: row.Key, Name: row.Name, API: row.API, Type: tvbox.SiteCMSJSON, Searchable: 1, Changeable: 1})
		}
	}
	return cfg
}

func (h vodHit) searchState(st tvbox.State) tvbox.State {
	if h.source.sel != nil && pandaBuiltin(h.source.sel.sub) {
		return tvbox.State{Subscriptions: pandaGroups}
	}
	return st
}

func (a *app) openPanda(word string) {
	path := "/panda"
	if word = normalizeSearchQuery(word); word != "" {
		path += "?pick=" + a.vodNav.push(vodPageEntry{query: word})
	}
	a.router.Push(path)
}

func (a *app) pandaDetailOptions(hit vodHit, alternatives []vodHit) {
	if hit.source.sel == nil || !pandaBuiltin(hit.source.sel.sub) {
		return
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, other := range alternatives {
			if other.source.sel == nil || !pandaBuiltin(other.source.sel.sub) || !compatibleTitle(hit.item, other.item) || other.source.watchKey() == hit.source.watchKey() {
				continue
			}
			ui.Button(other.source.page.site.Name).Style(touchStyle).OnClick(func() {
				id := a.vodNav.push(vodPageEntry{hit: other, alternatives: alternatives})
				a.router.Replace("/detail/local/" + id + "/vod")
			})
		}
		ui.Button("在 PandaTV 重新搜索").Style(touchStyle).OnClick(func() { a.openPanda(hit.item.Title) })
	})
}

func (a *app) pandaPage(initial string) {
	t := a.task()
	m := &vodManager{task: t, profile: vodProfile{http: vodHTTP(a.store.loadSettings().VODProxy, false), api: a.api}}
	ui.OnCleanup(m.profile.http.CloseIdleConnections)
	query := ui.NewSignal(initial)
	license := ui.NewSignal(false)
	group := ui.NewSignal("全部")
	hits := ui.NewSignal[*vodSearchResult](nil)
	page := ui.NewSignal[*vodPage](nil)
	var sel *vodSelection
	reset := func() { page.Set(nil); hits.Set(nil); t.status.Set("") }
	submit := func() {
		word := normalizeSearchQuery(query.Peek())
		if word == "" || t.busy.Peek() {
			return
		}
		reset()
		subs := pandaGroups
		for _, sub := range pandaGroups {
			if group.Peek() == sub.Name {
				subs = []tvbox.Subscription{sub}
			}
		}
		m.run(20*time.Second, func(ctx context.Context) (func(), error) {
			r, err := m.profile.search(ctx, tvbox.State{Subscriptions: subs}, word)
			return func() { hits.Set(r); t.status.Set(r.summary()) }, err
		})
	}
	load := func(q vodPage) {
		chosen := sel
		m.run(20*time.Second, func(ctx context.Context) (func(), error) {
			next, err := m.profile.browse(ctx, chosen, q)
			return func() { page.Set(next) }, err
		})
	}
	if initial != "" {
		ui.Current().Post(func() {
			if t.ctx.Err() == nil {
				submit()
			}
		})
	}
	ui.Column().Style(pageStyle).Children(func() {
		a.backButton()
		a.contentTitle("PandaTV")
		m.task.feedback()
		ui.Dynamic(func() {
			if p := page.Get(); p != nil {
				ui.Button("返回片源").Style(touchStyle).Disabled(t.busy).OnClick(reset)
				local := ui.NewSignal(p.keyword)
				vodScroll(func() {
					m.vodItems(p, local, t.busy, load, func(v tvbox.Vod) {
						a.openLocalFilm(vodHit{vodSource{sel, *p}, vodIdentity(v)}, nil)
					})
				})
				return
			}
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				for _, label := range []string{"全部", pandaGroups[0].Name, pandaGroups[1].Name} {
					ui.Button(label).Style(touchStyle, s.When(func() bool { return group.Get() == label }, s.TextColor(s.Palette.Accent))).Disabled(t.busy).OnClick(func() { group.Set(label); reset(); submit() })
				}
			})
			ui.Row().Style(rowStyle).Children(func() {
				ui.TextInput(query).Autocorrect(false).OnSubmit(submit).Placeholder("搜索电影、电视剧…").Style(equalCellStyle, s.MinHeight(48))
				ui.PrimaryButton("搜索").Style(touchStyle).Disabled(t.busy).OnClick(submit)
			})
			vodScroll(func() {
				ui.Dynamic(func() {
					if r := hits.Get(); r != nil {
						ui.Button("返回片源列表").Style(touchStyle).OnClick(func() { query.Set(""); reset() })
						m.resultCards(r.groups, r, a.openLocalFilm)
						return
					}
					for _, sub := range pandaGroups {
						if group.Get() != "全部" && group.Get() != sub.Name {
							continue
						}
						cfg := pandaConfig(sub)
						ui.Text(sub.Name).Style(titleStyle)
						ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
							for _, site := range cfg.Sites {
								ui.Button(site.Name).Style(touchStyle).Disabled(t.busy).OnClick(func() {
									sel = &vodSelection{sub: sub, cfg: cfg}
									load(vodPage{site: site, page: 1})
								})
							}
						})
					}
					ui.Button("PandaTV 开源许可").Style(touchStyle).OnClick(func() { license.Set(!license.Peek()) })
					ui.Show(license.Get, func() { ui.Text(pandaLicense).Style(mutedStyle) })
				})
			})
		})
	})
}
