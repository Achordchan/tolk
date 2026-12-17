// Package engine holds the translation engines ported from dazuo-win.
// Language names are the Chinese labels the legacy config uses.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Auto is the "detect the source language" label.
const Auto = "自动检测"

// Result is a finished translation.
type Result struct {
	Text     string `json:"text"`
	Detected string `json:"detected"` // engine language code, may be empty
	// Route names the endpoint an engine with several of them answered from
	// (微软翻译: "线路1" or "备用"); empty for the others.
	Route string `json:"route"`
	// Note says, for the log only, why a route other than the usual one
	// answered (微软翻译: the one tried first failed or was slow). It never
	// holds the text or the translation.
	Note string `json:"-"`
}

// Engine translates text between two named languages.
type Engine interface {
	Translate(ctx context.Context, text, source, target string) (Result, error)
}

// ErrEmpty is returned when there is nothing to translate.
var ErrEmpty = errors.New("没有要翻译的文本")

func defaultClient() *http.Client { return &http.Client{Timeout: 20 * time.Second} }

// A translation is a few small requests minutes apart; the TLS handshake costs
// more than the request itself, so keep idle connections around longer than
// Go's 90 seconds.
func init() {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.IdleConnTimeout = 10 * time.Minute
	}
}

// Warmer is an engine that can open its connection (and fetch any token)
// ahead of the first translation.
type Warmer interface {
	Warm(ctx context.Context) error
}

// warmHost opens a pooled connection to the host of url; the response does not matter.
func warmHost(ctx context.Context, c *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// httpError is a service answering with an HTTP error status. Its text may
// hold what the service said; logText is Tolk's own words and the status.
type httpError struct{ msg, logText string }

func (e *httpError) Error() string { return e.msg }

// logPrefixes are how the errors of the engines, and of the settings a
// translation reads, begin: Tolk's own words. LogReason logs one of them and
// never what follows it. Longer ones come first where one starts another.
var logPrefixes = []string{
	"Apple 本地翻译需要 macOS 15.1 或更高版本的原生助手",
	"Apple 本地翻译没有返回译文",
	"上游暂时限制访问",
	"内置引擎请求失败",
	"内置引擎翻译失败",
	"内置引擎没有返回译文",
	"请在设置 → 翻译服务中安装 Achord 翻译插件",
	"未设置DeepL API密钥",
	"无法连接到 DeepL 服务",
	"DeepL翻译失败",
	"DeepL未返回翻译结果",
	"没有要翻译的文本",
	"Google 翻译失败（需要能访问海外网站的网络）",
	"Google 返回了无法识别的结果",
	"Google 返回了空结果",
	"无法连接到微软翻译备用线路",
	"无法连接到微软翻译",
	"微软翻译页面结构已变化",
	"微软翻译访问令牌解析失败",
	"微软翻译未返回结果",
	"微软翻译未返回翻译结果",
	"微软翻译请求失败",
	"微软翻译返回了无法识别的结果",
	"微软翻译返回错误",
	"未设置模型URL",
	"未设置模型名称",
	"未设置API密钥",
	"无法连接到 AI 翻译服务",
	"AI翻译失败",
	"AI未返回翻译结果",
	"译文过长被截断",
	"无法读取翻译服务配置",
}

// msStatusRe is 微软翻译's "statusCode" in a reply, which is only a number.
var msStatusRe = regexp.MustCompile(`^微软翻译返回状态 -?\d+$`)

func logPrefix(msg string) string {
	if msStatusRe.MatchString(msg) {
		return msg
	}
	for _, p := range logPrefixes {
		if strings.HasPrefix(msg, p) {
			return p
		}
	}
	return ""
}

// LogReason says why a translation failed in words safe to write to the log,
// which goes out with feedback reports. Engines put what a server or the
// native helper answered into their errors (an AI service's response body,
// DeepL's message, a request URL holding the text), and that may echo the
// text sent, so no error text is logged unless Tolk wrote it: the kind of
// failure, an HTTP status the engine read off the response, and the start of
// an error from logPrefixes. Anything else is "未识别的错误".
func LogReason(err error) string {
	var routes *routesError
	var unsup *UnsupportedError
	var status *httpError
	var netErr net.Error
	prefix := ""
	if err != nil {
		prefix = logPrefix(err.Error())
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "超时"
	case errors.Is(err, context.Canceled):
		return "已取消"
	case errors.As(err, &routes):
		reason := func(err error, timeout bool) string {
			if timeout {
				return "超时"
			}
			return LogReason(err)
		}
		return fmt.Sprintf("两条线路都不可用（线路1：%s；备用：%s）", reason(routes.main, routes.mainTimeout),
			reason(routes.backup, routes.backupTimeout))
	case errors.As(err, &unsup):
		return "不支持所选语言" // the name in it is whatever the caller passed
	case errors.As(err, &status):
		if prefix != "" && error(status) != err { // wrapped, as Google does
			return prefix + "（" + status.logText + "）"
		}
		return status.logText
	case errors.As(err, &netErr):
		if prefix != "" {
			return prefix + "（网络错误）"
		}
		return "网络错误"
	case prefix != "":
		return prefix
	}
	return "未识别的错误"
}

// LogLanguage is a language label as the log may show it: one from the
// language table, 自动检测, or 中文, the old label the 内置引擎 still takes
// (builtinSource, builtinTarget). Anything else a caller passed, which could
// be any text, shows as "其他语言".
func LogLanguage(label string) string {
	if label == Auto || label == "中文" || slices.Contains(Languages, label) {
		return label
	}
	return "其他语言"
}
