package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tolk/internal/dlx"
)

func TestGooglePrimary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tl") != "zh-CN" || r.URL.Query().Get("q") != "hello" {
			t.Errorf("bad query %s", r.URL.RawQuery)
		}
		w.Write([]byte(`[[["你好","hello",null,null,10]],null,"en"]`))
	}))
	defer srv.Close()
	g := &Google{Client: srv.Client(), PrimaryURL: srv.URL}
	res, err := g.Translate(context.Background(), "hello", Auto, "简体中文")
	if err != nil || res.Text != "你好" || res.Detected != "en" {
		t.Fatalf("got %+v, %v", res, err)
	}
}

func TestGoogleFallbackWhenPrimaryRejected(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[["你好","en"]]`))
	}))
	defer good.Close()
	g := &Google{Client: good.Client(), PrimaryURL: bad.URL, FallbackURL: good.URL}
	res, err := g.Translate(context.Background(), "hello", Auto, "简体中文")
	if err != nil || res.Text != "你好" || res.Detected != "en" {
		t.Fatalf("got %+v, %v", res, err)
	}
}

func TestOpenAICompatScrubsKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-secret" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(401)
		w.Write([]byte(`bad key sk-secret`))
	}))
	defer srv.Close()
	o, err := NewOpenAICompat(srv.URL, "m", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Translate(context.Background(), "hi", Auto, "简体中文")
	if err == nil || strings.Contains(err.Error(), "sk-secret") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("error %v", err)
	}
}

func TestOpenAICompatOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Write([]byte(`{"choices":[{"message":{"content":" 你好 "}}]}`))
	}))
	defer srv.Close()
	o, _ := NewOpenAICompat(srv.URL+"/", "m", "k")
	res, err := o.Translate(context.Background(), "hi", "英语", "简体中文")
	if err != nil || res.Text != "你好" {
		t.Fatalf("got %+v, %v", res, err)
	}
}

func TestDeepLPlanAndTarget(t *testing.T) {
	d, _ := NewDeepL("abc:fx")
	if d.BaseURL != "https://api-free.deepl.com" {
		t.Fatal(d.BaseURL)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"translations":[{"text":"你好","detected_source_language":"EN"}]}`))
	}))
	defer srv.Close()
	d.BaseURL, d.Client = srv.URL, srv.Client()
	res, err := d.Translate(context.Background(), "hello", Auto, "简体中文")
	if err != nil || res.Text != "你好" || res.Detected != "EN" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if _, err := d.Translate(context.Background(), "x", Auto, "火星语"); err == nil {
		t.Fatal("expected unsupported target error")
	}
}

func TestSplitAndJoinKeepsText(t *testing.T) {
	text := strings.Repeat("这是一句话。", 400)
	chunks := splitText(text, 1000)
	if len(chunks) < 2 {
		t.Fatalf("chunks %d", len(chunks))
	}
	var parts []chunkPart
	for _, c := range chunks {
		if len([]rune(c)) > 1000 {
			t.Fatalf("chunk too long: %d", len([]rune(c)))
		}
		parts = append(parts, chunkPart{"", c, ""})
	}
	if joinChunks(parts) != text {
		t.Fatal("CJK chunks must rejoin without extra spaces")
	}
	got := joinChunks([]chunkPart{{"", "First sentence.", ""}, {"", "Next one.", ""}})
	if got != "First sentence. Next one." {
		t.Fatalf("got %q", got)
	}
}

func TestParseWebPage(t *testing.T) {
	html := `x IG:"ABC123" y data-iid="translator.5024" z params_AbusePreventionHelper = [1700000000000,"tok-en",3600000];`
	ig, iid, key, tok, exp, err := parseWebPage(html)
	if err != nil || ig != "ABC123" || iid != "translator.5024" || key != 1700000000000 || tok != "tok-en" || exp.Hours() != 1 {
		t.Fatalf("got %v %v %v %v %v %v", ig, iid, key, tok, exp, err)
	}
	if _, _, _, _, _, err := parseWebPage("<html></html>"); err == nil {
		t.Fatal("expected error")
	}
}

func TestMicrosoftWebMode(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm()
			calls++
			if r.PostForm.Get("token") != "T" || r.PostForm.Get("to") != "zh-Hans" || r.PostForm.Get("text") != "hello" {
				t.Errorf("form %v", r.PostForm)
			}
			w.Write([]byte(`[{"detectedLanguage":{"language":"en"},"translations":[{"text":"你好","to":"zh-Hans"}]}]`))
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	res, err := m.Translate(context.Background(), "hello", Auto, "简体中文")
	if err != nil || res.Text != "你好" || res.Detected != "en" || res.Route != "线路1" || calls != 1 {
		t.Fatalf("got %+v, %v, calls %d", res, err, calls)
	}
}

