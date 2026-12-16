package audiodrm

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestAppendAudioUserAgentOnlyForRemoteInputs(t *testing.T) {
	base := []string{"-decryption_key", "secret", "-i"}
	local := appendAudioUserAgent(append([]string(nil), base...), `D:\fanqie_data\audio\001.encrypted.m4a`)
	if reflect.DeepEqual(local, base) == false {
		t.Fatalf("本地密文不应带网络 UA 参数：%#v", local)
	}
	for _, target := range []string{"https://cdn.example/audio.m4a", "http://cdn.example/audio.m4a"} {
		remote := appendAudioUserAgent(append([]string(nil), base...), target)
		want := []string{"-decryption_key", "secret", "-i", "-user_agent", audioUA}
		if len(remote) != len(want) || !reflect.DeepEqual(remote[:3], want[:3]) || remote[3] != "-user_agent" || remote[4] != audioUA {
			t.Fatalf("远程地址应带网络 UA：target=%s args=%#v", target, remote)
		}
	}
}

func writeTestAudio(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAudioCacheUsesItemDirectory(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	want := filepath.Join(Dir(), "item-1", "item-1-0.v2.ogg")
	if got := PathOf("item-1", "0"); got != want {
		t.Fatalf("新音频路径 = %q, want %q", got, want)
	}

	writeTestAudio(t, want, audioMinBytes)
	if got, ok := Cached("item-1", "0"); !ok || got != want {
		t.Fatalf("新目录缓存未命中：path=%q ok=%v", got, ok)
	}
}

func TestAudioCacheReadsAndStatsLegacyFlatFiles(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	legacyV2 := legacyPathOfV2("item-v2", "0")
	legacyM4A := legacyPathOfM4A("item-m4a", "0")
	writeTestAudio(t, legacyV2, audioMinBytes+11)
	writeTestAudio(t, legacyM4A, audioMinBytes+22)

	if got, ok := Cached("item-v2", "0"); !ok || got != legacyV2 {
		t.Fatalf("旧 v2 平铺缓存未命中：path=%q ok=%v", got, ok)
	}
	if got, ok := Cached("item-m4a", "0"); !ok || got != legacyM4A {
		t.Fatalf("旧 M4A 平铺缓存未命中：path=%q ok=%v", got, ok)
	}

	stats := CacheStats([]string{"item-v2", "item-m4a"}, "0")
	if len(stats) != 2 || !stats[0].Exists || stats[0].Bytes != audioMinBytes+11 ||
		!stats[1].Exists || stats[1].Bytes != audioMinBytes+22 {
		t.Fatalf("旧平铺缓存统计不正确：%+v", stats)
	}
}

func TestRemoveCacheFilesDeletesNewAndLegacyFlatFiles(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	paths := []string{
		PathOf("item-1", "0"),
		PathOfM4A("item-1", "0"),
		legacyPathOfV2("item-1", "0"),
		legacyPathOf("item-1", "0"),
		legacyPathOfM4A("item-1", "0"),
	}
	for _, path := range paths {
		writeTestAudio(t, path, 128)
	}

	removed, freed, err := removeCacheFiles("item-1", "0")
	if err != nil {
		t.Fatal(err)
	}
	if removed != len(paths) || freed != int64(len(paths)*128) {
		t.Fatalf("删除计数错误：removed=%d freed=%d", removed, freed)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("文件未删除：%s", path)
		}
	}
	if _, err := os.Stat(filepath.Dir(paths[0])); !os.IsNotExist(err) {
		t.Fatalf("空的章节音频目录未清理")
	}
}
