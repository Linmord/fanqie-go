package dramavid

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// 找一个能生成视频的 ffmpeg；找不到就跳过（CI 上可能没有）。
func testFFmpeg(t *testing.T) string {
	t.Helper()
	ff, err := FindFFmpeg()
	if err != nil {
		t.Skip("没有 ffmpeg，跳过")
	}
	return ff
}

// ProbeUsable 要能识别出「只有音轨、没有画面」的坏成品——这正是
// 《明末孤城》第 114 集（bytevc2 源）转码后落到磁盘的样子。
func TestProbeUsableRejectsAudioOnly(t *testing.T) {
	ff := testFFmpeg(t)
	ffprobe, err := FindFFprobe()
	if err != nil {
		t.Skip("没有 ffprobe，跳过")
	}
	dir := t.TempDir()

	good := filepath.Join(dir, "good.mp4")
	if out, err := exec.Command(ff, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", good).CombinedOutput(); err != nil {
		t.Skipf("生成测试视频失败：%v %s", err, out)
	}
	if !ProbeUsable(ffprobe, good) {
		t.Fatalf("正常成品应判定为可用：%s", good)
	}

	bad := filepath.Join(dir, "bad.mp4")
	if out, err := exec.Command(ff, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:a", "aac", bad).CombinedOutput(); err != nil {
		t.Skipf("生成纯音频文件失败：%v %s", err, out)
	}
	if ProbeUsable(ffprobe, bad) {
		t.Fatalf("只有音轨的成品不能判定为可用：%s", bad)
	}

	empty := filepath.Join(dir, "empty.mp4")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ProbeUsable(ffprobe, empty) {
		t.Fatalf("空文件不能判定为可用：%s", empty)
	}
}

// 没有 ffprobe 时不能把正常播放挡住。
func TestProbeUsableWithoutFFprobe(t *testing.T) {
	if !ProbeUsable("", "whatever.mp4") {
		t.Fatal("没有 ffprobe 时应放行")
	}
}
