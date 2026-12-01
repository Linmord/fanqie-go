//go:build !windows

package main

import webview "github.com/webview/webview_go"

// 非 Windows 平台的窗口图标不在代码里设（macOS 走 app bundle，Linux 走桌面文件）。
func applyWindowIcon(w webview.WebView) {}
