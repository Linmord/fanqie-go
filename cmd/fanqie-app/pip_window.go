//go:build windows

package main

import (
	"encoding/json"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/webview/webview_go"
)

// 应用内自建画中画窗口：独立的 WebView2 顶层无边框窗口，不复用主窗体的 Document PiP。
// 这样主窗体最小化不会连带最小化/隐藏画中画，也没有 WebView2 Document PiP 自带的浏览器工具栏。

var (
	pipUser32 = syscall.NewLazyDLL("user32.dll")
	pipDwmapi = syscall.NewLazyDLL("dwmapi.dll")

	pipGetWindowLongPtr = pipUser32.NewProc("GetWindowLongPtrW")
	pipSetWindowLongPtr = pipUser32.NewProc("SetWindowLongPtrW")
	pipSetWindowPos     = pipUser32.NewProc("SetWindowPos")
	pipPostMessage      = pipUser32.NewProc("PostMessageW")
	pipSendMessage      = pipUser32.NewProc("SendMessageW")
	pipReleaseCapture   = pipUser32.NewProc("ReleaseCapture")
	pipGetSystemMetrics = pipUser32.NewProc("GetSystemMetrics")
	pipIsWindow         = pipUser32.NewProc("IsWindow")
	pipGetCursorPos     = pipUser32.NewProc("GetCursorPos")
	pipGetAsyncKeyState = pipUser32.NewProc("GetAsyncKeyState")
	pipGetWindowRect    = pipUser32.NewProc("GetWindowRect")
	pipDwmSetAttr       = pipDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	pipGWLStyle         uintptr = 0xFFFFFFF0 // -16，按 32 位索引传给 Win32
	pipGWLExStyle       uintptr = 0xFFFFFFEC // -20
	pipGWLPWndProc      uintptr = 0xFFFFFFFC // -4
	pipWSCaption                = 0x00C00000
	pipWSThickFrame             = 0x00040000
	pipWSMinimizeBox            = 0x00020000
	pipWSMaximizeBox            = 0x00010000
	pipWSSysMenu                = 0x00080000
	pipWSVisible                = 0x10000000
	pipWSPopup                  = 0x80000000
	pipWSClipSiblings           = 0x04000000
	pipWSClipChildren           = 0x02000000
	pipWSExTopmost              = 0x00000008
	pipWSExToolWindow           = 0x00000080
	pipWSExWindowEdge           = 0x00000100
	pipWSExClientEdge           = 0x00000200
	pipWSExDlgModal             = 0x00000001
	pipWSExAppWindow            = 0x00040000
	pipSWPNoZOrder              = 0x0004
	pipSWPNoSize                = 0x0001
	pipSWPNoMove                = 0x0002
	pipSWPNoActivate            = 0x0010
	pipSWPNoOwnerZOrder         = 0x0200
	pipSWPFrameChanged          = 0x0020
	pipSWPShowWindow            = 0x0040
	pipWMClose                  = 0x0010
	pipWMNCLButtonDown          = 0x00A1
	pipHTCaption                = 2
	pipHTBottomRight            = 17
	pipVKLeftButton             = 0x01
)

type pipPoint struct {
	x, y int32
}

type pipManager struct {
	mu       sync.Mutex
	main     webview.WebView
	pip      webview.WebView
	hwnd     uintptr
	visible  bool
	lastSeen string
	aspect   float64
	done     chan struct{}
}

// pipResizeGen 用于取消上一次尚未退出轮询的缩放循环（极快重复按下时避免两个循环抢窗口）。
var pipResizeGen atomic.Uint64

var pipMgr = &pipManager{}

