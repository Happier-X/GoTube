// Adapted from MyDouyin ce63a428cf4f app/tv_player.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/aisub"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep endpoints and credentials in memory only for the current film.
type subtitleOptions struct {
	base, key, asr, llm, target, language, whisper, qwen *ui.Signal[string]
	bilingual, free, gpu                                 *ui.Signal[bool]
}

func newSubtitleOptions() *subtitleOptions {
	return &subtitleOptions{
		base: ui.NewSignal(""), key: ui.NewSignal(""), asr: ui.NewSignal("whisper-1"), llm: ui.NewSignal(""),
		target: ui.NewSignal("zh-CN"), language: ui.NewSignal(""), whisper: ui.NewSignal(""), qwen: ui.NewSignal(""),
		bilingual: ui.NewSignal(true), free: ui.NewSignal(false), gpu: ui.NewSignal(false),
	}
}
func (o *subtitleOptions) config() aisub.Config {
	c := aisub.Config{
		BaseURL: o.base.Peek(), APIKey: o.key.Peek(), Model: o.asr.Peek(), Language: o.language.Peek(),
		LLMBaseURL: o.base.Peek(), LLMAPIKey: o.key.Peek(), LLMModel: o.llm.Peek(), TargetLang: o.target.Peek(),
		Bilingual: o.bilingual.Peek(), TranslateMode: aisub.TranslateOff,
		WhisperModel: o.whisper.Peek(), TranslationModel: o.qwen.Peek(), UseGPU: o.gpu.Peek(),
	}
	c.LocalASR = c.WhisperModel != ""
	if c.TranslationModel != "" {
		c.TranslateMode = aisub.TranslateLocal
	} else if o.free.Peek() {
		c.TranslateMode = aisub.TranslateFree
	} else if strings.TrimSpace(c.LLMModel) != "" {
		c.TranslateMode = aisub.TranslateLLM
	}
	return c.Normalized()
}
func aiEndpoint(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.User == nil && u.Hostname() != "" && u.RawQuery == "" && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))
}
func subtitleLine(text, translated string, bilingual bool) string {
	translated = truncateRunes(strings.TrimSpace(translated), 300)
	if translated == "" || text == translated {
		return text
	}
	if bilingual {
		return translated + "\n" + text
	}
	return translated
}
func aiCues(rows []aisub.Cue, bilingual bool) []subtitleCue {
	out := make([]subtitleCue, 0, len(rows))
	var end int64
	for _, v := range rows {
		end = max(end, v.End.Milliseconds())
		out = append(out, subtitleCue{start: v.Start.Milliseconds(), end: v.End.Milliseconds(), maxEnd: end, text: subtitleLine(v.Text, v.Translated, bilingual)})
	}
	return out
}

type vodAI struct {
	t                 mobileTask
	opt               *subtitleOptions
	post              func(func())
	cancel            context.CancelFunc
	session           aisub.Session
	original, applied []subtitleCue
	cues              *ui.Signal[[]subtitleCue]
	undo              *ui.Signal[bool]
}

