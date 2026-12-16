package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode/utf16"
)

// webView2URL is Microsoft's fixed link to the WebView2 Evergreen Bootstrapper,
// the one mygo names when the runtime is missing (#74). The installer uses it too.
const webView2URL = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

// webView2Tried marks a launch that follows an install of WebView2, so a
// runtime still missing is not offered again in a loop.
const webView2Tried = "TOLK_WEBVIEW2_TRIED"

// webView2Missing reports whether the core failed because this Windows has no
// WebView2 runtime. That is the machine, not a Tolk crash, and no update of
// Tolk can reach a copy that cannot open a window.
func webView2Missing(headline string) bool {
	return strings.Contains(headline, "WebView2 Runtime is not installed")
}

// maxBootstrapperBytes bounds the download; the bootstrapper is about 2 MB.
const maxBootstrapperBytes = 32 << 20

// microsoftOnly keeps the bootstrapper download on HTTPS Microsoft hosts
// across redirects, so what gets run comes from Microsoft.
func microsoftOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("重定向次数太多")
	}
	if !microsoftHost(req.URL) {
		return fmt.Errorf("下载地址被转到了 %s，不是微软的 HTTPS 地址", req.URL.Redacted())
	}
	return nil
}

func microsoftHost(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return u.Scheme == "https" && (h == "microsoft.com" || strings.HasSuffix(h, ".microsoft.com"))
}

// fetchBootstrapper saves what u serves as dest, a file that must not exist yet.
func fetchBootstrapper(ctx context.Context, client *http.Client, u, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBootstrapperBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxBootstrapperBytes {
		err = errors.New("下载的文件太大，不像 WebView2 安装程序")
	}
	if err == nil && n == 0 {
		err = errors.New("下载的文件是空的")
	}
	if err != nil {
		os.Remove(dest)
	}
	return err
}

// verifyScript passes when the file in TOLK_VERIFY_FILE has a valid
// Authenticode signature by Microsoft: what came over HTTPS is still checked
// before it runs, in case a proxy replaced it. The installer runs the same
// script (TestInstallerVerifiesTheSameWay); the path goes in the environment,
// never into the script. The module is loaded from this PowerShell's own
// folder: a PSModulePath left by PowerShell 7 would otherwise load 7's copy,
// which Windows PowerShell cannot.
const verifyScript = "Import-Module (Join-Path $PSHOME 'Modules\\Microsoft.PowerShell.Security\\Microsoft.PowerShell.Security.psd1')\n" +
	"$s = Get-AuthenticodeSignature -LiteralPath $env:TOLK_VERIFY_FILE\n" +
	"if ($s.Status -eq 'Valid' -and $s.SignerCertificate.Subject -match '(^|, )O=Microsoft Corporation(,|$)') { exit 0 }\n" +
	"Write-Output \"$($s.Status) $($s.SignerCertificate.Subject)\"\n" +
	"exit 1"

// encodedVerifyScript is verifyScript for powershell -EncodedCommand (base64
// of UTF-16LE), which leaves no quoting to the command line.
func encodedVerifyScript() string {
	u := utf16.Encode([]rune(verifyScript))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// verifyEnv is the environment for verifyScript: the inherited one without a
// TOLK_VERIFY_FILE of its own (the file checked must be the one about to run)
// or a PSModulePath (Windows PowerShell builds its own; PowerShell 7's breaks
// it), and path last.
func verifyEnv(environ []string, path string) []string {
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if k != "TOLK_VERIFY_FILE" && k != "PSMODULEPATH" {
			env = append(env, kv)
		}
	}
	return append(env, "TOLK_VERIFY_FILE="+path)
}
