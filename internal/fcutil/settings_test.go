package fcutil

import (
	"os"
	"path/filepath"
	"testing"
)

func isolateTestUserConfig(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("AppData", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HOME", home)
}

func TestConfigDirDefaultAndOverride(t *testing.T) {
	isolateTestUserConfig(t)
	t.Setenv("FANQIE_CONFIG_DIR", "")

	userCfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(userCfg, "fanqie-go", "config")
	if got := ConfigDir(); got != want {
		t.Fatalf("ConfigDir() = %q, want %q", got, want)
	}

	// 不缓存：换用户配置目录后必须立刻跟着变，测试之间才不会串目录。
	isolateTestUserConfig(t)
	userCfg2, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want2 := filepath.Join(userCfg2, "fanqie-go", "config")
	if want2 == want {
		t.Fatal("测试临时目录应不同")
	}
	if got := ConfigDir(); got != want2 {
		t.Fatalf("ConfigDir() 缓存了旧目录: got %q, want %q", got, want2)
	}

	override := filepath.Join(t.TempDir(), "config")
	t.Setenv("FANQIE_CONFIG_DIR", override)
	if got := ConfigDir(); got != override {
		t.Fatalf("FANQIE_CONFIG_DIR 覆盖未生效: got %q, want %q", got, override)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	root := t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", cfgDir)
	isolateTestUserConfig(t) // SaveDataDirChoice 仍写在用户配置目录
	SetRoot(root)

	// Paths 应反映新根目录
	p := Paths()
	if p.Root != root {
		t.Fatalf("Paths().Root = %q, want %q", p.Root, root)
	}
	if p.Data != filepath.Join(root, "data") {
		t.Fatalf("Paths().Data = %q", p.Data)
	}
	if p.ConfigFile != filepath.Join(cfgDir, "app-config.json") {
		t.Fatalf("Paths().ConfigFile = %q", p.ConfigFile)
	}

	// 配置目录固定：换数据根后不变，数据/缓存路径跟着换。
	movedRoot := t.TempDir()
	SetRoot(movedRoot)
	if got := ConfigDir(); got != cfgDir {
		t.Fatalf("SetRoot 后 ConfigDir() = %q, want %q", got, cfgDir)
	}
	p2 := Paths()
	if p2.Data != filepath.Join(movedRoot, "data") {
		t.Fatalf("SetRoot 后 Paths().Data = %q", p2.Data)
	}
	if p2.ConfigFile != filepath.Join(cfgDir, "app-config.json") {
		t.Fatalf("SetRoot 后 ConfigFile 不应变化: %q", p2.ConfigFile)
	}
	SetRoot(root)

	// SaveDataDirChoice 写到隔离后的用户配置目录，读回一致
	dir := filepath.Join(t.TempDir(), "moved")
	if err := SaveDataDirChoice(dir); err != nil {
		t.Fatal(err)
	}
	if got := LoadDataDirChoice(); got != dir {
		t.Fatalf("LoadDataDirChoice() = %q, want %q", got, dir)
	}

	// CacheStats 目录不存在时返回零值，不报错
	stats := CacheStats()
	if len(stats) == 0 {
		t.Fatal("CacheStats 为空")
	}
	for _, st := range stats {
		if st.Name == "" || st.Dir == "" {
			t.Fatalf("CacheStats 项不完整: %+v", st)
		}
	}

	// StatDir 不存在的目录返回零值
	if st := StatDir(filepath.Join(root, "nope")); st.Files != 0 || st.Bytes != 0 {
		t.Fatalf("StatDir 不存在目录应为空: %+v", st)
	}
	// HumanBytes 常见值
	if HumanBytes(0) != "0.0 B" {
		t.Fatalf("HumanBytes(0) = %q", HumanBytes(0))
	}
	if HumanBytes(1536) != "1.5 KB" {
		t.Fatalf("HumanBytes(1536) = %q", HumanBytes(1536))
	}
}
