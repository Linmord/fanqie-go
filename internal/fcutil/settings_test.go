package fcutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsRoundTrip(t *testing.T) {
	root := t.TempDir()
	SetRoot(root)

	// Paths 应反映新根目录
	p := Paths()
	if p.Root != root {
		t.Fatalf("Paths().Root = %q, want %q", p.Root, root)
	}
	if p.Data != filepath.Join(root, "data") {
		t.Fatalf("Paths().Data = %q", p.Data)
	}

	// SaveDataDirChoice 写到用户配置目录（本机），读回一致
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
	_ = os.Stat
}