package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"tolk/internal/direction"
	"tolk/internal/engine"
	"tolk/internal/legacy"
)

// Tolk is callable from the frontend.
type Tolk struct{}

// Version of the app.
func (Tolk) Version() string { return Version }

// LegacyConfig summarizes an existing dazuo-win config (no secrets).
func (Tolk) LegacyConfig() (legacy.Summary, error) {
	p, err := legacy.DefaultPath()
	if err != nil {
		return legacy.Summary{}, err
	}
	return legacy.Summarize(p)
}

// TranslateResult is what the page shows after a translation.
type TranslateResult struct {
	Text       string `json:"text"`
	Detected   string `json:"detected"`
	Engine     string `json:"engine"`
	Route      string `json:"route"` // endpoint that answered: 微软翻译 "线路1" or "备用", else empty
	DurationMs int64  `json:"durationMs"`
}

// Languages are the labels for the language pickers.
func (Tolk) Languages() []string { return engine.Languages }

// Translate runs the engine chosen in the legacy config. Only the main
// window calls it, and its page ignores any answer but the newest, so a new
// call cancels the one before: one still queued or retrying is never sent,
// and none holds the one slot of the 内置引擎 the new one waits for.
func (Tolk) Translate(text, source, target string) (TranslateResult, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mainTranslation.Lock()
	if mainTranslation.cancel != nil {
		mainTranslation.cancel()
	}
	mainTranslation.cancel = cancel
	mainTranslation.Unlock()
	return translateContext(ctx, text, source, target)
}

// mainTranslation holds the cancel of the main window's latest translation.
var mainTranslation struct {
	sync.Mutex
	cancel context.CancelFunc
}

// TranslateOnboarding always uses Microsoft without reading or changing the
// saved engine. Reuse the engine pool and request timeout of normal translations.
func (Tolk) TranslateOnboarding(text, target string) (TranslateResult, error) {
	if len([]rune(text)) > 1000 {
		return TranslateResult{}, fmt.Errorf("试用文字不能超过 1000 字")
	}
	eng, _, err := engineFor(nil, "microsoft")
	if err != nil {
		return TranslateResult{}, err
	}
	return runEngine(eng, "microsoft", text, engine.Auto, target)
}

// translate wraps newlines in a marker so engines keep paragraph breaks, as
// dazuo-win did.
func translate(text, source, target string) (TranslateResult, error) {
	return translateContext(context.Background(), text, source, target)
}

