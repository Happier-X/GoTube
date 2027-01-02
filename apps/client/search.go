package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func searchAPIPath(base, query string, special, fresh, refresh bool) string {
	path := base + "?q=" + url.QueryEscape(query)
	if fresh {
		path += "&fresh=1"
	}
	if refresh {
		path += "&refresh=1"
	}
	if special {
		path += "&special=1"
	}
	return path
}

func normalizeSearchQuery(query string) string {
	return strings.Join(strings.Fields(query), " ")
}

func mergeSearchResults(previous, incoming []searchResult) []searchResult {
	merged := make([]searchResult, 0, len(previous)+len(incoming))
	index := make(map[string]int, len(previous)+len(incoming))
	add := func(item searchResult) {
		key := item.Source + "+" + item.ID
		if i, ok := index[key]; ok {
			merged[i] = item
			return
		}
		index[key] = len(merged)
		merged = append(merged, item)
	}
	for _, item := range previous {
		add(item)
	}
	for _, item := range incoming {
		add(item)
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func (c *apiClient) streamSearch(ctx context.Context, query string, refresh bool, onSource func([]searchResult)) error {
	return c.streamScopedOptions(ctx, query, false, true, refresh, onSource)
}

func (c *apiClient) streamScoped(ctx context.Context, query string, special bool, onSource func([]searchResult)) error {
	return c.streamScopedOptions(ctx, query, special, false, false, onSource)
}

func (c *apiClient) streamScopedOptions(ctx context.Context, query string, special, fresh, refresh bool, onSource func([]searchResult)) error {
	if special && !c.scope.enabled() {
		return errSpecialDisabled
	}
	if !special {
		if plan := c.directPlan(ctx); plan != nil {
			return c.hybridSearch(ctx, plan, query, fresh, refresh, true, onSource)
		}
	}
	return c.remoteStream(ctx, query, special, fresh, refresh, "", onSource)
}

func (c *apiClient) remoteStream(ctx context.Context, query string, special, fresh, refresh bool, suffix string, onSource func([]searchResult)) error {
	path := searchAPIPath("/api/search/ws", query, special, fresh, refresh) + suffix
	token := c.currentToken()
	response, err := c.open(ctx, http.MethodGet, path, "text/event-stream", nil)
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusUnauthorized && token != "" {
		response.Body.Close()
		if err := c.refreshIfCurrent(ctx, token); err != nil {
			return err
		}
		response, err = c.open(ctx, http.MethodGet, path, "text/event-stream", nil)
		if err != nil {
			return err
		}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed ||
		(response.StatusCode == http.StatusOK && !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream")) {
		results, err := c.remoteSearch(ctx, query, special, fresh, refresh, suffix)
		if err == nil {
			onSource(results)
		}
		return err
	}
	if response.StatusCode != http.StatusOK {
		return &apiError{Status: response.StatusCode, Message: http.StatusText(response.StatusCode)}
	}
	delivered := false
	err = readSearchStream(response.Body, func(items []searchResult) {
		results := c.scope.filter(items, special)
		if len(results) > 0 {
			delivered = true
			onSource(results)
		}
	})
	// A proxy can truncate a JSON event. Preserve partial results and only
	// retry the same scoped query when nothing has reached the UI.
	if !delivered && errors.Is(err, errSearchEvent) && ctx.Err() == nil {
		results, retryErr := c.remoteSearch(ctx, query, special, fresh, refresh, suffix)
		if retryErr == nil {
			onSource(results)
		}
		return retryErr
	}
	return err
}

var errSearchEvent = errors.New("搜索数据不完整，请刷新重试")

func readSearchStream(body io.Reader, onSource func([]searchResult)) error {
	scanner := bufio.NewScanner(io.LimitReader(body, maxAPIRead))
	scanner.Buffer(make([]byte, 32<<10), 2<<20)
	succeeded, failed := false, false
	for scanner.Scan() {
		payload, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok || strings.TrimSpace(payload) == "" {
			continue
		}
		var event struct {
			Type    string
			Results []searchResult
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return errSearchEvent
		}
		switch event.Type {
		case "source_result":
			succeeded = true
			if len(event.Results) > 0 {
				onSource(event.Results)
			}
		case "source_error":
			failed = true
		case "complete":
			if failed && !succeeded {
				return errors.New("所有片源搜索失败，请稍后重试")
			}
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errors.New("搜索连接提前断开")
}

func initialSearchQuery(saved settings, platform string) string {
	// A cold start restores no search results. A prefilled mobile field
	// would hide the history while leaving the result area empty.
	if platform == "android" {
		return ""
	}
	return saved.LastQuery
}

func (a *app) searchHints(onEdit *func()) {
	pageCtx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	history := ui.NewSignalFunc[[]string](nil, nil)
	suggestions := ui.NewSignalFunc[[]string](nil, nil)
	reload := func() {
		ctx, cancel := context.WithTimeout(pageCtx, 10*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, client *apiClient) func() {
			words, _ := requestJSON[[]string](ctx, client, "/api/searchhistory")
			return func() { history.Set(words) }
		})
	}
	reload()
	cancelPrevious := func() {}
	*onEdit = func() {
		cancelPrevious()
		suggestions.Set(nil)
		keyword := strings.TrimSpace(a.query.Get())
		if keyword == "" {
			reload()
			return
		}
		ctx, cancel := context.WithTimeout(pageCtx, 6*time.Second)
		cancelPrevious = cancel
		a.runRequest(ctx, cancel, func(ctx context.Context, client *apiClient) func() {
			select {
			case <-ctx.Done():
				return func() {}
			case <-time.After(300 * time.Millisecond):
			}
			result, _ := requestJSON[struct {
				Suggestions []struct{ Text string }
			}](ctx, client, "/api/search/suggestions?q="+url.QueryEscape(keyword))
			words := make([]string, 0, len(result.Suggestions))
			for _, suggestion := range result.Suggestions {
				if suggestion.Text != "" {
					words = append(words, suggestion.Text)
				}
			}
			return func() {
				if strings.TrimSpace(a.query.Get()) == keyword && !a.busy.Get() {
					suggestions.Set(words)
				}
			}
		})
	}
	ui.Dynamic(func() {
		if a.busy.Get() {
			return
		}
		words := suggestions.Get()
		empty := strings.TrimSpace(a.query.Get()) == ""
		if empty {
			words = history.Get()
		}
		if len(words) == 0 && (!empty || a.mobileConfig == nil) {
			return
		}
		if empty {
			ui.Row().Style(rowStyle, s.Justify(s.SpaceBetween)).Children(func() {
				if a.mobileConfig != nil {
					ui.Text("搜索历史").Style(titleStyle)
				} else {
					ui.Text("搜索历史").Style(mutedStyle)
				}
				if len(words) == 0 {
					return
				}
				ui.Button("清空").Style(touchStyle).OnClick(func() {
					ctx, cancel := context.WithTimeout(pageCtx, 15*time.Second)
					a.runRequest(ctx, cancel, func(ctx context.Context, client *apiClient) func() {
						_, err := client.do(ctx, http.MethodDelete, "/api/searchhistory", nil)
						return func() {
							if err != nil {
								a.notice.Set(humanError(err))
								return
							}
							history.Set(nil)
						}
					})
				})
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			if !empty || a.mobileConfig == nil {
				words = words[:min(len(words), 5)]
			}
			for _, word := range words {
				if strings.TrimSpace(word) == "" {
					continue
				}
				wordStyle := touchStyle
				if a.mobileConfig != nil {
					wordStyle = s.Of(touchStyle, s.MaxWidth(s.Percent(82)), s.Radius(20), s.FontSize(14))
				}
				ui.Row().Style(s.Align(s.Center), s.MaxWidth(s.Fill)).Children(func() {
					ui.Button(word).Style(wordStyle).OnClick(func() {
						cancelPrevious()
						suggestions.Set(nil)
						a.query.Set(word)
						a.searchNow()
					})
					if empty && a.mobileConfig != nil {
						ui.Button("×").Label("删除历史 " + word).Style(s.MinHeight(44)).OnClick(func() {
							ctx, cancel := context.WithTimeout(pageCtx, 15*time.Second)
							a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
								_, err := c.do(ctx, "DELETE", "/api/searchhistory?keyword="+url.QueryEscape(word), nil)
								return func() {
									if err != nil {
										a.notice.Set(humanError(err))
										return
									}
									history.Set(slices.DeleteFunc(slices.Clone(history.Peek()), func(v string) bool { return v == word }))
								}
							})
						})
					}
				})
			}
		})
	})
}

const (
	allSources        = "全部来源"
	allTitles         = "全部标题"
	allYears          = "全部年份"
	allTypes          = "全部类型"
	unknownYearOption = "未知"
	defaultOrder      = "默认排序"
	newestFirst       = "年份从新到旧"
	oldestFirst       = "年份从旧到新"
)

var (
	searchEpisodeNumber = regexp.MustCompile(`(?i)第\d+集|第\d+话|EP?\d+`)
	searchYearPattern   = regexp.MustCompile(`^\d{4}$`)
)

func searchResultType(item searchResult) string {
	typeName := strings.ToLower(item.TypeName)
	if strings.Contains(typeName, "电影") || strings.Contains(typeName, "movie") ||
		(strings.HasSuffix(typeName, "片") && !strings.Contains(typeName, "动漫")) {
		return "movie"
	}
	if strings.Contains(typeName, "剧") || strings.Contains(typeName, "动漫") ||
		strings.Contains(typeName, "综艺") || strings.Contains(typeName, "anime") {
		return "tv"
	}
	if len(item.EpisodeTitles) > 0 && searchEpisodeNumber.MatchString(item.EpisodeTitles[0]) {
		return "tv"
	}
	if len(item.Episodes) == 1 {
		return "movie"
	}
	return "tv"
}

func searchResultYearValid(year string) bool {
	return year != "" && strings.TrimSpace(year) != "" && year != "unknown" && searchYearPattern.MatchString(year)
}

func searchExactResults(items []searchResult, query string, exact bool) []searchResult {
	query = strings.TrimSpace(query)
	if !exact || query == "" {
		return items
	}
	normalizedQuery := strings.ToLower(query)
	visible := make([]searchResult, 0, len(items))
	for _, item := range items {
		if item.Title == "" || strings.Contains(strings.ToLower(item.Title), normalizedQuery) {
			visible = append(visible, item)
		}
	}
	return visible
}

type searchGroup struct {
	key   string
	items []searchResult
}

func aggregateSearchGroups(items []searchResult) []searchGroup {
	type preliminaryGroup struct {
		key   string
		items []searchResult
	}
	preliminary := make([]preliminaryGroup, 0)
	preliminaryIndex := map[string]int{}
	for _, item := range items {
		key := normalizeSearchTitle(item.Title) + "-" + searchResultType(item)
		if i, ok := preliminaryIndex[key]; ok {
			preliminary[i].items = append(preliminary[i].items, item)
			continue
		}
		preliminaryIndex[key] = len(preliminary)
		preliminary = append(preliminary, preliminaryGroup{key: key, items: []searchResult{item}})
	}
	groups := make([]searchGroup, 0, len(preliminary))
	for _, group := range preliminary {
		years := make([]string, 0)
		byYear := map[string][]searchResult{}
		withoutYear := make([]searchResult, 0)
		for _, item := range group.items {
			if searchResultYearValid(item.Year) {
				if _, ok := byYear[item.Year]; !ok {
					years = append(years, item.Year)
				}
				byYear[item.Year] = append(byYear[item.Year], item)
			} else {
				withoutYear = append(withoutYear, item)
			}
		}
		if len(years) > 0 {
			for _, year := range years {
				merged := append(slices.Clone(byYear[year]), withoutYear...)
				groups = append(groups, searchGroup{key: group.key + "-" + year, items: merged})
			}
		} else if len(withoutYear) > 0 {
			groups = append(groups, searchGroup{key: group.key + "-unknown", items: withoutYear})
		}
	}
	return groups
}

func searchGroupKey(item searchResult) string {
	key := normalizeSearchTitle(item.Title) + "-" + searchResultType(item)
	if searchResultYearValid(item.Year) {
		return key + "-" + item.Year
	}
	return key + "-unknown"
}

func groupDisplayYear(group searchGroup) string {
	if len(group.items) == 0 {
		return "unknown"
	}
	year := group.items[0].Year
	if strings.TrimSpace(year) == "" || year == "unknown" {
		return "unknown"
	}
	return year
}

func searchSourceMatches(item searchResult, source string) bool {
	if source == "" || source == allSources {
		return true
	}
	return searchSource(item) == source || item.Source == source
}

func normalizedSearchYearFilter(year string) string {
	if year == unknownYearOption {
		return "unknown"
	}
	return year
}

func searchItemYearMatches(year, filter string) bool {
	filter = normalizedSearchYearFilter(filter)
	if filter == "" || filter == allYears {
		return true
	}
	return year == filter
}

func filterSearchItems(items []searchResult, source, title, year string) []searchResult {
	visible := make([]searchResult, 0, len(items))
	for _, item := range items {
		if !searchSourceMatches(item, source) {
			continue
		}
		if title != "" && title != allTitles && title != allTypes && item.Title != title {
			continue
		}
		if !searchItemYearMatches(item.Year, year) {
			continue
		}
		visible = append(visible, item)
	}
	return visible
}

func searchGroupMatches(group searchGroup, source, title, year string) bool {
	if len(group.items) == 0 {
		return false
	}
	if source != "" && source != allSources {
		matched := false
		for _, item := range group.items {
			if searchSourceMatches(item, source) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if title != "" && title != allTitles && title != allTypes && group.items[0].Title != title {
		return false
	}
	filterYear := normalizedSearchYearFilter(year)
	if filterYear != "" && filterYear != allYears && groupDisplayYear(group) != filterYear {
		return false
	}
	return true
}

func filterSearchGroups(groups []searchGroup, source, title, year string) []searchGroup {
	visible := make([]searchGroup, 0, len(groups))
	for _, group := range groups {
		if searchGroupMatches(group, source, title, year) {
			visible = append(visible, group)
		}
	}
	return visible
}

func searchYearNumber(year string) (int, bool) {
	value := strings.TrimSpace(year)
	if value == "" {
		return 0, false
	}
	end := 0
	if value[0] == '+' || value[0] == '-' {
		end++
	}
	digits := end
	for end < len(value) && value[end] >= '0' && value[end] <= '9' {
		end++
	}
	if end == digits {
		return 0, false
	}
	number, err := strconv.Atoi(value[:end])
	if err != nil {
		return 0, false
	}
	return number, true
}

func compareSearchYears(a, b, order string) int {
	if order == "" || order == defaultOrder {
		return 0
	}
	aNum, aOK := searchYearNumber(a)
	bNum, bOK := searchYearNumber(b)
	if !aOK && !bOK {
		return 0
	}
	if !aOK {
		return 1
	}
	if !bOK {
		return -1
	}
	if order == oldestFirst {
		return cmp.Compare(aNum, bNum)
	}
	return cmp.Compare(bNum, aNum)
}

func sortSearchResults(items []searchResult, query, order string) {
	if order == "" || order == defaultOrder {
		q := normalizeSearchTitle(query)
		if q == "" || len(items) < 2 {
			return
		}
		ranks := make(map[string]int, len(items))
		for _, v := range items {
			ranks[v.Title] = titleRank(normalizeSearchTitle(v.Title), q)
		}
		slices.SortStableFunc(items, func(a, b searchResult) int { return cmp.Compare(ranks[a.Title], ranks[b.Title]) })
		return
	}
	query = strings.TrimSpace(query)
	slices.SortStableFunc(items, func(a, b searchResult) int {
		if result := compareSearchYears(a.Year, b.Year, order); result != 0 {
			return result
		}
		aExact := a.Title == query
		bExact := b.Title == query
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		if order == oldestFirst {
			return cmp.Compare(a.Title, b.Title)
		}
		return cmp.Compare(b.Title, a.Title)
	})
}

func sortSearchGroups(groups []searchGroup, query, order string) {
	if order == "" || order == defaultOrder {
		rankTVBoxGroups(groups, query)
		return
	}
	query = strings.TrimSpace(query)
	slices.SortStableFunc(groups, func(a, b searchGroup) int {
		if len(a.items) == 0 || len(b.items) == 0 {
			return 0
		}
		aItem, bItem := a.items[0], b.items[0]
		if result := compareSearchYears(aItem.Year, bItem.Year, order); result != 0 {
			return result
		}
		aExact := aItem.Title == query
		bExact := bItem.Title == query
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		if order == oldestFirst {
			return cmp.Compare(aItem.Title, bItem.Title)
		}
		return cmp.Compare(bItem.Title, aItem.Title)
	})
}

func sortSearchBatchForNoOrder(items []searchResult, query string) []searchResult {
	query = strings.TrimSpace(query)
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b searchResult) int {
		aExact := strings.TrimSpace(a.Title) == query
		bExact := strings.TrimSpace(b.Title) == query
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		aNum, aValid := searchYearNumber(a.Year)
		bNum, bValid := searchYearNumber(b.Year)
		if aValid != bValid {
			if aValid {
				return -1
			}
			return 1
		}
		if aValid && bValid {
			return cmp.Compare(bNum, aNum)
		}
		return 0
	})
	return sorted
}

func sortedSearchOptionValues(all string, values []string) []string {
	seen := map[string]bool{all: true}
	options := make([]string, 1, len(values)+1)
	options[0] = all
	for _, value := range values {
		if strings.TrimSpace(value) == "" || seen[value] {
			continue
		}
		seen[value] = true
		options = append(options, value)
	}
	slices.Sort(options[1:])
	return options
}

func searchSourceOptions(items []searchResult) []string {
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, searchSource(item))
	}
	return sortedSearchOptionValues(allSources, values)
}

func searchGroupSourceOptions(groups []searchGroup) []string {
	values := make([]string, 0)
	for _, group := range groups {
		for _, item := range group.items {
			values = append(values, searchSource(item))
		}
	}
	return sortedSearchOptionValues(allSources, values)
}

func searchTitleOptions(items []searchResult) []string {
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.Title)
	}
	return sortedSearchOptionValues(allTitles, values)
}