// webview_go 通过 AddScriptToExecuteOnDocumentCreated 注入绑定；新建 WebView2 窗口的首个导航
// 偶尔会在脚本注册完成前提交，导致第二个窗口里 window.external/goPip* 全部缺失。
// 页面加载后再补一次同样的桥接脚本，保证拖动/关闭/上报和 prompt 绑定始终可用。
const pipBridgeJS = `
(function () {
  if (!window.external || typeof window.external.invoke !== 'function') {
    window.external = { invoke: function (s) { return window.chrome.webview.postMessage(s); } };
  }
  var RPC = window._rpc = window._rpc || { nextSeq: 1 };
  ['goPipReport', 'goPipDrag', 'goPipResize', 'goPipResizeFrom', 'goPipCloseSelf'].forEach(function (name) {
    if (typeof window[name] === 'function') return;
    window[name] = function () {
      var seq = RPC.nextSeq++;
      var promise = new Promise(function (resolve, reject) {
        RPC[seq] = { resolve: resolve, reject: reject };
      });
      window.external.invoke(JSON.stringify({
        id: seq,
        method: name,
        params: Array.prototype.slice.call(arguments),
      }));
      return promise;
    };
  });
})();
`

var (
	pipHookMu   sync.Mutex
	pipHookOrig uintptr
	pipHookHwnd uintptr
)

var pipWndProc = syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
	pipHookMu.Lock()
	orig := pipHookOrig
	hookHwnd := pipHookHwnd
	pipHookMu.Unlock()
	if orig == 0 {
		return 0
	}
	ret, _, _ := procCallWndProc.Call(orig, hwnd, msg, wParam, lParam)
	// webview_go 的窗口计数在主窗体仍存在时不会自动 PostQuitMessage，
	// 独立线程上的 PiP 窗口关闭后必须自己结束该线程的消息循环。
	if hwnd == hookHwnd && msg == pipWMClose {
		procPostQuitMsg.Call(0)
	}
	return ret
})

func bindPip(w webview.WebView) {
	pipMgr.mu.Lock()
	pipMgr.main = w
	pipMgr.mu.Unlock()
	_ = w.Bind("goPipOpen", func(url string, width int, height int) (bool, error) {
		return pipMgr.open(url, width, height), nil
	})
	_ = w.Bind("goPipClose", func() bool {
		pipMgr.close()
		return true
	})
	_ = w.Bind("goPipCommand", func(payload string) bool {
		return pipMgr.command(payload)
	})
	_ = w.Bind("goPipGetState", func() string {
		pipMgr.mu.Lock()
		defer pipMgr.mu.Unlock()
		return pipMgr.lastSeen
	})
	_ = w.Bind("goPipIsOpen", func() bool {
		return pipMgr.isOpen()
	})
}

func (m *pipManager) open(url string, width, height int) bool {
	if url == "" {
		return false
	}
	m.mu.Lock()
	if m.visible && m.pip != nil {
		m.mu.Unlock()
		return true
	}
	m.visible = true
	m.lastSeen = ""
	m.aspect = 0
	if width > 0 && height > 0 {
		if ratio := float64(width) / float64(height); validPipAspect(ratio) {
			m.aspect = ratio
		}
	}
	done := make(chan struct{})
	m.done = done
	m.mu.Unlock()
	go m.run(url, width, height, done)
	return true
}

