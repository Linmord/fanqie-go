package fcutil

import (
	"os"
	"path/filepath"
	"testing"
)

func writeLegacyFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMigrateLegacyConfig(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", cfgDir)
	legacy := t.TempDir()

	writeLegacyFile(t, filepath.Join(legacy, "data", "bookshelf.json"), `[{"id":"old"}]`)
	writeLegacyFile(t, filepath.Join(legacy, "data", "settings.json"), `{"fontSize":22}`)
	writeLegacyFile(t, filepath.Join(legacy, "data", "account.json"), `{"old":true}`)
	writeLegacyFile(t, filepath.Join(legacy, "data", "unrelated.txt"), "不要复制")
	writeLegacyFile(t, filepath.Join(legacy, "external.json"), `{"ffmpeg":"C:\\ffmpeg.exe"}`)

	// 新目录里已有的配置优先，旧文件不能覆盖。
	writeLegacyFile(t, filepath.Join(cfgDir, "account.json"), `{"new":true}`)

	if err := MigrateLegacyConfig(legacy); err != nil {
		t.Fatal(err)
	}

	if got := readTestFile(t, filepath.Join(cfgDir, "bookshelf.json")); got != `[{"id":"old"}]` {
		t.Fatalf("bookshelf.json 未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(cfgDir, "settings.json")); got != `{"fontSize":22}` {
		t.Fatalf("settings.json 未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(cfgDir, "external.json")); got != `{"ffmpeg":"C:\\ffmpeg.exe"}` {
		t.Fatalf("external.json 未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(cfgDir, "account.json")); got != `{"new":true}` {
		t.Fatalf("已有配置被覆盖: %q", got)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "unrelated.txt")); !os.IsNotExist(err) {
		t.Fatal("只应迁移已知配置文件")
	}

	// 源文件保留，等迁移数据目录时统一清理。
	for _, name := range []string{"bookshelf.json", "settings.json", "account.json"} {
		if _, err := os.Stat(filepath.Join(legacy, "data", name)); err != nil {
			t.Fatalf("旧配置 %s 不应被删除: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(legacy, "external.json")); err != nil {
		t.Fatalf("旧 external.json 不应被删除: %v", err)
	}

	// 重复迁移同样不能覆盖。
	writeLegacyFile(t, filepath.Join(legacy, "data", "bookshelf.json"), `[{"id":"newer-old"}]`)
	if err := MigrateLegacyConfig(legacy); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, filepath.Join(cfgDir, "bookshelf.json")); got != `[{"id":"old"}]` {
		t.Fatalf("重复迁移覆盖了配置: %q", got)
	}
}

func TestMigrateLegacyConfigEmptyRoot(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	if err := MigrateLegacyConfig(""); err != nil {
		t.Fatalf("空数据根应直接返回: %v", err)
	}
}
