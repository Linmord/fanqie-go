package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"fanqie-go/internal/webapi"
)

func TestParseDramaCencRange(t *testing.T) {
	const chunk = int64(2 << 20)
	cases := []struct {
		name    string
		header  string
		total   int64
		start   int64
		end     int64
		partial bool
		ok      bool
	}{
		{"no range", "", 1000, 0, 999, false, true},
		{"open range streams to end", "bytes=0-", chunk * 5, 0, chunk*5 - 1, true, true},
		{"large bounded not capped", "bytes=0-5242879", 9486150, 0, 5242879, true, true},
		{"bounded", "bytes=0-1", 100, 0, 1, true, true},
		{"open to end", "bytes=10-", 100, 10, 99, true, true},
		{"suffix", "bytes=-30", 100, 70, 99, true, true},
		{"clamp end", "bytes=90-500", 100, 90, 99, true, true},
		{"first of multi", "bytes=5-9, 20-30", 100, 5, 9, true, true},
		{"prefix only", "bytes=0-", 10, 0, 9, true, true},
		{"suffix larger than file", "bytes=-500", 100, 0, 99, true, true},
		{"wrong unit", "items=0-1", 100, 0, 0, false, false},
		{"start at end", "bytes=100-", 100, 0, 0, false, false},
		{"reversed", "bytes=9-3", 100, 0, 0, false, false},
		{"zero total", "bytes=0-", 0, 0, 0, false, false},
		{"empty spec", "bytes=-", 100, 0, 0, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, partial, ok := parseDramaCencRange(tc.header, tc.total)
			if ok != tc.ok || start != tc.start || end != tc.end || partial != tc.partial {
				t.Fatalf("got (%d,%d,%v,%v), want (%d,%d,%v,%v)",
					start, end, partial, ok, tc.start, tc.end, tc.partial, tc.ok)
			}
		})
	}
}

func TestDramaDirectPlayCodecs(t *testing.T) {
	for _, codec := range []string{"h264", "bytevc1", "HEVC", "hvc1", "hev1", "avc1"} {
		if !isBrowserPlayableDramaCodec(codec) {
			t.Fatalf("%s should be directly playable", codec)
		}
	}
	for _, codec := range []string{"bytevc2", "vvc1", "h266", "", "bvc2"} {
		if isBrowserPlayableDramaCodec(codec) {
			t.Fatalf("%s should not be directly playable", codec)
		}
	}
	if !isDramaVVCCodec("bytevc2") || !isDramaVVCCodec("VVC1") || isDramaVVCCodec("bytevc1") {
		t.Fatal("VVC codec detection is wrong")
	}
}

func TestProxyDramaCencStreamsFullRequestedRange(t *testing.T) {
	const (
		videoID = "cenc-full-range-video"
		quality = "1080p"
		total   = 5*1024*1024 + 37
	)
	data := make([]byte, total)
	for i := range data {
		data[i] = byte((i*31 + i/7) & 0xff)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, partial, ok := parseDramaCencRange(r.Header.Get("Range"), int64(len(data)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(data[start : end+1])
	}))
	defer upstream.Close()

	key, err := hex.DecodeString("2bc9ec34890c1d3b077cac9a072dbf93")
	if err != nil {
		t.Fatal(err)
	}
	cacheKey := dramaCencCacheKey(videoID, quality)
	dramaCencCache.Lock()
	dramaCencCache.entries[cacheKey] = dramaCencEntry{
		url:      upstream.URL,
		total:    int64(len(data)),
		key:      key,
		loadedAt: time.Now(),
	}
	dramaCencCache.Unlock()
	defer func() {
		dramaCencCache.Lock()
		delete(dramaCencCache.entries, cacheKey)
		dramaCencCache.Unlock()
	}()

	first, last := int64(100), int64(3*1024*1024+100+17)
	req := httptest.NewRequest(http.MethodGet, "/drama-stream/"+videoID+"?q="+quality, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", first, last))
	rec := httptest.NewRecorder()
	g := &gateway{}
	src := webapi.DramaSource{
		URL:     upstream.URL,
		SpadeA:  "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA==",
		Codec:   "hvc1",
		Encrypt: true,
	}
	if !g.proxyDramaCencStream(rec, req, videoID, quality, src) {
		t.Fatal("应接管 CENC Range 请求")
	}
	wantLen := int(last - first + 1)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", rec.Code)
	}
	if got, want := rec.Header().Get("Content-Length"), strconv.Itoa(wantLen); got != want {
		t.Fatalf("Content-Length = %q, want %q", got, want)
	}
	if got, want := rec.Header().Get("Content-Range"), fmt.Sprintf("bytes %d-%d/%d", first, last, len(data)); got != want {
		t.Fatalf("Content-Range = %q, want %q", got, want)
	}
	if rec.Body.Len() != wantLen {
		t.Fatalf("body length = %d, want %d", rec.Body.Len(), wantLen)
	}
	if !bytes.Equal(rec.Body.Bytes(), data[first:last+1]) {
		t.Fatal("响应正文与请求 Range 不一致")
	}
}