func (m *pipManager) run(url string, width, height int, done chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	pip := webview.NewWindow(false, nil)
	if pip == nil {
		log.Printf("pip: 创建画中画窗口失败")
		m.mu.Lock()
		m.visible = false
		m.mu.Unlock()
		m.notifyMainString(`{"type":"closed","state":null,"error":"create_failed"}`)
		return
	}
	hwnd := uintptr(pip.Window())
	m.mu.Lock()
	m.pip = pip
	m.hwnd = hwnd
	m.mu.Unlock()

	pipInstallWindowHook(hwnd)
	pipApplyBorderless(hwnd, width, height)

	_ = pip.Bind("goPipReport", func(payload string) string {
		m.mu.Lock()
		m.lastSeen = payload
		m.mu.Unlock()
		m.notifyMainString(payload)
		return "ok"
	})
	_ = pip.Bind("goPipDrag", func() string {
		pipBeginMove(hwnd)
		return "ok"
	})
	_ = pip.Bind("goPipResize", func() string {
		go pipBeginResizeFrom(hwnd, "se", 0)
		return "ok"
	})
	_ = pip.Bind("goPipResizeFrom", func(edge string, ratio ...float64) string {
		r := 0.0
		if len(ratio) > 0 {
			r = ratio[0]
		}
		go pipBeginResizeFrom(hwnd, edge, r)
		return "ok"
	})
	_ = pip.Bind("goPipCloseSelf", func() string {
		pipPostMessage.Call(hwnd, uintptr(pipWMClose), 0, 0)
		return "ok"
	})

	pip.Navigate(url)
	go func() {
		for _, delay := range []time.Duration{180 * time.Millisecond, 700 * time.Millisecond} {
			time.Sleep(delay)
			m.mu.Lock()
			alive := m.pip == pip
			m.mu.Unlock()
			if !alive {
				return
			}
			pip.Dispatch(func() {
				m.mu.Lock()
				stillAlive := m.pip == pip
				m.mu.Unlock()
				if stillAlive {
					pip.Eval(pipBridgeJS)
				}
			})
		}
	}()
	pip.Run()

	m.mu.Lock()
	if m.pip == pip {
		m.pip = nil
		m.hwnd = 0
	}
	state := m.lastSeen
	m.visible = false
	m.aspect = 0
	m.mu.Unlock()

	pipHookMu.Lock()
	if pipHookHwnd == hwnd {
		pipHookHwnd = 0
		pipHookOrig = 0
	}
	pipHookMu.Unlock()

	pip.Destroy()

	closed := map[string]any{"type": "closed"}
	if state != "" {
		var parsed any
		if err := json.Unmarshal([]byte(state), &parsed); err == nil {
			closed["state"] = parsed
		} else {
			closed["state"] = nil
		}
	} else {
		closed["state"] = nil
	}
	b, _ := json.Marshal(closed)
	m.notifyMainString(string(b))
}

func (m *pipManager) notifyMainString(payload string) {
	m.mu.Lock()
	main := m.main
	m.mu.Unlock()
	if main == nil {
		return
	}
	quoted, _ := json.Marshal(payload)
	js := "window.__fanqiePipEvent && window.__fanqiePipEvent(" + string(quoted) + ")"
	main.Dispatch(func() {
		main.Eval(js)
	})
}

func (m *pipManager) command(payload string) bool {
	m.mu.Lock()
	pip := m.pip
	m.mu.Unlock()
	if pip == nil {
		return false
	}
	quoted, _ := json.Marshal(payload)
	js := "window.__fanqiePipCommand && window.__fanqiePipCommand(" + string(quoted) + ")"
	pip.Dispatch(func() {
		m.mu.Lock()
		alive := m.pip == pip
		m.mu.Unlock()
		if alive {
			pip.Eval(js)
		}
	})
	return true
}

func (m *pipManager) close() {
	m.mu.Lock()
	hwnd := m.hwnd
	m.mu.Unlock()
	if hwnd != 0 {
		pipPostMessage.Call(hwnd, uintptr(pipWMClose), 0, 0)
	}
}

func (m *pipManager) isOpen() bool {
	m.mu.Lock()
	hwnd := m.hwnd
	pip := m.pip
	m.mu.Unlock()
	if pip == nil || hwnd == 0 {
		return false
	}
	ok, _, _ := pipIsWindow.Call(hwnd)
	if ok != 0 {
		return true
	}
	// 窗口已销毁但该线程的消息循环还卡着：让 PiP 线程自己调用 terminate 收尾。
	pip.Dispatch(func() {
		pip.Terminate()
	})
	return false
}

// shutdown 在主窗体消息循环退出后调用：先清掉 main 引用，避免 PiP 关闭回调再往已停的消息循环投递。
func (m *pipManager) shutdown(timeout time.Duration) {
	m.mu.Lock()
	m.main = nil
	hwnd := m.hwnd
	m.mu.Unlock()
	if hwnd != 0 {
		pipPostMessage.Call(hwnd, uintptr(pipWMClose), 0, 0)
	}
	m.waitClosed(timeout)
}