func searchGroupTitleOptions(groups []searchGroup) []string {
	values := make([]string, 0, len(groups))
	for _, group := range groups {
		if len(group.items) > 0 {
			values = append(values, group.items[0].Title)
		}
	}
	return sortedSearchOptionValues(allTitles, values)
}

func sortedSearchYearOptions(all string, years []string) []string {
	seen := map[string]bool{}
	known := make([]string, 0, len(years))
	hasUnknown := false
	for _, year := range years {
		if strings.TrimSpace(year) == "" {
			continue
		}
		if year == "unknown" {
			hasUnknown = true
			continue
		}
		if seen[year] {
			continue
		}
		seen[year] = true
		known = append(known, year)
	}
	slices.SortFunc(known, func(a, b string) int {
		aNum, aOK := searchYearNumber(a)
		bNum, bOK := searchYearNumber(b)
		if aOK && bOK {
			return cmp.Compare(bNum, aNum)
		}
		if aOK != bOK {
			if aOK {
				return -1
			}
			return 1
		}
		return cmp.Compare(a, b)
	})
	options := make([]string, 1, len(known)+2)
	options[0] = all
	options = append(options, known...)
	if hasUnknown {
		options = append(options, unknownYearOption)
	}
	return options
}

func searchYearOptions(items []searchResult) []string {
	years := make([]string, 0, len(items))
	for _, item := range items {
		years = append(years, item.Year)
	}
	return sortedSearchYearOptions(allYears, years)
}

