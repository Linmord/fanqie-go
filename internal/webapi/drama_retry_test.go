package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fanqie-go/internal/fcutil"
)

type fakeDramaPlayAPI struct {
	v5   func(videoID string) (string, error)
	play func(videoID, cookie string) (string, error)
	once func(videoID, cookie string) (string, error)

	v5Calls   int
	playCalls int
	onceCalls int
}

func (f *fakeDramaPlayAPI) VideoPlayV5(videoID string) (string, error) {
	f.v5Calls++
	if f.v5 != nil {
		return f.v5(videoID)
	}
	return "", errors.New("APP 接口返回 HTTP 503")
}

func (f *fakeDramaPlayAPI) VideoPlay(videoID, cookie string) (string, error) {
	f.playCalls++
	if f.play != nil {
		return f.play(videoID, cookie)
	}
	return "", errors.New("APP 接口返回 HTTP 503")
}

func (f *fakeDramaPlayAPI) VideoPlayOnce(videoID, cookie string) (string, error) {
	f.onceCalls++
	if f.once != nil {
		return f.once(videoID, cookie)
	}
	return "", errors.New("APP 接口返回 HTTP 503")
}

func testDramaPlayRaw(videoID, url string) string {
	model, _ := json.Marshal(map[string]any{
		"video_duration": 60.0,
		"url_expire":     time.Now().Add(time.Hour).Unix(),
		"video_list": []any{
			map[string]any{
				"main_url": url,
				"video_meta": map[string]any{
					"definition": "720p", "vwidth": 1280, "vheight": 720,
					"bitrate": 250000, "codec_type": "h264", "size": 12345,
				},
				"encrypt_info": map[string]any{"encrypt": false},
			},
		},
	})
	outer, _ := json.Marshal(map[string]any{
		"code": 0, "message": "SUCCESS",
		"data": map[string]any{"video_model": string(model)},
	})
	return string(outer)
}

func testWebPlayOKBody(url string) string {
	now := time.Now().Unix()
	return fmt.Sprintf(`{"main_url":%q,"url_expire":%d,"server_time":%d,"base_resp":{"StatusCode":0,"StatusMessage":""}}`,
		url, now+3600, now)
}

func isolateWebAPIData(t *testing.T) {
	t.Helper()
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	t.Cleanup(func() { fcutil.SetRoot(prevRoot) })
}

func withFastWebFetchGate(t *testing.T, maxConcurrent int, minInterval, jitter time.Duration) {
	t.Helper()
	restore := resetDramaFetchGateForTest(maxConcurrent, minInterval, jitter)
	t.Cleanup(restore)
}