// Bing refuses requests whose user agent claims Edge (#72), and a refused
// token gets one retry with a fresh page before the error reaches the user.
func TestMicrosoftRetriesRefusedTokenWithChromeUA(t *testing.T) {
	pages, calls := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.UserAgent(); strings.Contains(ua, "Edg/") || !strings.Contains(ua, "Chrome/") {
			t.Errorf("user agent %q", ua)
		}
		switch r.URL.Path {
		case "/translator":
			pages++
			fmt.Fprintf(w, `IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T%d",3600000];`, pages)
		case "/ttranslatev3":
			r.ParseForm()
			calls++
			want := fmt.Sprintf("T%d", calls)
			if got := r.PostForm.Get("token"); got != want {
				t.Errorf("request %d sent token %q, want %q", calls, got, want)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if calls == 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Write([]byte(`[{"translations":[{"text":"你好","to":"zh-Hans"}]}]`))
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	res, err := m.Translate(context.Background(), "hello", "英语", "简体中文")
	if err != nil || res.Text != "你好" || pages != 2 || calls != 2 {
		t.Fatalf("got %+v, %v, pages %d calls %d", res, err, pages, calls)
	}
}

func TestMicrosoftForbiddenDoesNotMentionAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/translator" {
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	_, err := m.Translate(context.Background(), "hello", "英语", "简体中文")
	if err == nil || !strings.Contains(err.Error(), "两条线路都不可用") || !strings.Contains(err.Error(), "HTTP 403") ||
		strings.Contains(err.Error(), "API Key") {
		t.Fatalf("err = %v", err)
	}
}

// microsoftRoutes serves 线路1 (/translator, /ttranslatev3) and the backup
// (/translatetext); lineOne and backup say whether each one answers.
func microsoftRoutes(t *testing.T, lineOne, backup *bool, hits map[string]int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			if !*lineOne {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Write([]byte(`[{"detectedLanguage":{"language":"en"},"translations":[{"text":"线路一","to":"zh-Hans"}]}]`))
		case "/translatetext":
			if !*backup {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			q := r.URL.Query()
			var texts []string
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&texts) != nil ||
				len(texts) != 1 || texts[0] != "hello" || q.Get("to") != "zh-Hans" || q.Get("from") != "" {
				t.Errorf("backup request %v %q %v", q, r.Header.Get("Content-Type"), texts)
			}
			w.Write([]byte(`[{"detectedLanguage":{"language":"en","score":1.0},"translations":[{"text":"备用的","to":"zh-Hans"}]}]`))
		}
	}))
}

// When 线路1 fails the same text goes to the backup, the backup stays first
// for a while, and 线路1 comes back once that time is over.
func TestMicrosoftFallsBackToBackupRoute(t *testing.T) {
	lineOne, backup := false, true
	hits := map[string]int{}
	srv := microsoftRoutes(t, &lineOne, &backup, hits)
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	ctx := context.Background()

	res, err := m.Translate(ctx, "hello", Auto, "简体中文")
	if err != nil || res.Text != "备用的" || res.Route != "备用" || res.Detected != "en" {
		t.Fatalf("first: %+v %v", res, err)
	}
	// 线路1 fixed itself, but the backup is still tried first.
	lineOne = true
	before := hits["/ttranslatev3"]
	res, err = m.Translate(ctx, "hello", Auto, "简体中文")
	if err != nil || res.Route != "备用" || hits["/ttranslatev3"] != before {
		t.Fatalf("second: %+v %v, 线路1 hits %d -> %d", res, err, before, hits["/ttranslatev3"])
	}
	// The backup failing while it goes first still reaches 线路1.
	backup = false
	res, err = m.Translate(ctx, "hello", Auto, "简体中文")
	if err != nil || res.Route != "线路1" || res.Text != "线路一" {
		t.Fatalf("third: %+v %v", res, err)
	}
	// 线路1 answered, so it is first again.
	backup = true
	before = hits["/translatetext"]
	res, err = m.Translate(ctx, "hello", Auto, "简体中文")
	if err != nil || res.Route != "线路1" || hits["/translatetext"] != before {
		t.Fatalf("fourth: %+v %v", res, err)
	}
}

