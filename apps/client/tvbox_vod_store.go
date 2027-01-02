// Adapted from MyDouyin ce63a428cf4f internal/core/tvbox_import_1514.go
// and mode_tvbox_sources.go (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

const (
	vodImportMax     = 100
	vodImportWorkers = 8
	vodImportTimeout = 15 * time.Second
	vodTextLimit     = 8 << 20
)

var inlineVODName = regexp.MustCompile(`^inline-[0-9a-f]{12}\.json$`)
var errVODWrite = errors.New("本机订阅保存失败，请检查存储空间和权限")

func vodProfileDir(store sessionStore, site, user string) string {
	if d, ok := store.(*deviceStore); ok && d.dir != "" && site != "" {
		return filepath.Join(d.dir, "tvbox-vod", phoneKey(site, user))
	}
	return ""
}

func allowedVOD(raw string) bool {
	_, err := publicLibrary(raw, livePlaylist)
	return err == nil
}

// Upgrade only a user-entered address. Never fetch over HTTP, or rewrite
// embedded provider URLs, plugin descriptors or multi-subscription manifests.
func vodInputURL(raw string) string {
	if len(raw) > len("http://") && strings.EqualFold(raw[:len("http://")], "http://") && !strings.ContainsAny(raw, " \t\r\n") {
		secure := "https://" + raw[len("http://"):]
		if allowedVOD(secure) {
			return secure
		}
	}
	return raw
}

func readVODText(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", errors.New("无法读取所选配置文件")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, vodTextLimit+1))
	if err != nil || len(b) > vodTextLimit {
		return "", errors.New("无法读取配置，文件大小上限为 8 MiB")
	}
	return string(b), nil
}

type vodProfile struct {
	dir  string
	http *http.Client
	api  *apiClient
}
type vodSelection struct {
	sub      tvbox.Subscription
	cfg      *tvbox.LoadedConfig
	switched bool
}
type vodReport struct {
	added, duplicates int
	failed            []string
}

func (r vodReport) summary() string {
	return fmt.Sprintf("新增 %d 条，重复 %d 条，失败 %d 条", r.added, r.duplicates, len(r.failed))
}

func (p vodProfile) load(ctx context.Context, sub tvbox.Subscription, depot, inline string) (*tvbox.LoadedConfig, error) {
	if pandaBuiltin(sub) {
		return pandaConfig(sub), nil
	}
	if inline == "" && inlineVODName.MatchString(sub.URL) && sub.ID != "" {
		var err error
		inline, err = readVODText(filepath.Join(p.dir, sub.URL))
		if err != nil || inline == "" {
			return nil, errors.New("本机配置不可用，请重新导入")
		}
	}
	if inline == "" && !allowedVOD(sub.URL) {
		return nil, errors.New("仅支持免登录、无查询参数的公网 HTTPS 地址")
	}
	scoped := *p.http
	scoped.Transport = liveConfigRequest{p.http.Transport}
	cfg, err := tvbox.NewLibraryReader(&scoped).LoadVODSubscription(ctx, sub, depot, inline, allowedVOD, prepareVODSite)
	if errors.Is(err, tvbox.ErrEmptySubscription) || errors.Is(err, tvbox.ErrNotSubscription) {
		return nil, errors.New("未找到可用的点播站点，请检查接口地址和插件配置")
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New(tvbox.SubscriptionErrorMessage(err))
	}
	parses := cfg.Parses[:0]
	for _, rule := range cfg.Parses {
		rule.URL = strings.TrimSpace(strings.TrimPrefix(rule.URL, "json:"))
		if rule.Type == 1 && validVODParser(rule.URL) {
			rule.Headers = mergeHeaderMaps(nil, rule.Headers)
			parses = append(parses, rule)
		}
	}
	cfg.Parses = parses
	return cfg, nil
}

