package main

import (
	"container/heap"
	"time"
)

// Scoped to one hybridSearch, protected by directCatalog.mu. Site-specific
// initialization, requests and playback errors never invalidate sibling sites.
type pluginScanKey struct{}
type pluginArtifact struct {
	jar, digest, engine, site string
	devicePin                 bool
}
type pluginFailures map[pluginArtifact]spiderIssue

func (p *phoneSpider) artifactKey() pluginArtifact {
	return pluginArtifact{p.Jar, p.SHA256, p.Engine, p.pinSite, p.DevicePin}
}

// Android coalesces approved downloads by digest even across mirrors.
// Failures still belong to a specific URL, so use this key only for scheduling.
func (p *phoneSpider) downloadGroup() pluginArtifact {
	if p.SHA256 != "" && !p.DevicePin {
		return pluginArtifact{digest: p.SHA256}
	}
	return p.artifactKey()
}

// Each group exposes only its next site. The smallest original index wins,
// except when an equally ranked site can use a different download.
type pluginHeads [][]int

func (h pluginHeads) Len() int           { return len(h) }
func (h pluginHeads) Less(i, j int) bool { return h[i][0] < h[j][0] }
func (h pluginHeads) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *pluginHeads) Push(v any)        { *h = append(*h, v.([]int)) }
func (h *pluginHeads) Pop() any {
	i := len(*h) - 1
	v := (*h)[i]
	(*h)[i] = nil
	*h = (*h)[:i]
	return v
}

type pluginQueue struct {
	sites   []cmsSite
	heads   pluginHeads
	busy    map[pluginArtifact]int
	rank    sourceSpeeds
	visited map[string]bool
	now     time.Time
}

func newPluginQueue(sites []cmsSite, rank sourceSpeeds, visited map[string]bool, now time.Time) *pluginQueue {
	groups := make(map[pluginArtifact][]int)
	for i, s := range sites {
		k := s.Plugin.downloadGroup()
		groups[k] = append(groups[k], i)
	}
	q := &pluginQueue{sites: sites, busy: make(map[pluginArtifact]int), rank: rank, visited: visited, now: now}
	for _, group := range groups {
		q.heads = append(q.heads, group)
	}
	heap.Init(&q.heads)
	return q
}

// Called under directCatalog.mu. At most one head per busy download is skipped.
func (q *pluginQueue) take() cmsSite {
	first := q.sites[q.heads[0][0]]
	var skipped [][]int
	for len(q.heads) > 1 {
		site := q.sites[q.heads[0][0]]
		if q.busy[site.Plugin.downloadGroup()] == 0 {
			break
		}
		skipped = append(skipped, heap.Pop(&q.heads).([]int))
	}
	candidate := q.sites[q.heads[0][0]]
	if len(skipped) > 0 && (q.busy[candidate.Plugin.downloadGroup()] > 0 ||
		q.visited[first.Key] != q.visited[candidate.Key] || q.rank.cost(first.Key, q.now) != q.rank.cost(candidate.Key, q.now)) {
		heap.Push(&q.heads, skipped[0])
		skipped = skipped[1:]
	}
	group := heap.Pop(&q.heads).([]int)
	site := q.sites[group[0]]
	if len(group) > 1 {
		heap.Push(&q.heads, group[1:])
	}
	for _, g := range skipped {
		heap.Push(&q.heads, g)
	}
	q.busy[site.Plugin.downloadGroup()]++
	return site
}
func (q *pluginQueue) finish(site cmsSite) {
	key := site.Plugin.downloadGroup()
	q.busy[key]--
	if q.busy[key] == 0 {
		delete(q.busy, key)
	}
}