func TestMicrosoftBackupWaitsOutItsTime(t *testing.T) {
	lineOne, backup := false, true
	hits := map[string]int{}
	srv := microsoftRoutes(t, &lineOne, &backup, hits)
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	if res, err := m.Translate(context.Background(), "hello", Auto, "简体中文"); err != nil || res.Route != "备用" {
		t.Fatalf("%+v %v", res, err)
	}
	lineOne = true
	m.offMu.Lock()
	m.lineOneOffUntil = time.Now().Add(-time.Second) // the backoff is over
	m.offMu.Unlock()
	if res, err := m.Translate(context.Background(), "hello", Auto, "简体中文"); err != nil || res.Route != "线路1" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestParseMicrosoftTokenExpired(t *testing.T) {
	_, expired, err := parseMicrosoft([]byte(`{"statusCode":205}`))
	if err == nil || !expired {
		t.Fatalf("expired=%v err=%v", expired, err)
	}
}

func TestBuiltinMapsLanguagesAndCoolsDown(t *testing.T) {
	old := builtinCall
	defer func() { builtinCall = old; builtinUntil = time.Time{} }()
	var gotSrc, gotTgt string
	builtinCall = func(_ context.Context, s, tg, text, _, _, _ string) (dlx.Result, error) {
		gotSrc, gotTgt = s, tg
		return dlx.Result{Code: 200, Data: "你好", SourceLang: "EN"}, nil
	}
	r, err := NewBuiltin().Translate(context.Background(), "hello", "自动检测", "简体中文")
	if err != nil || r.Text != "你好" || r.Detected != "英语" || gotSrc != "auto" || gotTgt != "ZH" {
		t.Fatalf("got %+v %v %s %s", r, err, gotSrc, gotTgt)
	}
	NewBuiltin().Translate(context.Background(), "hi", "自动检测", "英语")
	if gotTgt != "EN-US" {
		t.Fatalf("target %s", gotTgt)
	}
	builtinCall = func(_ context.Context, _, _, _, _, _, _ string) (dlx.Result, error) {
		return dlx.Result{Code: 429, Message: "Too many requests"}, nil
	}
	if _, err := NewBuiltin().Translate(context.Background(), "x", "自动检测", "简体中文"); err == nil {
		t.Fatal("want rate limit error")
	}
	calls := 0
	builtinCall = func(_ context.Context, _, _, _, _, _, _ string) (dlx.Result, error) {
		calls++
		return dlx.Result{Code: 200, Data: "a"}, nil
	}
	if _, err := NewBuiltin().Translate(context.Background(), "x", "自动检测", "简体中文"); err == nil || calls != 0 {
		t.Fatalf("cooldown should block, calls=%d err=%v", calls, err)
	}
}

func TestLanguageTableCoversBothApps(t *testing.T) {
	if len(Languages) != 37 {
		t.Fatalf("want 37 target languages (Mac's 38 minus auto, plus none), got %d", len(Languages))
	}
	for _, l := range Languages {
		if googleCodes[l] == "" || microsoftCodes[l] == "" {
			t.Errorf("%s missing a Google or Microsoft code", l)
		}
	}
	_, err := NewGoogle().Translate(context.Background(), "x", Auto, "火星语")
	if err == nil || !strings.Contains(err.Error(), "火星语") {
		t.Fatalf("unknown target must be an error, got %v", err)
	}
	if _, err := NewBuiltin().Translate(context.Background(), "x", Auto, "斯瓦希里语"); err == nil {
		t.Fatal("built-in engine has no Swahili")
	}
}

func TestAppleUsesTheHelperCall(t *testing.T) {
	a := &Apple{Call: func(_ context.Context, texts []string, s, tg string) ([]string, error) {
		return []string{texts[0] + "|" + s + "|" + tg}, nil
	}}
	r, err := a.Translate(context.Background(), "hi", Auto, "简体中文")
	if err != nil || r.Text != "hi|自动检测|简体中文" {
		t.Fatalf("%v %v", r, err)
	}
	if _, err := (&Apple{}).Translate(context.Background(), "hi", Auto, "英语"); err == nil {
		t.Fatal("no helper must be an error")
	}
}

func TestOpenAICompatTruncatedIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"content":"half"},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()
	o, _ := NewOpenAICompat(srv.URL, "m", "k")
	if _, err := o.Translate(context.Background(), "x", Auto, "English"); err == nil {
		t.Fatal("a length-limited reply must not be reported as a finished translation")
	}
}