func translateContext(ctx context.Context, text, source, target string) (TranslateResult, error) {
	p, err := legacy.DefaultPath()
	if err != nil {
		return TranslateResult{}, err
	}
	cfg, err := legacy.Load(p)
	if err != nil {
		if !os.IsNotExist(err) {
			return TranslateResult{}, fmt.Errorf("无法读取翻译服务配置：%w", err)
		}
		cfg = map[string]any{} // missing first-run configuration only
	}
	api := legacy.APIName(cfg)
	eng, key, err := engineFor(cfg, api)
	if err != nil {
		return TranslateResult{}, err
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	ck := strings.Join([]string{key, source, target, text}, "\x00")
	if r, ok := results.get(ck); ok {
		return r, nil
	}
	r, err := runEngineContext(ctx, eng, api, text, source, target)
	if err == nil {
		results.put(ck, r)
	}
	return r, err
}

func runEngine(eng engine.Engine, api, text, source, target string) (TranslateResult, error) {
	return runEngineContext(context.Background(), eng, api, text, source, target)
}

// runEngineContext runs one translation. With the source on 自动检测 it first
// asks the text itself (direction.Detect): engines detect a whole text as one
// language, and mixed text fools them into returning it untranslated.
func runEngineContext(parent context.Context, eng engine.Engine, api, text, source, target string) (TranslateResult, error) {
	if source != engine.Auto {
		return runEngineOnce(parent, eng, api, text, source, target)
	}
	g := direction.Detect(text)
	if g.Label == "" || g.Label == target {
		return runEngineOnce(parent, eng, api, text, source, target)
	}
	if g.Sure {
		r, err := runEngineOnce(parent, eng, api, text, g.Label, target)
		if err == nil {
			r.Detected = engine.CodeForLabel(g.Label)
			return r, nil
		}
		// The engine does not offer that source language: let it detect.
		var unsup *engine.UnsupportedError
		if errors.As(err, &unsup) {
			return runEngineOnce(parent, eng, api, text, source, target)
		}
		return r, err
	}
	r, err := runEngineOnce(parent, eng, api, text, source, target)
	// The engine read the language wrong and handed the text back: translate
	// it once more from what the text says.
	if err == nil && g.Misread(text, r.Text, r.Detected, target) {
		if r2, err2 := runEngineOnce(parent, eng, api, text, g.Label, target); err2 == nil {
			r2.Detected = engine.CodeForLabel(g.Label)
			r2.DurationMs += r.DurationMs
			return r2, nil
		}
	}
	return r, err
}

func runEngineOnce(parent context.Context, eng engine.Engine, api, text, source, target string) (TranslateResult, error) {
	// Apple's on-device translator may be waiting on the user to approve a
	// language-pack download, which can take minutes; network engines keep 30s.
	timeout := 30 * time.Second
	if api == "apple" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	start := time.Now()
	if api == "apple" { // the system translator keeps line breaks itself
		res, err := eng.Translate(ctx, text, source, target)
		if err != nil {
			return TranslateResult{}, err
		}
		return TranslateResult{Text: res.Text, Detected: res.Detected, Engine: api, Route: res.Route, DurationMs: time.Since(start).Milliseconds()}, nil
	}
	token := fmt.Sprintf("[[TOLK_NL_%x]]", time.Now().UnixNano())
	res, err := eng.Translate(ctx, strings.ReplaceAll(text, "\n", " "+token+" "), source, target)
	if err != nil {
		return TranslateResult{}, err
	}
	out := strings.ReplaceAll(strings.ReplaceAll(res.Text, " "+token+" ", "\n"), token, "\n")
	return TranslateResult{Text: out, Detected: res.Detected, Engine: api, Route: res.Route, DurationMs: time.Since(start).Milliseconds()}, nil
}

// Engines are kept between translations: rebuilding one per request threw
// away its pooled connection and, for 微软翻译, the web token, which cost a
// page download (seconds) on every translation.
var (
	enginesMu sync.Mutex
	engines   = map[string]engine.Engine{}
)

// engineFor returns the engine for api, reused while its settings stay the same.
func engineFor(cfg map[string]any, api string) (engine.Engine, string, error) {
	b, _ := json.Marshal([]any{cfg["deepl"], cfg["openai_compat"]})
	key := api + "|" + string(b)
	enginesMu.Lock()
	defer enginesMu.Unlock()
	if e, ok := engines[key]; ok {
		return e, key, nil
	}
	e, err := legacy.BuildEngine(cfg, api)
	if err != nil {
		return nil, "", err
	}
	clear(engines) // the old settings are gone
	engines[key] = e
	return e, key, nil
}

// results remembers recent translations, so copying the same text again or
// switching the pair back and forth answers at once.
var results = &resultCache{m: map[string]TranslateResult{}}

type resultCache struct {
	mu    sync.Mutex
	m     map[string]TranslateResult
	order []string
}

func (c *resultCache) get(k string) (TranslateResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.m[k]
	if ok {
		r.DurationMs = 0
	}
	return r, ok
}

func (c *resultCache) put(k string, r TranslateResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; !ok {
		c.order = append(c.order, k)
	}
	c.m[k] = r
	for len(c.order) > 200 {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

// warmEngine opens the current engine's connection ahead of the next
// translation. Called at start, after the engine changes and every so often
// while idle, so a double copy after a pause does not pay a TLS handshake.
func warmEngine() {
	p, err := legacy.DefaultPath()
	if err != nil {
		return
	}
	cfg, err := legacy.Load(p)
	if err != nil {
		cfg = map[string]any{}
	}
	e, _, err := engineFor(cfg, legacy.APIName(cfg))
	if err != nil {
		return
	}
	if w, ok := e.(engine.Warmer); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = w.Warm(ctx)
	}
}

func keepEngineWarm() {
	warmEngine()
	for range time.Tick(90 * time.Second) {
		warmEngine()
	}
}

// ClipboardText returns the current clipboard text.
func (Tolk) ClipboardText() string { return mygo.Clipboard.ReadText() }
