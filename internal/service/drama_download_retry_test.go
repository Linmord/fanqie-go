package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

type dramaRetryTestEnv struct {
	t       *testing.T
	s       *Service
	videoID string
	quality string
	key     string
	runID   uint64

	fetchCalls    atomic.Int32
	downloadCalls atomic.Int32
	urlsMu        sync.Mutex
	urls          []string
}

func newDramaRetryTestEnv(t *testing.T) *dramaRetryTestEnv {
	t.Helper()
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	oldMax := dramaRetryMaxAttempts
	oldBase := dramaRetryBaseDelay
	oldMaxDelay := dramaRetryMaxDelay
	oldJitter := dramaRetryJitter
	oldMaxRetryAfter := dramaRetryMaxRetryAfter
	oldCancelPoll := dramaRetryCancelPoll
	t.Cleanup(func() {
		fcutil.SetRoot(prevRoot)
		dramaRetryMaxAttempts = oldMax
		dramaRetryBaseDelay = oldBase
		dramaRetryMaxDelay = oldMaxDelay
		dramaRetryJitter = oldJitter
		dramaRetryMaxRetryAfter = oldMaxRetryAfter
		dramaRetryCancelPoll = oldCancelPoll
	})

	const videoID = "7692402569892596760"
	const quality = "720p"
	env := &dramaRetryTestEnv{
		t:       t,
		s:       &Service{},
		videoID: videoID,
		quality: quality,
		key:     dramaDownloadKey(videoID, quality),
		runID:   1,
	}
	env.s.dramaDownloads = map[string]dramaDownloadState{}
	env.s.dramaDownloadQueue = make(chan dramaDownloadQueueItem, 8)
	env.s.dramaTranscodeQueue = make(chan dramaDownloadQueueItem, 8)
	now := time.Now().UnixMilli()
	env.s.dramaDownloads[env.key] = dramaDownloadState{
		videoID: videoID, quality: quality, runID: env.runID,
		state: "queued", stage: "queued", percent: 0,
		startedAt: now, updatedAt: now,
	}
	env.setRetry(4, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)

	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		n := env.fetchCalls.Add(1)
		url := fmt.Sprintf("https://cdn.example/episode-%d.mp4", n)
		env.urlsMu.Lock()
		env.urls = append(env.urls, url)
		env.urlsMu.Unlock()
		return webapi.DramaSource{VideoID: videoID, Quality: "720p", URL: url}, nil
	}
	env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		n := env.downloadCalls.Add(1)
		progress(100, 2048, 2048)
		return writeFakeDramaEnc(dir, n)
	}
	return env
}

func (e *dramaRetryTestEnv) setRetry(maxAttempts int, base, maxDelay time.Duration, jitter float64, maxRetryAfter, cancelPoll time.Duration) {
	dramaRetryMaxAttempts = maxAttempts
	dramaRetryBaseDelay = base
	dramaRetryMaxDelay = maxDelay
	dramaRetryJitter = jitter
	dramaRetryMaxRetryAfter = maxRetryAfter
	dramaRetryCancelPoll = cancelPoll
}

func (e *dramaRetryTestEnv) state() dramaDownloadState {
	e.s.dramaDownloadMu.Lock()
	defer e.s.dramaDownloadMu.Unlock()
	return e.s.dramaDownloads[e.key]
}

func (e *dramaRetryTestEnv) urlsCopy() []string {
	e.urlsMu.Lock()
	defer e.urlsMu.Unlock()
	return append([]string(nil), e.urls...)
}

func writeFakeDramaEnc(dir string, n int32) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("fake-%d.enc", n))
	if err := os.WriteFile(path, make([]byte, 2048), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func TestPrepareDramaDownloadRetriesTransientDownloadAndRefetches(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		n := env.downloadCalls.Add(1)
		if n <= 2 {
			return "", errors.New("timeout")
		}
		progress(100, 2048, 2048)
		return writeFakeDramaEnc(dir, n)
	}

	env.s.prepareDramaDownload(env.key, env.runID)

	if got := env.fetchCalls.Load(); got != 3 {
		t.Fatalf("fetchCalls = %d，想要 3（每次重试都重新取址）", got)
	}
	if got := env.downloadCalls.Load(); got != 3 {
		t.Fatalf("downloadCalls = %d，想要 3", got)
	}
	urls := env.urlsCopy()
	if len(urls) != 3 {
		t.Fatalf("取址 URL 数量 = %d", len(urls))
	}
	seen := map[string]bool{}
	for _, u := range urls {
		if seen[u] {
			t.Fatalf("重试复用了旧直链: %v", urls)
		}
		seen[u] = true
	}
	st := env.state()
	if st.state != "waiting_transcode" {
		t.Fatalf("state = %q (err=%q)，想要 waiting_transcode", st.state, st.err)
	}
	if st.err != "" {
		t.Fatalf("成功后不应有 err: %q", st.err)
	}
	if st.endedAt == 0 && st.updatedAt == 0 {
		t.Fatalf("状态时间未更新: %+v", st)
	}
	select {
	case item := <-env.s.dramaTranscodeQueue:
		if item.key != env.key || item.runID != env.runID {
			t.Fatalf("转码队列项不对: %+v", item)
		}
	default:
		t.Fatal("成功后应进入转码队列")
	}
}

