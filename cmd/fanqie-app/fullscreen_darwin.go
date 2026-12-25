//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static bool fqToggle(void *ptr, bool on) {
	NSWindow *win = (NSWindow *)ptr;
	if (win == nil) { return false; }
	BOOL isFull = ([win styleMask] & NSWindowStyleMaskFullScreen) != 0;
	if (on != (bool)isFull) { [win toggleFullScreen:nil]; }
	return on;
}

static bool fqIsFull(void *ptr) {
	NSWindow *win = (NSWindow *)ptr;
	if (win == nil) { return false; }
	return ([win styleMask] & NSWindowStyleMaskFullScreen) != 0;
}
*/
import "C"

import (
	"unsafe"

	webview "github.com/webview/webview_go"
)

// macOS 走原生 NSWindow.toggleFullScreen：动画和菜单栏行为跟浏览器里一致。
func setNativeFullscreen(w webview.WebView, on bool) bool {
	ptr := w.Window()
	if ptr == nil {
		return false
	}
	return bool(C.fqToggle(unsafe.Pointer(ptr), C.bool(on)))
}

func nativeFullscreen(w webview.WebView) bool {
	ptr := w.Window()
	if ptr == nil {
		return false
	}
	return bool(C.fqIsFull(unsafe.Pointer(ptr)))
}

func installWindowMaximizeHook(webview.WebView) {}

func toggleNativeFullscreen(w webview.WebView) bool {
	return setNativeFullscreen(w, !nativeFullscreen(w))
}
