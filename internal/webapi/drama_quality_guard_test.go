package webapi

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

func qualityTestBox(kind string, payload ...[]byte) []byte {
	n := 8
	for _, part := range payload {
		n += len(part)
	}
	out := make([]byte, n)
	binary.BigEndian.PutUint32(out[:4], uint32(n))
	copy(out[4:8], kind)
	at := 8
	for _, part := range payload {
		at += copy(out[at:], part)
	}
	return out
}

func qualityTestTrack(handler, tag string, width, height uint16) []byte {
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[24:26], width)
	binary.BigEndian.PutUint16(entry[26:28], height)
	stsd := qualityTestBox("stsd", make([]byte, 8), qualityTestBox(tag, entry))
	stbl := qualityTestBox("stbl", stsd)
	minf := qualityTestBox("minf", stbl)
	hdlr := qualityTestBox("hdlr", make([]byte, 8), []byte(handler), make([]byte, 12))
	mdia := qualityTestBox("mdia", hdlr, minf)
	return qualityTestBox("trak", mdia)
}

func qualityTestMP4(tag string, width, height uint16) []byte {
	ftyp := qualityTestBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := qualityTestBox("mdat", make([]byte, 16))
	moov := qualityTestBox("moov", qualityTestTrack("vide", tag, width, height))
	return append(append(ftyp, mdat...), moov...)
}

func TestGetDramaSourceExplicitQualityNeverFallsBackToAuto(t *testing.T) {
	isolateWebAPIData(t)
	oldLoader := dramaSourceLoader
	t.Cleanup(func() { dramaSourceLoader = oldLoader })

	var calls []string
	dramaSourceLoader = func(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
		calls = append(calls, quality)
		return dramaURL{}, errors.New("App 1080p 取址失败")
	}
	_, err := GetDramaSourceWithPref(&appapi.AppApi{}, "7703934364060503064", "1080p", "", true)
	if err == nil {
		t.Fatal("显式 1080p 取址失败时应返回错误")
	}
	if len(calls) != 1 || calls[0] != "1080p" {
		t.Fatalf("显式档位失败后不得回退空档自动路径，实际调用 quality=%v", calls)
	}

	// 即使 loader 返回官网直连，显式档位也必须拒绝。
	calls = nil
	dramaSourceLoader = func(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
		calls = append(calls, quality)
		return dramaURL{direct: true, codec: "h264", url: "https://cdn.example/360.mp4"}, nil
	}
	_, err = GetDramaSourceWithPref(&appapi.AppApi{}, "7703934364060503064", "1080p", "", true)
	if err == nil || !IsPermanentDramaError(err) || !strings.Contains(err.Error(), "不提供指定清晰度 1080p") {
		t.Fatalf("显式 1080p 遇直连应返回永久错误，实际 %v", err)
	}
	if len(calls) != 1 || calls[0] != "1080p" {
		t.Fatalf("显式直连失败后不得回退空档，实际调用 quality=%v", calls)
	}

	// 自动档仍允许官网直连回退。
	dramaSourceLoader = func(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
		calls = append(calls, quality)
		return dramaURL{direct: true, codec: "h264", url: "https://cdn.example/360.mp4"}, nil
	}
	src, err := GetDramaSourceWithPref(&appapi.AppApi{}, "7703934364060503064", "", "", true)
	if err != nil || !src.Direct || src.URL != "https://cdn.example/360.mp4" {
		t.Fatalf("自动档直连应通过: %+v err=%v", src, err)
	}
}

func TestFetchDramaURLExplicitQualityDoesNotCallWebFallback(t *testing.T) {
	isolateWebAPIData(t)
	withFastWebFetchGate(t, 2, 0, 0)
	oldURL := hgWebPlayURL
	t.Cleanup(func() { hgWebPlayURL = oldURL })

	var webCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(testWebPlayOKBody("https://cdn.example/360.mp4")))
	}))
	defer srv.Close()
	hgWebPlayURL = srv.URL

	api := &fakeDramaPlayAPI{
		v5:   func(string) (string, error) { return "", errors.New("v5 失败") },
		play: func(string, string) (string, error) { return "", errors.New("play 失败") },
		once: func(string, string) (string, error) { return "", errors.New("once 失败") },
	}
	if _, err := fetchDramaURLContext(context.Background(), api, "7703934364060503064", "1080p", ""); err == nil {
		t.Fatal("显式 1080p App 取址失败时应返回错误")
	}
	if got := webCalls.Load(); got != 0 {
		t.Fatalf("显式档位不得请求官网公开回退，实际请求 %d 次", got)
	}
}

