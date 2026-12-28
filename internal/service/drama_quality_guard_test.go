package service

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func serviceQualityBox(kind string, payload ...[]byte) []byte {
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

func serviceQualityMP4(tag string, width, height uint16) []byte {
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[24:26], width)
	binary.BigEndian.PutUint16(entry[26:28], height)
	stsd := serviceQualityBox("stsd", make([]byte, 8), serviceQualityBox(tag, entry))
	stbl := serviceQualityBox("stbl", stsd)
	minf := serviceQualityBox("minf", stbl)
	hdlr := serviceQualityBox("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 12))
	mdia := serviceQualityBox("mdia", hdlr, minf)
	trak := serviceQualityBox("trak", mdia)
	moov := serviceQualityBox("moov", trak)
	ftyp := serviceQualityBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := serviceQualityBox("mdat", make([]byte, 16))
	return append(append(ftyp, mdat...), moov...)
}

func newDramaQualityTestEnv(t *testing.T, quality string) *dramaRetryTestEnv {
	t.Helper()
	env := newDramaRetryTestEnv(t)
	env.quality = quality
	env.key = dramaDownloadKey(env.videoID, quality)
	now := env.s.dramaDownloads[dramaDownloadKey(env.videoID, "720p")].startedAt
	env.s.dramaDownloads = map[string]dramaDownloadState{
		env.key: {
			videoID: env.videoID, quality: quality, runID: env.runID,
			state: "queued", stage: "queued", percent: 0,
			startedAt: now, updatedAt: now,
		},
	}
	return env
}

func TestPrepareDramaDownloadExplicitQualityRejectsMismatchedOrEmptySource(t *testing.T) {
	cases := []struct {
		name     string
		sourceQ  string
		direct   bool
		wantText string
	}{
		{"360p-mismatch", "360p", false, "实际 360p"},
		{"empty-label", "", false, "未提供清晰度标签"},
		{"direct", "", true, "官网公开回退"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newDramaQualityTestEnv(t, "1080p")
			env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
				env.fetchCalls.Add(1)
				return webapi.DramaSource{
					VideoID: videoID,
					Quality: tc.sourceQ,
					URL:     "https://cdn.example/360.mp4",
					Direct:  tc.direct,
				}, nil
			}
			env.s.prepareDramaDownload(env.key, env.runID)
			st := env.state()
			if st.state != "error" || !strings.Contains(st.err, tc.wantText) || !strings.Contains(st.err, "已拒绝缓存") {
				t.Fatalf("显式 1080p 源异常应失败: state=%q err=%q", st.state, st.err)
			}
			if got := env.downloadCalls.Load(); got != 0 {
				t.Fatalf("校验失败前不应下载，downloadCalls=%d", got)
			}
			if got := env.fetchCalls.Load(); got != 1 {
				t.Fatalf("永久失败不应重试，fetchCalls=%d", got)
			}
			if matches, _ := filepath.Glob(filepath.Join(dramaCacheDir(), env.videoID+"_1080p.mp4")); len(matches) != 0 {
				t.Fatalf("不得落盘假的 _1080p.mp4: %v", matches)
			}
		})
	}
}

func TestPrepareDramaDownloadExplicitQualityAcceptsMatchingSource(t *testing.T) {
	env := newDramaQualityTestEnv(t, "1080p")
	var gotSrc dramavid.Source
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		return webapi.DramaSource{VideoID: videoID, Quality: "1080p", URL: "https://cdn.example/1080.mp4"}, nil
	}
	env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		gotSrc = src
		env.downloadCalls.Add(1)
		progress(100, 2048, 2048)
		return writeFakeDramaEnc(dir, 1)
	}
	env.s.prepareDramaDownload(env.key, env.runID)
	st := env.state()
	if st.state != "waiting_transcode" || st.actualQuality != "1080p" {
		t.Fatalf("匹配的 1080p 源应进入转码队列: state=%q actual=%q err=%q", st.state, st.actualQuality, st.err)
	}
	if gotSrc.VideoID != env.videoID+"_1080p" || gotSrc.Quality != "1080p" {
		t.Fatalf("下载 Source = %+v，想要 videoID_1080p / Quality=1080p", gotSrc)
	}
}

