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
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[24:26], 1280)
	binary.BigEndian.PutUint16(entry[26:28], 720)
	stsd := cacheTestBox("stsd", make([]byte, 8), cacheTestBox(tag, entry))
	stbl := cacheTestBox("stbl", stsd)
	minf := cacheTestBox("minf", stbl)
	hdlr := cacheTestBox("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 12))
	mdia := cacheTestBox("mdia", hdlr, minf)
	moov := cacheTestBox("moov", cacheTestBox("trak", mdia))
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

func cacheTestAudioOnlyMP4() []byte {
	entry := make([]byte, 24)
	stsd := cacheTestBox("stsd", make([]byte, 8), cacheTestBox("mp4a", entry))
	stbl := cacheTestBox("stbl", stsd)
	minf := cacheTestBox("minf", stbl)
	hdlr := cacheTestBox("hdlr", make([]byte, 8), []byte("soun"), make([]byte, 12))
	mdia := cacheTestBox("mdia", hdlr, minf)
	moov := cacheTestBox("moov", cacheTestBox("trak", mdia))
	ftyp := cacheTestBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := cacheTestBox("mdat", make([]byte, 16))
	return append(append(ftyp, mdat...), moov...)
}

func TestDramaH264CacheUploadRejectsInvalidWithoutDestroyingExisting(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	const videoID = "7551410685922528318"
	const quality = "540p"
	dramaDir := fcutil.Paths().Drama
	rawPath := filepath.Join(dramaDir, "7554214703682030654", videoID+"_"+quality+".mp4")
	writeRaw := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(rawPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rawPath, cacheTestMP4("vvc1"), 0o644); err != nil {
			t.Fatal(err)
		}
		dramavid.InvalidateDirCache(dramaDir)
	}
	writeRaw()

	g := &gateway{svc: &service.Service{}}
	validBytes := cacheTestMP4("avc1")
	req := httptest.NewRequest(http.MethodPost, "/drama-cache/"+videoID+"?q="+quality, bytes.NewReader(validBytes))
	rec := httptest.NewRecorder()
	g.handleDramaCacheUpload().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	target := transcodedDramaPathForRaw(rawPath)
	gotValid, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotValid, validBytes) {
		t.Fatalf("valid upload target corrupted: err=%v", err)
	}

	invalid := []struct {
		name string
		data []byte
	}{
		{"12byte-fake-ftyp", []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}},
		{"ftyp-only", cacheTestBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))},
		{"audio-only", cacheTestAudioOnlyMP4()},
		{"corrupt", []byte("not an mp4 but long enough body")},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			writeRaw()
			req := httptest.NewRequest(http.MethodPost, "/drama-cache/"+videoID+"?q="+quality, bytes.NewReader(tc.data))
			rec := httptest.NewRecorder()
			g.handleDramaCacheUpload().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status=%d body=%s，想要 400", tc.name, rec.Code, rec.Body.String())
			}
			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatalf("%s 不应破坏既有成品: %v", tc.name, err)
			}
			if !bytes.Equal(got, validBytes) {
				t.Fatalf("%s 改写了既有成品", tc.name)
			}
			if gotPath, ok := webapi.CachedDramaH264Path(dramaDir, videoID, quality); !ok || gotPath != target {
				t.Fatalf("%s 后既有成品不再可查: %q ok=%v", tc.name, gotPath, ok)
			}
		})
	}
}