func TestFetchDramaWebURLClassifiesTransientAndPermanent(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	cases := []struct {
		name          string
		status        int
		body          string
		retryAfter    string
		wantTransient bool
		wantPermanent bool
		wantWebUnav   bool
		wantRetry     time.Duration
		wantMsg       string
	}{
		{
			name: "429限流带RetryAfter", status: http.StatusTooManyRequests,
			body: `{"error":"rate_limited"}`, retryAfter: "7",
			wantTransient: true, wantRetry: 7 * time.Second, wantMsg: "限流",
		},
		{
			name: "503网关抖动", status: http.StatusServiceUnavailable,
			body: `tengine error`, wantTransient: true, wantMsg: "暂时不可用",
		},
		{
			name: "403游客未开放", status: http.StatusForbidden,
			body:          `{"error":"public_fallback_unavailable"}`,
			wantPermanent: true, wantWebUnav: true, wantMsg: "未开放",
		},
		{
			name: "403临时拒绝", status: http.StatusForbidden,
			body:          `{"error":"waf_blocked"}`,
			wantTransient: true, wantMsg: "暂时不可用",
		},
		{
			name: "400非临时错误", status: http.StatusBadRequest,
			body: `{"error":"bad_request"}`, wantPermanent: true, wantMsg: "返回 HTTP 400",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			hgWebPlayURL = srv.URL

			_, err := fetchDramaWebURLContext(context.Background(), "7692402569892600001")
			if err == nil {
				t.Fatal("期望失败，实际成功")
			}
			if got := IsTransientDramaError(err); got != tc.wantTransient {
				t.Errorf("transient = %v，想要 %v: %v", got, tc.wantTransient, err)
			}
			if got := IsPermanentDramaError(err); got != tc.wantPermanent {
				t.Errorf("permanent = %v，想要 %v: %v", got, tc.wantPermanent, err)
			}
			if got := IsWebDramaUnavailable(err); got != tc.wantWebUnav {
				t.Errorf("IsWebDramaUnavailable = %v，想要 %v: %v", got, tc.wantWebUnav, err)
			}
			if got := DramaRetryAfter(err); got != tc.wantRetry {
				t.Errorf("RetryAfter = %v，想要 %v", got, tc.wantRetry)
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("错误文案 %q 不含 %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestFetchDramaWebURLTransientThenSuccess(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(testWebPlayOKBody("https://cdn.example/retry-ok.mp4")))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	if _, err := fetchDramaWebURLContext(context.Background(), "7692402569892600002"); err == nil || !IsTransientDramaError(err) {
		t.Fatalf("第一次 429 应为临时错误: %v", err)
	}
	u, err := fetchDramaWebURLContext(context.Background(), "7692402569892600002")
	if err != nil {
		t.Fatalf("429 后重试成功失败: %v", err)
	}
	if u.url != "https://cdn.example/retry-ok.mp4" || !u.direct || u.codec != "h264" {
		t.Fatalf("解析结果不对: %+v", u)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d，想要 2", calls.Load())
	}
}

func TestDramaTimeoutErrorClassifiedTransient(t *testing.T) {
	type timeoutNetErr struct{}
	if !IsTransientDramaError(context.DeadlineExceeded) {
		t.Error("context.DeadlineExceeded 应为临时错误")
	}
	if !IsTransientDramaError(errors.New("timeout")) {
		t.Error("timeout 字符串应为临时错误")
	}
	_ = timeoutNetErr{}
	if !IsTransientDramaError(errors.New("Post \"https://example\": i/o timeout")) {
		t.Error("i/o timeout 应为临时错误")
	}
	if IsTransientDramaError(context.Canceled) {
		t.Error("取消不应被当成临时重试错误")
	}
	for _, msg := range []string{
		"播放信息接口返回 code=101121 短剧不存在",
		"BOOK_FULLLY_REMOVE",
		"这一集没有播放地址",
		"这一集没给主链（可能要解锁）",
	} {
		if IsTransientDramaError(errors.New(msg)) {
			t.Errorf("%q 不应被当成临时错误", msg)
		}
	}
}

func TestFetchDramaURLWeb403AppSuccess(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"public_fallback_unavailable"}`))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	const videoID = "7692402569892600003"
	api := &fakeDramaPlayAPI{
		v5: func(videoID string) (string, error) {
			return testDramaPlayRaw(videoID, "https://cdn.example/app-v5.mp4"), nil
		},
	}
	u, err := fetchDramaURLContext(context.Background(), api, videoID, "", "")
	if err != nil {
		t.Fatalf("官网 403 时 App 成功应返回成功: %v", err)
	}
	if u.url != "https://cdn.example/app-v5.mp4" {
		t.Fatalf("url = %q", u.url)
	}
	if api.v5Calls != 1 || api.playCalls != 0 {
		t.Fatalf("App 调用次数 v5=%d play=%d", api.v5Calls, api.playCalls)
	}
}

func TestFetchDramaURLWeb429AppSuccess(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	const videoID = "7692402569892600004"
	api := &fakeDramaPlayAPI{
		v5: func(videoID string) (string, error) {
			return testDramaPlayRaw(videoID, "https://cdn.example/app-after-429.mp4"), nil
		},
	}
	u, err := fetchDramaURLContext(context.Background(), api, videoID, "", "")
	if err != nil {
		t.Fatalf("官网 429 时 App 成功应返回成功: %v", err)
	}
	if u.url != "https://cdn.example/app-after-429.mp4" {
		t.Fatalf("url = %q", u.url)
	}
}

func TestFetchDramaURLMergesWebAndAppErrors(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"public_fallback_unavailable"}`))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	t.Run("官网未开放加App临时限流仍可重试且保留双方原因", func(t *testing.T) {
		api := &fakeDramaPlayAPI{
			v5:   func(string) (string, error) { return "", errors.New("APP 接口返回 HTTP 503") },
			play: func(string, string) (string, error) { return "", errors.New("APP 接口返回 HTTP 503") },
		}
		_, err := fetchDramaURLContext(context.Background(), api, "7692402569892600005", "", "")
		if err == nil {
			t.Fatal("双方都失败时应返回错误")
		}
		if !IsTransientDramaError(err) {
			t.Errorf("App 临时限流时合并错误应为可重试: %v", err)
		}
		if !IsWebDramaUnavailable(err) {
			t.Errorf("合并错误应仍保留官网未开放子原因: %v", err)
		}
		msg := err.Error()
		for _, want := range []string{"官网公开", "未开放", "App", "503"} {
			if !strings.Contains(msg, want) {
				t.Errorf("合并错误 %q 缺少 %q", msg, want)
			}
		}
	})

	t.Run("官网未开放加App永久不可播快速失败", func(t *testing.T) {
		raw := `{"code":101121,"message":"短剧不存在"}`
		api := &fakeDramaPlayAPI{
			v5:   func(string) (string, error) { return raw, nil },
			play: func(string, string) (string, error) { return raw, nil },
		}
		_, err := fetchDramaURLContext(context.Background(), api, "7692402569892600006", "", "")
		if err == nil {
			t.Fatal("双方都失败时应返回错误")
		}
		if IsTransientDramaError(err) {
			t.Errorf("双方永久失败不应被标成可重试: %v", err)
		}
		if !IsPermanentDramaError(err) {
			t.Errorf("应为永久错误: %v", err)
		}
		msg := err.Error()
		for _, want := range []string{"未开放", "App", "101121"} {
			if !strings.Contains(msg, want) {
				t.Errorf("合并错误 %q 缺少 %q", msg, want)
			}
		}
	})
}

func TestDramaFetchGateConcurrencyCap(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	var current, maxSeen atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := current.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		current.Add(-1)
		_, _ = w.Write([]byte(testWebPlayOKBody("https://cdn.example/gate.mp4")))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	const workers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := fetchDramaWebURLContext(context.Background(), fmt.Sprintf("76924025698926%05d", i)); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发取址失败: %v", err)
	}
	if got := maxSeen.Load(); got > 2 {
		t.Fatalf("并发上限被突破: max=%d", got)
	} else if got < 2 {
		t.Fatalf("闸门没有真正并行（max=%d），测试可能无效", got)
	}
}

func TestDramaFetchGateWaitCancellable(t *testing.T) {
	restore := resetDramaFetchGateForTest(2, 500*time.Millisecond, 0)
	defer restore()

	release, err := dramaFetchGate.acquire(context.Background())
	if err != nil {
		t.Fatalf("第一次 acquire 失败: %v", err)
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		rel, err := dramaFetchGate.acquire(ctx)
		if rel != nil {
			rel()
		}
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("等待间隔被取消应返回 context.Canceled，实际 %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("取消后取址闸门等待没有及时退出")
	}
}
