package dramavid

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStatValueParsesSignalStats(t *testing.T) {
	text := `[Parsed_metadata_1 @ 0x1] frame:0    pts:0       pts_time:0
[Parsed_metadata_1 @ 0x1] lavfi.signalstats.YMIN=0
[Parsed_metadata_1 @ 0x1] lavfi.signalstats.YAVG=97.4523
[Parsed_metadata_1 @ 0x1] lavfi.signalstats.YMAX=255
`
	v, ok := statValue(text, "lavfi.signalstats.YAVG")
	if !ok || v < 97 || v > 98 {
		t.Fatalf("v=%v ok=%v", v, ok)
	}
	if _, ok := statValue(text, "lavfi.signalstats.YAVG2"); ok {
		t.Fatal("不该匹配到别的键")
	}
}

// 整片纯黑的成品必须被拦下；能出画面的成品不能被误伤。
func TestHasPictureRejectsBlackVideo(t *testing.T) {
	ff, err := FindFFmpeg()
	if err != nil || ff == "" {
		t.Skip("没有 ffmpeg")
	}
	dir := t.TempDir()
	black := filepath.Join(dir, "black.mp4")
	color := filepath.Join(dir, "color.mp4")
	mk := func(out, src string) {
		cmd := exec.Command(ff, "-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", src, "-t", "3", "-r", "25",
			"-c:v", "libx264", "-pix_fmt", "yuv420p", out)
		hideCmd(cmd)
		if err := cmd.Run(); err != nil {
			t.Skipf("生成样片失败：%v", err)
		}
	}
	mk(black, "color=c=black:s=320x180:d=3:r=25")
	mk(color, "testsrc=s=320x180:d=3:r=25")
	if hasPicture(ff, black) {
		t.Fatal("纯黑成品被当成能播")
	}
	if !hasPicture(ff, color) {
		t.Fatal("彩色样片被误判成黑屏")
	}
}
