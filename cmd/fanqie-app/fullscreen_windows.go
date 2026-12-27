//go:build windows

package main

import (
	"log"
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
	procPostQuitMsg = fqUser32.NewProc("PostQuitMessage")
	procIsIconic    = fqUser32.NewProc("IsIconic")

	fqMu    sync.Mutex
	fqSaved = make(map[uintptr]*fqWindow)

	fqHookMu sync.Mutex
	fqHooks  = make(map[uintptr]fqWndHook)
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
	fqWSMaximize   = 0x01000000
	fqWSMinimize   = 0x20000000

	fqSWPNoZOrder     = 0x0004
	fqSWPFrameChanged = 0x0020
	fqSWShow          = 5
	fqSWRestore       = 9

	fqMonitorDefault = 0x00000002

	fqWMNCDestroy    = 0x0082
	fqWMSysCommand   = 0x0112
	fqSCMaximize     = 0xF030
	fqSysCommandMask = 0xFFF0
)

type fqWndHook struct {
	orig uintptr
	view webview.WebView
}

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
	if msg == 0x0010 {
		log.Printf("窗口收到 WM_CLOSE (hwnd=%#x)", hwnd)
	} else if msg == 0x0002 {
		log.Printf("窗口收到 WM_DESTROY (hwnd=%#x)", hwnd)
	} else if msg == 0x0016 {
		log.Printf("窗口收到 WM_ENDSESSION (hwnd=%#x)", hwnd)
	}
	fqHookMu.Lock()
	hook := fqHooks[hwnd]
	if msg == fqWMNCDestroy {
		// 窗口销毁后 HWND 可能被系统复用，必须清掉旧条目，避免泄漏并持有旧 webview。
		delete(fqHooks, hwnd)
	}
	fqHookMu.Unlock()
	if msg == fqWMNCDestroy {
		fqMu.Lock()
		delete(fqSaved, hwnd)
		fqMu.Unlock()
	}
	if msg == fqWMSysCommand && wParam&fqSysCommandMask == fqSCMaximize && hook.view != nil {
		view := hook.view
		view.Dispatch(func() {
			wasOn := nativeFullscreen(view)
			next := setNativeFullscreen(view, true)
			if next && !wasOn {
				notifyFullscreen(view, true)
			}
		})
		return 0
	}
	if hook.orig == 0 {
		return 0
	}
	ret, _, _ := procCallWndProc.Call(hook.orig, hwnd, msg, wParam, lParam)
	// 存在画中画等其它 webview 窗口时，webview_go 的全局窗口计数不会归零，
	// 主窗体关闭后需要自己结束主线程消息循环，否则进程会留下空壳。
	if msg == 0x0010 {
		procPostQuitMsg.Call(0)
	}
	return ret
}

func installWindowMaximizeHook(w webview.WebView) {
	hwnd := w.Window()
	if hwnd == nil {
		return
	}
	key := uintptr(hwnd)
	fqHookMu.Lock()
	defer fqHookMu.Unlock()
	// 即使 map 里已有同 HWND 条目（例如上一次子类化失效或窗口被复用），也重新
	// SetWindowLongPtrW 安装子类化并更新条目；若返回的 old 就是我们的回调，保留
	// 原先的 orig，避免自递归。
	old, _, _ := procSetWndPtr.Call(key, uintptr(fqWndProcIndex), fqWndProc)
	if hook, ok := fqHooks[key]; ok {
		hook.view = w
		if old != 0 && old != fqWndProc {
			hook.orig = old
		}
		fqHooks[key] = hook
		return
	}
	if old == 0 {
		return
	}
	if old == fqWndProc {
		fqHooks[key] = fqWndHook{orig: 0, view: w}
		return
	}
	fqHooks[key] = fqWndHook{orig: old, view: w}
}

// 去掉标题栏/边框/系统菜单，并清掉最大化与最小化状态位：
// 保存的样式若带 WS_MAXIMIZE，直接铺到显示器边界时仍会被系统按最大化规则约束。
func borderlessWindowStyle(style uintptr) uintptr {
	return style &^ (fqWSCaption | fqWSThickFrame | fqWSMinBox | fqWSMaxBox | fqWSSysMenu | fqWSMaximize | fqWSMinimize)
}

func setNativeFullscreen(w webview.WebView, on bool) bool {
	hwnd := w.Window()
	if hwnd == nil {
		return false
	}
	fqMu.Lock()
	defer fqMu.Unlock()
	return setNativeFullscreenLocked(uintptr(hwnd), on)
}