func TestPrepareDramaDownloadRetriesFetchTransientThenSucceeds(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(6, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)
	defaultFetch := env.s.dramaSourceFetch
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		n := env.fetchCalls.Add(1)
		if n >= 2 {
			if st := env.state(); st.state != "downloading" || st.err != "" {
				t.Errorf("第 %d 次取址时状态应为 downloading 且无最终错误，实际 state=%q err=%q", n, st.state, st.err)
			}
		}
		if n <= 4 {
			return webapi.DramaSource{}, errors.New("官网公开取址被限流（HTTP 429）")
		}
		env.fetchCalls.Add(-1)
		return defaultFetch(videoID, quality, hevcNative)
	}

	env.s.prepareDramaDownload(env.key, env.runID)

	if got := env.fetchCalls.Load(); got != 5 {
		t.Fatalf("fetchCalls = %d，想要 5（失败 4 次后退避重试成功）", got)
	}
	if got := env.downloadCalls.Load(); got != 1 {
		t.Fatalf("downloadCalls = %d，想要 1", got)
	}
	if st := env.state(); st.state != "waiting_transcode" {
		t.Fatalf("state = %q (err=%q)", st.state, st.err)
	}
}

func TestPrepareDramaDownloadPermanentFailsFast(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(6, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		return webapi.DramaSource{}, errors.New("播放信息接口返回 code=101121 短剧不存在")
	}

	env.s.prepareDramaDownload(env.key, env.runID)

	if got := env.fetchCalls.Load(); got != 1 {
		t.Fatalf("fetchCalls = %d，想要 1（永久不可播不重试）", got)
	}
	if got := env.downloadCalls.Load(); got != 0 {
		t.Fatalf("downloadCalls = %d，想要 0", got)
	}
	st := env.state()
	if st.state != "error" {
		t.Fatalf("state = %q，想要 error", st.state)
	}
	if !strings.Contains(st.err, "101121") {
		t.Fatalf("错误文案应保留原始原因: %q", st.err)
	}
	if strings.Contains(st.err, "限流") {
		t.Fatalf("永久不可播不应提示限流: %q", st.err)
	}
}

func TestPrepareDramaDownloadExhaustedTransientError(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(3, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		return webapi.DramaSource{}, errors.New("官网公开取址被限流（HTTP 429）")
	}

	env.s.prepareDramaDownload(env.key, env.runID)

	if got := env.fetchCalls.Load(); got != 3 {
		t.Fatalf("fetchCalls = %d，想要 3", got)
	}
	if got := env.downloadCalls.Load(); got != 0 {
		t.Fatalf("downloadCalls = %d，想要 0", got)
	}
	st := env.state()
	if st.state != "error" {
		t.Fatalf("state = %q，想要 error", st.state)
	}
	for _, want := range []string{"片方接口限流或网络超时", "共尝试 3 次", "429"} {
		if !strings.Contains(st.err, want) {
			t.Errorf("错误文案 %q 缺少 %q", st.err, want)
		}
	}
}

