package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func TestDramaSourceAllowsVVCStreamingRangeHeadAndSuffix(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	const (
		videoID = "cenc-vvc-source-video"
		quality = "720p"
		total   = 3*1024*1024 + 37
	)
	data := make([]byte, total)
	for i := range data {
		data[i] = byte((i*17 + i/11) & 0xff)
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

	key, _ := hex.DecodeString("2bc9ec34890c1d3b077cac9a072dbf93")
	cacheKey := dramaCencCacheKey(videoID, quality)
	dramaCencCache.Lock()
	dramaCencCache.entries[cacheKey] = dramaCencEntry{url: upstream.URL, total: int64(len(data)), key: key, loadedAt: time.Now()}
	dramaCencCache.Unlock()
	defer func() {
		dramaCencCache.Lock()
		delete(dramaCencCache.entries, cacheKey)
		dramaCencCache.Unlock()
	}()

	src := webapi.DramaSource{
		VideoID: videoID, Quality: quality, URL: upstream.URL,
		SpadeA: "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA==",
		Codec:  "bytevc2", Encrypt: true,
	}
	g := &gateway{}
	opts := dramaCencStreamOptions{hevcNative: false, allowCodec: isDramaPlayableSourceCodec}

	// 跨 2MiB block 边界的 Range。
	first, last := int64(100), int64(2*1024*1024+200)
	req := httptest.NewRequest(http.MethodGet, "/drama-source/"+videoID+"?q="+quality, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", first, last))
	rec := httptest.NewRecorder()
	if !g.proxyDramaCencStreamWithOptions(rec, req, videoID, quality, src, opts) {
		t.Fatal("drama-source 应接管 VVC CENC 流")
	}
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status=%d, want 206", rec.Code)
	}
	if got := rec.Header().Get("X-Drama-Codec"); got != "vvc" {
		t.Fatalf("X-Drama-Codec=%q, want vvc", got)
	}
	if got, want := rec.Header().Get("Content-Length"), strconv.FormatInt(last-first+1, 10); got != want {
		t.Fatalf("Content-Length=%q, want %q", got, want)
	}
	if !bytes.Equal(rec.Body.Bytes(), data[first:last+1]) {
		t.Fatal("VVC 流式响应正文与请求 Range 不一致")
	}

	// HEAD。
	headReq := httptest.NewRequest(http.MethodHead, "/drama-source/"+videoID, nil)
	headReq.Header.Set("Range", "bytes=0-")
	headRec := httptest.NewRecorder()
	if !g.proxyDramaCencStreamWithOptions(headRec, headReq, videoID, quality, src, opts) {
		t.Fatal("HEAD 应被接管")
	}
	if headRec.Code != http.StatusPartialContent || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d body=%d", headRec.Code, headRec.Body.Len())
	}
	if got, want := headRec.Header().Get("Content-Length"), strconv.Itoa(total); got != want {
		t.Fatalf("HEAD Content-Length=%q, want %q", got, want)
	}

	// 后缀 Range。
	suffixReq := httptest.NewRequest(http.MethodGet, "/drama-source/"+videoID, nil)
	suffixReq.Header.Set("Range", "bytes=-500")
	suffixRec := httptest.NewRecorder()
	if !g.proxyDramaCencStreamWithOptions(suffixRec, suffixReq, videoID, quality, src, opts) {
		t.Fatal("后缀 Range 应被接管")
	}
	if suffixRec.Code != http.StatusPartialContent {
		t.Fatalf("suffix status=%d", suffixRec.Code)
	}
	if got, want := suffixRec.Header().Get("Content-Range"), fmt.Sprintf("bytes %d-%d/%d", total-500, total-1, total); got != want {
		t.Fatalf("suffix Content-Range=%q, want %q", got, want)
	}
	if !bytes.Equal(suffixRec.Body.Bytes(), data[total-500:]) {
		t.Fatal("后缀 Range 正文不一致")
	}
	dramavid.DefaultStreamCache().Flush()
}

func TestDramaStreamRejectsVVCStreaming(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	const videoID = "cenc-vvc-stream-reject"
	const quality = "720p"
	data := make([]byte, 1024*1024)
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

	key, _ := hex.DecodeString("2bc9ec34890c1d3b077cac9a072dbf93")
	cacheKey := dramaCencCacheKey(videoID, quality)
	dramaCencCache.Lock()
	dramaCencCache.entries[cacheKey] = dramaCencEntry{url: upstream.URL, total: int64(len(data)), key: key, loadedAt: time.Now()}
	dramaCencCache.Unlock()
	defer func() {
		dramaCencCache.Lock()
		delete(dramaCencCache.entries, cacheKey)
		dramaCencCache.Unlock()
	}()

	src := webapi.DramaSource{
		VideoID: videoID, Quality: quality, URL: upstream.URL,
		SpadeA: "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA==",
		Codec:  "bytevc2", Encrypt: true,
	}
	g := &gateway{}
	req := httptest.NewRequest(http.MethodGet, "/drama-stream/"+videoID, nil)
	req.Header.Set("Range", "bytes=0-99")
	rec := httptest.NewRecorder()
	if g.proxyDramaCencStream(rec, req, videoID, quality, src) {
		t.Fatal("drama-stream 不应把 VVC 裸流直接交给原生 <video>")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("拒绝前不应写正文，实际 %d", rec.Body.Len())
	}
}

func TestParseDramaHevcPref(t *testing.T) {
	for _, raw := range []string{"0", "false", "FALSE", " false "} {
		if parseDramaHevcPref(raw) {
			t.Fatalf("%q 应视为不支持 HEVC", raw)
		}
	}
	for _, raw := range []string{"", "1", "true", "yes"} {
		if !parseDramaHevcPref(raw) {
			t.Fatalf("%q 应默认视为支持 HEVC", raw)
		}
	}
}
