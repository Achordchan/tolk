package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestMiniDiagString(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    miniDiag
		want string
	}{
		{"shown", miniDiag{X: 414, Y: 318, W: 376, H: 96, DPI: 96, Visible: true, Topmost: true, Foreground: "notepad.exe [Notepad]"},
			"位置 (414,318) 376x96 像素，DPI 96，可见 是，置顶 是，被系统隐藏 否，中心是 Mini 自己，前台 notepad.exe [Notepad]"},
		{"lost", miniDiag{X: -3000, Y: 10, W: 300, H: 96, DPI: 144, Visible: true, Cloaked: true, OffScreen: true, Cover: "（没有窗口）", Foreground: "game.exe [UnityWndClass]", FullScreen: true},
			"位置 (-3000,10) 300x96 像素，DPI 144，可见 是，置顶 否，被系统隐藏 是，不在任何屏幕上，中心被 （没有窗口） 挡住，前台 game.exe [UnityWndClass]（全屏）"},
	} {
		if got := tc.d.String(); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

func TestDisplaysSummary(t *testing.T) {
	got := displaysSummary([]mygo.Display{
		{Bounds: mygo.Rectangle{Width: 1707, Height: 1067}, ScaleFactor: 1.5, Primary: true},
		{Bounds: mygo.Rectangle{X: 1707, Width: 1920, Height: 1080}, ScaleFactor: 1},
	})
	if want := "2 个：(0,0) 1707x1067 150% 主；(1707,0) 1920x1080 100%"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
