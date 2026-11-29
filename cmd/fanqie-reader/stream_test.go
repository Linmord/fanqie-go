package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestStreamAudioReadsWhileDownloading 验证「边下边听」的核心承诺：
// 服务端只吐出前 4 字节并挂住，读操作也必须立刻拿到这 4 字节，而不是等下载完成。
func TestStreamAudioReadsWhileDownloading(t *testing.T) {
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("AAAA"))
		w.(http.Flusher).Flush()
		<-gate // 后半段故意不发送
		_, _ = w.Write([]byte("BBBB"))
	}))
	defer srv.Close()

	s := newStreamAudio(srv.URL) // 若这里同步等待下载，测试会超时

	type readResult struct {
		n    int
		err  error
		data string
	}
	done := make(chan readResult, 1)
	go func() {
		buf := make([]byte, 4)
		n, err := io.ReadFull(s, buf)
		done <- readResult{n: n, err: err, data: string(buf[:n])}
	}()

	select {
	case got := <-done:
		if got.err != nil || got.n != 4 || got.data != "AAAA" {
			t.Fatalf("首批读取错误: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("下载未完成时读取被阻塞——边下边听失效")
	}

	if s.Complete() {
		t.Error("此时下载不应已完成")
	}
	if got := s.Downloaded(); got < 4 {
		t.Errorf("已下载字节数应至少 4，得到 %d", got)
	}

	// 放行后半段，剩余内容应能读完
	release()
	rest, err := io.ReadAll(s)
	if err != nil {
		t.Fatalf("读取剩余内容失败: %v", err)
	}
	if string(rest) != "BBBB" {
		t.Errorf("剩余内容应为 BBBB，得到 %q", rest)
	}
}

// TestStreamAudioSeek 允许在已下载范围内回退定位（解码器跳过 ID3 会用到）。
func TestStreamAudioSeek(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()

	s := newStreamAudio(srv.URL)
	buf := make([]byte, 4)
	if _, err := io.ReadFull(s, buf); err != nil {
		t.Fatalf("首次读取失败: %v", err)
	}
	if pos, err := s.Seek(2, io.SeekStart); err != nil || pos != 2 {
		t.Fatalf("定位失败: pos=%d err=%v", pos, err)
	}
	again := make([]byte, 3)
	if _, err := io.ReadFull(s, again); err != nil {
		t.Fatalf("定位后读取失败: %v", err)
	}
	if string(again) != "234" {
		t.Errorf("定位后应读到 234，得到 %q", again)
	}
}
