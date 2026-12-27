package dramavid

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func streamTestBox(kind string, payload ...[]byte) []byte {
	size := 8
	for _, part := range payload {
		size += len(part)
	}
	out := make([]byte, size)
	binary.BigEndian.PutUint32(out[:4], uint32(size))
	copy(out[4:8], kind)
	at := 8
	for _, part := range payload {
		at += copy(out[at:], part)
	}
	return out
}

func streamTestMP4() []byte {
	ftyp := streamTestBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[24:26], 1280)
	binary.BigEndian.PutUint16(entry[26:28], 720)
	stsd := streamTestBox("stsd", make([]byte, 8), streamTestBox("avc1", entry))
	stbl := streamTestBox("stbl", stsd)
	minf := streamTestBox("minf", stbl)
	hdlr := streamTestBox("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 12))
	mdia := streamTestBox("mdia", hdlr, minf)
	trak := streamTestBox("trak", mdia)
	moov := streamTestBox("moov", trak)
	mdat := streamTestBox("mdat", make([]byte, 40))
	return append(append(ftyp, moov...), mdat...)
}

func TestStreamCacheHitAndSingleflight(t *testing.T) {
	dir := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: dir, BlockSize: 16, MaxBytes: 1 << 20})
	payload := streamTestMP4()
	total := int64(len(payload))

	var calls int32
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	fetch := func(ctx context.Context, start, end int64) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		once.Do(func() { close(started) })
		<-release
		return append([]byte(nil), payload[start:end+1]...), nil
	}

	const workers = 8
	results := make([][]byte, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = c.ReadBlock(context.Background(), "key-a", 0, total, "", fetch)
		}(i)
	}
	<-started
	close(release)
	wg.Wait()
	c.Flush()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("并发同一 block 上游请求次数 = %d，want 1", got)
	}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err=%v", i, errs[i])
		}
		if !bytes.Equal(results[i], payload[:16]) {
			t.Fatalf("worker %d data mismatch", i)
		}
	}

	// 命中本地后不再访问上游。
	calls = 0
	hit, err := c.ReadBlock(context.Background(), "key-a", 0, total, "", func(context.Context, int64, int64) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return nil, errors.New("should not fetch")
	})
	if err != nil || !bytes.Equal(hit, payload[:16]) {
		t.Fatalf("命中读取失败: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("命中后仍拉取上游 %d 次", got)
	}
}

func TestStreamCacheFinalizeWithDeclaredHeightAllowsMislabeledTier(t *testing.T) {
	root := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: filepath.Join(root, "_stream_cache"), BlockSize: 16, MaxBytes: 1 << 20})
	payload := streamTestMP4()
	total := int64(len(payload))
	count := (total + 15) / 16
	fetch := func(ctx context.Context, start, end int64) ([]byte, error) {
		return append([]byte(nil), payload[start:end+1]...), nil
	}

	// 有上游声明高度 720：1080p 标签的 720p 成品转正应通过。
	finalOK := filepath.Join(root, "_items", "vid-mis", "vid-mis_1080p.mp4")
	for i := int64(0); i < count; i++ {
		if _, err := c.ReadBlockWithDeclaredHeight(context.Background(), "vid-mis|1080p|hevc", i, total, finalOK, 720, fetch); err != nil {
			t.Fatalf("declared block %d: %v", i, err)
		}
	}
	c.Flush()
	got, err := os.ReadFile(finalOK)
	if err != nil {
		t.Fatalf("带声明高度的误标档应转正成功: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("转正成品内容不一致: len=%d want=%d", len(got), len(payload))
	}

	// 无声明高度：同样 720p 内容落盘为 _1080p.mp4 仍必须被严格拒绝。
	finalStrict := filepath.Join(root, "_items", "vid-strict", "vid-strict_1080p.mp4")
	for i := int64(0); i < count; i++ {
		if _, err := c.ReadBlock(context.Background(), "vid-strict|1080p|hevc", i, total, finalStrict, fetch); err != nil {
			t.Fatalf("strict block %d: %v", i, err)
		}
	}
	c.Flush()
	if _, err := os.Stat(finalStrict); !os.IsNotExist(err) {
		t.Fatalf("无上游声明时 720p 不得转正为 1080p: %v", err)
	}
}

func TestStreamCachePromotesCompleteMP4(t *testing.T) {
	root := t.TempDir()
	cacheDir := filepath.Join(root, "_stream_cache")
	c := NewStreamCache(StreamCacheOptions{Dir: cacheDir, BlockSize: 16, MaxBytes: 1 << 20})
	payload := streamTestMP4()
	total := int64(len(payload))
	finalPath := filepath.Join(root, "_items", "vid-1", "vid-1.mp4")
	count := (total + 15) / 16
	for i := int64(0); i < count; i++ {
		idx := i
		block, err := c.ReadBlock(context.Background(), "vid-1|720p|h264", idx, total, finalPath, func(ctx context.Context, start, end int64) ([]byte, error) {
			return append([]byte(nil), payload[start:end+1]...), nil
		})
		if err != nil {
			t.Fatalf("block %d: %v", idx, err)
		}
		if len(block) == 0 {
			t.Fatalf("block %d empty", idx)
		}
	}
	c.Flush()

	got, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("正式成品未生成: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("正式成品内容不一致: %d/%d", len(got), len(payload))
	}
	if !validMP4File(finalPath) {
		t.Fatal("正式成品应通过 MP4 校验")
	}
	// 转正后临时分片应被清理。
	if entries, err := os.ReadDir(cacheDir); err == nil && len(entries) != 0 {
		t.Fatalf("转正后流式缓存目录应清空，仍有 %d 项", len(entries))
	}
}