func searchGroupYearOptions(groups []searchGroup) []string {
	years := make([]string, 0, len(groups))
	for _, group := range groups {
		years = append(years, groupDisplayYear(group))
	}
	return sortedSearchYearOptions(allYears, years)
}

func searchFilterRow(source, title, year, order *ui.Signal[string], exactItems func() []searchResult, aggregate func() bool) {
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Select(source, func() []string {
			items := exactItems()
			if aggregate() {
				groups := filterSearchGroups(aggregateSearchGroups(items), allSources, title.Get(), year.Get())
				return searchGroupSourceOptions(groups)
			}
			return searchSourceOptions(filterSearchItems(items, allSources, title.Get(), year.Get()))
		}).Label("来源").Style(touchStyle, s.MaxWidth(s.Fill))
		ui.Select(title, func() []string {
			items := exactItems()
			if aggregate() {
				groups := filterSearchGroups(aggregateSearchGroups(items), source.Get(), allTitles, year.Get())
				return searchGroupTitleOptions(groups)
			}
			return searchTitleOptions(filterSearchItems(items, source.Get(), allTitles, year.Get()))
		}).Label("标题").Style(touchStyle, s.MaxWidth(s.Fill))
		ui.Select(year, func() []string {
			items := exactItems()
			if aggregate() {
				groups := filterSearchGroups(aggregateSearchGroups(items), source.Get(), title.Get(), allYears)
				return searchGroupYearOptions(groups)
			}
			return searchYearOptions(filterSearchItems(items, source.Get(), title.Get(), allYears))
		}).Label("年份").Style(touchStyle, s.MaxWidth(s.Fill))
		ui.Select(order, []string{defaultOrder, newestFirst, oldestFirst}).Label("排序").Style(touchStyle, s.MaxWidth(s.Fill))
	})
}

