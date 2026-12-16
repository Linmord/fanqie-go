package fcutil

import (
	"os/exec"
	"strings"
	"testing"
)

func TestPrepareMediaCommandRemovesProxy(t *testing.T) {
	cmd := exec.Command("ffmpeg")
	cmd.Env = []string{
		"PATH=C:\\bin",
		"HTTP_PROXY=http://127.0.0.1:7890",
		"HTTPS_PROXY=http://127.0.0.1:7890",
		"ALL_PROXY=socks5://127.0.0.1:7890",
		"http_proxy=http://127.0.0.1:7890",
		"NO_PROXY=127.0.0.1",
		"FANQIE_FFMPEG=D:\\ffmpeg.exe",
	}
	PrepareMediaCommand(cmd)
	env := strings.Join(cmd.Env, "\n")
	for _, unwanted := range []string{"HTTP_PROXY=", "HTTPS_PROXY=", "ALL_PROXY=", "http_proxy="} {
		if strings.Contains(env, unwanted) {
			t.Fatalf("媒体进程仍携带 %s：\n%s", unwanted, env)
		}
	}
	for _, kept := range []string{"PATH=C:\\bin", "NO_PROXY=127.0.0.1", "FANQIE_FFMPEG=D:\\ffmpeg.exe"} {
		if !strings.Contains(env, kept) {
			t.Fatalf("无关环境变量被删除：%s", kept)
		}
	}
}