func (m *pipManager) waitClosed(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		open := m.visible
		m.mu.Unlock()
		if !open {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func pipInstallWindowHook(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	pipHookMu.Lock()
	defer pipHookMu.Unlock()
	if pipHookHwnd != 0 {
		return
	}
	old, _, _ := pipSetWindowLongPtr.Call(hwnd, pipGWLPWndProc, pipWndProc)
	if old != 0 {
		pipHookOrig = old
		pipHookHwnd = hwnd
	}
}

func pipApplyBorderless(hwnd uintptr, width, height int) {
	if hwnd == 0 {
		return
	}
	style, _, _ := pipGetWindowLongPtr.Call(hwnd, pipGWLStyle)
	style &^= uintptr(pipWSCaption | pipWSThickFrame | pipWSMinimizeBox | pipWSMaximizeBox | pipWSSysMenu)
	style |= uintptr(pipWSPopup | pipWSVisible | pipWSClipSiblings | pipWSClipChildren)
	pipSetWindowLongPtr.Call(hwnd, pipGWLStyle, style)

	exStyle, _, _ := pipGetWindowLongPtr.Call(hwnd, pipGWLExStyle)
	exStyle &^= uintptr(pipWSExWindowEdge | pipWSExClientEdge | pipWSExDlgModal | pipWSExAppWindow)
	exStyle |= uintptr(pipWSExTopmost | pipWSExToolWindow)
	pipSetWindowLongPtr.Call(hwnd, pipGWLExStyle, exStyle)

	workLeft, workTop, workRight, workBottom := 0, 0, 1920, 1080
	if mon, _, _ := procMonitorFrom.Call(hwnd, uintptr(fqMonitorDefault)); mon != 0 {
		mi := fqMonitorInfo{size: uint32(unsafe.Sizeof(fqMonitorInfo{}))}
		if ok, _, _ := procMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 && mi.rcWork.right > mi.rcWork.left && mi.rcWork.bottom > mi.rcWork.top {
			workLeft, workTop = int(mi.rcWork.left), int(mi.rcWork.top)
			workRight, workBottom = int(mi.rcWork.right), int(mi.rcWork.bottom)
		}
	}
	if cx, _, _ := pipGetSystemMetrics.Call(0); cx > 0 && workRight <= workLeft {
		workRight = int(cx)
	}
	if cy, _, _ := pipGetSystemMetrics.Call(1); cy > 0 && workBottom <= workTop {
		workBottom = int(cy)
	}
	sw, sh := workRight-workLeft, workBottom-workTop
	if width < 200 {
		width = 200
	}
	if height < 120 {
		height = 120
	}
	margin := 32
	maxW := sw - margin*2
	maxH := sh - margin*2
	if maxW < 200 {
		maxW = sw
	}
	if maxH < 120 {
		maxH = sh
	}
	if width > maxW {
		ratio := float64(maxW) / float64(width)
		width = maxW
		height = int(float64(height) * ratio)
	}
	if height > maxH {
		ratio := float64(maxH) / float64(height)
		height = maxH
		width = int(float64(width) * ratio)
	}
	x := workRight - width - margin
	y := workBottom - height - margin
	if x < workLeft {
		x = workLeft
	}
	if y < workTop {
		y = workTop
	}
	pipSetWindowPos.Call(
		hwnd,
		^uintptr(0),
		uintptr(int64(int32(x))),
		uintptr(int64(int32(y))),
		uintptr(int64(int32(width))),
		uintptr(int64(int32(height))),
		uintptr(pipSWPFrameChanged|pipSWPShowWindow|pipSWPNoOwnerZOrder),
	)

	// Windows 11：圆角 + 细边框，去掉系统标题栏后的白边。
	var dark int32 = 1
	pipDwmSetAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)
	var corner int32 = 2
	pipDwmSetAttr.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), 4)
	var border uint32 = 0x00FFFFFF
	pipDwmSetAttr.Call(hwnd, 34, uintptr(unsafe.Pointer(&border)), 4)
}