func TestPrepareDramaDownloadOldRunDoesNotClobberNewRun(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(6, 200*time.Millisecond, 400*time.Millisecond, 0, 100*time.Millisecond, 5*time.Millisecond)
	fetchStarted := make(chan struct{}, 1)
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		select {
		case fetchStarted <- struct{}{}:
		default:
		}
		return webapi.DramaSource{}, errors.New("timeout")
	}

	done := make(chan struct{})
	start := time.Now()
	go func() {
		env.s.prepareDramaDownload(env.key, env.runID)
		close(done)
	}()
	select {
	case <-fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("取址钩子没有被调用")
	}
	time.Sleep(15 * time.Millisecond)
	// 模拟同一集被新的 runID 重新排队：旧任务必须自行退出，不能覆盖新状态。
	env.s.dramaDownloadMu.Lock()
	st := env.s.dramaDownloads[env.key]
	st.runID = 2
	st.state = "queued"
	st.stage = "queued"
	st.err = ""
	env.s.dramaDownloads[env.key] = st
	env.s.dramaDownloadMu.Unlock()

	select {
	case <-done:
	case <-time.After(400 * time.Millisecond):
		t.Fatal("旧 runID 没有在退避检查中及时退出")
	}
	if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
		t.Fatalf("旧 runID 退出耗时 %v，未及时感知被替换", elapsed)
	}
	if got := env.fetchCalls.Load(); got != 1 {
		t.Fatalf("旧 runID 不应继续取址，fetchCalls = %d", got)
	}
	st = env.state()
	if st.runID != 2 || st.state != "queued" || st.err != "" {
		t.Fatalf("旧任务覆盖了新 run 的状态: %+v", st)
	}
}

func TestPrepareDramaDownloadCancelInterruptsBackoff(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(6, 1*time.Second, 2*time.Second, 0, 100*time.Millisecond, 5*time.Millisecond)
	fetchStarted := make(chan struct{}, 1)
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		select {
		case fetchStarted <- struct{}{}:
		default:
		}
		return webapi.DramaSource{}, errors.New("timeout")
	}

	done := make(chan struct{})
	start := time.Now()
	go func() {
		env.s.prepareDramaDownload(env.key, env.runID)
		close(done)
	}()
	select {
	case <-fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("取址钩子没有被调用")
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := env.s.CancelDramaDownload(env.videoID, env.quality); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	select {
	case <-done:
	case <-time.After(400 * time.Millisecond):
		t.Fatal("取消没有及时中断退避等待")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("取消耗时 %v，说明仍在睡完整 1s 退避", elapsed)
	}
	if got := env.fetchCalls.Load(); got != 1 {
		t.Fatalf("取消后退避期间不应继续取址，fetchCalls = %d", got)
	}
	if got := env.downloadCalls.Load(); got != 0 {
		t.Fatalf("downloadCalls = %d，想要 0", got)
	}
	st := env.state()
	if st.state != "canceled" {
		t.Fatalf("state = %q，想要 canceled", st.state)
	}
	if st.err != "" {
		t.Fatalf("取消不应写入失败原因: %q", st.err)
	}
}

func TestPrepareDramaVideoQualityOnceReusesBackoffPolicy(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(2, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		return webapi.DramaSource{}, errors.New("官网公开取址被限流（HTTP 429）")
	}

	var stages []string
	_, err := env.s.prepareDramaVideoQualityOnce(env.videoID, env.quality, env.key, func(stage string, percent int) {
		stages = append(stages, stage)
	})
	if err == nil {
		t.Fatal("连续限流应返回错误")
	}
	if got := env.fetchCalls.Load(); got != 2 {
		t.Fatalf("fetchCalls = %d，想要 2", got)
	}
	for _, want := range []string{"片方接口限流或网络超时", "共尝试 2 次", "429"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误文案 %q 缺少 %q", err.Error(), want)
		}
	}
	foundError := false
	for _, s := range stages {
		if s == "error" {
			foundError = true
		}
	}
	if !foundError {
		t.Fatalf("失败后应上报 error 阶段，实际 stages=%v", stages)
	}
}

func TestPrepareDramaDownloadPermanentDownloadFailsWithoutRetry(t *testing.T) {
	env := newDramaRetryTestEnv(t)
	env.setRetry(6, 2*time.Millisecond, 8*time.Millisecond, 0, 100*time.Millisecond, 1*time.Millisecond)
	env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		env.downloadCalls.Add(1)
		return "", errors.New("下载片源失败（uTLS: 下载地址协议不对；Go: 下载片源失败: HTTP 404)")
	}

	env.s.prepareDramaDownload(env.key, env.runID)

	if got := env.fetchCalls.Load(); got != 1 {
		t.Fatalf("fetchCalls = %d，想要 1（永久错误不重新取址）", got)
	}
	if got := env.downloadCalls.Load(); got != 1 {
		t.Fatalf("downloadCalls = %d，想要 1（永久错误不重试）", got)
	}
	st := env.state()
	if st.state != "error" {
		t.Fatalf("state = %q，想要 error", st.state)
	}
	if !strings.Contains(st.err, "HTTP 404") {
		t.Fatalf("应保留原始永久错误原因: %q", st.err)
	}
	if strings.Contains(st.err, "限流") || strings.Contains(st.err, "共尝试 6 次") {
		t.Fatalf("永久错误不应按限流重试报告: %q", st.err)
	}
}