// toggleNativeFullscreen 在同一把锁里完成状态判断与切换，返回切换后的真实状态。
func toggleNativeFullscreen(w webview.WebView) bool {
	hwnd := w.Window()
	if hwnd == nil {
		return false
	}
	key := uintptr(hwnd)
	fqMu.Lock()
	defer fqMu.Unlock()
	if fqToggleWouldExitLocked(key) {
		return setNativeFullscreenLocked(key, false)
	}
	return setNativeFullscreenLocked(key, true)
}

// fqToggleWouldExitLocked 要求调用方已持有 fqMu。快照按 HWND 分开保存，
// 多个 webview 窗口各自进出全屏时互不覆盖。
func fqToggleWouldExitLocked(hwnd uintptr) bool {
	return fqSaved[hwnd] != nil
}

// setNativeFullscreenLocked 要求调用方已持有 fqMu；返回操作后的原生全屏状态。
func setNativeFullscreenLocked(hwnd uintptr, on bool) bool {
	if on {
		if fqSaved[hwnd] != nil {
			return true
		}
		if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
			procShowWnd.Call(hwnd, uintptr(fqSWRestore))
		}
		style, _, _ := procGetWndLong.Call(hwnd, uintptr(fqStyleIndex))
		var rc fqRect
		if ok, _, _ := procGetWndRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); ok == 0 {
			return false
		}

		bounds := rc
		mon, _, _ := procMonitorFrom.Call(hwnd, uintptr(fqMonitorDefault))
		if mon != 0 {
			mi := fqMonitorInfo{size: uint32(unsafe.Sizeof(fqMonitorInfo{}))}
			if ok, _, _ := procMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
				bounds = mi.rcMonitor
			}
		}

		borderless := borderlessWindowStyle(style)
		procSetWndLong.Call(hwnd, uintptr(fqStyleIndex), borderless)
		ok, _, _ := procSetWndPos.Call(
			hwnd, 0,
			uintptr(bounds.left), uintptr(bounds.top),
			uintptr(bounds.right-bounds.left), uintptr(bounds.bottom-bounds.top),
			uintptr(fqSWPNoZOrder|fqSWPFrameChanged),
		)
		if ok == 0 {
			// 铺满失败：恢复原样式，避免窗口留在无边框半成品状态
			procSetWndLong.Call(hwnd, uintptr(fqStyleIndex), style)
			procSetWndPos.Call(hwnd, 0, uintptr(rc.left), uintptr(rc.top), uintptr(rc.right-rc.left), uintptr(rc.bottom-rc.top), uintptr(fqSWPNoZOrder|fqSWPFrameChanged))
			log.Printf("进入原生全屏失败 SetWindowPos hwnd=%#x style=%#x", hwnd, style)
			return false
		}
		fqSaved[hwnd] = &fqWindow{style: style, x: rc.left, y: rc.top, cx: rc.right - rc.left, cy: rc.bottom - rc.top}
		procShowWnd.Call(hwnd, uintptr(fqSWShow))
		log.Printf("进入原生全屏 hwnd=%#x style=%#x->%#x rect=%d,%d-%d,%d", hwnd, style, borderless, bounds.left, bounds.top, bounds.right, bounds.bottom)
		return true
	}

	saved := fqSaved[hwnd]
	if saved == nil {
		return false
	}
	delete(fqSaved, hwnd)
	procSetWndLong.Call(hwnd, uintptr(fqStyleIndex), saved.style)
	ok, _, _ := procSetWndPos.Call(
		hwnd, 0,
		uintptr(saved.x), uintptr(saved.y),
		uintptr(saved.cx), uintptr(saved.cy),
		uintptr(fqSWPNoZOrder|fqSWPFrameChanged),
	)
	procShowWnd.Call(hwnd, uintptr(fqSWShow))
	if ok == 0 {
		// 恢复失败：保留快照，下一次退出请求还能重试
		fqSaved[hwnd] = saved
		log.Printf("退出原生全屏失败 SetWindowPos hwnd=%#x，保留快照等待重试", hwnd)
		return true
	}
	log.Printf("退出原生全屏 hwnd=%#x style=%#x rect=%d,%d %dx%d", hwnd, saved.style, saved.x, saved.y, saved.cx, saved.cy)
	return false
}

func nativeFullscreen(w webview.WebView) bool {
	hwnd := w.Window()
	if hwnd == nil {
		return false
	}
	fqMu.Lock()
	defer fqMu.Unlock()
	return fqSaved[uintptr(hwnd)] != nil
}