func TestDramaPlayableVariantExplicitStrictAndAutoDirect(t *testing.T) {
	direct := dramaURL{direct: true, codec: "h264", url: "https://cdn.example/360.mp4"}
	for _, q := range []string{"720p", "1080p"} {
		_, err := dramaPlayableVariantWithPref(direct, q, true)
		if err == nil || !IsPermanentDramaError(err) || !strings.Contains(err.Error(), "不提供指定清晰度") {
			t.Fatalf("显式 %s 遇 direct 应拒绝，实际 %v", q, err)
		}
	}
	if got, err := dramaPlayableVariantWithPref(direct, "", true); err != nil || !got.direct {
		t.Fatalf("自动档 direct 应通过: %+v err=%v", got, err)
	}

	noRes := dramaURL{quality: "1080p", codec: "h264", url: "https://cdn.example/1080.mp4"}
	for _, q := range []string{"720p", "1080p"} {
		if _, err := dramaPlayableVariantWithPref(noRes, q, true); err == nil {
			t.Fatalf("显式 %s 遇无 resolutions 应拒绝", q)
		}
	}
	if got, err := dramaPlayableVariantWithPref(noRes, "", true); err != nil || got.url != noRes.url {
		t.Fatalf("自动档无 resolutions 应保持原行为: %+v err=%v", got, err)
	}

	only720 := dramaURL{resolutions: []dramaResolution{
		{label: "720p", width: 1280, height: 720, codec: "bytevc1", url: "https://cdn.example/720.mp4"},
	}}
	if _, err := dramaPlayableVariantWithPref(only720, "1080p", true); err == nil || !IsPermanentDramaError(err) {
		t.Fatalf("显式 1080p 遇仅 720p 档应拒绝，实际 %v", err)
	}
	if got, err := dramaPlayableVariantWithPref(only720, "720p", true); err != nil || got.quality != "720p" {
		t.Fatalf("显式 720p 标签一致应通过: %+v err=%v", got, err)
	}
	if got, err := dramaPlayableVariantWithPref(only720, "", true); err != nil || got.quality != "720p" {
		t.Fatalf("自动档应取 720p: %+v err=%v", got, err)
	}
}