func (a *app) searchResultsView() {
	a.resultPanel(a.submittedQuery, a.results, a.busy, a.searched, func() { a.query.Set(a.submittedQuery.Peek()); a.searchNowWithRefresh(true) }, nil)
}

// Filtering, sorting and grouping are identical for both scopes. Keep their
// results and open handlers separate so local IDs never reach the site.
func (a *app) resultPanel(submitted *ui.Signal[string], results *ui.Signal[[]searchResult], busy, searched *ui.Signal[bool], refresh func(), local func([]searchGroup)) {
	// Only combine at display time. Account playback recovery must never
	// submit a local ID to a remote detail endpoint.
	visible := func() []searchResult {
		items := results.Get()
		if local == nil && a.builtinResults != nil && len(a.builtinResults.Get()) > 0 {
			return append(slices.Clone(items), a.builtinResults.Get()...)
		}
		return items
	}
	source, title, year := ui.NewSignal(allSources), ui.NewSignal(allTitles), ui.NewSignal(allYears)
	order, showFilters := ui.NewSignal(defaultOrder), ui.NewSignal(false)
	selected := ui.NewSignal("")
	var choose func([]searchResult)
	if local == nil && a.mobileConfig != nil {
		choose = a.mobileSourcePicker()
	}
	ui.Watch(submitted.Get, func(_, _ string) {
		if choose != nil {
			choose(nil)
		}
		selected.Set("")
		source.Set(allSources)
		title.Set(allTitles)
		year.Set(allYears)
		order.Set(defaultOrder)
	})

	ui.Show(func() bool { return submitted.Get() != "" }, func() {
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Text("搜索结果").Style(titleStyle, s.Grow(1))
			if a.mobileConfig != nil {
				ui.ButtonBase().Label("强制刷新搜索结果").Style(s.Width(40), s.Height(40), s.Align(s.Center), s.Justify(s.Center)).Disabled(busy).OnClick(refresh).Children(func() {
					ui.Icon(playbackIcon("M20 11a8 8 0 1 0-1 6 M20 4v7h-7")).Style(s.Width(18), s.Height(18), mutedStyle)
				})
			}
			ui.Button(func() string {
				if showFilters.Get() {
					return "收起筛选"
				}
				return "筛选"
			}).Style(touchStyle).OnClick(func() { showFilters.Set(!showFilters.Get()) })
		})
		ui.Show(showFilters, func() {
			ui.Column().Style(sectionStyle).Children(func() {
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					a.searchToggle("聚合", a.aggregateSearch, func(p *settings, value bool) { p.AggregateSearch = value })
					a.searchToggle("按片名过滤", a.exactSearch, func(p *settings, value bool) { p.ExactSearch = value })
				})
				searchFilterRow(source, title, year, order, func() []searchResult {
					return searchExactResults(visible(), submitted.Get(), a.exactSearch.Get())
				}, func() bool { return a.aggregateSearch.Get() })
			})
		})
		ui.Dynamic(func() {
			items := visible()
			query := submitted.Get()
			exactItems := searchExactResults(items, query, a.exactSearch.Get())
			if a.aggregateSearch.Get() {
				groups := filterSearchGroups(aggregateSearchGroups(exactItems), source.Get(), title.Get(), year.Get())
				sortSearchGroups(groups, query, order.Get())
				if busy.Get() {
					ui.Text("正在搜索…").Style(mutedStyle)
				} else if searched.Get() && len(groups) == 0 {
					ui.Text("未找到相关结果").Style(mutedStyle)
				}
				if len(groups) > 0 {
					ui.Textf("%d 条结果 / 筛选前 %d 条", len(groups), len(exactItems)).Style(mutedStyle)
					if local != nil {
						local(groups)
					} else if a.mobileConfig != nil {
						a.mobileGroupCards(groups, choose)
					} else {
						a.desktopSearchGroups(groups, selected)
					}
				}
				return
			}
			matches := filterSearchItems(exactItems, source.Get(), title.Get(), year.Get())
			sortSearchResults(matches, query, order.Get())
			if busy.Get() {
				ui.Text("正在搜索…").Style(mutedStyle)
			} else if searched.Get() && len(matches) == 0 {
				ui.Text("未找到相关结果").Style(mutedStyle)
			}
			if len(matches) > 0 {
				ui.Textf("%d 条结果 / 筛选前 %d 条", len(matches), len(exactItems)).Style(mutedStyle)
				if local != nil {
					groups := make([]searchGroup, len(matches))
					for i, item := range matches {
						groups[i].items = []searchResult{item}
					}
					local(groups)
				} else if a.mobileConfig != nil {
					posterGrid(matches, 8, a.resultCard)
				} else {
					mediaGrid(matches, a.resultCard)
				}
			}
		})
	})
}

