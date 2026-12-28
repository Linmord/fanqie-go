//go:build windows

package main

import "testing"

func TestBorderlessWindowStyleClearsFrameAndStates(t *testing.T) {
	// 正常带框窗口样式
	normal := uintptr(0x14CF0000)
	got := borderlessWindowStyle(normal)
	want := uintptr(0x14000000) // 保留 WS_VISIBLE | WS_CLIPSIBLINGS
	if got != want {
		t.Fatalf("borderlessWindowStyle(0x%X) = 0x%X, want 0x%X", normal, got, want)
	}

	// 已最大化窗口：保存的样式含 WS_MAXIMIZE(0x01000000)，进入全屏时必须一并清掉
	maximized := uintptr(0x15CF0000)
	if got := borderlessWindowStyle(maximized); got&fqWSMaximize != 0 {
		t.Fatalf("borderlessWindowStyle kept WS_MAXIMIZE: 0x%X", got)
	}
	if got := borderlessWindowStyle(maximized); got != want {
		t.Fatalf("borderlessWindowStyle(maximized) = 0x%X, want 0x%X", got, want)
	}

	// 最小化状态位也应清掉，并保留可见位
	minimized := uintptr(0x34CF0000)
	if got := borderlessWindowStyle(minimized); got != want {
		t.Fatalf("borderlessWindowStyle(minimized) = 0x%X, want 0x%X", got, want)
	}
}

func TestWindowProcNCDestroyCleansHookMap(t *testing.T) {
	hwnd := uintptr(0x1234)
	other := uintptr(0x5678)
	fqHookMu.Lock()
	fqHooks[hwnd] = fqWndHook{orig: 0}
	fqHooks[other] = fqWndHook{orig: 0}
	fqHookMu.Unlock()
	t.Cleanup(func() {
		fqHookMu.Lock()
		delete(fqHooks, hwnd)
		delete(fqHooks, other)
		fqHookMu.Unlock()
	})

	_ = fqWindowProc(hwnd, fqWMNCDestroy, 0, 0)

	fqHookMu.Lock()
	_, still := fqHooks[hwnd]
	_, otherStill := fqHooks[other]
	fqHookMu.Unlock()
	if still {
		t.Fatal("WM_NCDESTROY 后应删除 fqHooks[hwnd]，避免泄漏与 HWND 复用跳过子类化")
	}
	if !otherStill {
		t.Fatal("不应误删其他 HWND 的钩子条目")
	}
}

func TestWindowProcNCDestroyCleansSavedSnapshot(t *testing.T) {
	hwnd := uintptr(0x2345)
	other := uintptr(0x6789)
	fqMu.Lock()
	fqSaved[hwnd] = &fqWindow{style: 0x14CF0000}
	fqSaved[other] = &fqWindow{style: 0x14CF0000}
	fqMu.Unlock()
	t.Cleanup(func() {
		fqMu.Lock()
		delete(fqSaved, hwnd)
		delete(fqSaved, other)
		fqMu.Unlock()
	})

	_ = fqWindowProc(hwnd, fqWMNCDestroy, 0, 0)

	fqMu.Lock()
	_, still := fqSaved[hwnd]
	_, otherStill := fqSaved[other]
	fqMu.Unlock()
	if still {
		t.Fatal("WM_NCDESTROY 后应删除 fqSaved[hwnd]，避免 HWND 复用后把普通窗口当成全屏")
	}
	if !otherStill {
		t.Fatal("不应误删其他 HWND 的全屏快照")
	}
}

func TestFullscreenSnapshotIsPerWindow(t *testing.T) {
	first := uintptr(0x1111)
	second := uintptr(0x2222)
	fqMu.Lock()
	fqSaved[first] = &fqWindow{style: 0x14CF0000}
	delete(fqSaved, second)
	firstWouldExit := fqToggleWouldExitLocked(first)
	secondWouldExit := fqToggleWouldExitLocked(second)
	// 第二个窗口进入全屏不能覆盖第一个窗口的快照
	fqSaved[second] = &fqWindow{style: 0x14CF0000, x: 100, y: 100, cx: 800, cy: 600}
	savedFirst := fqSaved[first]
	fqMu.Unlock()
	t.Cleanup(func() {
		fqMu.Lock()
		delete(fqSaved, first)
		delete(fqSaved, second)
		fqMu.Unlock()
	})

	if !firstWouldExit {
		t.Fatal("已记录快照的窗口应走退出分支")
	}
	if secondWouldExit {
		t.Fatal("未记录快照的同进程另一窗口不应被当成全屏")
	}
	if savedFirst == nil || savedFirst.style != 0x14CF0000 {
		t.Fatal("第二个窗口的进入不应覆盖第一个窗口的快照")
	}
}
