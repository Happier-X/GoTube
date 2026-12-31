// Adapted from MyDouyin ce63a428cf4f (Apache-2.0). See ../NOTICE.
package aisub

import (
	"context"
	"encoding/json"
	"errors"

	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

type subtitleAudio interface {
	Read(context.Context, time.Duration, time.Duration) (media.SubtitlePCM, error)
	Close()
}

type subtitleEngine struct {
	openAudio func(context.Context, StreamSource) (subtitleAudio, error)

	retryDelay time.Duration
}

// NewEngine accepts a native PCM reader or opens the Windows playback relay.
func NewEngine() Engine {
	return subtitleEngine{openAudio: func(ctx context.Context, src StreamSource) (subtitleAudio, error) {
		if src.Media != nil {
			return src.Media, nil
		}
		return openAudio(ctx, src.URL)
	}}
}

func (e subtitleEngine) Start(ctx context.Context, cfg Config, src StreamSource, onUpdate func()) (Session, error) {
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return newSession(ctx, cfg, src, e.openAudio, e.retryDelay, onUpdate), nil
}

// translationOnly ends the test message when translation works but speech
// recognition is not set up yet.
const translationOnly = "；语音识别尚未就绪，目前仅用于外语字幕、简介和评论翻译"

func (e subtitleEngine) TestConfig(ctx context.Context, cfg Config) (message string, err error) {
	cfg = cfg.Normalized()
	asrReady := true
	if err := cfg.Validate(); err != nil {
		// A ready translator makes the error about speech recognition, which
		// subtitle, description and comment translation don't need.
		if !cfg.TranslateReady() {
			return "", err
		}
		asrReady = false
	}
	if cfg.LocalASR || cfg.TranslateMode == TranslateLocal {
		cfg.workers = &localWorkers{}
		defer cfg.workers.speech.close()
		defer cfg.workers.translation.close()
		defer func() {
			if err == nil {
				message += cfg.deviceSummary()
			}
		}()
	}
	client := configuredClient(nil)
	if asrReady {
		if err := testASR(ctx, client, cfg); err != nil {
			return "", err
		}
	}
	switch cfg.TranslateMode {
	case TranslateLocal:
		if _, err := translateLocal(ctx, cfg, []string{"Hello."}); err != nil {
			return "", err
		}
		if !asrReady {
			return "本地翻译可用" + translationOnly, nil
		}
		return "语音识别和本地翻译可用", nil
	case TranslateLLM:
		if _, err := translateLLM(ctx, client, cfg, nil, []string{"Hello."}); err != nil {
			return "", err
		}
		if !asrReady {
			return "AI 翻译接口连接成功" + translationOnly, nil
		}
		return "语音识别和 AI 翻译接口连接成功", nil
	default:
		if cfg.LocalASR {
			return "本地语音识别可用", nil
		}
		return "语音识别接口连接成功", nil
	}
}

func testASR(ctx context.Context, client *http.Client, cfg Config) error {
	if !cfg.LocalASR {
		var models struct{ Data []json.RawMessage }
		err := endpointRequest(ctx, client, "语音识别", http.MethodGet, cfg.BaseURL, "models", cfg.APIKey, "", nil, &models)
		var status endpointStatus
		if err == nil && models.Data != nil {
			return nil
		}
		if err != nil && !errors.Is(err, errEndpointJSON) && !(errors.As(err, &status) && (status == 404 || status == 405)) {
			return err
		}
	}
	_, err := transcribe(ctx, client, cfg, make([]int16, media.SubtitleSampleRate/2))
	return err
}

var systemClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

func configuredClient(base *http.Client) *http.Client {
	if base == nil {
		base = systemClient
	}
	return &http.Client{
		Transport:     base.Transport,
		Timeout:       base.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// endpointPaths are the OpenAI-compatible routes this package calls. Users
// often paste one of them as the whole address.
var endpointPaths = []string{"chat/completions", "audio/transcriptions", "models"}

// endpointURL joins path onto base after dropping any route base already
// ends with, so a pasted full endpoint isn't doubled into a 404.
func endpointURL(base, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	for _, route := range endpointPaths {
		if strings.HasSuffix(strings.ToLower(p), "/"+route) {
			p = p[:len(p)-len(route)-1]
			break
		}
	}
	u.Path, u.RawPath = p, ""
	return u.JoinPath(path).String(), nil
}
