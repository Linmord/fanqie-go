//go:build windows

package main

import (
	"sync"
	"syscall"
	"unsafe"

	webview "github.com/webview/webview_go"
)

// Windows 下的「真全屏」：网页的 requestFullscreen 只把内容铺满窗口，
// 窗口本身还带标题栏。这里用 Win32 去掉边框、把窗口铺到所在显示器上。

var (
	fqUser32        = syscall.NewLazyDLL("user32.dll")
	procGetWndLong  = fqUser32.NewProc("GetWindowLongW")
	procSetWndLong  = fqUser32.NewProc("SetWindowLongW")
	procSetWndPos   = fqUser32.NewProc("SetWindowPos")
	procShowWnd     = fqUser32.NewProc("ShowWindow")
	procMonitorFrom = fqUser32.NewProc("MonitorFromWindow")
	procMonitorInfo = fqUser32.NewProc("GetMonitorInfoW")
	procGetWndRect  = fqUser32.NewProc("GetWindowRect")
	procSetWndPtr   = fqUser32.NewProc("SetWindowLongPtrW")
	procCallWndProc = fqUser32.NewProc("CallWindowProcW")

	fqMu    sync.Mutex
	fqSaved *fqWindow

	fqHookMu   sync.Mutex
	fqHookOrig uintptr
	fqHookView webview.WebView
)

// GWL_STYLE 是 -16，用 int32 变量存再转 uintptr，直接写常量会溢出
var fqStyleIndex int32 = -16
var fqWndProcIndex int32 = -4

const (
	fqWSCaption    = 0x00C00000
	fqWSThickFrame = 0x00040000
	fqWSMinBox     = 0x00020000
	fqWSMaxBox     = 0x00010000
	fqWSSysMenu    = 0x00080000

	fqSWPNoZOrder     = 0x0004
	fqSWPFrameChanged = 0x0020
	fqSWShow          = 5

	fqMonitorDefault = 0x00000002

	fqWMSysCommand   = 0x0112
	fqSCMaximize     = 0xF030
	fqSysCommandMask = 0xFFF0
)

type fqRect struct{ left, top, right, bottom int32 }

type fqWindow struct {
	style        uintptr
	x, y, cx, cy int32
}

type fqMonitorInfo struct {
	size      uint32
	rcMonitor fqRect
	rcWork    fqRect
	flags     uint32
}

var fqWndProc = syscall.NewCallback(fqWindowProc)

func fqWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	fqHookMu.Lock()
	orig := fqHookOrig
	view := fqHookView
	fqHookMu.Unlock()
	if msg == fqWMSysCommand && wParam&fqSysCommandMask == fqSCMaximize && view != nil {
		view.Dispatch(func() {
			if setNativeFullscreen(view, true) {
				notifyFullscreen(view, true)
			}
		})
		return 0
	}
	if orig == 0 {
		return 0
	}
	ret, _, _ := procCallWndProc.Call(orig, hwnd, msg, wParam, lParam)
	return ret
}

func installWindowMaximizeHook(w webview.WebView) {
	hwnd := w.Window()
	if hwnd == nil {
		return
	}
	fqHookMu.Lock()
	defer fqHookMu.Unlock()
	fqHookView = w
	if fqHookOrig != 0 {
		return
	}
	old, _, _ := procSetWndPtr.Call(uintptr(hwnd), uintptr(fqWndProcIndex), fqWndProc)
	if old != 0 {
		fqHookOrig = old
	}
}

func setNativeFullscreen(w webview.WebView, on bool) bool {
	hwnd := w.Window()
	if hwnd == nil {
		return false
	}
	fqMu.Lock()
	defer fqMu.Unlock()

	if on {
		if fqSaved != nil {
			return true
		}
		style, _, _ := procGetWndLong.Call(uintptr(hwnd), uintptr(fqStyleIndex))
		var rc fqRect
		if ok, _, _ := procGetWndRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rc))); ok == 0 {
			return false
		}
		fqSaved = &fqWindow{style: style, x: rc.left, y: rc.top, cx: rc.right - rc.left, cy: rc.bottom - rc.top}

		bounds := rc
		mon, _, _ := procMonitorFrom.Call(uintptr(hwnd), uintptr(fqMonitorDefault))
		if mon != 0 {
			mi := fqMonitorInfo{size: uint32(unsafe.Sizeof(fqMonitorInfo{}))}
			if ok, _, _ := procMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
				bounds = mi.rcMonitor
			}
		}

		borderless := style &^ (fqWSCaption | fqWSThickFrame | fqWSMinBox | fqWSMaxBox | fqWSSysMenu)
		procSetWndLong.Call(uintptr(hwnd), uintptr(fqStyleIndex), borderless)
		procSetWndPos.Call(
			uintptr(hwnd), 0,
			uintptr(bounds.left), uintptr(bounds.top),
			uintptr(bounds.right-bounds.left), uintptr(bounds.bottom-bounds.top),
			uintptr(fqSWPNoZOrder|fqSWPFrameChanged),
		)
		procShowWnd.Call(uintptr(hwnd), uintptr(fqSWShow))
		return true
	}

	if fqSaved == nil {
		return false
	}
	saved := fqSaved
	fqSaved = nil
	procSetWndLong.Call(uintptr(hwnd), uintptr(fqStyleIndex), saved.style)
	procSetWndPos.Call(
		uintptr(hwnd), 0,
		uintptr(saved.x), uintptr(saved.y),
		uintptr(saved.cx), uintptr(saved.cy),
		uintptr(fqSWPNoZOrder|fqSWPFrameChanged),
	)
	procShowWnd.Call(uintptr(hwnd), uintptr(fqSWShow))
	return false
}

func nativeFullscreen(w webview.WebView) bool {
	fqMu.Lock()
	defer fqMu.Unlock()
	return fqSaved != nil
}
