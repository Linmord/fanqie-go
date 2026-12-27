package dramavid

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func probeTrack(handler, tag string, width, height uint16, withDims bool) []byte {
	entry := make([]byte, 28)
	if withDims {
		binary.BigEndian.PutUint16(entry[24:26], width)
		binary.BigEndian.PutUint16(entry[26:28], height)
	}
	stsd := probeBox("stsd", make([]byte, 8), probeBox(tag, entry))
	stbl := probeBox("stbl", stsd)
	minf := probeBox("minf", stbl)
	hdlr := probeBox("hdlr", make([]byte, 8), []byte(handler), make([]byte, 12))
	mdia := probeBox("mdia", hdlr, minf)
	return probeBox("trak", mdia)
}

func probeVideoMP4(tag string, width, height uint16) []byte {
	ftyp := probeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := probeBox("mdat", make([]byte, 16))
	moov := probeBox("moov", probeTrack("vide", tag, width, height, true))
	return append(append(ftyp, mdat...), moov...)
}

func probeVideoWithAudioFirstMP4(audioTag, videoTag string, width, height uint16) []byte {
	ftyp := probeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := probeBox("mdat", make([]byte, 16))
	moov := probeBox("moov",
		probeTrack("soun", audioTag, 0, 0, false),
		probeTrack("vide", videoTag, width, height, true),
	)
	return append(append(ftyp, mdat...), moov...)
}

func writeProbeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProbeVideoCodecPrefersVideoTrackOverAudio(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name      string
		audioTag  string
		videoTag  string
		wantCodec string
		wantW     int
		wantH     int
	}{
		{"h264-audio-first", "mp4a", "avc1", "h264", 640, 360},
		{"hevc-audio-first", "mp4a", "hvc1", "hevc", 1920, 1080},
		{"vvc-audio-first", "mp4a", "vvc1", "vvc", 1920, 1080},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeProbeFile(t, dir, tc.name+".mp4", probeVideoWithAudioFirstMP4(tc.audioTag, tc.videoTag, uint16(tc.wantW), uint16(tc.wantH)))
			if got := ProbeVideoCodec(path); got != tc.wantCodec {
				t.Fatalf("ProbeVideoCodec = %q, want %q", got, tc.wantCodec)
			}
			info := ProbeVideoInfo(path)
			if !info.HasVideo || info.Codec != tc.wantCodec || info.Width != tc.wantW || info.Height != tc.wantH {
				t.Fatalf("ProbeVideoInfo = %+v, want codec=%s %dx%d", info, tc.wantCodec, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestValidateArtifactQuality(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		return writeProbeFile(t, dir, name, data)
	}
	small := write("small.mp4", probeVideoMP4("avc1", 640, 360))
	fullHD := write("fullhd.mp4", probeVideoMP4("hvc1", 1920, 1080))
	p576 := write("p576.mp4", probeVideoMP4("hvc1", 720, 576))
	p720 := write("p720.mp4", probeVideoMP4("vvc1", 1280, 720))
	noDims := write("nodims.mp4", probeMP4("avc1"))
	corrupt := write("corrupt.mp4", []byte("not-an-mp4-file-at-all"))

	if err := ValidateArtifactQuality(small, "1080p"); err == nil || !strings.Contains(err.Error(), "实际 360p") || !strings.Contains(err.Error(), "已拒绝缓存") {
		t.Fatalf("640x360 冒充 1080p 应报错，实际 %v", err)
	}
	if err := ValidateArtifactQuality(fullHD, "1080p"); err != nil {
		t.Fatalf("真实 1080p 应通过: %v", err)
	}
	if err := ValidateArtifactQuality(p576, "540p"); err != nil {
		t.Fatalf("540p 允许 576 高度，应通过: %v", err)
	}
	if err := ValidateArtifactQuality(p576, "720p"); err == nil {
		t.Fatal("576 高度不应冒充 720p")
	}
	if err := ValidateArtifactQuality(p720, "720p"); err != nil {
		t.Fatalf("真实 720p 应通过: %v", err)
	}
	if err := ValidateArtifactQuality(small, "360p"); err != nil {
		t.Fatalf("360p 源配 360p 标签应通过: %v", err)
	}
	if err := ValidateArtifactQuality(fullHD, ""); err != nil {
		t.Fatalf("自动档/无档位应沿用原判定: %v", err)
	}
	if err := ValidateArtifactQuality(noDims, "1080p"); err == nil {
		t.Fatal("显式 1080p 且无法解析视频轨/宽高时必须 fail-closed")
	}
	if err := ValidateArtifactQuality(corrupt, "1080p"); err == nil {
		t.Fatal("损坏文件应报错")
	}
	if err := ValidateArtifactQuality(filepath.Join(dir, "missing.mp4"), "1080p"); err == nil {
		t.Fatal("不存在文件必须报错")
	}
	if err := ValidateArtifactQuality(dir, "1080p"); err == nil {
		t.Fatal("目录路径必须报错")
	}
	short := write("short.mp4", []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	if err := ValidateArtifactQuality(short, "1080p"); err == nil {
		t.Fatal("小于 16 字节的成品必须报错")
	}
	// 合法 HEVC/H264/VVC 显式档位均应通过。
	if err := ValidateArtifactQuality(write("h264_1080p.mp4", probeVideoMP4("avc1", 1920, 1080)), "1080p"); err != nil {
		t.Fatalf("合法 H.264 1080p 应通过: %v", err)
	}
	if err := ValidateArtifactQuality(write("vvc_1080p.mp4", probeVideoMP4("vvc1", 1920, 1080)), "1080p"); err != nil {
		t.Fatalf("合法 VVC 1080p 应通过: %v", err)
	}
	// 无标签历史路径允许宽容入口（只做 MP4 结构校验），但不用于写成品替换。
	if err := ValidateArtifactPath(noDims); err != nil {
		t.Fatalf("无标签历史路径应保留宽容入口: %v", err)
	}
	// 音频-only 即使在显式档位下也必须拒绝。
	if err := ValidateArtifactQuality(write("audio_1080p.mp4", audioOnlyMP4()), "1080p"); err == nil {
		t.Fatal("音频-only 显式 1080p 应报错")
	}
}

func audioOnlyMP4() []byte {
	ftyp := probeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := probeBox("mdat", make([]byte, 16))
	moov := probeBox("moov", probeTrack("soun", "mp4a", 0, 0, false))
	return append(append(ftyp, mdat...), moov...)
}

func TestArtifactQualityLabel(t *testing.T) {
	cases := map[string]string{
		"7703934364060503064_1080p.mp4":           "1080p",
		"7703934364060503064_720p_hevc.mp4":       "720p",
		"7703934364060503064_540p.h264.mp4":       "540p",
		"7703934364060503064.mp4":                 "",
		"7703934364060503064_1080p.invalid-1.mp4": "",
		"7703934364060503064.part.mp4":            "",
	}
	for name, want := range cases {
		if got := ArtifactQualityLabel(name); got != want {
			t.Errorf("ArtifactQualityLabel(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestFinalizeArtifactRejectsMismatchAndQuarantinesOld(t *testing.T) {
	dir := t.TempDir()
	const videoID = "7703934364060503064"
	out := filepath.Join(dir, videoID+"_1080p.mp4")

	tmpDirty := writeProbeFile(t, dir, "dirty.part.mp4", probeVideoMP4("avc1", 640, 360))
	if err := FinalizeArtifact(tmpDirty, out, "1080p"); err == nil {
		t.Fatal("360p 临时成品不得落盘为 1080p")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("失败后不应产生目标文件: %v", err)
	}
	if _, err := os.Stat(tmpDirty); !os.IsNotExist(err) {
		t.Fatalf("失败后应清理临时成品: %v", err)
	}

	// 已有脏 1080p 缓存 + 新到的合法 1080p：旧文件应改名隔离，新文件落盘。
	if err := os.WriteFile(out, probeVideoMP4("avc1", 640, 360), 0o644); err != nil {
		t.Fatal(err)
	}
	tmpGood := writeProbeFile(t, dir, "good.part.mp4", probeVideoMP4("hvc1", 1920, 1080))
	if err := FinalizeArtifact(tmpGood, out, "1080p"); err != nil {
		t.Fatalf("合法 1080p 落盘失败: %v", err)
	}
	info := ProbeVideoInfo(out)
	if info.Height != 1080 {
		t.Fatalf("目标文件实际高度 = %d，想要 1080", info.Height)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	quarantined := 0
	for _, e := range entries {
		if strings.Contains(e.Name(), ".invalid-") && strings.HasSuffix(e.Name(), ".mp4") {
			quarantined++
		}
	}
	if quarantined != 1 {
		t.Fatalf("旧脏缓存应隔离 1 个文件，实际 %d: %v", quarantined, entries)
	}
}

func TestLocalPathQuarantinesDirtyExplicitTier(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { invalidateDirIndex(dir) })
	const videoID = "7703934364060503064"
	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(seriesDir, videoID+"_1080p.mp4")
	if err := os.WriteFile(dirty, probeVideoMP4("avc1", 640, 360), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := LocalPath(dir, videoID+"_1080p"); ok {
		t.Fatalf("脏 1080p 缓存不应命中: %q", got)
	}
	if _, err := os.Stat(dirty); !os.IsNotExist(err) {
		t.Fatalf("脏文件应已改名隔离: %v", err)
	}
	entries, _ := os.ReadDir(seriesDir)
	foundInvalid := false
	for _, e := range entries {
		if strings.Contains(e.Name(), ".invalid-") {
			foundInvalid = true
		}
	}
	if !foundInvalid {
		t.Fatalf("应留下 .invalid- 隔离文件: %v", entries)
	}

	if err := os.WriteFile(dirty, probeVideoMP4("hvc1", 1920, 1080), 0o644); err != nil {
		t.Fatal(err)
	}
	invalidateDirIndex(dir)
	if got, ok := LocalPath(dir, videoID+"_1080p"); !ok || got != dirty {
		t.Fatalf("真实 1080p 应命中: %q ok=%v", got, ok)
	}
}

func TestFinalizeArtifactRejectsInvalidBeforeTouchingExistingTarget(t *testing.T) {
	dir := t.TempDir()
	const videoID = "7703934364060503064"
	out := filepath.Join(dir, videoID+"_1080p.mp4")
	goodBytes := probeVideoMP4("hvc1", 1920, 1080)
	if err := os.WriteFile(out, goodBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fakeFTYP := []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
	shortFTYP := probeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	corrupt := []byte("not-an-mp4-file-at-all")
	cases := []struct {
		name    string
		data    []byte
		quality string
	}{
		{"12byte-fake-ftyp", fakeFTYP, "1080p"},
		{"ftyp-only", shortFTYP, "1080p"},
		{"audio-only", audioOnlyMP4(), "1080p"},
		{"audio-only-unlabeled", audioOnlyMP4(), ""},
		{"corrupt", corrupt, "1080p"},
		{"no-dims-video", probeMP4("avc1"), "1080p"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := writeProbeFile(t, dir, tc.name+".part.mp4", tc.data)
			if err := FinalizeArtifact(tmp, out, tc.quality); err == nil {
				t.Fatalf("%s 应被拒绝", tc.name)
			}
			if _, err := os.Stat(tmp); !os.IsNotExist(err) {
				t.Fatalf("%s 失败后应清理临时文件", tc.name)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("%s 不应破坏既有成品: %v", tc.name, err)
			}
			if !bytes.Equal(got, goodBytes) {
				t.Fatalf("%s 改动了既有成品内容", tc.name)
			}
		})
	}
}

func TestValidateArtifactQualityDeclaredHeightRelaxation(t *testing.T) {
	dir := t.TempDir()
	p1080 := writeProbeFile(t, dir, "true1080.mp4", probeVideoMP4("hvc1", 1920, 1080))
	p720 := writeProbeFile(t, dir, "p720.mp4", probeVideoMP4("vvc1", 1280, 720))
	p360 := writeProbeFile(t, dir, "p360.mp4", probeVideoMP4("avc1", 640, 360))

	// 上游 1080p 档自己声明 height=720：真实 720p 放行，真实 1080p 更应放行。
	if err := ValidateArtifactQualityWithDeclaredHeight(p720, "1080p", 720); err != nil {
		t.Fatalf("上游 1080p 档声明 720p、成品 720p 应放行: %v", err)
	}
	if err := ValidateArtifactQualityWithDeclaredHeight(p1080, "1080p", 720); err != nil {
		t.Fatalf("上游声明 720p、实际 1080p 应放行: %v", err)
	}
	if err := ValidateArtifactQualityWithDeclaredHeight(p1080, "1080p", 0); err != nil {
		t.Fatalf("真实 1920x1080 应按严格档位通过: %v", err)
	}

	// 声明 1080/未知，或声明 720 但成品只有 360：仍必须拒绝。
	cases := []struct {
		name     string
		path     string
		declared int
		want     string
	}{
		{"declared1080-actual720", p720, 1080, "实际 720p"},
		{"declared0-actual720", p720, 0, "实际 720p"},
		{"declared720-actual360", p360, 720, "实际 360p"},
		{"declared1080-actual360", p360, 1080, "实际 360p"},
	}
	for _, tc := range cases {
		err := ValidateArtifactQualityWithDeclaredHeight(tc.path, "1080p", tc.declared)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "已拒绝缓存") {
			t.Errorf("%s: 应拒绝并报告 %s，实际 %v", tc.name, tc.want, err)
		}
	}

	// 文件名带 _1080p 的 720p 文件：严格路径仍拒绝，带声明高度时放行。
	labeled := writeProbeFile(t, dir, "7716405639584418840_1080p.mp4", probeVideoMP4("vvc1", 1280, 720))
	if err := ValidateArtifactPath(labeled); err == nil {
		t.Fatal("严格 ValidateArtifactPath 仍应拒绝 _1080p 的 720p 文件")
	}
	if err := ValidateArtifactPathWithDeclaredHeight(labeled, 720); err != nil {
		t.Fatalf("带上游声明高度 720 的读取校验应放行: %v", err)
	}
	if err := ValidateArtifactPathWithDeclaredHeight(labeled, 0); err == nil {
		t.Fatal("无声明高度时读取校验仍应拒绝 720p 冒充 1080p")
	}
}

func TestFinalizeArtifactWithDeclaredHeightAcceptsMislabeledTier(t *testing.T) {
	dir := t.TempDir()
	const videoID = "7716405639584418840"
	out := filepath.Join(dir, videoID+"_1080p.mp4")

	tmpReject := writeProbeFile(t, dir, "reject.part.mp4", probeVideoMP4("vvc1", 1280, 720))
	if err := FinalizeArtifactWithDeclaredHeight(tmpReject, out, "1080p", 0); err == nil {
		t.Fatal("无上游声明高度时 720p 不得落盘为 1080p")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("拒绝后不应产生目标文件: %v", err)
	}

	tmpOK := writeProbeFile(t, dir, "ok.part.mp4", probeVideoMP4("vvc1", 1280, 720))
	if err := FinalizeArtifactWithDeclaredHeight(tmpOK, out, "1080p", 720); err != nil {
		t.Fatalf("上游声明 720p 时 720p 成品应落盘: %v", err)
	}
	if info := ProbeVideoInfo(out); info.Height != 720 {
		t.Fatalf("落盘成品实际高度 = %d，想要 720", info.Height)
	}

	// 已有误标档成品（实际 720p）在新成品替换时应按声明高度校验通过，不被隔离。
	tmpNext := writeProbeFile(t, dir, "next.part.mp4", probeVideoMP4("vvc1", 1280, 720))
	if err := FinalizeArtifactWithDeclaredHeight(tmpNext, out, "1080p", 720); err != nil {
		t.Fatalf("替换已有误标档成品失败: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".invalid-") {
			t.Fatalf("按上游声明放行的成品不应被隔离: %s", e.Name())
		}
	}
}

func TestLocalPathWithDeclaredHeightKeepsMislabeled720(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { invalidateDirIndex(dir) })
	const videoID = "7716405639584418840"
	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(seriesDir, videoID+"_1080p.mp4")
	data := probeVideoMP4("vvc1", 1280, 720)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := LocalPathWithDeclaredHeight(dir, videoID+"_1080p", 720); !ok || got != path {
		t.Fatalf("带声明高度的 720p 误标档应命中: got=%q ok=%v", got, ok)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("命中后原文件应保留且内容不变: err=%v", err)
	}
}
