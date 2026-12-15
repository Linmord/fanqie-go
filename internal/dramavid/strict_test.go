package dramavid

import (
	"path/filepath"
	"testing"
)

// 这些是实测里「退出码 0 但画面已经坏了」时 ffmpeg 真正会打的措辞。
func TestStderrHasDecodeError(t *testing.T) {
	bad := []string{
		"[vvc @ 0x1] Decoding error: Invalid data",
		"[h264 @ 0x2] Error while decoding MB 12 34",
		"[vvc @ 0x3] Error submitting packet to decoder: Invalid data found when processing input",
		"[h264 @ 0x4] corrupt decoded frame in stream 0",
	}
	for _, s := range bad {
		if !stderrHasDecodeError(s) {
			t.Fatalf("没认出来：%s", s)
		}
	}
	// 正常转码 + 编码器常规告警都不该算失败
	good := []string{
		"",
		"[libx264 @ 0x5] using cpu capabilities: MMX2 SSE2Fast SSSE3 SSE4.2 AVX FMA3 BMI2 AVX2\n",
		"[mp4 @ 0x6] Starting second pass: moving the moov atom to the beginning of the file\n",
		"[libx264 @ 0x7] frame=  900 fps=0.0 q=0.0 size=0kB time=00:00:29.96 bitrate=0.0kbits/s speed=1x\n",
	}
	for _, s := range good {
		if stderrHasDecodeError(s) {
			t.Fatalf("误伤：%s", s)
		}
	}
}

// 正常转码不能被误伤。
func TestRunFFStrictPassesCleanEncode(t *testing.T) {
	ff, err := FindFFmpeg()
	if err != nil {
		t.Skip("没有 ffmpeg，跳过")
	}
	out := filepath.Join(t.TempDir(), "ok.mp4")
	err = runFFStrict(ff, []string{"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", out})
	if err != nil {
		t.Fatalf("正常转码被判失败：%v", err)
	}
}