func TestStreamCacheRejectsInvalidMP4AndKeepsBlocks(t *testing.T) {
	root := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: filepath.Join(root, "_stream_cache"), BlockSize: 16, MaxBytes: 1 << 20})
	payload := bytes.Repeat([]byte("x"), 40)
	finalPath := filepath.Join(root, "bad.mp4")
	for i := int64(0); i < 3; i++ {
		idx := i
		if _, err := c.ReadBlock(context.Background(), "bad", idx, int64(len(payload)), finalPath, func(ctx context.Context, start, end int64) ([]byte, error) {
			return payload[start : end+1], nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	c.Flush()
	if _, err := os.Stat(finalPath); !os.IsNotExist(err) {
		t.Fatalf("非 MP4 不应转正，stat err=%v", err)
	}
}

func TestStreamCacheLRUEvictsLeastRecentlyUsedKey(t *testing.T) {
	root := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: filepath.Join(root, "_stream_cache"), BlockSize: 16, MaxBytes: 32})
	clock := time.Unix(1000, 0)
	var clockMu sync.Mutex
	c.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		clock = clock.Add(d)
		clockMu.Unlock()
	}
	data := bytes.Repeat([]byte("a"), 16)
	var callsA, callsB, callsC int32
	fetchFor := func(counter *int32, b byte) BlockFetcher {
		return func(ctx context.Context, start, end int64) ([]byte, error) {
			atomic.AddInt32(counter, 1)
			return bytes.Repeat([]byte{b}, int(end-start+1)), nil
		}
	}

	read := func(key string, counter *int32, b byte) {
		t.Helper()
		if _, err := c.ReadBlock(context.Background(), key, 0, 32, "", fetchFor(counter, b)); err != nil {
			t.Fatal(err)
		}
		c.Flush()
	}

	read("A", &callsA, 'a')
	advance(time.Second)
	read("B", &callsB, 'b')
	// 再访问一次 A，使 B 成为最久未访问。
	advance(time.Second)
	hit, err := c.ReadBlock(context.Background(), "A", 0, 32, "", fetchFor(&callsA, 'a'))
	if err != nil || !bytes.Equal(hit, data) {
		t.Fatalf("A hit failed: %v", err)
	}
	advance(time.Second)
	read("C", &callsC, 'c') // 总量 48 > 32，应淘汰 B

	if got := atomic.LoadInt32(&callsB); got != 1 {
		t.Fatalf("B initial fetch = %d", got)
	}
	// A 仍命中。
	atomic.StoreInt32(&callsA, 0)
	if _, err := c.ReadBlock(context.Background(), "A", 0, 32, "", fetchFor(&callsA, 'a')); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&callsA); got != 0 {
		t.Fatalf("A 不应被淘汰，重新拉取 %d 次", got)
	}
	// B 被淘汰，重新读取会再次拉取。
	atomic.StoreInt32(&callsB, 0)
	if _, err := c.ReadBlock(context.Background(), "B", 0, 32, "", fetchFor(&callsB, 'b')); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&callsB); got != 1 {
		t.Fatalf("B 应已被淘汰并重新拉取，实际 %d 次", got)
	}
	c.Flush()
}

func TestStreamCacheStateFinalPathImmutableAndIsolated(t *testing.T) {
	root := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: filepath.Join(root, "_stream_cache"), BlockSize: 16, MaxBytes: 1 << 20})
	c.mu.Lock()
	stA := c.stateLocked("same-key", 128, filepath.Join(root, "a.mp4"))
	stB := c.stateLocked("same-key", 128, filepath.Join(root, "b.mp4"))
	stA2 := c.stateLocked("same-key", 128, filepath.Join(root, "a.mp4"))
	c.mu.Unlock()
	if stA != stA2 {
		t.Fatalf("相同 key/finalPath/total 应复用同一个 state")
	}
	if stA == stB {
		t.Fatalf("不同 finalPath 不应共用 state（旧实现会覆盖 finalPath 导致串写）")
	}
	if stA.finalPath != filepath.Join(root, "a.mp4") || stB.finalPath != filepath.Join(root, "b.mp4") {
		t.Fatalf("finalPath 被意外改写: A=%q B=%q", stA.finalPath, stB.finalPath)
	}
	if stA.dir == stB.dir {
		t.Fatalf("不同 finalPath 的 state 应使用不同分片目录: %q", stA.dir)
	}
}

