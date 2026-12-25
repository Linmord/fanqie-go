//go:build linux

package main

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>

static void fqToggle(GtkWidget *w, gboolean on) {
	if (w == NULL) { return; }
	if (on) { gtk_window_fullscreen(GTK_WINDOW(w)); }
	else { gtk_window_unfullscreen(GTK_WINDOW(w)); }
}

static gboolean fqIsFull(GtkWidget *w) {
	if (w == NULL) { return FALSE; }
	GdkWindow *gdk = gtk_widget_get_window(w);
	if (gdk == NULL) { return FALSE; }
	return (gdk_window_get_state(gdk) & GDK_WINDOW_STATE_FULLSCREEN) != 0;
}
*/
import "C"

import (
	"unsafe"

	webview "github.com/webview/webview_go"
)

// Linux 用 GTK 的 gtk_window_fullscreen：窗口管理器负责去掉边框，X11/Wayland 都认。
func setNativeFullscreen(w webview.WebView, on bool) bool {
	ptr := w.Window()
	if ptr == nil {
		return false
	}
	C.fqToggle((*C.GtkWidget)(unsafe.Pointer(ptr)), C.gboolean(boolToInt(on)))
	return on
}

func nativeFullscreen(w webview.WebView) bool {
	ptr := w.Window()
	if ptr == nil {
		return false
	}
	return C.fqIsFull((*C.GtkWidget)(unsafe.Pointer(ptr))) != 0
}

func boolToInt(on bool) int32 {
	if on {
		return 1
	}
	return 0
}

func installWindowMaximizeHook(webview.WebView) {}

func toggleNativeFullscreen(w webview.WebView) bool {
	return setNativeFullscreen(w, !nativeFullscreen(w))
}