// Batch and manual edits share a staging store. Only the final state is written,
// so failed validation and cancelled batches leave existing subscriptions alone.
func (p vodProfile) draft() *tvbox.Store {
	s := tvbox.NewStore("")
	_ = s.SaveState(tvbox.NewStore(p.dir).LoadState())
	return s
}
func (p vodProfile) save(ctx context.Context, st tvbox.State) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.dir == "" || tvbox.NewStore(p.dir).SaveState(st) != nil {
		return errVODWrite
	}
	return nil
}

func (p vodProfile) selectSub(ctx context.Context, sub tvbox.Subscription, depot string) (*vodSelection, error) {
	sub.Name, sub.URL, sub.UserAgent = strings.TrimSpace(sub.Name), strings.TrimSpace(sub.URL), strings.TrimSpace(sub.UserAgent)
	sub.URL = vodInputURL(sub.URL)
	if len(sub.Name) > 256 || len(sub.UserAgent) > 512 || strings.IndexFunc(sub.Name+sub.UserAgent, unicode.IsControl) >= 0 {
		return nil, errors.New("请检查订阅名称和 User-Agent")
	}
	draft := p.draft()
	st := draft.LoadState()
	if sub.ID != "" {
		idx := slices.IndexFunc(st.Subscriptions, func(old tvbox.Subscription) bool { return old.ID == sub.ID })
		if idx < 0 {
			return nil, errors.New("订阅已被移除，请重新加载")
		}
		if st.Subscriptions[idx].URL != sub.URL {
			if inlineVODName.MatchString(st.Subscriptions[idx].URL) || !allowedVOD(sub.URL) {
				return nil, errors.New("请检查订阅地址")
			}
			if slices.ContainsFunc(st.Subscriptions, func(old tvbox.Subscription) bool { return old.URL == sub.URL }) {
				return nil, errors.New("已有相同订阅地址")
			}
			st.Subscriptions[idx].URL = sub.URL
			if st.ActiveSubID == sub.ID {
				st.ActiveDepotURL, st.ActiveSiteKey = "", ""
			}
			_ = draft.SaveState(st)
		}
	}
	if depot == "" && st.ActiveSubID != "" && slices.ContainsFunc(st.Subscriptions, func(old tvbox.Subscription) bool { return old.ID == st.ActiveSubID && old.URL == sub.URL }) {
		depot = st.ActiveDepotURL
	}
	cfg, err := p.load(ctx, sub, depot, "")
	if err != nil {
		return nil, err
	}
	sub, st, err = draft.AddSubscriptionWithUA(sub.Name, sub.URL, sub.UserAgent)
	if err != nil {
		return nil, errVODWrite
	}
	if st.ActiveSubID != sub.ID || st.ActiveDepotURL != cfg.ActiveDepot || !slices.ContainsFunc(cfg.Sites, func(site tvbox.Site) bool { return site.Key == st.ActiveSiteKey }) {
		st.ActiveSiteKey = ""
	}
	st.ActiveSubID, st.ActiveDepotURL = sub.ID, cfg.ActiveDepot
	if err = p.save(ctx, st); err != nil {
		return nil, err
	}
	switched := depot != "" && !cfg.InDepot(depot) || depot == "" && len(cfg.Depots) > 0 && !cfg.InDepot(cfg.Depots[0].URL)
	return &vodSelection{sub, cfg, switched}, nil
}
func (p vodProfile) remove(ctx context.Context, id string) error {
	draft := p.draft()
	var file string
	for _, sub := range draft.LoadState().Subscriptions {
		if sub.ID == id && inlineVODName.MatchString(sub.URL) {
			file = sub.URL
		}
	}
	st, err := draft.RemoveSubscription(id)
	if err != nil {
		return errVODWrite
	}
	if err = p.save(ctx, st); err != nil {
		return err
	}
	if file != "" {
		if err = os.Remove(filepath.Join(p.dir, file)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("订阅已移除，本机配置文件清理失败")
		}
	}
	return nil
}

