package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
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
	// Note is for the log only: why the engine answered the way it did
	// (engine.Result.Note, a second pass from what the text says). Never the
	// text or the translation.
	Note string `json:"-"`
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
	r, t, err := translateQuiet(ctx, text, source, target)
	logTranslation(t, source, target, r, err)
	return r, err
}

// translation is what the log says about one translation: never the text.
type translation struct {
	api    string
	runes  int
	cached bool
	took   time.Duration
}

// translateQuiet translates like translateContext without writing the log, for
// callers that log a batch of translations as one line.
func translateQuiet(ctx context.Context, text, source, target string) (_ TranslateResult, t translation, _ error) {
	start := time.Now()
	t.runes = len([]rune(text))
	defer func() {
		if !t.cached {
			t.took = time.Since(start)
		}
	}()
	p, err := legacy.DefaultPath()
	if err != nil {
		return TranslateResult{}, t, err
	}
	cfg, err := legacy.Load(p)
	if err != nil {
		if !os.IsNotExist(err) {
			return TranslateResult{}, t, fmt.Errorf("无法读取翻译服务配置：%w", err)
		}
		cfg = map[string]any{} // missing first-run configuration only
	}
	t.api = legacy.APIName(cfg)
	eng, key, err := engineFor(cfg, t.api)
	if err != nil {
		return TranslateResult{}, t, err
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	ck := strings.Join([]string{key, source, target, text}, "\x00")
	if r, ok := results.get(ck); ok {
		t.cached = true
		return r, t, nil
	}
	r, err := runEngineContext(ctx, eng, t.api, text, source, target)
	if err == nil {
		results.put(ck, r)
	}
	return r, t, err
}

// logTranslation writes one line on a translation: the engine, the route that
// answered and why, the length and how long it took, or why it failed, in the
// words of engine.LogReason, never the error itself. A cached answer cost
// nothing and a cancelled one was replaced by a newer one, so neither is
// logged.
func logTranslation(t translation, source, target string, r TranslateResult, err error) {
	if t.cached || errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		Logs.Warnf("翻译失败：%s，%s，%d 字，%dms：%s", logAPI(t.api), logPair(source, target), t.runes, t.took.Milliseconds(), engine.LogReason(err))
		return
	}
	Logs.Infof("翻译：%s，%s，%d 字，%dms%s", engineRoute(t.api, r.Route), logPair(source, target), t.runes, t.took.Milliseconds(), noteSuffix(r.Note))
}

// logAPI is the engine as the log shows it: its name when Tolk knows it, as
// the config may hold any text there.
func logAPI(api string) string {
	if legacy.KnownAPI(api) {
		return api
	}
	return "其他引擎"
}

// logPair is the language pair as the log shows it (engine.LogLanguage).
func logPair(source, target string) string {
	return engine.LogLanguage(source) + "→" + engine.LogLanguage(target)
}

func engineRoute(api, route string) string {
	if route == "" {
		return logAPI(api)
	}
	return logAPI(api) + "·" + route
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return "（" + note + "）"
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
			r2.Note = joinNotes(r.Note, "引擎认错语言，按"+g.Label+"重翻", r2.Note)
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
		return TranslateResult{Text: res.Text, Detected: res.Detected, Engine: api, Route: res.Route,
			DurationMs: time.Since(start).Milliseconds(), Note: res.Note}, nil
	}
	token := fmt.Sprintf("[[TOLK_NL_%x]]", time.Now().UnixNano())
	res, err := eng.Translate(ctx, strings.ReplaceAll(text, "\n", " "+token+" "), source, target)
	if err != nil {
		return TranslateResult{}, err
	}
	return TranslateResult{Text: restoreNewlines(res.Text, token), Detected: res.Detected, Engine: api, Route: res.Route,
		DurationMs: time.Since(start).Milliseconds(), Note: res.Note}, nil
}

// restoreNewlines turns the markers runEngineOnce put in place of newlines
// back into newlines, with the one space on either side that went in with
// each. Engines do not always keep both: 微软翻译's backup answers
// "你好，[[TOLK_NL_…]] 世界" for "Hello\nworld", which must not leave the
// second line starting with a space. Any further spaces were the text's own.
func restoreNewlines(text, token string) string {
	return regexp.MustCompile(` ?`+regexp.QuoteMeta(token)+` ?`).ReplaceAllString(text, "\n")
}

func joinNotes(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, "；")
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

// logBatch writes one line for a batch of texts the helper sent at once
// (screenshot translation, 输入助手): a screenshot is often a dozen
// paragraphs, and a line each would push everything else out of the log a
// report carries. It counts the routes that answered and keeps every
// different note; a text with nothing in it was not translated and is left
// out. Each text loads the settings itself, so a batch the user switched
// engines in the middle of names every engine and counts the routes per
// engine. A failure is told in the words of engine.LogReason.
func logBatch(source, target string, rs []TranslateResult, ts []translation, errs []error, took time.Duration) {
	var apis []string
	for i := range rs {
		if a := ts[i].api; a != "" && !slices.Contains(apis, logAPI(a)) {
			apis = append(apis, logAPI(a))
		}
	}
	var segs, runes, cached, failed int
	routes := map[string]int{}
	var routeOrder, notes []string
	var firstErr error
	for i := range rs {
		if ts[i].api == "" && errs[i] == nil {
			continue // blank
		}
		segs++
		runes += ts[i].runes
		switch {
		case errs[i] != nil:
			failed++
			if firstErr == nil {
				firstErr = errs[i]
			}
		case ts[i].cached:
			cached++
		default:
			r := rs[i].Route
			if len(apis) > 1 {
				r = engineRoute(ts[i].api, r)
			}
			if r != "" {
				if routes[r] == 0 {
					routeOrder = append(routeOrder, r)
				}
				routes[r]++
			}
			for _, n := range strings.Split(rs[i].Note, "；") {
				if n != "" && !slices.Contains(notes, n) {
					notes = append(notes, n)
				}
			}
		}
	}
	if segs == 0 {
		return
	}
	desc := fmt.Sprintf("%s，%s，%d 段 共 %d 字，%dms", strings.Join(apis, "、"), logPair(source, target), segs, runes, took.Milliseconds())
	if len(routeOrder) > 0 {
		counts := make([]string, len(routeOrder))
		for i, r := range routeOrder {
			counts[i] = fmt.Sprintf("%s×%d", r, routes[r])
		}
		desc += "，" + strings.Join(counts, " ")
	}
	if cached > 0 {
		desc += fmt.Sprintf("，缓存 %d 段", cached)
	}
	desc += noteSuffix(joinNotes(notes...))
	if failed > 0 {
		Logs.Warnf("批量翻译有 %d 段失败：%s：%s", failed, desc, engine.LogReason(firstErr))
		return
	}
	Logs.Infof("批量翻译：%s", desc)
}