func TestBuiltinQueuedRequestRespectsFreshCooldown(t *testing.T) {
	old := builtinCall
	defer func() { builtinCall = old; builtinUntil = time.Time{} }()
	builtinUntil = time.Time{}
	var mu sync.Mutex
	calls := 0
	started := make(chan struct{})
	release := make(chan struct{})
	builtinCall = func(_ context.Context, _, _, _, _, _, _ string) (dlx.Result, error) {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			close(started)
			<-release
			return dlx.Result{Code: 429, Message: "Too many requests"}, nil
		}
		return dlx.Result{Code: 200, Data: "a"}, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = NewBuiltin().Translate(context.Background(), "x", "自动检测", "简体中文")
		}(i)
		if i == 0 {
			<-started // the first request holds the slot; the second queues behind it
			time.Sleep(50 * time.Millisecond)
		}
	}
	close(release)
	wg.Wait()
	if calls != 1 || errs[0] == nil || errs[1] == nil {
		t.Fatalf("queued request must not hit DeepLX during the cooldown: calls=%d errs=%v", calls, errs)
	}
}

// A translation cancelled while the backup works returns context.Canceled,
// whether the backup went first or came after 线路1 failed.
func TestMicrosoftCancelDuringBackupIsCanceled(t *testing.T) {
	for _, backupFirst := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/translator":
				w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
			case "/ttranslatev3":
				w.WriteHeader(http.StatusForbidden)
			case "/translatetext":
				io.Copy(io.Discard, r.Body) // lets the server notice the client hang up
				cancel()                    // a newer translation replaced this one
				<-r.Context().Done()
			}
		}))
		m := NewMicrosoft()
		m.EntryURL = srv.URL + "/translator"
		m.BackupURL = srv.URL + "/translatetext"
		if backupFirst {
			m.lineOneOffUntil = time.Now().Add(time.Minute)
		}
		_, err := m.Translate(ctx, "hello", Auto, "简体中文")
		if !errors.Is(err, context.Canceled) || strings.Contains(fmt.Sprint(err), "两条线路") {
			t.Errorf("backupFirst=%v: err = %v", backupFirst, err)
		}
		srv.Close()
		cancel()
	}
}

// A hung 线路1 does not use up the whole time: the backup still answers
// before the deadline, and the backup goes first afterwards.
func TestMicrosoftHungLineOneLeavesBackupTime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			<-r.Context().Done() // the page never comes
		case "/translatetext":
			w.Write([]byte(`[{"translations":[{"text":"备用的","to":"zh-Hans"}]}]`))
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	res, err := m.Translate(ctx, "hello", Auto, "简体中文")
	if err != nil || res.Route != "备用" {
		t.Fatalf("%+v %v", res, err)
	}
	m.offMu.Lock()
	off := m.lineOneOffUntil
	m.offMu.Unlock()
	if !time.Now().Before(off) {
		t.Fatal("线路1 should be backed off after timing out")
	}
}

