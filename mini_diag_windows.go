//go:build windows

package main

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	mdUser32            = windows.NewLazySystemDLL("user32.dll")
	mdIsWindowVisible   = mdUser32.NewProc("IsWindowVisible")
	mdGetWindowRect     = mdUser32.NewProc("GetWindowRect")
	mdGetWindowLong     = mdUser32.NewProc("GetWindowLongW")
	mdGetDpiForWindow   = mdUser32.NewProc("GetDpiForWindow")
	mdWindowFromPoint   = mdUser32.NewProc("WindowFromPoint")
	mdGetAncestor       = mdUser32.NewProc("GetAncestor")
	mdGetForeground     = mdUser32.NewProc("GetForegroundWindow")
	mdGetClassName      = mdUser32.NewProc("GetClassNameW")
	mdGetWindowPID      = mdUser32.NewProc("GetWindowThreadProcessId")
	mdMonitorFromRect   = mdUser32.NewProc("MonitorFromRect")
	mdMonitorFromWindow = mdUser32.NewProc("MonitorFromWindow")
	mdGetMonitorInfo    = mdUser32.NewProc("GetMonitorInfoW")
	mdDwmGetAttribute   = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
)

const (
	mdGwlExStyle       = ^uintptr(20 - 1) // GWL_EXSTYLE, -20
	mdWsExTopmost      = 0x8
	mdDwmwaCloaked     = 14
	mdGaRoot           = 2
	mdMonitorNull      = 0
	mdMonitorToNearest = 2
)

type mdRect struct{ Left, Top, Right, Bottom int32 }

type mdMonitorInfo struct {
	Size          uint32
	Monitor, Work mdRect
	Flags         uint32
}

func mdWindowRect(h uintptr) mdRect {
	var r mdRect
	mdGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

// mdWho names a window by its program's file name and its class, never by
// its title, which may be the name of the user's document.
func mdWho(h uintptr) string {
	cls := make([]uint16, 128)
	mdGetClassName.Call(h, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
	exe := "?"
	var pid uint32
	mdGetWindowPID.Call(h, uintptr(unsafe.Pointer(&pid)))
	if p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(p, 0, &buf[0], &n) == nil {
			exe = filepath.Base(windows.UTF16ToString(buf[:n]))
		}
		windows.CloseHandle(p)
	}
	return exe + " [" + windows.UTF16ToString(cls) + "]"
}

// collectMiniDiag reads the state of the bubble's window h from Windows.
func collectMiniDiag(h uintptr) (miniDiag, bool) {
	if h == 0 {
		return miniDiag{}, false
	}
	r := mdWindowRect(h)
	d := miniDiag{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
	vis, _, _ := mdIsWindowVisible.Call(h)
	d.Visible = vis != 0
	dpi, _, _ := mdGetDpiForWindow.Call(h)
	d.DPI = int(dpi)
	ex, _, _ := mdGetWindowLong.Call(h, mdGwlExStyle)
	d.Topmost = ex&mdWsExTopmost != 0
	var cloaked uint32
	if hr, _, _ := mdDwmGetAttribute.Call(h, mdDwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked)); hr == 0 {
		d.Cloaked = cloaked != 0
	}
	if m, _, _ := mdMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), mdMonitorNull); m == 0 {
		d.OffScreen = true
	}
	// POINT goes by value: x in the low half, y in the high half.
	cx, cy := (r.Left+r.Right)/2, (r.Top+r.Bottom)/2
	at, _, _ := mdWindowFromPoint.Call(uintptr(uint32(cx)) | uintptr(uint32(cy))<<32)
	if root, _, _ := mdGetAncestor.Call(at, mdGaRoot); root != h {
		if root == 0 {
			d.Cover = "（没有窗口）"
		} else {
			d.Cover = mdWho(root)
		}
	}
	if fg, _, _ := mdGetForeground.Call(); fg != 0 && fg != h {
		d.Foreground = mdWho(fg)
		mi := mdMonitorInfo{Size: uint32(unsafe.Sizeof(mdMonitorInfo{}))}
		m, _, _ := mdMonitorFromWindow.Call(fg, mdMonitorToNearest)
		if ok, _, _ := mdGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			fr := mdWindowRect(fg)
			d.FullScreen = fr.Left <= mi.Monitor.Left && fr.Top <= mi.Monitor.Top && fr.Right >= mi.Monitor.Right && fr.Bottom >= mi.Monitor.Bottom
		}
	}
	return d, true
}
