package main

import (
	"log"

	webview "github.com/webview/webview_go"
)

// 网页里的 requestFullscreen 只能把内容铺满窗口，窗口本身还是带标题栏的普通窗口，
// 所以桌面版看起来「只占满窗体」。这里把窗口也切进系统级全屏（Windows 去掉边框铺满显示器、
// macOS 走原生 toggleFullScreen、Linux 走 GTK 全屏），两者叠起来才是浏览器里那种效果。

// shellJS 在每次页面加载时注入：把绑定好的原生函数包成 window.__FANQIE_SHELL__。
// 绑定名带前缀，避免和业务全局变量撞名。
const shellJS = `
(function () {
  if (typeof window.__fanqieFullscreen !== 'function') return;
  var shell = {
    fullscreen: function (on) { return window.__fanqieFullscreen(!!on); },
    isFullscreen: function () { return window.__fanqieIsFullscreen(); }
  };
  if (typeof window.__fanqieToggleFullscreen === 'function') {
    shell.toggle = function () { return window.__fanqieToggleFullscreen(); };
  }
  window.__FANQIE_SHELL__ = shell;
})();
`

// installShell 把全屏能力挂到页面全局。必须在 Navigate 之前调用。
func installShell(w webview.WebView) {
	if err := w.Bind("__fanqieFullscreen", func(on bool) (bool, error) {
		next := setNativeFullscreen(w, on)
		notifyFullscreen(w, next)
		return next, nil
	}); err != nil {
		log.Printf("绑定全屏开关失败：%v", err)
		return
	}
	if err := w.Bind("__fanqieIsFullscreen", func() (bool, error) {
		return nativeFullscreen(w), nil
	}); err != nil {
		log.Printf("绑定全屏状态失败：%v", err)
		return
	}
	if err := w.Bind("__fanqieToggleFullscreen", func() (bool, error) {
		next := toggleNativeFullscreen(w)
		notifyFullscreen(w, next)
		return next, nil
	}); err != nil {
		log.Printf("绑定全屏切换失败：%v", err)
		return
	}
	w.Init(shellJS)
	installWindowMaximizeHook(w)
}

// notifyFullscreen 把最新状态推回页面：前端要拿它更新按钮图标。
// 走自定义事件而不是绑定回调，是为了让页面里任意组件都能监听。
func notifyFullscreen(w webview.WebView, on bool) {
	value := "false"
	if on {
		value = "true"
	}
	w.Eval("window.dispatchEvent(new CustomEvent('fanqie:fullscreen', { detail: " + value + " }));")
}