// A long text whose chunks together outlast the first route's bound still
// finishes on 线路1 when it fits the caller's deadline: the bound is per chunk.
func TestMicrosoftLongTextKeepsLineOne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm()
			select {
			case <-time.After(600 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			w.Write([]byte(`[{"translations":[{"text":"段","to":"zh-Hans"}]}]`))
		case "/translatetext":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	para := strings.Repeat("word ", 180) // 900 characters: one chunk each
	text := strings.Join([]string{para, para, para, para}, "\n")
	if n := len(splitText(text, webChunkLimit)); n != 4 {
		t.Fatalf("%d chunks", n)
	}
	// 4 × 600ms = 2.4s: past a 2s bound on the whole text, inside 3s.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := m.Translate(ctx, text, "英语", "简体中文")
	if err != nil || res.Route != "线路1" || strings.Count(res.Text, "段") != 4 {
		t.Fatalf("%+v %v", res, err)
	}
}

// When a later piece fails, only that piece and the ones after it move to the
// other route: the pieces already translated are kept, not sent again.
func TestMicrosoftSwitchKeepsDonePieces(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm()
			text := r.PostForm.Get("text")
			mu.Lock()
			hits["1:"+text[:5]]++
			mu.Unlock()
			if strings.HasPrefix(text, "gamma") {
				<-r.Context().Done() // the last piece hangs on 线路1
				return
			}
			fmt.Fprintf(w, `[{"detectedLanguage":{"language":"en"},"translations":[{"text":"%s段","to":"zh-Hans"}]}]`, text[:5])
		case "/translatetext":
			var texts []string
			json.NewDecoder(r.Body).Decode(&texts)
			mu.Lock()
			hits["b:"+texts[0][:5]]++
			mu.Unlock()
			fmt.Fprintf(w, `[{"translations":[{"text":"%s备","to":"zh-Hans"}]}]`, texts[0][:5])
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	para := func(w string) string { return strings.TrimSpace(strings.Repeat(w+" ", 900/(len(w)+1))) }
	text := strings.Join([]string{para("alpha"), para("betaa"), para("gamma")}, "\n")
	if n := len(splitText(text, webChunkLimit)); n != 3 {
		t.Fatalf("%d pieces", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	res, err := m.Translate(ctx, text, Auto, "简体中文")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "alpha段\nbetaa段\ngamma备" || res.Route != "备用" || res.Detected != "en" {
		t.Fatalf("%q %+v", res.Text, res)
	}
	mu.Lock()
	defer mu.Unlock()
	want := map[string]int{"1:alpha": 1, "1:betaa": 1, "1:gamma": 1, "b:gamma": 1}
	if fmt.Sprint(hits) != fmt.Sprint(want) {
		t.Fatalf("requests %v, want %v", hits, want)
	}
}

// Every piece gets both routes: after the first piece moved to the backup, a
// second piece the backup fails on goes back to 线路1, which works again.
func TestMicrosoftEveryPieceGetsBothRoutes(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm()
			text := r.PostForm.Get("text")
			mu.Lock()
			hits["1:"+text[:5]]++
			mu.Unlock()
			if strings.HasPrefix(text, "alpha") { // a passing failure on 线路1
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			fmt.Fprintf(w, `[{"translations":[{"text":"%s段","to":"zh-Hans"}]}]`, text[:5])
		case "/translatetext":
			var texts []string
			json.NewDecoder(r.Body).Decode(&texts)
			mu.Lock()
			hits["b:"+texts[0][:5]]++
			mu.Unlock()
			if strings.HasPrefix(texts[0], "betaa") {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprintf(w, `[{"translations":[{"text":"%s备","to":"zh-Hans"}]}]`, texts[0][:5])
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	para := func(w string) string { return strings.TrimSpace(strings.Repeat(w+" ", 900/(len(w)+1))) }
	text := para("alpha") + "\n" + para("betaa")
	res, err := m.Translate(context.Background(), text, "英语", "简体中文")
	if err != nil || res.Text != "alpha备\nbetaa段" || res.Route != "线路1" {
		t.Fatalf("%q %+v %v", res.Text, res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := map[string]int{"1:alpha": 1, "b:alpha": 1, "b:betaa": 1, "1:betaa": 1}
	if fmt.Sprint(hits) != fmt.Sprint(want) {
		t.Fatalf("requests %v, want %v", hits, want)
	}
	// 线路1 answered last, so it is not held back.
	if time.Now().Before(m.lineOneOffUntil) {
		t.Fatal("线路1 should not be backed off")
	}
}

// A 线路1 that answers, but slowly, is passed by the backup (#81): the backup
// is asked once 线路1 has had HedgeAfter, its answer is used, the slow
// request is dropped without fetching a page again, and the next translation
// asks the backup first.
func TestMicrosoftSlowLineOneIsPassedByBackup(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm() // lets the server notice the client hang up
			select {
			case <-time.After(3 * time.Second):
				w.Write([]byte(`[{"translations":[{"text":"线路一","to":"zh-Hans"}]}]`))
			case <-r.Context().Done():
			}
		case "/translatetext":
			w.Write([]byte(`[{"detectedLanguage":{"language":"en"},"translations":[{"text":"备用的","to":"zh-Hans"}]}]`))
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	m.HedgeAfter = 50 * time.Millisecond
	start := time.Now()
	res, err := m.Translate(context.Background(), "hello", Auto, "简体中文")
	if err != nil || res.Text != "备用的" || res.Route != "备用" || res.Detected != "en" {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v: the backup should not wait for 线路1", d)
	}
	if !strings.Contains(res.Note, "线路1 50ms 未回") {
		t.Fatalf("note %q", res.Note)
	}
	m.offMu.Lock()
	off := m.lineOneOffUntil
	m.offMu.Unlock()
	if !time.Now().Before(off) {
		t.Fatal("线路1 lost after going first, so it should be backed off")
	}
	time.Sleep(100 * time.Millisecond) // let the dropped request finish
	mu.Lock()
	before := hits["/ttranslatev3"]
	pages := hits["/translator"]
	mu.Unlock()
	if pages != 1 {
		t.Fatalf("the dropped 线路1 request fetched the page again: %d pages", pages)
	}
	res, err = m.Translate(context.Background(), "hello", Auto, "简体中文")
	mu.Lock()
	after := hits["/ttranslatev3"]
	mu.Unlock()
	if err != nil || res.Route != "备用" || res.Note != "" || after != before {
		t.Fatalf("second: %+v %v, 线路1 hits %d -> %d", res, err, before, after)
	}
}

// Pieces sent at once that all have their token refused fetch the page once
// between them, not once each while holding the lock the others wait on.
func TestMicrosoftConcurrentRefusalsFetchPageOnce(t *testing.T) {
	var mu sync.Mutex
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			mu.Lock()
			pages++
			n := pages
			mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			fmt.Fprintf(w, `IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T%d",3600000];`, n)
		case "/ttranslatev3":
			r.ParseForm()
			if r.PostForm.Get("token") == "T1" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Write([]byte(`[{"translations":[{"text":"你好","to":"zh-Hans"}]}]`))
		case "/translatetext":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	if err := m.refresh(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var res Result
			res, errs[i] = m.Translate(context.Background(), "hello", "英语", "简体中文")
			if errs[i] == nil && res.Route != "线路1" {
				errs[i] = fmt.Errorf("route %q", res.Route)
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if pages != 2 {
		t.Fatalf("%d pages, want the first and one more", pages)
	}
}

// A server may echo the text sent to it in an error, and engines put what a
// server answered into their errors; LogReason keeps all of it out of the
// log and leaves Tolk's own words, the HTTP status and the kind of failure.
func TestLogReasonKeepsServerTextOut(t *testing.T) {
	const secret = "机密原文 secret-text"
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			w.WriteHeader(http.StatusForbidden)
		case "/translatetext":
			fmt.Fprintf(w, `{"error":{"message":"bad input: %s"}}`, secret)
		default: // an AI service answering with the request in its body
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, `{"error":"cannot translate %s"}`, secret)
		}
	}))
	defer echo.Close()

	o, _ := NewOpenAICompat(echo.URL, "m", "k")
	_, err := o.Translate(context.Background(), secret, Auto, "英语")
	if err == nil || !strings.Contains(err.Error(), "secret-text") {
		t.Fatalf("the test needs an error that holds the text: %v", err)
	}
	if got := LogReason(err); got != "AI翻译失败（HTTP 500）" {
		t.Errorf("openai: %q", got)
	}

	m := NewMicrosoft()
	m.EntryURL = echo.URL + "/translator"
	m.BackupURL = echo.URL + "/translatetext"
	_, err = m.Translate(context.Background(), secret, "英语", "简体中文")
	if err == nil || !strings.Contains(err.Error(), "secret-text") {
		t.Fatalf("the test needs an error that holds the text: %v", err)
	}
	got := LogReason(err)
	if strings.Contains(got, "secret") || !strings.Contains(got, "线路1：微软翻译拒绝了这次请求（HTTP 403）") ||
		!strings.Contains(got, "备用：微软翻译返回错误") {
		t.Errorf("microsoft: %q", got)
	}

	// A request that never reached a server: the error holds the URL, and
	// Google's URL holds the text.
	g := NewGoogle()
	g.PrimaryURL = "http://127.0.0.1:1/single"
	g.FallbackURL = "http://127.0.0.1:1/t"
	_, err = g.Translate(context.Background(), secret, Auto, "简体中文")
	if err == nil || !strings.Contains(err.Error(), "secret-text") {
		t.Fatalf("the test needs an error that holds the text: %v", err)
	}
	if got := LogReason(err); strings.Contains(got, "secret") || !strings.Contains(got, "网络错误") {
		t.Errorf("google: %q", got)
	}

	if got := LogReason(fmt.Errorf("x: %w", context.DeadlineExceeded)); got != "超时" {
		t.Errorf("timeout: %q", got)
	}
}

// When 线路1 fails with a message that echoes the text and the backup
// answers, the note for the log still holds no text.
func TestMicrosoftNoteKeepsServerTextOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			w.Write([]byte(`{"error":{"message":"bad input: secret-text"}}`))
		case "/translatetext":
			w.Write([]byte(`[{"translations":[{"text":"备用的","to":"zh-Hans"}]}]`))
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	res, err := m.Translate(context.Background(), "secret-text", "英语", "简体中文")
	if err != nil || res.Route != "备用" || res.Note != "线路1失败：微软翻译返回错误" {
		t.Fatalf("%+v %v", res, err)
	}
}
