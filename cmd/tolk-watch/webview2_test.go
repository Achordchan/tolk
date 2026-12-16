package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebView2Missing(t *testing.T) {
	// The headline #74 reported, as mygo words it.
	if !webView2Missing("panic: mygo: cannot create window: mygo: the Microsoft Edge WebView2 Runtime is not installed; get it from https://go.microsoft.com/fwlink/p/?LinkId=2124703") {
		t.Fatal("mygo's missing-runtime panic not recognised")
	}
	for _, h := range []string{"", "panic: mygo: cannot create window: access denied", "fatal error: out of memory"} {
		if webView2Missing(h) {
			t.Fatalf("%q taken for a missing runtime", h)
		}
	}
}

func TestMicrosoftOnly(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://go.microsoft.com/fwlink/p/?LinkId=2124703":                                     true,
		"https://msedge.sf.dl.delivery.mp.microsoft.com/filestreamingservice/files/x/Setup.exe": true,
		"https://microsoft.com/x":                         true,
		"http://msedge.sf.dl.delivery.mp.microsoft.com/x": false, // not HTTPS
		"https://evilmicrosoft.com/x":                     false,
		"https://microsoft.com.example.cn/x":              false,
		"https://example.com/microsoft.com":               false,
	} {
		u, _ := url.Parse(raw)
		err := microsoftOnly(&http.Request{URL: u}, []*http.Request{{}})
		if (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
	u, _ := url.Parse("https://go.microsoft.com/x")
	if microsoftOnly(&http.Request{URL: u}, make([]*http.Request, 10)) == nil {
		t.Error("endless redirects allowed")
	}
}

func TestFetchBootstrapper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("MZ setup"))
		case "/big":
			w.Write([]byte(strings.Repeat("x", maxBootstrapperBytes+1)))
		case "/empty":
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "ok.exe")
	if err := fetchBootstrapper(context.Background(), srv.Client(), srv.URL+"/ok", dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "MZ setup" {
		t.Fatalf("%q", b)
	}
	// A file already there is never overwritten.
	if fetchBootstrapper(context.Background(), srv.Client(), srv.URL+"/ok", dest) == nil {
		t.Fatal("overwrote an existing file")
	}
	for _, path := range []string{"/big", "/empty", "/missing"} {
		dest := filepath.Join(dir, strings.Trim(path, "/")+".exe")
		if err := fetchBootstrapper(context.Background(), srv.Client(), srv.URL+path, dest); err == nil {
			t.Errorf("%s accepted", path)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Errorf("%s left %s behind", path, dest)
		}
	}
}

// The real link still leads to Microsoft's bootstrapper through HTTPS
// Microsoft hosts only. Network: run with TOLK_WEBVIEW2_LIVE=1.
func TestWebView2LinkLive(t *testing.T) {
	if os.Getenv("TOLK_WEBVIEW2_LIVE") == "" {
		t.Skip("set TOLK_WEBVIEW2_LIVE=1")
	}
	dest := filepath.Join(t.TempDir(), "MicrosoftEdgeWebview2Setup.exe")
	if err := fetchBootstrapper(context.Background(), &http.Client{CheckRedirect: microsoftOnly}, webView2URL, dest); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dest)
	if len(b) < 1<<20 || string(b[:2]) != "MZ" {
		t.Fatalf("not an executable: %d bytes", len(b))
	}
	if err := verifyDownloaded(dest); err != nil {
		t.Fatal(err)
	}
}

// The installer checks the bootstrapper with the same script as the launcher.
func TestInstallerVerifiesTheSameWay(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "installer", "setup.iss"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `#define VerifyScript "`+encodedVerifyScript()+`"`) {
		t.Fatal("setup.iss VerifyScript differs from verifyScript")
	}
}

// The file checked is always the one passed, whatever the parent had set.
func TestVerifyEnv(t *testing.T) {
	env := verifyEnv([]string{"PATH=x", "TOLK_VERIFY_FILE=C:\\Windows\\notepad.exe", "tolk_verify_file=y", "PSModulePath=z", "OTHER=1"}, `C:\tmp\setup.exe`)
	want := []string{"PATH=x", "OTHER=1", `TOLK_VERIFY_FILE=C:\tmp\setup.exe`}
	if strings.Join(env, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", env)
	}
}
