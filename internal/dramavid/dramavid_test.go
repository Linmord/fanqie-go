package dramavid

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeFakeFFmpeg(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("fake ffmpeg"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeExternalFFmpeg(t *testing.T, cfgDir, ffmpeg string) {
	t.Helper()
	data, err := json.Marshal(map[string]string{"ffmpeg": ffmpeg})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "external.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExternalFFmpegPriorityAndReset(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", cfgDir)
	t.Setenv("FANQIE_FFMPEG", "")
	ResetFFmpegCache()
	t.Cleanup(ResetFFmpegCache)

	ffA := writeFakeFFmpeg(t, "ffmpeg-a.exe")
	ffB := writeFakeFFmpeg(t, "ffmpeg-b.exe")
	ffC := writeFakeFFmpeg(t, "ffmpeg-c.exe")

	// 配置文件里的路径排在 PATH 前面。
	writeExternalFFmpeg(t, cfgDir, ffA)
	if got := externalFFmpeg(); got != ffA {
		t.Fatalf("externalFFmpeg() = %q, want %q", got, ffA)
	}
	got, err := FindFFmpeg()
	if err != nil || got != ffA {
		t.Fatalf("FindFFmpeg() = %q, %v; want %q", got, err, ffA)
	}

	// 没 Reset 时继续用缓存，改了 external.json 也不会变。
	writeExternalFFmpeg(t, cfgDir, ffB)
	got, err = FindFFmpeg()
	if err != nil || got != ffA {
		t.Fatalf("缓存应继续返回 %q，得到 %q, %v", ffA, got, err)
	}

	ResetFFmpegCache()
	got, err = FindFFmpeg()
	if err != nil || got != ffB {
		t.Fatalf("Reset 后 FindFFmpeg() = %q, %v; want %q", got, err, ffB)
	}

	// FANQIE_FFMPEG 优先级最高，盖过配置目录里的文件。
	t.Setenv("FANQIE_FFMPEG", ffC)
	ResetFFmpegCache()
	got, err = FindFFmpeg()
	if err != nil || got != ffC {
		t.Fatalf("环境变量优先级不符: got %q, %v; want %q", got, err, ffC)
	}
}

func TestKeyHex(t *testing.T) {
	// 真实样片（api/fplaytest/model.json 里那一集的 spade_a）
	spade := "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA=="
	want := "2bc9ec34890c1d3b077cac9a072dbf93"
	got, err := KeyHex(spade)
	if err != nil {
		t.Fatalf("KeyHex 报错: %v", err)
	}
	if got != want {
		t.Fatalf("KeyHex = %q，期望 %q", got, want)
	}
}

func TestKeyHexEmpty(t *testing.T) {
	if _, err := KeyHex("  "); err == nil {
		t.Fatal("空 spade_a 应该报错")
	}
}

func TestKeyHexGarbage(t *testing.T) {
	if _, err := KeyHex("abc"); err == nil {
		t.Fatal("坏 base64 应该报错")
	}
}

func TestValidID(t *testing.T) {
	if !ValidID("7709460605186346008") {
		t.Fatal("正常 vid 应通过")
	}
	for _, bad := range []string{"", "../etc/passwd", "abc", "a/b"} {
		if ValidID(bad) {
			t.Fatalf("%q 应该被拒绝", bad)
		}
	}
}

func TestParseFFProgressSeconds(t *testing.T) {
	cases := []struct {
		key  string
		val  string
		want float64
		ok   bool
	}{
		{"out_time_us", "125000000", 125, true},
		{"out_time_ms", "800000", 0.8, true},
		{"out_time", "00:01:02.500000", 62.5, true},
		{"out_time_us", "N/A", 0, false},
		{"out_time", "bad", 0, false},
		{"frame", "10", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseFFProgressSeconds(tc.key, tc.val)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseFFProgressSeconds(%q, %q) = %v, %v; want %v, %v", tc.key, tc.val, got, ok, tc.want, tc.ok)
		}
	}
}
