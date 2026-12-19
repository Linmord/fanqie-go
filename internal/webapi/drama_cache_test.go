package webapi

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fanqie-go/internal/fcutil"
)

func resetDramaModelCacheForTest() {
	dramaModelMu.Lock()
	dramaModels = make(map[string]dramaModelEntry)
	dramaModelLoaded = ""
	dramaModelMu.Unlock()
}

func TestDramaModelCacheSingleflightAndPersistentReload(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	resetDramaModelCacheForTest()

	cacheKey := "singleflight-test-video|"
	expire := time.Now().Add(time.Hour).Unix()
	var calls atomic.Int32
	start := make(chan struct{})
	const workers = 12
	results := make(chan dramaURL, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			u, err := loadDramaModelFrom(cacheKey, "test|"+cacheKey, func() (dramaURL, error) {
				calls.Add(1)
				time.Sleep(40 * time.Millisecond)
				return dramaURL{
					url: "https://example.test/video.mp4", expireAt: expire,
					width: 1280, height: 720, quality: "720p",
				}, nil
			})
			if err != nil {
				errs <- err
				return
			}
			results <- u
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Fatal(err)
	}
	count := 0
	for u := range results {
		count++
		if u.url != "https://example.test/video.mp4" || u.expireAt != expire {
			t.Fatalf("unexpected cached url: %+v", u)
		}
	}
	if count != workers || calls.Load() != 1 {
		t.Fatalf("results=%d loader calls=%d, want %d and 1", count, calls.Load(), workers)
	}

	dramaModelMu.Lock()
	dramaModels = make(map[string]dramaModelEntry)
	dramaModelLoaded = ""
	dramaModelMu.Unlock()
	reloaded, err := loadDramaModelFrom(cacheKey, "reload", func() (dramaURL, error) {
		return dramaURL{}, errors.New("loader should not be called after persistent reload")
	})
	if err != nil {
		t.Fatalf("persistent reload failed: %v", err)
	}
	if reloaded.width != 1280 || reloaded.height != 720 || reloaded.quality != "720p" {
		t.Fatalf("persistent fields lost: %+v", reloaded)
	}

	ForgetDramaModel("singleflight-test-video")
	dramaModelMu.Lock()
	dramaModels = make(map[string]dramaModelEntry)
	dramaModelLoaded = ""
	dramaModelMu.Unlock()
	if _, err := loadDramaModelFrom(cacheKey, "after-forget", func() (dramaURL, error) {
		return dramaURL{}, errors.New("cache should be empty after forget")
	}); err == nil {
		t.Fatal("ForgetDramaModel should also remove the persisted entry")
	}
}

func TestDramaModelCacheReusesOtherQuality(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	resetDramaModelCacheForTest()
	now := time.Now()
	base := dramaURL{
		url: "https://example.test/720.mp4", backup: "https://example.test/720-b.mp4",
		expireAt: now.Add(time.Hour).Unix(), width: 1280, height: 720,
		quality: "720p", spadeA: "spade-720", kid: "kid-720",
		resolutions: []dramaResolution{
			{
				label: "720p", width: 1280, height: 720, codec: "bytevc1",
				url: "https://example.test/720.mp4", backup: "https://example.test/720-b.mp4",
				spadeA: "spade-720", kid: "kid-720",
			},
			{
				label: "1080p", width: 1920, height: 1080, codec: "bytevc1",
				url: "https://example.test/1080.mp4", backup: "https://example.test/1080-b.mp4",
				spadeA: "spade-1080", kid: "kid-1080",
			},
		},
	}
	dramaModelMu.Lock()
	ensureDramaModelCacheLocked()
	dramaModels["video-1|"] = dramaModelEntry{url: base, at: now}
	dramaModelMu.Unlock()

	got, ok := cachedDramaModel("video-1|1080p", now)
	if !ok {
		t.Fatal("1080p should be derived from the cached default model")
	}
	if got.url != "https://example.test/1080.mp4" || got.backup != "https://example.test/1080-b.mp4" ||
		got.spadeA != "spade-1080" || got.kid != "kid-1080" || got.width != 1920 || got.height != 1080 {
		t.Fatalf("wrong derived quality: %+v", got)
	}

	resetDramaModelCacheForTest()
	dramaModelMu.Lock()
	ensureDramaModelCacheLocked()
	dramaModels["video-2|"] = dramaModelEntry{
		url: dramaURL{
			url: "https://example.test/direct.mp4", direct: true,
			expireAt: now.Add(time.Hour).Unix(),
		},
		at: now,
	}
	dramaModelMu.Unlock()
	if got, ok := cachedDramaModel("video-2|1080p", now); ok {
		t.Fatalf("explicit quality must not borrow a single direct source: %+v", got)
	}
	direct, ok := cachedDramaModel("video-2|", now)
	if !ok || direct.url != "https://example.test/direct.mp4" || !direct.direct {
		t.Fatalf("auto/direct source should still be reused for the default key: %+v ok=%v", direct, ok)
	}
}
