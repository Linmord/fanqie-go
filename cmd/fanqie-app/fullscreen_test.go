package main

import (
	"strings"
	"testing"
)

func TestShellBridgeRecoveryJSDefinesBridgeParts(t *testing.T) {
	// 第二实例缺少 AddScriptToExecuteOnDocumentCreated 注入时，补注脚本必须自带
	// RPC 基础（external.invoke / _rpc）、全屏与主窗口画中画绑定包装、__FANQIE_SHELL__，
	// 并在补齐后派发 fanqie-shell-ready 让前端刷新桥状态。
	for _, want := range []string{
		"window.chrome.webview",
		"window.external.invoke",
		"window._rpc",
		"window.chrome.webview.postMessage",
		"__fanqieFullscreen",
		"__fanqieIsFullscreen",
		"__fanqieToggleFullscreen",
		"goPipOpen",
		"goPipClose",
		"goPipCommand",
		"goPipGetState",
		"goPipIsOpen",
		"window.__FANQIE_SHELL__",
		"fanqie-shell-ready",
		"dispatchEvent",
		"Array.prototype.slice.call(arguments)",
	} {
		if !strings.Contains(shellBridgeRecoveryJS, want) {
			t.Fatalf("shellBridgeRecoveryJS 缺少 %q", want)
		}
	}
}

func TestShellBridgeRecoveryDelaysCoverLateInjection(t *testing.T) {
	if len(shellBridgeRecoveryDelays) < 2 {
		t.Fatalf("至少需要两次补注机会，当前只有 %d 次", len(shellBridgeRecoveryDelays))
	}
	for i := 1; i < len(shellBridgeRecoveryDelays); i++ {
		if shellBridgeRecoveryDelays[i] <= shellBridgeRecoveryDelays[i-1] {
			t.Fatalf("补注时机必须严格递增：%v", shellBridgeRecoveryDelays)
		}
	}
}
