package service

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func TestDramaNextVideoIDsSkipsLockedAndLimitsWindow(t *testing.T) {
	play := map[string]any{
		"index": 1,
		"episodes": []any{
			map[string]any{"index": 1, "videoId": "ep-1", "needUnlock": false},
			map[string]any{"index": 2, "videoId": "ep-2", "needUnlock": false},
			map[string]any{"index": 3, "videoId": "ep-3", "needUnlock": true},
			map[string]any{"index": 4, "videoId": "ep-4", "needUnlock": false},
			map[string]any{"index": 5, "videoId": "ep-5", "needUnlock": false},
			map[string]any{"index": 6, "videoId": "ep-6", "needUnlock": false},
		},
	}
	got := dramaNextVideoIDs(play, 3)
	want := []string{"ep-2", "ep-4", "ep-5"}
	if len(got) != len(want) {
		t.Fatalf("dramaNextVideoIDs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dramaNextVideoIDs = %v, want %v", got, want)
		}
	}
	if first := dramaNextVideoID(play); first != "ep-2" {
		t.Fatalf("dramaNextVideoID = %q, want ep-2", first)
	}
}

func TestWarmDramaOneConcurrentDedupe(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	var sourceCalls, hookCalls int32
	s := &Service{}
	s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		atomic.AddInt32(&sourceCalls, 1)
		return webapi.DramaSource{VideoID: videoID, Quality: "720p", Direct: true}, nil
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	s.SetDramaWarmHook(func(videoID, quality string, src webapi.DramaSource) {
		atomic.AddInt32(&hookCalls, 1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	})

	const workers = 8
	gate := make(chan struct{})
	done := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			s.warmDramaOne("warm-dedupe-video", "720p")
			done <- struct{}{}
		}()
	}
	close(gate)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("warm hook 未启动")
	}
	for i := 1; i < workers; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("并发重复预热请求未及时被去重返回")
		}
	}
	close(release)
	<-done
	wg.Wait()
	if got := atomic.LoadInt32(&hookCalls); got != 1 {
		t.Fatalf("并发同一集预热 hook 调用 %d 次，want 1", got)
	}
	if got := atomic.LoadInt32(&sourceCalls); got != 1 {
		t.Fatalf("并发同一集取片源 %d 次，want 1", got)
	}
}
