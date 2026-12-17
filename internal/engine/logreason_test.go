package engine

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An error Tolk did not write, such as one the native helper passed through
// for Apple's translator, is not logged at all, colon or not.
func TestLogReasonDeniesUnknownErrors(t *testing.T) {
	a := &Apple{Call: func(context.Context, []string, string, string) ([]string, error) {
		return nil, errors.New("could not translate 机密原文 secret-text")
	}}
	_, err := a.Translate(context.Background(), "机密原文 secret-text", Auto, "英语")
	if got := LogReason(err); got != "未识别的错误" {
		t.Fatalf("%q", got)
	}
	if got := LogReason(errors.New("x：secret-text")); got != "未识别的错误" {
		t.Fatalf("%q", got)
	}
}

// A status in what a server said is not taken for the status it answered.
func TestLogReasonTakesStatusOnlyFromTheResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			w.Write([]byte(`{"error":{"message":"HTTP 503 Service Unavailable in the log you sent"}}`))
		case "/translatetext":
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	_, err := m.Translate(context.Background(), "HTTP 503 Service Unavailable", "英语", "简体中文")
	want := "两条线路都不可用（线路1：微软翻译返回错误；备用：微软翻译备用线路暂时限制了当前网络的访问（HTTP 429），请稍后再试）"
	if got := LogReason(err); got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
	if got := LogReason(fmt.Errorf("Google 翻译失败（需要能访问海外网站的网络）: %w", &httpError{"HTTP 503", "HTTP 503"})); got != "Google 翻译失败（需要能访问海外网站的网络）（HTTP 503）" {
		t.Fatalf("google: %q", got)
	}
}

// Every error the engines write themselves has a prefix in logPrefixes, so a
// new one reaches the log as more than "未识别的错误". Errors built from a
// format that starts with a value are told apart by type instead.
func TestEveryEngineErrorHasALogPrefix(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || !(pkg.Name == "errors" && sel.Sel.Name == "New" || pkg.Name == "fmt" && sel.Sel.Name == "Errorf") {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			if strings.HasPrefix(s, "%") { // typed: routesError, UnsupportedError, httpError
				return true
			}
			checked++
			if logPrefix(strings.ReplaceAll(s, "%d", "1")) == "" {
				t.Errorf("%s: %q has no prefix in logPrefixes", fset.Position(lit.Pos()), s)
			}
			return true
		})
	}
	if checked < 20 {
		t.Fatalf("only %d errors found", checked)
	}
}

// A language name a caller passed is not logged unless it is in the table.
func TestLogLanguageAndUnsupported(t *testing.T) {
	odd := "机密\nsecret"
	if LogLanguage(Auto) != Auto || LogLanguage("简体中文") != "简体中文" || LogLanguage("中文") != "中文" ||
		LogLanguage(odd) != "其他语言" {
		t.Fatal(LogLanguage(odd))
	}
	_, err := NewMicrosoft().Translate(context.Background(), "x", odd, "简体中文")
	if got := LogReason(err); got != "不支持所选语言" {
		t.Fatalf("%q", got)
	}
}

// 线路1 running out of its time while the backup is refused is logged as a
// timeout, not as the connection failure its error reads as.
func TestLogReasonKeepsLineOneTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translator":
			w.Write([]byte(`IG:"I" data-iid="D" params_AbusePreventionHelper = [5,"T",3600000];`))
		case "/ttranslatev3":
			r.ParseForm()
			<-r.Context().Done()
		case "/translatetext":
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()
	m := NewMicrosoft()
	m.EntryURL = srv.URL + "/translator"
	m.BackupURL = srv.URL + "/translatetext"
	m.HedgeAfter = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err := m.Translate(ctx, "hello", "英语", "简体中文")
	want := "两条线路都不可用（线路1：超时；备用：微软翻译备用线路暂时限制了当前网络的访问（HTTP 429），请稍后再试）"
	if got := LogReason(err); got != want {
		t.Fatalf("%q\nwant %q (err %v)", got, want, err)
	}
}
