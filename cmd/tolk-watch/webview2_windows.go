package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"
)

// webView2Installed is Microsoft's documented check: a version other than
// 0.0.0.0 under either key. A machine-wide install is in the 32-bit view.
func webView2Installed() bool {
	const key = `SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, at := range []struct {
		root   registry.Key
		access uint32
	}{
		{registry.LOCAL_MACHINE, registry.QUERY_VALUE | registry.WOW64_32KEY},
		{registry.CURRENT_USER, registry.QUERY_VALUE},
	} {
		k, err := registry.OpenKey(at.root, key, at.access)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("pv")
		k.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return true
		}
	}
	return false
}

// offerWebView2 asks to install WebView2 and does it. It reports whether the
// runtime is there now, so Tolk can be started again. tried means this launch
// already follows an install: then only the manual way is left.
func offerWebView2(tried bool) bool {
	if tried {
		messageBox("Tolk 还是打不开：系统里仍然找不到 Microsoft Edge WebView2 运行时。\n\n"+manualWebView2, mbIconError)
		openLink(webView2URL)
		return false
	}
	if messageBox("Tolk 的窗口要用到 Microsoft Edge WebView2 运行时，这台电脑上还没有装，所以打不开。\n\n"+
		"现在自动从微软下载安装吗？需要联网，可能要几分钟。", mbIconWarning|mbYesNo) != idYes {
		return false
	}
	err := installWebView2()
	if err == nil && !webView2Installed() {
		err = errors.New("安装程序结束了，但系统里还是没有 WebView2")
	}
	if err == nil {
		return true
	}
	messageBox(fmt.Sprintf("WebView2 没有装成：%v\n\n%s", err, manualWebView2), mbIconError)
	openLink(webView2URL)
	return false
}

// installWebView2 downloads Microsoft's bootstrapper and runs it. Run without
// switches it shows its own progress window, as when the user opens it; this
// launcher is not elevated, so it installs for the current user.
func installWebView2() error {
	dir, err := os.MkdirTemp("", "tolk-webview2-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	setup := filepath.Join(dir, "MicrosoftEdgeWebview2Setup.exe")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	client := &http.Client{CheckRedirect: microsoftOnly}
	if err := fetchBootstrapper(ctx, client, webView2URL, setup); err != nil {
		return fmt.Errorf("下载安装程序失败：%w", err)
	}
	if err := signedByMicrosoft(setup); err != nil {
		return err
	}
	if err := exec.Command(setup).Run(); err != nil {
		return fmt.Errorf("安装程序出错：%w", err)
	}
	return nil
}

// manualWebView2 is the way left when the automatic install did not work. The
// address is in the text too, for a Windows where the browser does not open.
const manualWebView2 = "点「确定」会打开微软的下载地址，请手动下载安装，然后再打开 Tolk：\n" + webView2URL

// verifyScript passes when the file in TOLK_VERIFY_FILE has a valid
// Authenticode signature by Microsoft: what came over HTTPS is still checked
// before it runs, in case a proxy replaced it.
const verifyScript = `$s = Get-AuthenticodeSignature -LiteralPath $env:TOLK_VERIFY_FILE
if ($s.Status -eq 'Valid' -and $s.SignerCertificate.Subject -match '(^|, )O=Microsoft Corporation(,|$)') { exit 0 }
Write-Output "$($s.Status) $($s.SignerCertificate.Subject)"
exit 1`

// signedByMicrosoft checks path with the system's PowerShell, without a
// console window popping up from this windowsgui launcher.
func signedByMicrosoft(path string) error {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", verifyScript)
	cmd.Env = append(os.Environ(), "TOLK_VERIFY_FILE="+path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("下载的安装程序没有通过微软签名校验，没有运行它（%s）", strings.TrimSpace(string(out)))
	}
	return nil
}

const createNoWindow = 0x08000000

// verifyDownloaded is the signature check where there is one (Windows).
func verifyDownloaded(path string) error { return signedByMicrosoft(path) }

// relaunchFailed says WebView2 is in but Tolk did not start again.
func relaunchFailed(err error) {
	messageBox(fmt.Sprintf("WebView2 已经装好，但 Tolk 没能自动重新打开：%v\n\n请手动打开 Tolk。", err), mbIconError)
}

// openLink opens u in the default browser.
func openLink(u string) {
	_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Start()
}