func TestStreamCacheConcurrentDifferentFinalPathIsolated(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "_stream_cache")
	c := NewStreamCache(StreamCacheOptions{Dir: dir, BlockSize: 16, MaxBytes: 1 << 20})
	payloadA := streamTestMP4()
	payloadB := append([]byte(nil), payloadA...)
	payloadB[len(payloadB)-1] ^= 0x5A
	finalA := filepath.Join(root, "_items", "vid", "a.mp4")
	finalB := filepath.Join(root, "_items", "vid", "b.mp4")
	total := int64(len(payloadA))
	count := (total + 15) / 16

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	fetchFor := func(payload []byte) BlockFetcher {
		var once sync.Once
		return func(ctx context.Context, start, end int64) ([]byte, error) {
			once.Do(func() {
				started <- struct{}{}
				<-release
			})
			return append([]byte(nil), payload[start:end+1]...), nil
		}
	}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	run := func(i int, final string, payload []byte) {
		defer wg.Done()
		fetch := fetchFor(payload)
		for idx := int64(0); idx < count; idx++ {
			if _, err := c.ReadBlock(context.Background(), "vid-1|720p|h264", idx, total, final, fetch); err != nil {
				errs[i] = err
				return
			}
		}
	}
	wg.Add(2)
	go run(0, finalA, payloadA)
	go run(1, finalB, payloadB)
	<-started
	<-started
	close(release)
	wg.Wait()
	c.Flush()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发请求 %d 失败: %v", i, err)
		}
	}
	gotA, err := os.ReadFile(finalA)
	if err != nil {
		t.Fatalf("finalA 未生成: %v", err)
	}
	if !bytes.Equal(gotA, payloadA) {
		t.Fatalf("finalA 内容被串写: got=%d want=%d", len(gotA), len(payloadA))
	}
	gotB, err := os.ReadFile(finalB)
	if err != nil {
		t.Fatalf("finalB 未生成: %v", err)
	}
	if !bytes.Equal(gotB, payloadB) {
		t.Fatalf("finalB 内容被串写: got=%d want=%d", len(gotB), len(payloadB))
	}
	if !validMP4File(finalA) || !validMP4File(finalB) {
		t.Fatalf("两个成品都应通过 MP4 校验")
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("转正后流式缓存目录应清空，仍有 %d 项", len(entries))
	}
}

func TestStreamCacheFlightWaitHonorsContextCancel(t *testing.T) {
	root := t.TempDir()
	c := NewStreamCache(StreamCacheOptions{Dir: filepath.Join(root, "_stream_cache"), BlockSize: 16, MaxBytes: 1 << 20})
	payload := streamTestMP4()
	total := int64(len(payload))
	finalPath := filepath.Join(root, "out.mp4")
	started := make(chan struct{})
	release := make(chan struct{})
	leaderDone := make(chan error, 1)
	go func() {
		_, err := c.ReadBlock(context.Background(), "cancel-key", 0, total, finalPath, func(ctx context.Context, start, end int64) ([]byte, error) {
			close(started)
			<-release
			return append([]byte(nil), payload[start:end+1]...), nil
		})
		leaderDone <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := c.ReadBlock(ctx, "cancel-key", 0, total, finalPath, func(ctx context.Context, start, end int64) ([]byte, error) {
		t.Error("等待中的请求不应再发 fetch")
		return nil, errors.New("unexpected fetch")
	})
	elapsed := time.Since(begin)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("等待 flight 应随 ctx 取消返回，得到 err=%v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("ctx 取消后等待过久: %v", elapsed)
	}
	close(release)
	if err := <-leaderDone; err != nil {
		t.Fatalf("leader 请求失败: %v", err)
	}
	c.Flush()
}

func TestMoovCachePrefetchIdempotentAndConcurrent(t *testing.T) {
	payload := streamTestMP4()
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		start, end, partial, ok := parseTestRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	if err := PrefetchMoov(context.Background(), srv.URL); err != nil {
		t.Fatalf("prefetch: %v", err)
	}
	before := atomic.LoadInt32(&requests)
	if before == 0 {
		t.Fatal("首次预热应请求上游")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := PrefetchMoov(context.Background(), srv.URL); err != nil {
				t.Errorf("concurrent prefetch: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&requests); got != before {
		t.Fatalf("缓存命中后并发预热不应再请求上游，%d -> %d", before, got)
	}
	info, err := LoadMoov(context.Background(), srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if info.Total != int64(len(payload)) || info.Base == 0 {
		t.Fatalf("尾部 moov 解析错误: %+v", info)
	}
}

func parseTestRange(header string, total int64) (start, end int64, partial, ok bool) {
	if header == "" {
		return 0, total - 1, false, true
	}
	var a, b int64
	if _, err := fmt.Sscanf(header, "bytes=%d-%d", &a, &b); err != nil {
		return 0, 0, false, false
	}
	if a < 0 || b < a {
		return 0, 0, false, false
	}
	if b >= total {
		b = total - 1
	}
	return a, b, true, true
}
