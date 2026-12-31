// Adapted from MyDouyin ce63a428cf4f tv_state.go and netdisk_login.go
// (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var errVODAction = errors.New("插件未返回可用的配置，请重试或使用网盘官网")

// Keep action IDs out of film navigation, watch records, and media resolution.
func vodActionCards(items []tvbox.Vod) (cards, films []tvbox.Vod) {
	for _, v := range items {
		if strings.TrimSpace(v.Action) == "" {
			films = append(films, v)
			continue
		}
		if len(v.Action) <= 8192 && len(cards) < 64 {
			cards = append(cards, v)
		}
	}
	return
}

func actionLogin(label, action string) bool {
	text := strings.ToLower(label + " " + action)
	for _, bad := range []string{"清除", "删除", "退出", "禁用", "注销", "logout", "clean", "delete"} {
		if strings.Contains(text, bad) {
			return false
		}
	}
	for _, key := range []string{"登入", "登录", "扫码", "授权", "login"} {
		if strings.Contains(text, key) {
			return true
		}
	}
	return false
}

// Config pages can belong to a different subscription from the active depot
// after a cross-subscription match. Keep the selected grant and recheck it on
// each user action, without writing the active site or trusting feed URLs.
func (p vodProfile) actionReader(ctx context.Context, sel *vodSelection, q *vodPage) (*tvbox.Client, error) {
	if q.site.Type != tvbox.SiteSpider || sel == nil || sel.cfg == nil || !slices.ContainsFunc(sel.cfg.Sites, func(site tvbox.Site) bool {
		return site.Key == q.site.Key && site.API == q.site.API && site.Jar == q.site.Jar && site.Ext == q.site.Ext && site.Type == q.site.Type
	}) {
		return nil, errVODPlugin
	}
	if !(vodHit{source: vodSource{sel: sel}}).available(tvbox.NewStore(p.dir).LoadState()) {
		return nil, errWatchSource
	}
	return p.reader(ctx, q)
}
func (p vodProfile) actionHome(ctx context.Context, sel *vodSelection, site tvbox.Site) (vodPage, error) {
	q := vodPage{site: site}
	reader, err := p.actionReader(ctx, sel, &q)
	if err != nil {
		return q, err
	}
	home, err := reader.Home(ctx, site)
	if err != nil {
		return q, vodRequestError(err, errVODAction)
	}
	seen := map[string]bool{}
	add := func(rows []tvbox.Vod) bool {
		cards, _ := vodActionCards(rows)
		login := false
		for _, v := range cards {
			if seen[v.Action] || len(q.items) >= 64 {
				continue
			}
			seen[v.Action] = true
			q.items = append(q.items, v)
			login = login || actionLogin(v.Title, v.Action)
		}
		return login
	}
	if !add(home.Items) {
		for _, cat := range home.Categories[:min(len(home.Categories), 3)] {
			if ctx.Err() != nil {
				return q, ctx.Err()
			}
			page, err := reader.Category(ctx, site, cat.ID, 1, nil)
			if errors.Is(err, errVODChanged) {
				return q, err
			}
			if err == nil && add(page.Items) {
				break
			}
		}
	}
	if len(q.items) == 0 {
		return q, errors.New("配置中心未返回可操作的卡片，请打开对应站点或网盘官网")
	}
	slices.SortStableFunc(q.items, func(a, b tvbox.Vod) int {
		if actionLogin(a.Title, a.Action) == actionLogin(b.Title, b.Action) {
			return 0
		}
		if actionLogin(a.Title, a.Action) {
			return -1
		}
		return 1
	})
	return q, nil
}

