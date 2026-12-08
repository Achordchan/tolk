package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
)

// miniDiag is what the system says about the Mini bubble's window once it
// is shown, logged so that a report of a bubble nobody saw (#69) tells where
// it went: off every display, under another window, hidden by the
// compositor, or behind a full-screen app. Only Windows collects it.
type miniDiag struct {
	X, Y, W, H int // the window, in screen pixels
	DPI        int
	Visible    bool
	Topmost    bool
	Cloaked    bool // the compositor keeps it out of sight
	OffScreen  bool // on no display
	// Cover is what shows at the window's centre when it is not the bubble
	// itself: the program's file name and the window's class.
	Cover string
	// Foreground is the program the user is in, and FullScreen whether its
	// window covers the whole display.
	Foreground string
	FullScreen bool
}

func yesNo(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

func (d miniDiag) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "位置 (%d,%d) %dx%d 像素，DPI %d，可见 %s，置顶 %s，被系统隐藏 %s",
		d.X, d.Y, d.W, d.H, d.DPI, yesNo(d.Visible), yesNo(d.Topmost), yesNo(d.Cloaked))
	if d.OffScreen {
		b.WriteString("，不在任何屏幕上")
	}
	if d.Cover == "" {
		b.WriteString("，中心是 Mini 自己")
	} else {
		b.WriteString("，中心被 " + d.Cover + " 挡住")
	}
	if d.Foreground != "" {
		b.WriteString("，前台 " + d.Foreground)
		if d.FullScreen {
			b.WriteString("（全屏）")
		}
	}
	return b.String()
}

// displaysSummary lists the displays as mygo sees them, in its screen
// coordinates, with their scale.
func displaysSummary(ds []mygo.Display) string {
	parts := make([]string, 0, len(ds))
	for _, d := range ds {
		s := fmt.Sprintf("(%d,%d) %dx%d %.0f%%", d.Bounds.X, d.Bounds.Y, d.Bounds.Width, d.Bounds.Height, d.ScaleFactor*100)
		if d.Primary {
			s += " 主"
		}
		parts = append(parts, s)
	}
	return fmt.Sprintf("%d 个：%s", len(ds), strings.Join(parts, "；"))
}
