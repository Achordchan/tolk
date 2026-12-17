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

var httpStatusRe = regexp.MustCompile(`HTTP (\d{3})`)

// LogReason says why a translation failed in words safe to write to the log,
// which goes out with feedback reports. Engines put what a server answered
// into their errors (an AI service's response body, DeepL's message, a
// request URL holding the text), and a server may echo the text sent to it,
// so the error itself is never logged: only what Tolk wrote before the first
// colon, which the engines here never fill from a reply, the HTTP status, and
// the kind of failure.
func LogReason(err error) string {
	var routes *routesError
	var unsup *UnsupportedError
	var netErr net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "超时"
	case errors.Is(err, context.Canceled):
		return "已取消"
	case errors.As(err, &routes):
		return fmt.Sprintf("两条线路都不可用（线路1：%s；备用：%s）", LogReason(routes.main), LogReason(routes.backup))
	case errors.As(err, &unsup):
		return unsup.Error() // names only languages from the table
	}
	msg := err.Error()
	head := msg
	if i := strings.IndexAny(head, ":："); i >= 0 {
		head = strings.TrimSpace(head[:i])
	}
	var tags []string
	if m := httpStatusRe.FindStringSubmatch(msg); m != nil && !strings.Contains(head, m[0]) {
		tags = append(tags, m[0])
	}
	if errors.As(err, &netErr) {
		tags = append(tags, "网络错误")
	}
	if len(tags) > 0 {
		head += "（" + strings.Join(tags, "，") + "）"
	}
	return head
}