func (p vodProfile) sendAction(ctx context.Context, sel *vodSelection, q vodPage, action string) (*tvbox.SpiderActionPayload, error) {
	if q.grant == nil || strings.TrimSpace(action) == "" || len(action) > 8192 {
		return nil, errVODAction
	}
	reader, err := p.actionReader(ctx, sel, &q)
	if err != nil {
		return nil, err
	}
	raw, err := reader.SpiderAction(ctx, q.site, action)
	if err != nil {
		return nil, vodRequestError(err, errVODAction)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(raw) > 192<<10 || raw == "" || raw == "{}" || raw == "null" {
		return nil, errVODAction
	}
	if payload, ok := tvbox.ParseSpiderActionPayload(raw); ok {
		if len(payload.Option) > 64 || len(payload.Items) > 12 {
			return nil, errVODAction
		}
		return payload, nil
	}
	if raw[0] == '{' || raw[0] == '[' || actionText(raw) == "" {
		return nil, errVODAction
	}
	return &tvbox.SpiderActionPayload{Type: "msg", Msg: raw}, nil
}

// The configuration form is for ordinary options only. Credentials are handled
// by the app's dedicated sign-in controls, never by a plugin-supplied form.
func actionSensitive(text string) bool {
	text = strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, text))
	for _, key := range []string{"cookie", "token", "password", "passwd", "apikey", "secret", "authorization", "session", "bearer", "pwd", "账号", "帐号", "账户", "密码", "口令", "令牌", "密钥", "验证码", "授权码", "登录码", "手机号", "短信"} {
		if strings.Contains(text, key) {
			return true
		}
	}
	return false
}
func actionText(raw string) string {
	if actionSensitive(raw) || strings.ContainsAny(raw, "{}[]") {
		return ""
	}
	return watchText(raw)
}
func actionFields(p *tvbox.SpiderActionPayload) ([]tvbox.SpiderActionInput, bool) {
	fields := slices.Clone(p.Items)
	if len(fields) == 0 && (strings.EqualFold(p.Type, "input") || strings.EqualFold(p.Type, "edit")) {
		fields = []tvbox.SpiderActionInput{{ID: "value", Name: p.Title, Tip: p.Tip, Value: p.Value}}
	}
	if len(fields) == 0 {
		return nil, true
	}
	if len(fields) > 12 || actionSensitive(p.Title+p.Tip+p.Msg+p.ActionID+p.ID) {
		return nil, false
	}
	seen := map[string]bool{"actionId": true}
	for i, f := range fields {
		key := strings.TrimSpace(firstNonempty(f.ID, f.Name))
		if key == "" || len(key) > 96 || seen[key] || actionSensitive(key+f.Name+f.Tip) || actionText(key) != key {
			return nil, false
		}
		seen[key] = true
		fields[i].ID = key
		fields[i].Value = actionText(f.Value)
	}
	return fields, true
}
func actionForm(p *tvbox.SpiderActionPayload, values []string) (string, error) {
	fields, ok := actionFields(p)
	if !ok || len(fields) == 0 || len(fields) != len(values) {
		return "", errVODAction
	}
	data := map[string]string{}
	if id := strings.TrimSpace(firstNonempty(p.ActionID, p.ID)); id != "" {
		data["actionId"] = id
	}
	for i, v := range values {
		v = strings.TrimSpace(v)
		if len([]rune(v)) > 128 || v != "" && actionText(v) != v {
			return "", errors.New("仅支持简短的普通配置，不能提交地址或登录信息")
		}
		data[fields[i].ID] = v
	}
	b, err := json.Marshal(data)
	if err != nil || len(b) > 8192 {
		return "", errVODAction
	}
	return string(b), nil
}

// Never render a plugin-supplied bitmap or redirect as a sign-in QR. Only the
// selected provider's own HTTPS server may supply the image, after a tap.
func officialActionImage(raw, want string) (driveShare, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || len(raw) > 4096 {
		return driveShare{}, false
	}
	for _, home := range driveHomes {
		if companionHost(home.provider, raw) != "" && (want == "" || !tvbox.NetdiskLine(want) || tvbox.MatchesPanApp(want, home.provider)) {
			return home, true
		}
	}
	return driveShare{}, false
}
func loadActionImage(ctx context.Context, raw, want string) (*ui.Bitmap, error) {
	if _, ok := officialActionImage(raw, want); !ok {
		return nil, errVODAction
	}
	c := newCMSHTTP()
	defer c.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e != nil {
		return nil, errVODAction
	}
	res, e := c.Do(req)
	if e != nil {
		return nil, errVODAction
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errVODAction
	}
	const limit = 512 << 10
	b, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil || len(b) > limit {
		return nil, errVODAction
	}
	size, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || format != "png" && format != "jpeg" || size.Width < 32 || size.Height < 32 || size.Width > 1024 || size.Height > 1024 {
		return nil, errVODAction
	}
	img, e := ui.DecodeBitmapScaled(b, 360)
	if e != nil {
		return nil, errVODAction
	}
	return img, nil
}
func (m *vodManager) vodConfigCenter(sel *vodSelection, want string, retry func()) {
	if sel == nil || sel.cfg == nil {
		return
	}
	for _, site := range sel.cfg.Sites {
		if !tvbox.IsConfigCenterSite(site) {
			continue
		}
		open := ui.NewSignal(false)
		ui.Button("订阅配置中心 · " + firstNonempty(actionText(site.Name), "网盘设置")).Style(touchStyle).Disabled(m.task.busy).OnClick(func() { open.Set(!open.Peek()) })
		ui.Show(open, func() {
			t := m.task.a.task()
			t.feedback()
			page := ui.NewSignal[*vodPage](nil)
			load := func() {
				if t.ctx.Err() != nil || t.busy.Peek() {
					return
				}
				t.busy.Set(true)
				t.status.Set("")
				page.Set(nil)
				ctx, cancel := context.WithTimeout(t.ctx, 30*time.Second)
				t.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
					q, err := m.profile.actionHome(ctx, sel, site)
					return func() {
						t.busy.Set(false)
						if err != nil {
							t.status.Set(err.Error())
							return
						}
						page.Set(&q)
					}
				})
			}
			ui.Current().Post(load)
			ui.Dynamic(func() {
				if q := page.Get(); q != nil {
					m.actionPanel(sel, *q, q.items, want, retry)
				}
			})
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button("刷新配置").Style(touchStyle).Disabled(t.busy).OnClick(load)
				ui.Button("收起配置中心").Style(touchStyle).OnClick(func() { open.Set(false) })
			})
		})
	}
}