func (a *app) newVODAI(o *subtitleOptions, cues *ui.Signal[[]subtitleCue]) *vodAI {
	v := ui.Current()
	ai := &vodAI{t: a.task(), opt: o, cues: cues, post: func(f func()) { v.Post(f) }, undo: ui.NewSignal(false)}
	ui.OnCleanup(ai.stop)
	return ai
}
func (ai *vodAI) stop() {
	if ai.cancel != nil {
		ai.cancel()
		ai.cancel = nil
	}
	if ai.session != nil {
		ai.session.Close()
		ai.session = nil
	}
	ai.t.busy.Set(false)
}
func (ai *vodAI) apply(rows []subtitleCue) {
	if len(rows) == 0 {
		return
	}
	if !ai.undo.Peek() || !sameCues(ai.cues.Peek(), ai.applied) {
		ai.original = ai.cues.Peek()
	}
	ai.applied = rows
	ai.cues.Set(rows)
	ai.undo.Set(true)
}
func sameCues(a, b []subtitleCue) bool { return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) }
func (ai *vodAI) translate() {
	c := ai.opt.config()
	t := ai.t
	src := ai.cues.Peek()
	if len(src) == 0 {
		t.status.Set("请先选择字幕")
		return
	}
	if c.TranslateMode == aisub.TranslateOff || c.TranslateMode == aisub.TranslateLLM && !aiEndpoint(c.LLMBaseURL) {
		t.status.Set("请开启免费在线翻译、选择本地模型或填写接口和翻译模型")
		return
	}
	t.busy.Set(true)
	t.status.Set("正在翻译本集字幕…")
	ctx, stop := context.WithTimeout(t.ctx, 15*time.Minute)
	ai.cancel = stop
	t.a.runRequest(ctx, stop, func(ctx context.Context, _ *apiClient) func() {
		lines := make([]string, len(src))
		for i, v := range src {
			lines[i] = v.text
		}
		translated, err := aisub.TranslateLines(ctx, c, c.TargetLang, lines)
		out := slices.Clone(src)
		n := 0
		for i, text := range translated {
			if text != "" {
				out[i].text = subtitleLine(out[i].text, text, c.Bilingual)
				out[i].runs = nil
				n++
			}
		}
		return func() {
			ai.stop()
			if !sameCues(src, ai.cues.Peek()) {
				t.status.Set("字幕轨已切换，已忽略翻译结果")
				return
			}
			if err != nil && n == 0 {
				t.status.Set("翻译失败，请检查接口或本地模型")
				return
			}
			if n > 0 {
				ai.apply(out)
			}
			t.status.Set(fmt.Sprintf("已翻译 %d 条，其他字幕保留原文", n))
		}
	})
}
func (ai *vodAI) start(v *libraryPlayback, raw string, p settings, quality *episodeQuality) {
	t, c := ai.t, ai.opt.config()
	if (!c.LocalASR || c.TranslateMode == aisub.TranslateLLM) && !aiEndpoint(c.BaseURL) {
		t.status.Set("请填写 HTTPS 接口地址，本机接口可使用 HTTP")
		return
	}
	if !c.LocalASR && c.Model == "" {
		t.status.Set("请填写语音识别模型")
		return
	}
	ctx, stop := context.WithCancel(t.ctx)
	ai.cancel = stop
	client := vodHTTP(p.VODProxy, true)
	relay, err := openLiveRelay(ctx, client, raw, v.headers)
	if err != nil {
		ai.stop()
		t.status.Set("当前线路不支持音频提取")
		return
	}
	t.busy.Set(true)
	t.status.Set("正在准备语音识别…")
	prev := ai.cues.Peek()
	stream := aisub.StreamSource{URL: relay}
	if runtime.GOOS == "android" {
		if !subtitleRelayURL(relay) {
			ai.stop()
			t.status.Set("Android 语音识别需要可定位的媒体直链，请切换线路")
			return
		}
		stream.Media = subtitleRelay{url: relay, call: readSubtitleAudio}
	}
	sess, err := aisub.NewEngine().Start(ctx, c, stream, func() {
		ai.post(func() {
			if ctx.Err() != nil || ai.session == nil {
				return
			}
			if !sameCues(prev, ai.cues.Peek()) {
				ai.stop()
				t.status.Set("字幕轨已切换，已停止识别")
				return
			}
			status, _, _ := ai.session.Snapshot(quality.position)
			if status.Kind == aisub.StatusError {
				ai.stop()
				t.status.Set(status.Detail)
				return
			}
			rows := aiCues(ai.session.Cues(), c.Bilingual)
			if len(rows) > 0 {
				ai.apply(rows)
				prev = rows
			}
			t.status.Set(fmt.Sprintf("语音识别中 · %d 条 %s", len(rows), status.Detail))
		})
	})
	if err != nil {
		ai.stop()
		t.status.Set(err.Error())
		return
	}
	ai.session = sess
	sess.UpdatePlayhead(quality.position, !quality.play.Peek())
}
func (ai *vodAI) models(translation bool, id *ui.Signal[string]) {
	t := ai.t
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("使用接口").Style(touchStyle).Disabled(t.busy).OnClick(func() { id.Set("") })
		for _, m := range aisub.LocalModels(translation) {
			ui.Button(m.Name).Style(touchStyle).Disabled(t.busy).OnClick(func() { id.Set(m.ID) })
		}
	})
	ui.Dynamic(func() {
		if id.Get() == "" {
			return
		}
		m := ai.opt.config().LocalModel(translation)
		ui.Button(fmt.Sprintf("校验或下载 %s · %d MB 及运行库", m.Name, m.Size/1000000)).Style(touchStyle).Disabled(t.busy).OnClick(func() {
			m := ai.opt.config().LocalModel(translation)
			t.busy.Set(true)
			t.status.Set("正在校验模型和运行库…")
			ctx, stop := context.WithTimeout(t.ctx, time.Hour)
			ai.cancel = stop
			t.a.runRequest(ctx, stop, func(ctx context.Context, _ *apiClient) func() {
				var last int64
				err := m.Install(ctx, func(done, total int64) {
					if done-last >= 4<<20 {
						last = done
						ai.post(func() {
							if ctx.Err() == nil {
								t.status.Set(fmt.Sprintf("下载中 · %d / %d MB", done/1000000, total/1000000))
							}
						})
					}
				})
				return func() {
					ai.stop()
					if err != nil {
						t.status.Set("下载或校验失败，请检查网络与剩余空间")
						return
					}
					t.status.Set(m.Name + " 已就绪")
				}
			})
		})
	})
}
func (ai *vodAI) tools(source func() (*libraryPlayback, string), p settings, q *episodeQuality) {
	t, o := ai.t, ai.opt
	open := ui.NewSignal(false)
	ui.Button("AI 字幕").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Text(t.status).Style(mutedStyle)
	ui.Show(t.busy, func() {
		ui.Button("停止 AI 任务").Style(touchStyle).OnClick(func() { ai.stop(); t.status.Set("已停止") })
	})
	ui.Show(ai.undo, func() {
		ui.Button("恢复原字幕").Style(touchStyle).OnClick(func() {
			ai.stop()
			if sameCues(ai.cues.Peek(), ai.applied) {
				ai.cues.Set(ai.original)
			}
			ai.undo.Set(false)
			t.status.Set("")
		})
	})
	ui.Show(open, func() {
		ui.Text("使用接口会向所填服务发送音频片段或字幕文本，可能计费。仅处理有权分享的内容。密钥仅在本次影片页面有效。选择本地模型后对应任务在本机运行。").Style(mutedStyle)
		field := func(v *ui.Signal[string], label string) {
			ui.TextInput(v).Password(v == o.key).Autocorrect(false).ReadOnly(t.busy).Label(label).Style(s.Width(s.Fill), s.MinHeight(44))
		}
		field(o.base, "OpenAI 兼容接口地址（含 /v1）")
		field(o.key, "API Key（可选）")
		field(o.target, "翻译目标语言")
		toggle := func(v *ui.Signal[bool], label string) {
			ui.Button(func() string {
				if v.Get() {
					return label + " · 开"
				}
				return label + " · 关"
			}).Style(touchStyle).Disabled(t.busy).OnClick(func() { v.Set(!v.Peek()) })
		}
		toggle(o.bilingual, "双语字幕")
		if aisub.LocalSupported() {
			toggle(o.gpu, "本地 GPU 加速")
			ui.Text("翻译模型")
			ai.models(true, o.qwen)
		}
		ui.Show(func() bool { return o.qwen.Get() == "" }, func() {
			toggle(o.free, "免费在线翻译")
			ui.Show(o.free, func() {
				ui.Text("开启后，翻译时将向 Google 或 MyMemory 发送字幕文本。关闭后使用自定义翻译模型。").Style(mutedStyle)
			}, func() { field(o.llm, "翻译模型（留空关闭翻译）") })
		})
		ui.Button("翻译当前字幕").Style(touchStyle).Disabled(t.busy).OnClick(ai.translate)
		if runtime.GOOS == "windows" || runtime.GOOS == "android" {
			if runtime.GOOS == "android" {
				ui.Text("点击开始后，系统将提取第一条音轨，分段发送到所填接口。支持系统可解码、可定位的媒体直链，暂不支持 HLS。换集或换线后停止。").Style(mutedStyle)
			} else {
				ui.Text("语音识别需安装 FFmpeg 并加入 PATH。播放中会持续识别，换集后停止。").Style(mutedStyle)
			}
			if aisub.LocalSupported() {
				ai.models(false, o.whisper)
			}
			ui.Show(func() bool { return o.whisper.Get() == "" }, func() { field(o.asr, "语音识别模型") })
			field(o.language, "音轨语言（留空自动检测）")
			ui.Button("开始语音识别").Style(primaryStyle).Disabled(t.busy).OnClick(func() { v, raw := source(); ai.start(v, raw, p, q) })
		}
	})
}
