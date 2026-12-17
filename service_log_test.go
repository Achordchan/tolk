package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tolk/internal/engine"
)

func TestRestoreNewlines(t *testing.T) {
	tok := "[[TOLK_NL_1a]]"
	cases := map[string]string{
		"你好 " + tok + " 世界":           "你好\n世界",
		"你好，" + tok + " 世界":           "你好，\n世界", // 微软翻译's backup drops the space before
		"a" + tok + "b":               "a\nb",
		"a " + tok + "   b":           "a\n  b", // the text's own indent stays
		"a " + tok + " " + tok + " b": "a\n\nb",
	}
	for in, want := range cases {
		if got := restoreNewlines(in, tok); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// routeEngine answers like 微软翻译 that had to switch routes.
type routeEngine struct{ err error }

func (e routeEngine) Translate(_ context.Context, text, _, _ string) (engine.Result, error) {
	if e.err != nil {
		return engine.Result{}, e.err
	}
	return engine.Result{Text: "机密译文", Route: "备用", Note: "线路1 700ms 未回，同时请求备用"}, nil
}

func logsSince(id int64) []string {
	var out []string
	for _, e := range Logs.Since(id) {
		out = append(out, e.Level+" "+e.Text)
	}
	return out
}

func lastLogID() int64 {
	all := Logs.Since(0)
	if len(all) == 0 {
		return 0
	}
	return all[len(all)-1].ID
}

// Every translation leaves one line with the engine, route, length, time and
// why it switched; never the text or its translation. A cached answer and a
// cancelled one leave none.
func TestTranslateLogsRouteNotText(t *testing.T) {
	t.Setenv("TOLK_HOME", t.TempDir()) // no config: microsoft with no options
	results = &resultCache{m: map[string]TranslateResult{}}
	enginesMu.Lock()
	clear(engines)
	engines[`microsoft|[null,null]`] = routeEngine{}
	enginesMu.Unlock()
	t.Cleanup(func() { enginesMu.Lock(); clear(engines); enginesMu.Unlock() })

	id := lastLogID()
	if _, err := translate("秘密原文 secret", "英语", "简体中文"); err != nil {
		t.Fatal(err)
	}
	lines := logsSince(id)
	if len(lines) != 1 || !strings.Contains(lines[0], "翻译：microsoft·备用，英语→简体中文，11 字，") ||
		!strings.Contains(lines[0], "（线路1 700ms 未回，同时请求备用）") {
		t.Fatalf("log %q", lines)
	}
	if s := strings.Join(lines, "\n"); strings.Contains(s, "秘密") || strings.Contains(s, "secret") || strings.Contains(s, "机密") {
		t.Fatalf("the log holds the text: %q", s)
	}
	id = lastLogID()
	translate("秘密原文 secret", "英语", "简体中文") // cached
	if lines := logsSince(id); len(lines) != 0 {
		t.Fatalf("a cached answer was logged: %q", lines)
	}

	enginesMu.Lock()
	// a server that echoes the text in its error
	engines[`microsoft|[null,null]`] = routeEngine{err: errors.New("AI翻译失败: HTTP 500 cannot translate 另一段秘密")}
	enginesMu.Unlock()
	id = lastLogID()
	translate("另一段秘密", "英语", "简体中文")
	if lines := logsSince(id); len(lines) != 1 || !strings.HasPrefix(lines[0], "warn 翻译失败：microsoft，英语→简体中文，5 字，") ||
		!strings.HasSuffix(lines[0], "ms：AI翻译失败") {
		t.Fatalf("log %q", lines)
	}
	// an error Tolk did not write, with no colon, as the native helper may pass on
	enginesMu.Lock()
	engines[`microsoft|[null,null]`] = routeEngine{err: errors.New("could not translate 第四段秘密")}
	enginesMu.Unlock()
	id = lastLogID()
	translate("第四段秘密", "英语", "简体中文")
	if lines := logsSince(id); len(lines) != 1 || !strings.HasSuffix(lines[0], "ms：未识别的错误") {
		t.Fatalf("log %q", lines)
	}
	enginesMu.Lock()
	engines[`microsoft|[null,null]`] = routeEngine{err: context.Canceled}
	enginesMu.Unlock()
	id = lastLogID()
	translate("第三段", "英语", "简体中文")
	if lines := logsSince(id); len(lines) != 0 {
		t.Fatalf("a cancelled translation was logged: %q", lines)
	}
}

// A batch from the helper is one line: how many pieces, the routes that
// answered and the notes, once each.
func TestLogBatchIsOneLine(t *testing.T) {
	note := "线路1 700ms 未回，同时请求备用"
	rs := []TranslateResult{{Route: "备用", Note: note}, {Route: "备用", Note: note}, {Route: "线路1"}, {}, {Route: "备用"}}
	ts := []translation{{api: "microsoft", runes: 10}, {api: "microsoft", runes: 20}, {api: "microsoft", runes: 5}, {}, {api: "microsoft", runes: 7, cached: true}}
	errs := make([]error, len(rs))
	id := lastLogID()
	logBatch(engine.Auto, "简体中文", rs, ts, errs, 1234*time.Millisecond)
	lines := logsSince(id)
	want := "info 批量翻译：microsoft，自动检测→简体中文，4 段 共 42 字，1234ms，备用×2 线路1×1，缓存 1 段（" + note + "）"
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("log %q\nwant %q", lines, want)
	}
	errs[1] = errors.New("内置引擎翻译失败：echo 原文秘密")
	id = lastLogID()
	logBatch(engine.Auto, "简体中文", rs, ts, errs, time.Second)
	if lines := logsSince(id); len(lines) != 1 || !strings.HasPrefix(lines[0], "warn 批量翻译有 1 段失败：") ||
		!strings.HasSuffix(lines[0], "：内置引擎翻译失败") {
		t.Fatalf("log %q", lines)
	}
	errs[1] = errors.New("helper failed on 原文秘密")
	id = lastLogID()
	logBatch(engine.Auto, "简体中文", rs, ts, errs, time.Second)
	if lines := logsSince(id); len(lines) != 1 || !strings.HasSuffix(lines[0], "：未识别的错误") || strings.Contains(lines[0], "秘密") {
		t.Fatalf("log %q", lines)
	}
}

// A batch the user switched engines in the middle of names both engines and
// counts each route under its own engine.
func TestLogBatchNamesEveryEngine(t *testing.T) {
	rs := []TranslateResult{{Route: "备用"}, {}, {}}
	ts := []translation{{api: "microsoft", runes: 1}, {api: "google", runes: 2}, {api: "google", runes: 3}}
	id := lastLogID()
	logBatch(engine.Auto, "简体中文", rs, ts, make([]error, 3), time.Second)
	want := "info 批量翻译：microsoft、google，自动检测→简体中文，3 段 共 6 字，1000ms，microsoft·备用×1 google×2"
	if lines := logsSince(id); len(lines) != 1 || lines[0] != want {
		t.Fatalf("log %q\nwant %q", lines, want)
	}
}

// A language or engine name that is not Tolk's own, which a caller or the
// config could fill with anything, is not logged as given.
func TestLogShowsOnlyKnownNames(t *testing.T) {
	id := lastLogID()
	logTranslation(translation{api: "secret\nengine", runes: 1}, "机密\n语言", "简体中文", TranslateResult{}, nil)
	logBatch("机密\n语言", "简体中文", []TranslateResult{{}}, []translation{{api: "secret\nengine", runes: 1}}, []error{nil}, time.Second)
	lines := logsSince(id)
	if len(lines) != 2 || lines[0] != "info 翻译：其他引擎，其他语言→简体中文，1 字，0ms" ||
		lines[1] != "info 批量翻译：其他引擎，其他语言→简体中文，1 段 共 1 字，1000ms" {
		t.Fatalf("log %q", lines)
	}
}