func (m *vodManager) vodActionPanel(sel *vodSelection, q vodPage) []tvbox.Vod {
	if q.site.Type != tvbox.SiteSpider {
		return q.items
	}
	cards, films := vodActionCards(q.items)
	if len(cards) > 0 {
		m.actionPanel(sel, q, cards, "", nil)
	}
	return films
}

func (m *vodManager) actionPanel(sel *vodSelection, q vodPage, cards []tvbox.Vod, want string, retry func()) {
	t := m.task.a.task()
	ui.Text("操作由已授权的订阅插件提供。请核对网盘名称与设备，勿向插件提交密码或登录凭据。").Style(mutedStyle)
	t.feedback()
	prompt := ui.NewSignal[*tvbox.SpiderActionPayload](nil)
	var cancel context.CancelFunc
	submit := func(action string) {
		if t.ctx.Err() != nil || t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, stop := context.WithTimeout(t.ctx, 30*time.Second)
		cancel = stop
		t.a.runRequest(ctx, stop, func(ctx context.Context, _ *apiClient) func() {
			result, err := m.profile.sendAction(ctx, sel, q, action)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set(err.Error())
					return
				}
				prompt.Set(result)
			}
		})
	}
	ui.Show(t.busy, func() {
		ui.Button("取消插件请求").Style(touchStyle).OnClick(func() {
			if cancel != nil {
				cancel()
			}
			t.busy.Set(false)
		})
	})
	ui.Dynamic(func() {
		if p := prompt.Get(); p != nil {
			vodActionDialog(t, p, want, submit)
			ui.Button("返回配置列表").Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); prompt.Set(nil) })
			return
		}
		vodRows(cards, func(card tvbox.Vod) { actionButton(t, card.Title, card.Action, want, submit) })
	})
	if retry != nil {
		ui.Button("已完成配置，重试播放").Style(primaryStyle).Disabled(t.busy).OnClick(retry)
	}
}
func actionButton(t mobileTask, name, action, want string, submit func(string)) {
	if len(action) > 8192 || strings.TrimSpace(action) == "" {
		return
	}
	label := firstNonempty(actionText(name), actionText(action))
	if label == "" {
		return
	}
	if actionLogin(label, action) {
		if want != "" && tvbox.MatchesPanApp(label, want) {
			label = "当前网盘 · " + label
		}
		ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { submit(action) })
		return
	}
	confirmedAdminAction(t, label, "确认执行插件操作「"+label+"」？", func() { submit(action) })
}
func vodActionDialog(t mobileTask, p *tvbox.SpiderActionPayload, want string, submit func(string)) {
	ui.Text(firstNonempty(actionText(p.Title), "插件配置")).Style(titleStyle)
	if msg := actionText(p.Msg); msg != "" {
		ui.Text(msg).Style(mutedStyle)
	}
	if raw := firstNonempty(p.ImageURL, p.QRCode); raw != "" {
		if home, ok := officialActionImage(raw, want); ok {
			imageTask := t.a.task()
			imageTask.feedback()
			src := ui.NewSignal[*ui.Bitmap](nil)
			ui.Text("图片来源 · " + companionHost(home.provider, raw) + "。扫码前请在网盘应用中核对授权对象。").Style(mutedStyle)
			ui.Button("加载" + home.provider + "二维码").Style(touchStyle).Disabled(imageTask.busy).OnClick(func() {
				imageTask.busy.Set(true)
				src.Set(nil)
				imageTask.status.Set("")
				ctx, cancel := context.WithTimeout(imageTask.ctx, 10*time.Second)
				t.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
					img, err := loadActionImage(ctx, raw, want)
					return func() {
						imageTask.busy.Set(false)
						if err != nil {
							imageTask.status.Set("二维码不可用，请返回并重新选择登录入口")
							return
						}
						src.Set(img)
					}
				})
			})
			ui.Dynamic(func() {
				if img := src.Get(); img != nil {
					ui.Image(func() ui.ImageSource { return img }).Style(s.Width(220), s.Height(220))
				}
			})
		} else {
			ui.Text("无法确认二维码来源，请改用网盘官网或伴侣登录。").Style(mutedStyle)
		}
	}
	for _, o := range p.Option {
		actionButton(t, o.Name, o.Action, want, submit)
	}
	fields, ok := actionFields(p)
	if !ok {
		ui.Text("此配置可能包含登录信息，请通过官网或网盘伴侣完成登录。").Style(mutedStyle)
		return
	}
	if len(fields) == 0 {
		return
	}
	values := make([]*ui.Signal[string], len(fields))
	for i, f := range fields {
		values[i] = ui.NewSignal(f.Value)
		ui.TextInput(values[i]).Autocorrect(false).ReadOnly(t.busy).Label(firstNonempty(actionText(f.Name), actionText(f.Tip), f.ID)).Placeholder(actionText(f.Tip)).Style(s.Width(s.Fill), s.MinHeight(44))
	}
	ui.Button("向插件提交配置").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
		input := make([]string, len(values))
		for i, s := range values {
			input[i] = s.Peek()
		}
		action, err := actionForm(p, input)
		if err != nil {
			t.status.Set(err.Error())
			return
		}
		submit(action)
	})
}
