package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

// isolateSettingsDirs 把数据根、配置目录和「用户配置目录」都隔离到临时目录，
// 避免设置相关测试碰到真实 AppData。
func isolateSettingsDirs(t *testing.T) (root, cfgDir string) {
	t.Helper()
	root = t.TempDir()
	cfgDir = t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", cfgDir)
	userCfg := t.TempDir()
	t.Setenv("AppData", userCfg)
	t.Setenv("XDG_CONFIG_HOME", userCfg)
	t.Setenv("HOME", userCfg)
	fcutil.SetRoot(root)
	return root, cfgDir
}

func writeSettingsTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readSettingsTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCopyTreeMergesExistingDir(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	writeSettingsTestFile(t, filepath.Join(src, "a.txt"), "new-a")
	writeSettingsTestFile(t, filepath.Join(src, "sub", "b.bin"), "bbbbbb")
	writeSettingsTestFile(t, filepath.Join(src, "sub", "deep", "c.txt"), "ccc")

	writeSettingsTestFile(t, filepath.Join(dst, "a.txt"), "stale-and-longer")
	writeSettingsTestFile(t, filepath.Join(dst, "extra.txt"), "keep")

	files, bytes, err := copyTree(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if files != 3 {
		t.Fatalf("copyTree files = %d, want 3", files)
	}
	wantBytes := int64(len("new-a") + len("bbbbbb") + len("ccc"))
	if bytes != wantBytes {
		t.Fatalf("copyTree bytes = %d, want %d", bytes, wantBytes)
	}

	if got := readSettingsTestFile(t, filepath.Join(dst, "a.txt")); got != "new-a" {
		t.Fatalf("冲突文件未覆盖: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(dst, "sub", "b.bin")); got != "bbbbbb" {
		t.Fatalf("子目录文件未复制: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(dst, "sub", "deep", "c.txt")); got != "ccc" {
		t.Fatalf("深层文件未复制: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(dst, "extra.txt")); got != "keep" {
		t.Fatalf("目标额外文件应保留: %q", got)
	}
}

func TestSetDataDirMergesAndKeepsConfig(t *testing.T) {
	oldRoot, cfgDir := isolateSettingsDirs(t)
	newRoot := t.TempDir()

	writeSettingsTestFile(t, filepath.Join(oldRoot, "cache", "chapters", "a.txt"), "chapter-a")
	writeSettingsTestFile(t, filepath.Join(oldRoot, "offline", "images", "img.bin"), "img")
	writeSettingsTestFile(t, filepath.Join(oldRoot, "data", "drama", "ep.mp4"), "video")
	writeSettingsTestFile(t, filepath.Join(oldRoot, "data", "bookshelf.json"), `{"old":1}`)
	writeSettingsTestFile(t, filepath.Join(oldRoot, "data", "account.json"), `{"old-account":true}`)
	writeSettingsTestFile(t, filepath.Join(oldRoot, "external.json"), `{"ffmpeg":"C:\\old.exe"}`)
	writeSettingsTestFile(t, filepath.Join(oldRoot, "ws-token.txt"), "token")

	// 新目录已有部分内容：冲突文件应被旧目录覆盖，额外文件保留。
	writeSettingsTestFile(t, filepath.Join(newRoot, "cache", "chapters", "a.txt"), "stale")
	writeSettingsTestFile(t, filepath.Join(newRoot, "cache", "extra.txt"), "keep")
	// 固定配置目录里的新配置不能被旧文件覆盖。
	writeSettingsTestFile(t, filepath.Join(cfgDir, "account.json"), `{"new-account":true}`)

	g := newGateway()
	v, err := g.mSetDataDir(map[string]any{"dir": newRoot})
	if err != nil {
		t.Fatal(err)
	}
	res, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("setDataDir 返回类型不对: %T", v)
	}
	if res["moved"] != 3 {
		t.Fatalf("moved = %v, want 3", res["moved"])
	}
	if res["files"] != 5 {
		t.Fatalf("files = %v, want 5", res["files"])
	}
	wantBytes := int64(len("chapter-a") + len("img") + len("video") + len(`{"old":1}`) + len(`{"old-account":true}`))
	if res["bytes"] != wantBytes {
		t.Fatalf("bytes = %v, want %d", res["bytes"], wantBytes)
	}
	if res["root"] != filepath.Clean(newRoot) {
		t.Fatalf("root = %v, want %q", res["root"], newRoot)
	}
	if got := fcutil.Paths().Root; got != filepath.Clean(newRoot) {
		t.Fatalf("数据根未切换: %q", got)
	}

	if got := readSettingsTestFile(t, filepath.Join(newRoot, "cache", "chapters", "a.txt")); got != "chapter-a" {
		t.Fatalf("冲突缓存未覆盖: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(newRoot, "cache", "extra.txt")); got != "keep" {
		t.Fatalf("新目录额外文件应保留: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(newRoot, "offline", "images", "img.bin")); got != "img" {
		t.Fatalf("离线文件未迁移: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(newRoot, "data", "drama", "ep.mp4")); got != "video" {
		t.Fatalf("短剧文件未迁移: %q", got)
	}

	// 旧缓存清掉了，但旧根和 ws-token.txt 保留。
	for _, part := range []string{"cache", "offline", "data"} {
		if _, err := os.Stat(filepath.Join(oldRoot, part)); !os.IsNotExist(err) {
			t.Fatalf("旧目录 %s 应被清理: %v", part, err)
		}
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "ws-token.txt")); got != "token" {
		t.Fatalf("旧根 ws-token.txt 应保留: %q", got)
	}

	// 配置进入固定目录，且已有新配置优先。
	if got := readSettingsTestFile(t, filepath.Join(cfgDir, "bookshelf.json")); got != `{"old":1}` {
		t.Fatalf("旧书架未迁移到配置目录: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(cfgDir, "account.json")); got != `{"new-account":true}` {
		t.Fatalf("配置目录已有文件被覆盖: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(cfgDir, "external.json")); got != `{"ffmpeg":"C:\\old.exe"}` {
		t.Fatalf("旧 external.json 未迁移: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "external.json")); got != `{"ffmpeg":"C:\\old.exe"}` {
		t.Fatalf("旧根 external.json 应保留（旧根不整体删除）: %q", got)
	}

	if got := fcutil.LoadDataDirChoice(); got != filepath.Clean(newRoot) {
		t.Fatalf("数据目录选择未保存: %q", got)
	}
}

func TestSetDataDirFailureKeepsOldRoot(t *testing.T) {
	oldRoot, cfgDir := isolateSettingsDirs(t)
	newRoot := t.TempDir()

	writeSettingsTestFile(t, filepath.Join(oldRoot, "cache", "chapters", "a.txt"), "chapter-a")
	writeSettingsTestFile(t, filepath.Join(oldRoot, "data", "bookshelf.json"), `{"old":1}`)
	writeSettingsTestFile(t, filepath.Join(oldRoot, "ws-token.txt"), "token")
	// 目标 cache 位置是文件，复制目录必然失败。
	writeSettingsTestFile(t, filepath.Join(newRoot, "cache"), "not-a-dir")

	g := newGateway()
	_, err := g.mSetDataDir(map[string]any{"dir": newRoot})
	if err == nil {
		t.Fatal("目标目录不可写时应失败")
	}
	if !strings.Contains(err.Error(), "cache") {
		t.Fatalf("错误应指明失败的缓存块: %v", err)
	}
	if got := fcutil.Paths().Root; got != oldRoot {
		t.Fatalf("失败后数据根不应切换: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "cache", "chapters", "a.txt")); got != "chapter-a" {
		t.Fatalf("失败后旧缓存不应被改动: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "data", "bookshelf.json")); got != `{"old":1}` {
		t.Fatalf("失败后旧数据不应被改动: %q", got)
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "ws-token.txt")); got != "token" {
		t.Fatalf("失败后旧根文件不应被改动: %q", got)
	}
	if got := fcutil.LoadDataDirChoice(); got != "" {
		t.Fatalf("失败后不应记录数据目录选择: %q", got)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "bookshelf.json")); err != nil {
		t.Fatalf("复制前仍应完成旧配置迁移: %v", err)
	}
}

func TestSetDataDirRefusesConfigInsideOldData(t *testing.T) {
	oldRoot := t.TempDir()
	cfgDir := filepath.Join(oldRoot, "data", "config")
	t.Setenv("FANQIE_CONFIG_DIR", cfgDir)
	userCfg := t.TempDir()
	t.Setenv("AppData", userCfg)
	t.Setenv("XDG_CONFIG_HOME", userCfg)
	t.Setenv("HOME", userCfg)
	fcutil.SetRoot(oldRoot)
	writeSettingsTestFile(t, filepath.Join(oldRoot, "data", "bookshelf.json"), `{"old":1}`)

	g := newGateway()
	_, err := g.mSetDataDir(map[string]any{"dir": t.TempDir()})
	if err == nil {
		t.Fatal("配置目录位于待删除数据目录内时应拒绝迁移")
	}
	if !strings.Contains(err.Error(), "配置目录") {
		t.Fatalf("错误应说明配置目录冲突: %v", err)
	}
	if got := readSettingsTestFile(t, filepath.Join(oldRoot, "data", "bookshelf.json")); got != `{"old":1}` {
		t.Fatalf("拒绝迁移后旧配置不应被删除: %q", got)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "bookshelf.json")); !os.IsNotExist(err) {
		t.Fatalf("拒绝迁移时不应写配置目录: %v", err)
	}
}

func TestSetFFmpegInvalidatesCache(t *testing.T) {
	root, cfgDir := isolateSettingsDirs(t)
	t.Setenv("FANQIE_FFMPEG", "")
	dramavid.ResetFFmpegCache()
	t.Cleanup(dramavid.ResetFFmpegCache)

	ffA := filepath.Join(t.TempDir(), "ffmpeg-a.exe")
	ffB := filepath.Join(t.TempDir(), "ffmpeg-b.exe")
	writeSettingsTestFile(t, ffA, "a")
	writeSettingsTestFile(t, ffB, "b")

	g := newGateway()
	if _, err := g.mSetFFmpeg(map[string]any{"path": ffA}); err != nil {
		t.Fatal(err)
	}
	if got, err := dramavid.FindFFmpeg(); err != nil || got != ffA {
		t.Fatalf("FindFFmpeg() = %q, %v; want %q", got, err, ffA)
	}

	// 不手动 Reset：mSetFFmpeg 自己必须让新路径立即生效。
	if _, err := g.mSetFFmpeg(map[string]any{"path": ffB}); err != nil {
		t.Fatal(err)
	}
	if got, err := dramavid.FindFFmpeg(); err != nil || got != ffB {
		t.Fatalf("切换后 FindFFmpeg() = %q, %v; want %q", got, err, ffB)
	}

	data, err := os.ReadFile(filepath.Join(cfgDir, "external.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]string
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["ffmpeg"] != ffB {
		t.Fatalf("external.json 内容不符: %v", cfg)
	}
	if _, err := os.Stat(filepath.Join(root, "external.json")); !os.IsNotExist(err) {
		t.Fatalf("external.json 不应写到数据根: %v", err)
	}
}