func (p vodProfile) importText(ctx context.Context, text, name string) (vodReport, error) {
	var out vodReport
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))
	if text == "" || len(text) > vodTextLimit {
		return out, errors.New("请粘贴有效内容，最多 8 MiB")
	}
	if p.dir == "" {
		return out, errVODWrite
	}
	listed := tvbox.ListSubscriptions(vodInputURL(text))
	if len(listed) == 0 && (len(name) > 256 || strings.IndexFunc(name, unicode.IsControl) >= 0) {
		return out, errors.New("请检查订阅名称")
	}
	draft := p.draft()
	have := map[string]bool{}
	for _, s := range draft.LoadState().Subscriptions {
		have[s.URL] = true
	}
	if len(listed) == 0 {
		cfg, err := p.load(ctx, tvbox.Subscription{}, "", text)
		if err != nil {
			return out, err
		}
		if err = ctx.Err(); err != nil {
			return out, err
		}
		// Store normalized rules only. Plugin permissions always come from the account.
		data, err := json.Marshal(struct {
			Sites  []tvbox.Site      `json:"sites"`
			Parses []tvbox.ParseRule `json:"parses,omitempty"`
			Flags  []string          `json:"flags,omitempty"`
		}{cfg.Sites, cfg.Parses, cfg.Flags})
		if err != nil || len(data) > vodTextLimit {
			return out, errors.New("配置内容过大")
		}
		key := tvbox.InlineConfigStem(string(data)) + ".json"
		if have[key] {
			out.duplicates = 1
			return out, nil
		}
		if name = strings.TrimSpace(name); name == "" {
			name = fmt.Sprintf("导入的配置 · %d 个站点", len(cfg.Sites))
		}
		sub, st, err := draft.AddSubscription(name, key)
		if err != nil {
			return out, errVODWrite
		}
		st.ActiveSubID, st.ActiveDepotURL, st.ActiveSiteKey = sub.ID, "", ""
		if err = ctx.Err(); err != nil {
			return out, err
		}
		path, err := tvbox.SaveInlineConfig(p.dir, string(data), cfg)
		if err != nil {
			return out, errVODWrite
		}
		if err = p.save(ctx, st); err != nil {
			_ = os.Remove(path)
			return out, err
		}
		out.added = 1
		return out, nil
	}
	subs := listed[:0]
	for _, s := range listed {
		if have[s.URL] {
			out.duplicates++
			continue
		}
		have[s.URL] = true
		subs = append(subs, s)
	}
	if len(subs) > vodImportMax {
		return out, fmt.Errorf("一次最多导入 %d 个新订阅，这里有 %d 个", vodImportMax, len(subs))
	}
	errs := make([]error, len(subs))
	var group sync.WaitGroup
	for w := range min(vodImportWorkers, len(subs)) {
		group.Go(func() {
			for i := w; i < len(subs) && ctx.Err() == nil; i += vodImportWorkers {
				if len(subs[i].Name) > 256 || strings.IndexFunc(subs[i].Name, unicode.IsControl) >= 0 {
					errs[i] = errors.New("请检查订阅名称")
					continue
				}
				lctx, cancel := context.WithTimeout(ctx, vodImportTimeout)
				_, errs[i] = p.load(lctx, tvbox.Subscription{URL: subs[i].URL}, "", "")
				if lctx.Err() != nil {
					errs[i] = errors.New(tvbox.SubscriptionErrorMessage(lctx.Err()))
				}
				cancel()
			}
		})
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	var first string
	for i, s := range subs {
		if errs[i] != nil {
			label := truncateRunes(s.Name, 80)
			if u, err := url.Parse(s.URL); label == "" && err == nil && u.Hostname() != "" {
				label = u.Hostname()
			}
			out.failed = append(out.failed, firstNonempty(label, "未命名订阅")+" · "+errs[i].Error())
			continue
		}
		sub, _, err := draft.AddSubscription(s.Name, s.URL)
		if err != nil {
			return out, errVODWrite
		}
		if first == "" {
			first = sub.ID
		}
		out.added++
	}
	if first != "" {
		st := draft.LoadState()
		st.ActiveSubID, st.ActiveDepotURL, st.ActiveSiteKey = first, "", ""
		if err := p.save(ctx, st); err != nil {
			return vodReport{}, err
		}
	}
	return out, nil
}
