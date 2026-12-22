//go:build !windows

package main

import (
	"time"

	webview "github.com/webview/webview_go"
)

type pipManager struct{}

var pipMgr = &pipManager{}

func bindPip(_ webview.WebView) {}

func (m *pipManager) shutdown(_ time.Duration) {}
