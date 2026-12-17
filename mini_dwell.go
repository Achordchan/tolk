package main

import (
	"fmt"
	"time"
	"unicode"
)

// The Mini bubble's 停留时间 (Prefs.MiniDwell), in seconds: miniDwellAuto
// follows the length of the translation, miniDwellNever leaves the bubble up
// until something else closes it (an outside click, Esc, a new copy).
const (
	miniDwellAuto  = 0
	miniDwellNever = -1
	// A fixed time leaves at least a moment to read, and at most two minutes.
	miniDwellMinSec = 3
	miniDwellMaxSec = 120
)

// validMiniDwell is whether sec can be stored as Prefs.MiniDwell.
func validMiniDwell(sec int) bool {
	return sec == miniDwellAuto || sec == miniDwellNever || (sec >= miniDwellMinSec && sec <= miniDwellMaxSec)
}

// The automatic dwell: never shorter than the 8 seconds the bubble always
// had, and capped so a long text does not pin it for minutes.
const (
	miniAutoMin  = 8 * time.Second
	miniAutoMax  = 30 * time.Second
	miniAutoBase = 4 * time.Second
	// miniReadRate is characters per second. A CJK character counts as one,
	// any other letter as a third: roughly a word in a third of a second.
	miniReadRate = 6
)

// miniDwellFor is how long the bubble showing text stays up after it
// appears, for the setting sec; ok is false when it should not close by itself.
func miniDwellFor(text string, sec int) (d time.Duration, ok bool) {
	switch {
	case sec == miniDwellNever:
		return 0, false
	case sec > 0:
		return time.Duration(sec) * time.Second, true
	}
	var cjk, other int
	for _, r := range text {
		switch {
		case unicode.IsSpace(r):
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
			cjk++
		default:
			other++
		}
	}
	weight := float64(cjk) + float64(other)/3
	d = miniAutoBase + time.Duration(weight/miniReadRate*float64(time.Second))
	return min(max(d, miniAutoMin), miniAutoMax), true
}

// miniDwellLabel names a setting for the log and the feedback report.
func miniDwellLabel(sec int) string {
	switch sec {
	case miniDwellAuto:
		return "按译文长度"
	case miniDwellNever:
		return "不自动关闭"
	}
	return fmt.Sprintf("%d 秒", sec)
}

// miniLeaveGrace is the least time left once the pointer leaves the bubble:
// whoever moved off it after reading for a while still gets a moment.
const miniLeaveGrace = 3 * time.Second

// miniClock decides when the bubble closes by itself. The page cannot tell:
// on macOS the bubble is shown without taking focus, and a web view in a
// window that is not the key window receives no mouse enter, leave or move
// events (#80). So the cursor is compared with the window from Go instead.
type miniClock struct {
	armed    bool // a deadline runs
	deadline time.Time
	inside   bool // the pointer was over the bubble at the last tick
	// queued is a countdown set for a result the page has not shown yet.
	queued    bool
	queuedFor time.Duration
}

// start runs the countdown of d from now, for a result or an error shown.
func (c *miniClock) start(now time.Time, d time.Duration) {
	c.armed, c.deadline = true, now.Add(d)
}

// queue sets the countdown d for a result, to run from begin: the time to
// read starts once the page shows it, not while its web view still loads.
func (c *miniClock) queue(d time.Duration) { c.queued, c.queuedFor = true, d }

// begin runs the queued countdown from now. Once only: a second begin (the
// page reporting ready again) leaves a running countdown alone.
func (c *miniClock) begin(now time.Time) {
	if c.queued {
		c.queued = false
		c.start(now, c.queuedFor)
	}
}

// stop drops the countdown and any queued one.
func (c *miniClock) stop() { c.armed, c.queued = false, false }

// tick reports whether the bubble should close now, given whether the
// pointer is over it. While it is, the bubble stays; once it leaves, at
// least miniLeaveGrace is left.
func (c *miniClock) tick(now time.Time, inside bool) bool {
	was := c.inside
	c.inside = inside
	if !c.armed || inside {
		return false
	}
	if was {
		if left := now.Add(miniLeaveGrace); left.After(c.deadline) {
			c.deadline = left
		}
		return false
	}
	return !now.Before(c.deadline)
}
