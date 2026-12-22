package main

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/service"
	"fanqie-go/internal/webapi"
)

func cacheTestBox(kind string, payload ...[]byte) []byte {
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

func cacheTestMP4(tag string) []byte {
	stsd := cacheTestBox("stsd", make([]byte, 8), cacheTestBox(tag, make([]byte, 24)))
	moov := cacheTestBox("moov", cacheTestBox("trak", cacheTestBox("mdia", cacheTestBox("minf", cacheTestBox("stbl", stsd)))))
	ftyp := cacheTestBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := cacheTestBox("mdat", make([]byte, 16))
	return append(append(ftyp, mdat...), moov...)
}

func TestDramaH264CacheUploadAndServe(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	const videoID = "7551410685922528318"
	const quality = "540p"
	rawPath := filepath.Join(fcutil.Paths().Drama, "7554214703682030654", videoID+"_"+quality+".mp4")
	if err := os.MkdirAll(filepath.Dir(rawPath), 0o755); err != nil {
		t.Fatal(err)
	}
	rawBytes := cacheTestMP4("vvc1")
	if err := os.WriteFile(rawPath, rawBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(fcutil.Paths().Drama)

	g := &gateway{svc: &service.Service{}}
	h264Bytes := cacheTestMP4("avc1")
	req := httptest.NewRequest(http.MethodPost, "/drama-cache/"+videoID+"?q="+quality, bytes.NewReader(h264Bytes))
	rec := httptest.NewRecorder()
	g.handleDramaCacheUpload().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	cachedPath, ok := webapi.CachedDramaH264Path(fcutil.Paths().Drama, videoID, quality)
	if !ok {
		t.Fatal("h264 cache not found")
	}
	if cachedPath != transcodedDramaPathForRaw(rawPath) {
		t.Fatalf("h264 path=%q want=%q", cachedPath, transcodedDramaPathForRaw(rawPath))
	}

	streamReq := httptest.NewRequest(http.MethodGet, "/drama-stream/"+videoID+"?q="+quality, nil)
	streamRec := httptest.NewRecorder()
	g.handleDramaStream().ServeHTTP(streamRec, streamReq)
	if streamRec.Code != http.StatusOK {
		t.Fatalf("stream status=%d", streamRec.Code)
	}
	if got := streamRec.Header().Get("X-Drama-Codec"); got != "h264" {
		t.Fatalf("stream codec=%q", got)
	}
	if !bytes.Equal(streamRec.Body.Bytes(), h264Bytes) {
		t.Fatal("stream did not serve uploaded h264 bytes")
	}

	sourceReq := httptest.NewRequest(http.MethodHead, "/drama-source/"+videoID+"?q="+quality, nil)
	sourceRec := httptest.NewRecorder()
	g.handleDramaSource().ServeHTTP(sourceRec, sourceReq)
	if sourceRec.Code != http.StatusOK {
		t.Fatalf("source status=%d", sourceRec.Code)
	}
	if got := sourceRec.Header().Get("X-Drama-Codec"); got != "vvc" {
		t.Fatalf("source codec=%q", got)
	}
	if got := sourceRec.Header().Get("Content-Length"); got == "" {
		t.Fatal("source head missing content length")
	}
}

func TestDramaH264CacheRejectsInvalidUpload(t *testing.T) {
	g := &gateway{svc: &service.Service{}}
	req := httptest.NewRequest(http.MethodPost, "/drama-cache/7551410685922528318?q=540p", bytes.NewReader([]byte("not an mp4")))
	rec := httptest.NewRecorder()
	g.handleDramaCacheUpload().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict && rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status=%d", rec.Code)
	}
}