func TestCachedDramaVariantRejectsDirty1080pAndQuarantines(t *testing.T) {
	isolateWebAPIData(t)
	const videoID = "7703934364060503064"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "1080p", width: 1920, height: 1080, codec: "bytevc1"},
		{label: "720p", width: 1280, height: 720, codec: "bytevc2"},
		{label: "540p", width: 960, height: 576, codec: "bytevc2"},
		{label: "360p", width: 640, height: 360, codec: "bytevc2"},
	})
	dir := filepath.Join(fcutil.DataDir(), "drama")
	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(seriesDir, videoID+"_1080p.mp4")
	if err := os.WriteFile(dirty, qualityTestMP4("avc1", 640, 360), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)

	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "1080p", true); ok {
		t.Fatalf("640x360 冒充的 _1080p 不应命中: %q", got)
	}
	if _, err := os.Stat(dirty); !os.IsNotExist(err) {
		t.Fatalf("脏缓存应已改名隔离: %v", err)
	}
	entries, _ := os.ReadDir(seriesDir)
	quarantined := false
	for _, e := range entries {
		if strings.Contains(e.Name(), ".invalid-") {
			quarantined = true
		}
	}
	if !quarantined {
		t.Fatalf("应留下 .invalid- 隔离文件: %v", entries)
	}
	if got := CachedDramaVariantPaths(dir, []string{videoID}, "1080p"); len(got) != 0 {
		t.Fatalf("dramaCached 不应计入脏 1080p: %v", got)
	}
	if got := CachedDramaVariantPaths(dir, []string{videoID}, ""); len(got) != 0 {
		t.Fatalf("自动档也不应命中脏 1080p: %v", got)
	}

	// 真实 1080p 通过。
	if err := os.WriteFile(dirty, qualityTestMP4("hvc1", 1920, 1080), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)
	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "1080p", true); !ok || got != dirty {
		t.Fatalf("真实 1080p 应命中: %q ok=%v", got, ok)
	}
	if got := CachedDramaVariantPaths(dir, []string{videoID}, ""); got[videoID] != dirty {
		t.Fatalf("自动档应命中真实 1080p: %v", got)
	}

	// 540p 允许 576 高度。
	p540 := filepath.Join(seriesDir, videoID+"_540p.mp4")
	if err := os.WriteFile(p540, qualityTestMP4("vvc1", 720, 576), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)
	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "540p", true); !ok || got != p540 {
		t.Fatalf("576 高度配 540p 应通过: %q ok=%v", got, ok)
	}

	// 旧版无后缀文件若实际只有 360p，显式 720p 也必须拒绝并隔离。
	const legacyVideo = "7600000000000000456"
	writeDramaQualityMeta(legacyVideo, []dramaResolution{
		{label: "720p", width: 1280, height: 720, codec: "h264"},
	})
	legacy := filepath.Join(seriesDir, legacyVideo+".mp4")
	if err := os.WriteFile(legacy, qualityTestMP4("avc1", 640, 360), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)
	if got, ok := CachedDramaVariantPathWithPref(dir, legacyVideo, "720p", true); ok {
		t.Fatalf("无后缀 360p 文件不应命中显式 720p: %q", got)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("旧脏文件应隔离: %v", err)
	}
}

func TestExplicit1080RequestDoesNotQuarantineValid720Cache(t *testing.T) {
	isolateWebAPIData(t)
	const videoID = "7703934364060503064"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "1080p", width: 1920, height: 1080, codec: "bytevc1", bitrate: 4000},
		{label: "720p", width: 1280, height: 720, codec: "bytevc1", bitrate: 2000},
	})
	dir := filepath.Join(fcutil.DataDir(), "drama")
	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path720 := filepath.Join(seriesDir, videoID+"_720p.mp4")
	valid720 := qualityTestMP4("hvc1", 1280, 720)
	if err := os.WriteFile(path720, valid720, 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)

	// 请求 1080p 时仅有合法 720p：绝不能把 720p 当 1080p 返回，也不能隔离/改名。
	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "1080p", true); ok {
		t.Fatalf("请求 1080p 不应命中 720p 缓存: %q", got)
	}
	assertNotQuarantined := func(stage string) {
		t.Helper()
		got, err := os.ReadFile(path720)
		if err != nil {
			t.Fatalf("%s: 合法 720p 缓存应保留在原路径: %v", stage, err)
		}
		if string(got) != string(valid720) {
			t.Fatalf("%s: 720p 缓存内容被改动", stage)
		}
		entries, err := os.ReadDir(seriesDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.Contains(e.Name(), ".invalid-") {
				t.Fatalf("%s: 不应产生隔离文件: %s", stage, e.Name())
			}
		}
	}
	assertNotQuarantined("explicit-1080-miss")

	if got := CachedDramaVariantPaths(dir, []string{videoID}, "1080p"); len(got) != 0 {
		t.Fatalf("批量查询 1080p 不应返回 720p: %v", got)
	}
	assertNotQuarantined("batch-1080-miss")

	// 自动档枚举/状态查询也不得隔离合法低档。
	if got := CachedDramaVariantPaths(dir, []string{videoID}, ""); got[videoID] != path720 {
		t.Fatalf("自动档应命中合法 720p，实际 %v", got)
	}
	assertNotQuarantined("auto-enum")

	// 随后请求 720p 应正常返回。
	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "720p", true); !ok || got != path720 {
		t.Fatalf("请求 720p 应命中 %q，实际 %q ok=%v", path720, got, ok)
	}
	assertNotQuarantined("explicit-720-hit")
}
