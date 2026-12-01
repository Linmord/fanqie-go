//go:build windows

package main

import (
	_ "embed"
	"encoding/binary"
	"syscall"
	"unsafe"

	webview "github.com/webview/webview_go"
)

// webview 建窗口时把窗口类图标写死成系统的默认图标（IDI_APPLICATION），
// 所以即使 exe 自己带图标资源，标题栏和任务栏看到的还是那张空白页。
// 这里在建完窗口后手动给窗口发 WM_SETICON，把图标换成 app.ico。

//go:embed app.ico
var appIconData []byte

var (
	iconUser32   = syscall.NewLazyDLL("user32.dll")
	procSendMsg  = iconUser32.NewProc("SendMessageW")
	procCreateIc = iconUser32.NewProc("CreateIconFromResourceEx")
	procGetMetr  = iconUser32.NewProc("GetSystemMetrics")
)

const (
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1

	smCXIcon    = 11
	smCYIcon    = 12
	smCXSmIcon  = 49
	smCYSmIcon  = 50

	// 0x00030000 是图标资源的版本号，LoadIcon/CreateIconFromResourceEx 都要它
	iconResVersion = 0x00030000
)

// applyWindowIcon 给窗口换图标。调用点在建完窗口、进消息循环之前，此时就在 UI 线程上，
// 直接 SendMessage 即可；走 webview 的 Dispatch 反而要等消息循环转起来，图标会先闪一下默认图。
func applyWindowIcon(w webview.WebView) {
	hwnd := w.Window()
	if hwnd == nil {
		return
	}
	big := makeIcon(metric(smCXIcon), metric(smCYIcon))
	small := makeIcon(metric(smCXSmIcon), metric(smCYSmIcon))
	if big != 0 {
		sendMessage(hwnd, wmSetIcon, iconBig, big)
	}
	if small != 0 {
		sendMessage(hwnd, wmSetIcon, iconSmall, small)
	}
}

func metric(index int) int {
	r, _, _ := procGetMetr.Call(uintptr(index))
	if r == 0 {
		return 32
	}
	return int(r)
}

// makeIcon 从内嵌的 ico 里挑一张最接近请求尺寸的图，做成 HICON。
// 找不到就返回 0，调用方跳过即可（窗口继续用默认图标）。
func makeIcon(wantW, wantH int) uintptr {
	img, ok := pickIconImage(appIconData, wantW, wantH)
	if !ok {
		return 0
	}
	h, _, _ := procCreateIc.Call(
		uintptr(unsafe.Pointer(&img[0])),
		uintptr(len(img)),
		1, // fIcon
		uintptr(iconResVersion),
		uintptr(wantW),
		uintptr(wantH),
		0, // LR_DEFAULTCOLOR
	)
	return h
}

// pickIconImage 从 ico 文件里挑尺寸最贴近的一张，返回那张图的原始字节。
// ico 是「6 字节头 + 每张 16 字节目录 + 各自的位图数据」，位图可以是 DIB 也可以是 PNG，
// CreateIconFromResourceEx 两种都认。
func pickIconImage(ico []byte, wantW, wantH int) ([]byte, bool) {
	if len(ico) < 6 || binary.LittleEndian.Uint16(ico[0:2]) != 0 {
		return nil, false
	}
	n := int(binary.LittleEndian.Uint16(ico[4:6]))
	if n <= 0 || len(ico) < 6+n*16 {
		return nil, false
	}
	want := wantW
	if wantH > want {
		want = wantH
	}

	bestScore := 1 << 30
	var best []byte
	for i := 0; i < n; i++ {
		off := 6 + i*16
		// 宽高是单字节，0 表示 256
		w := int(ico[off])
		h := int(ico[off+1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		size := int(binary.LittleEndian.Uint32(ico[off+8 : off+12]))
		dataOff := int(binary.LittleEndian.Uint32(ico[off+12 : off+16]))
		if size <= 0 || dataOff <= 0 || dataOff+size > len(ico) {
			continue
		}
		// 优先要够大的（缩小比放大好看），同样够大时取最小的那个
		score := w
		if w < want {
			score = 10000 - w // 小于目标尺寸的排后面
		} else {
			score = w - want
		}
		if score < bestScore {
			bestScore = score
			best = ico[dataOff : dataOff+size]
		}
	}
	if best == nil {
		return nil, false
	}
	return best, true
}

func sendMessage(hwnd unsafe.Pointer, msg, wparam, lparam uintptr) {
	procSendMsg.Call(uintptr(hwnd), msg, wparam, lparam)
}