func pipBeginMove(hwnd uintptr) {
	var start, cur pipPoint
	if ok, _, _ := pipGetCursorPos.Call(uintptr(unsafe.Pointer(&start))); ok == 0 {
		return
	}
	var rc fqRect
	if ok, _, _ := pipGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); ok == 0 {
		return
	}
	for {
		state, _, _ := pipGetAsyncKeyState.Call(pipVKLeftButton)
		if state&0x8000 == 0 {
			break
		}
		pipGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
		nx := int(rc.left) + int(cur.x-start.x)
		ny := int(rc.top) + int(cur.y-start.y)
		pipSetWindowPos.Call(
			hwnd,
			^uintptr(0),
			uintptr(int64(int32(nx))),
			uintptr(int64(int32(ny))),
			0,
			0,
			uintptr(pipSWPNoZOrder|pipSWPNoSize|pipSWPNoActivate),
		)
		time.Sleep(12 * time.Millisecond)
	}
}

func (m *pipManager) aspectRatio() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.aspect
}

func (m *pipManager) setAspectRatio(ratio float64) {
	if !validPipAspect(ratio) {
		return
	}
	m.mu.Lock()
	m.aspect = ratio
	m.mu.Unlock()
}

func pipWorkAreaRect(hwnd uintptr) pipResizeRect {
	if mon, _, _ := procMonitorFrom.Call(hwnd, uintptr(fqMonitorDefault)); mon != 0 {
		mi := fqMonitorInfo{size: uint32(unsafe.Sizeof(fqMonitorInfo{}))}
		if ok, _, _ := procMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 && mi.rcWork.right > mi.rcWork.left && mi.rcWork.bottom > mi.rcWork.top {
			return pipResizeRect{left: mi.rcWork.left, top: mi.rcWork.top, right: mi.rcWork.right, bottom: mi.rcWork.bottom}
		}
	}
	cx, _, _ := pipGetSystemMetrics.Call(0)
	cy, _, _ := pipGetSystemMetrics.Call(1)
	w, h := int32(cx), int32(cy)
	if w <= 0 {
		w = 1920
	}
	if h <= 0 {
		h = 1080
	}
	return pipResizeRect{left: 0, top: 0, right: w, bottom: h}
}

// pipBeginResizeFrom 在独立 goroutine 里轮询鼠标位移并 SetWindowPos，避免阻塞 WebView 消息循环。
// 任意角/边都固定对边或对角作为锚点，按 ratio 等比缩放。
func pipBeginResizeFrom(hwnd uintptr, edgeName string, ratio float64) {
	edge, ok := parsePipResizeEdge(edgeName)
	if !ok || hwnd == 0 {
		return
	}
	gen := pipResizeGen.Add(1)
	var start, cur pipPoint
	if ok, _, _ := pipGetCursorPos.Call(uintptr(unsafe.Pointer(&start))); ok == 0 {
		return
	}
	var rc fqRect
	if ok, _, _ := pipGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); ok == 0 {
		return
	}
	startRect := pipResizeRect{left: rc.left, top: rc.top, right: rc.right, bottom: rc.bottom}
	if startRect.width() <= 0 || startRect.height() <= 0 {
		return
	}
	if !validPipAspect(ratio) {
		ratio = pipMgr.aspectRatio()
	}
	if !validPipAspect(ratio) {
		ratio = float64(startRect.width()) / float64(startRect.height())
	}
	if !validPipAspect(ratio) {
		ratio = 16.0 / 9.0
	}
	pipMgr.setAspectRatio(ratio)
	work := pipWorkAreaRect(hwnd)
	last := startRect
	for {
		if pipResizeGen.Load() != gen {
			return
		}
		if alive, _, _ := pipIsWindow.Call(hwnd); alive == 0 {
			return
		}
		state, _, _ := pipGetAsyncKeyState.Call(pipVKLeftButton)
		if state&0x8000 == 0 {
			break
		}
		pipGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
		next := computePipResizeRect(
			startRect,
			edge,
			int(cur.x-start.x),
			int(cur.y-start.y),
			ratio,
			work,
			pipResizeMargin,
		)
		if next != last {
			pipSetWindowPos.Call(
				hwnd,
				0,
				uintptr(int64(next.left)),
				uintptr(int64(next.top)),
				uintptr(int64(next.width())),
				uintptr(int64(next.height())),
				uintptr(pipSWPNoZOrder|pipSWPNoActivate),
			)
			last = next
		}
		time.Sleep(8 * time.Millisecond)
	}
}
