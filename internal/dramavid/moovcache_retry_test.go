package dramavid

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func withFastRangeRetry(t *testing.T) {
	t.Helper()
	old := rangeFetchRetryDelays
	rangeFetchRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { rangeFetchRetryDelays = old })
}

func serveTestRangePayload(w http.ResponseWriter, r *http.Request, payload []byte) {
	start, end, partial, ok := parseTestRange(r.Header.Get("Range"), int64(len(payload)))
	if !ok || start < 0 || end >= int64(len(payload)) {
		http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
	}
	_, _ = w.Write(payload[start : end+1])
}

func TestFetchRangeRetriesTransient403(t *testing.T) {
	withFastRangeRetry(t)
	payload := streamTestMP4()
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 2 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		serveTestRangePayload(w, r, payload)
	}))
	defer srv.Close()

	body, total, err := FetchRange(context.Background(), srv.URL+"/ep.mp4", 0, 15)
	if err != nil {
		t.Fatalf("403 两次后第三次应成功: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("403 应重试 2 次共 3 次请求，实际 %d", got)
	}
	if !bytes.Equal(body, payload[:16]) || total != int64(len(payload)) {
		t.Fatalf("返回数据不符: len=%d total=%d", len(body), total)
	}
}

func TestFetchRangeRetries5xxAndEmptyResponse(t *testing.T) {
	withFastRangeRetry(t)
	payload := streamTestMP4()
	cases := []struct {
		name  string
		first func(w http.ResponseWriter, total int64)
	}{
		{
			name: "5xx",
			first: func(w http.ResponseWriter, _ int64) {
				http.Error(w, "upstream error", http.StatusBadGateway)
			},
		},
		{
			name: "empty-partial",
			first: func(w http.ResponseWriter, total int64) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-15/%d", total))
				w.WriteHeader(http.StatusPartialContent)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					tc.first(w, int64(len(payload)))
					return
				}
				serveTestRangePayload(w, r, payload)
			}))
			defer srv.Close()

			body, total, err := FetchRange(context.Background(), srv.URL+"/ep.mp4", 0, 15)
			if err != nil {
				t.Fatalf("%s 后重试应成功: %v", tc.name, err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("%s 应重试 1 次，实际请求 %d 次", tc.name, got)
			}
			if !bytes.Equal(body, payload[:16]) || total != int64(len(payload)) {
				t.Fatalf("返回数据不符: len=%d total=%d", len(body), total)
			}
		})
	}
}

func TestFetchRangeDoesNotRetry404(t *testing.T) {
	withFastRangeRetry(t)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	_, _, err := FetchRange(context.Background(), srv.URL+"/missing.mp4", 0, 15)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("404 应直接返回错误，实际 %v", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("404 不应重试，实际请求 %d 次", got)
	}
}

func TestLoadMoovWithBackupFallsBackWhenPrimaryForbidden(t *testing.T) {
	withFastRangeRetry(t)
	payload := streamTestMP4()
	var primaryHits, backupHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		serveTestRangePayload(w, r, payload)
	}))
	defer backup.Close()

	primaryURL := primary.URL + "/ep.mp4"
	backupURL := backup.URL + "/ep.mp4"
	info, err := LoadMoovWithBackup(context.Background(), primaryURL, backupURL, false)
	if err != nil {
		t.Fatalf("主地址 403 应切备用地址成功: %v", err)
	}
	if info.URL != primaryURL || info.Total != int64(len(payload)) || len(info.Moov) == 0 {
		t.Fatalf("缓存/长度信息不符: %+v", info)
	}
	if got := primaryHits.Load(); got != 3 {
		t.Fatalf("主地址应尝试 3 次（1+2 重试），实际 %d", got)
	}
	if got := backupHits.Load(); got != 1 {
		t.Fatalf("备用地址应只尝试 1 次，实际 %d", got)
	}

	// 备用地址拉到的结果仍按主 URL 缓存，后续同主 URL 直接命中，不再请求任一地址。
	beforePrimary, beforeBackup := primaryHits.Load(), backupHits.Load()
	hit, err := LoadMoovWithBackup(context.Background(), primaryURL, backupURL, false)
	if err != nil {
		t.Fatalf("缓存命中失败: %v", err)
	}
	if hit.URL != primaryURL || len(hit.Moov) == 0 {
		t.Fatalf("缓存命中信息不符: %+v", hit)
	}
	if primaryHits.Load() != beforePrimary || backupHits.Load() != beforeBackup {
		t.Fatalf("缓存命中后不应再请求上游：primary %d->%d backup %d->%d",
			beforePrimary, primaryHits.Load(), beforeBackup, backupHits.Load())
	}
}

func TestLoadMoovWithoutBackupReportsForbidden(t *testing.T) {
	withFastRangeRetry(t)
	var primaryHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer primary.Close()

	if _, err := LoadMoov(context.Background(), primary.URL+"/ep.mp4", false); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("无备用地址时 403 应返回错误，实际 %v", err)
	}
	if got := primaryHits.Load(); got != 3 {
		t.Fatalf("主地址应尝试 1+2 次，实际 %d", got)
	}
}