func (a *app) searchToggle(label string, value *ui.Signal[bool], write func(*settings, bool)) {
	ui.Button(func() string {
		if value.Get() {
			return label + " · 开"
		}
		return label + " · 关"
	}).Style(touchStyle).OnClick(func() {
		next := !value.Get()
		saved := a.store.loadSettings()
		write(&saved, next)
		if err := a.store.saveSettings(saved); err != nil {
			a.notice.Set(humanError(err))
			return
		}
		value.Set(next)
	})
}

func searchSource(item searchResult) string { return firstNonempty(item.SourceName, item.Source) }

func searchOptions(items []searchResult, all string, value func(searchResult) string) []string {
	seen := map[string]bool{all: true, "": true, "unknown": true}
	options := []string{all}
	for _, item := range items {
		name := value(item)
		if !seen[name] {
			options = append(options, name)
			seen[name] = true
		}
	}
	slices.Sort(options[1:])
	return options
}

func filterSearchResults(items []searchResult, query, source, year, kind, order string, exact, aggregate bool) []searchResult {
	exactItems := searchExactResults(items, query, exact)
	title := allTitles
	if kind != "" && kind != allTypes && kind != allTitles {
		title = kind
	}
	if aggregate {
		groups := filterSearchGroups(aggregateSearchGroups(exactItems), source, title, year)
		sortSearchGroups(groups, query, order)
		visible := make([]searchResult, 0, len(groups))
		for _, group := range groups {
			if len(group.items) > 0 {
				visible = append(visible, group.items[0])
			}
		}
		return visible
	}
	visible := filterSearchItems(exactItems, source, title, year)
	sortSearchResults(visible, query, order)
	return visible
}
func (a *app) mobileSearchField(edit func()) {
	searchField(a.query, a.busy, a.searchNow, edit, func() {
		a.submittedQuery.Set("")
		a.clearResultLists()
		a.searched.Set(false)
		a.notice.Set("")
		edit()
	})
}
func searchField(query *ui.Signal[string], busy *ui.Signal[bool], submit, edit, clear func()) {
	ui.Row().Style(rowStyle, s.Height(48), s.Radius(24), s.Padding(0, 4), s.Gap(0), s.Background(s.Palette.Surface)).Children(func() {
		headerButton("提交搜索", searchGlyph, s.Palette.Accent, func() {
			if !busy.Peek() {
				submit()
			}
		})
		ui.TextInput(query).Autocorrect(false).Placeholder("搜索电影、电视剧…").OnSubmit(submit).OnChange(edit).Label("关键词").Style(equalCellStyle, s.Height(44), s.FontSize(14), s.BorderWidth(0), s.Radius(22), s.Background(s.Palette.Surface))
		ui.Show(func() bool { return query.Get() != "" }, func() {
			headerButton("清除", videoClose, s.Palette.TextMuted, func() {
				if busy.Peek() {
					return
				}
				query.Set("")
				clear()
			})
		})
	})
}
