package main

import (
	"log"
	"sync"
	"time"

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

// shellBridgeRecoveryJS 在页面加载后补齐可能缺失的主窗口绑定。
// WebView2 在部分场景（例如旧实例仍占用同一份固定用户数据目录时启动新实例，或首个导航
// 早于绑定脚本注册提交）会漏掉 AddScriptToExecuteOnDocumentCreated 注入的脚本：此时页面里
// window.external.invoke、__fanqie*、goPip* 和 window.__FANQIE_SHELL__ 全部不存在，热区/工具栏只能
// 退回网页全屏，画中画按钮也因为没有 goPipOpen 退回浏览器原生视频 PiP。这里沿用 pipBridgeJS
// 的思路重放一层 RPC 包装，Go 侧 Bind 注册的回调仍然有效；补桥后派发 fanqie-shell-ready
// 事件，让前端从「无桥」刷新为「壳内窗口」入口。
const shellBridgeRecoveryJS = `
(function () {
  if (!window.chrome || !window.chrome.webview) return;
  if (!window.external || typeof window.external.invoke !== 'function') {
    window.external = { invoke: function (s) { return window.chrome.webview.postMessage(s); } };
  }
  var RPC = window._rpc = window._rpc || { nextSeq: 1 };
  function invokeHost(payload) {
    if (window.external && typeof window.external.invoke === 'function') {
      return window.external.invoke(payload);
    }
    return window.chrome.webview.postMessage(payload);
  }
  [
    '__fanqieFullscreen', '__fanqieIsFullscreen', '__fanqieToggleFullscreen',
    'goPipOpen', 'goPipClose', 'goPipCommand', 'goPipGetState', 'goPipIsOpen'
  ].forEach(function (name) {
    if (typeof window[name] === 'function') return;
    window[name] = function () {
      var seq = RPC.nextSeq++;
      var promise = new Promise(function (resolve, reject) {
        RPC[seq] = { resolve: resolve, reject: reject };
      });
      invokeHost(JSON.stringify({
        id: seq,
        method: name,
        params: Array.prototype.slice.call(arguments),
      }));
      return promise;
    };
  });
  if (typeof window.__fanqieFullscreen !== 'function') return;
  var shell = {
    fullscreen: function (on) { return window.__fanqieFullscreen(!!on); },
    isFullscreen: function () { return window.__fanqieIsFullscreen(); }
  };
  if (typeof window.__fanqieToggleFullscreen === 'function') {
    shell.toggle = function () { return window.__fanqieToggleFullscreen(); };
  }
  window.__FANQIE_SHELL__ = shell;
  try {
    window.dispatchEvent(new Event('fanqie-shell-ready'));
  } catch (_) {}
})();
`

// 页面加载后补注桥接的时机（累计毫秒）：既要覆盖本地页面瞬时加载，也要覆盖冷启动/首次
// WebView2 初始化较慢的情况；重复注入是幂等的。
var shellBridgeRecoveryDelays = []time.Duration{
	200 * time.Millisecond,
	800 * time.Millisecond,
	1800 * time.Millisecond,
	3500 * time.Millisecond,
}

// startShellBridgeRecovery 在 Navigate 之后调用。返回的 stop 会停止后台重试并等待其退出，
// 必须在 webview 销毁前调用。
func startShellBridgeRecovery(w webview.WebView) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var elapsed time.Duration
		for _, at := range shellBridgeRecoveryDelays {
			timer := time.NewTimer(at - elapsed)
			select {
			case <-done:
				timer.Stop()
				return
			case <-timer.C:
			}
			elapsed = at
			w.Dispatch(func() {
				select {
				case <-done:
					return
				default:
				}
				w.Eval(shellBridgeRecoveryJS)
				// 补桥后同步一次真实状态，避免前端在补桥前已经拿过 null 桥。
				notifyFullscreen(w, nativeFullscreen(w))
			})
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
		})
	}
}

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