func TestPrepareDramaDownloadAutoKeepsRealSourceLabel(t *testing.T) {
	env := newDramaQualityTestEnv(t, "")
	var gotSrc dramavid.Source
	env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		env.fetchCalls.Add(1)
		return webapi.DramaSource{VideoID: videoID, URL: "https://cdn.example/plain.mp4", Direct: true}, nil
	}
	env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		gotSrc = src
		env.downloadCalls.Add(1)
		progress(100, 2048, 2048)
		return writeFakeDramaEnc(dir, 1)
	}
	env.s.prepareDramaDownload(env.key, env.runID)
	st := env.state()
	if st.state != "waiting_transcode" || st.actualQuality != "" {
		t.Fatalf("自动档应接受直连且不回填档位: state=%q actual=%q err=%q", st.state, st.actualQuality, st.err)
	}
	if gotSrc.VideoID != env.videoID || gotSrc.Quality != "" {
		t.Fatalf("自动档不得伪造档位后缀: %+v", gotSrc)
	}
}

func TestPrepareDramaDownloadPropagatesDeclaredHeight(t *testing.T) {
	cases := []struct {
		name         string
		sourceHeight int
		wantHeight   int
	}{
		{"mislabeled-1080p-declared-720", 720, 720},
		{"unknown-declared-height", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newDramaQualityTestEnv(t, "1080p")
			var gotSrc dramavid.Source
			env.s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
				env.fetchCalls.Add(1)
				return webapi.DramaSource{
					VideoID: videoID,
					Quality: "1080p",
					Width:   1280,
					Height:  tc.sourceHeight,
					URL:     "https://cdn.example/ep.mp4",
				}, nil
			}
			env.s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
				gotSrc = src
				env.downloadCalls.Add(1)
				progress(100, 2048, 2048)
				return writeFakeDramaEnc(dir, 1)
			}
			env.s.prepareDramaDownload(env.key, env.runID)
			st := env.state()
			if st.state != "waiting_transcode" || st.actualQuality != "1080p" {
				t.Fatalf("上游自标 1080p 档应通过直连守卫: state=%q actual=%q err=%q", st.state, st.actualQuality, st.err)
			}
			if gotSrc.DeclaredHeight != tc.wantHeight || gotSrc.Quality != "1080p" {
				t.Fatalf("Source.DeclaredHeight = %d Quality=%q，想要 %d/1080p", gotSrc.DeclaredHeight, gotSrc.Quality, tc.wantHeight)
			}
		})
	}
}

func TestCachedDramaFilesExcludesDirty1080p(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	t.Cleanup(func() { fcutil.SetRoot(prevRoot) })

	const videoID = "7703934364060503064"
	dir := dramaCacheDir()
	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(seriesDir, videoID+"_1080p.mp4")
	if err := os.WriteFile(dirty, serviceQualityMP4("avc1", 640, 360), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)
	s := &Service{}
	if items := s.cachedDramaFiles([]string{videoID}, "1080p"); len(items) != 0 {
		t.Fatalf("dramaCached 不应把 640x360 脏缓存计入已下载: %v", items)
	}
	if _, err := os.Stat(dirty); !os.IsNotExist(err) {
		t.Fatalf("脏缓存应被隔离: %v", err)
	}

	if err := os.WriteFile(dirty, serviceQualityMP4("hvc1", 1920, 1080), 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)
	items := s.cachedDramaFiles([]string{videoID}, "1080p")
	if len(items) != 1 {
		t.Fatalf("真实 1080p 应计入 dramaCached: %v", items)
	}
	item := items[0].(map[string]any)
	if item["videoId"] != videoID || item["cached"] != true {
		t.Fatalf("dramaCached item = %v", item)
	}
}
