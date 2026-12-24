package webviewdata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func clearTargetEnv(t *testing.T) {
	t.Helper()
	t.Setenv("FANQIE_WEBVIEW_DATA_DIR", "")
	t.Setenv("WEBVIEW2_USER_DATA_FOLDER", "")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func legacyEB(appData, exeName string) string {
	return filepath.Join(appData, exeName, ProfileDir)
}

func TestMigrateCurrentExeLegacyProfile(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	exeName := "fanqie-desktop-2.0.3-local-219.exe"

	writeFile(t, filepath.Join(legacyEB(appData, exeName), "Default", "Cookies"), "login-cookie")
	writeFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies"), "other-app")

	target, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: exeName})
	if err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	wantTarget := filepath.Join(local, AppName, UserDataFolder)
	if target != wantTarget {
		t.Fatalf("target = %q, want %q", target, wantTarget)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "login-cookie" {
		t.Fatalf("迁移后的 cookie = %q", got)
	}
	if _, err := os.Stat(filepath.Join(appData, exeName)); !os.IsNotExist(err) {
		t.Fatalf("旧 exe 目录应已清理: %v", err)
	}
	if got := readFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies")); got != "other-app" {
		t.Fatalf("magpie 数据被动了: %q", got)
	}
	if got := os.Getenv("WEBVIEW2_USER_DATA_FOLDER"); got != target {
		t.Fatalf("WEBVIEW2_USER_DATA_FOLDER = %q, want %q", got, target)
	}
}

func TestMigrateNewestOtherLegacyWhenCurrentMissing(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()

	oldA := filepath.Join(legacyEB(appData, "fanqie-desktop-1.0.0.exe"), "Default", "Cookies")
	oldB := filepath.Join(legacyEB(appData, "fanqie-desktop-1.1.0.exe"), "Default", "Cookies")
	writeFile(t, oldA, "older")
	writeFile(t, oldB, "newer")
	writeFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies"), "other-app")
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldA, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(legacyEB(appData, "fanqie-desktop-1.0.0.exe")), oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	target, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: "fanqie-desktop-2.0.0.exe"})
	if err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "newer" {
		t.Fatalf("应迁移较新的旧 profile，得到 %q", got)
	}
	for _, name := range []string{"fanqie-desktop-1.0.0.exe", "fanqie-desktop-1.1.0.exe"} {
		if _, err := os.Stat(filepath.Join(appData, name)); !os.IsNotExist(err) {
			t.Fatalf("旧目录 %s 应已清理: %v", name, err)
		}
	}
	if _, err := os.Stat(legacyEB(appData, "magpie.exe")); err != nil {
		t.Fatalf("magpie 数据被动了: %v", err)
	}
}

func TestExistingFixedProfileNotOverwritten(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	exeName := "fanqie-desktop-2.0.3-local-219.exe"

	target := filepath.Join(local, AppName, UserDataFolder)
	writeFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies"), "current-cookie")
	writeFile(t, filepath.Join(legacyEB(appData, exeName), "Default", "Cookies"), "stale-cookie")

	gotTarget, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: exeName})
	if err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	if gotTarget != target {
		t.Fatalf("target = %q, want %q", gotTarget, target)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "current-cookie" {
		t.Fatalf("固定目录已有登录态被覆盖: %q", got)
	}
	if _, err := os.Stat(filepath.Join(appData, exeName)); !os.IsNotExist(err) {
		t.Fatalf("旧目录应仍被清理: %v", err)
	}
}

func TestEmptyFixedDirSkeletonStillMigrates(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	exeName := "fanqie-desktop-2.0.3.exe"

	target := filepath.Join(local, AppName, UserDataFolder)
	if err := os.MkdirAll(filepath.Join(target, ProfileDir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(legacyEB(appData, exeName), "Default", "Cookies"), "login")

	gotTarget, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: exeName})
	if err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	if got := readFile(t, filepath.Join(gotTarget, ProfileDir, "Default", "Cookies")); got != "login" {
		t.Fatalf("空骨架应允许迁移，得到 %q", got)
	}
}

func TestCleanupLeavesOtherProgramsAndNonWebViewData(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	target := filepath.Join(local, AppName, UserDataFolder)
	writeFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies"), "existing")

	// 应清理的旧 WebView 目录
	for _, name := range []string{
		"fanqie-desktop-1.0.0.exe",
		"fanqie-desktop.exe",
		"fanqie-server-1.2.3.exe",
		"fanqie-app.exe",
	} {
		writeFile(t, filepath.Join(legacyEB(appData, name), "Default", "Cookies"), "old")
	}
	// 不应触碰的东西
	writeFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies"), "other")
	writeFile(t, filepath.Join(appData, "fanqie-go", "config", "account.json"), "cfg")
	writeFile(t, filepath.Join(appData, "fanqie-desktop-not-webview.exe", "keep.txt"), "keep")

	if _, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: "fanqie-desktop-1.0.0.exe"}); err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	for _, name := range []string{
		"fanqie-desktop-1.0.0.exe",
		"fanqie-desktop.exe",
		"fanqie-server-1.2.3.exe",
		"fanqie-app.exe",
	} {
		if _, err := os.Stat(filepath.Join(appData, name)); !os.IsNotExist(err) {
			t.Fatalf("%s 应已清理: %v", name, err)
		}
	}
	if got := readFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies")); got != "other" {
		t.Fatalf("magpie 被动了: %q", got)
	}
	if got := readFile(t, filepath.Join(appData, "fanqie-go", "config", "account.json")); got != "cfg" {
		t.Fatalf("fanqie-go 配置目录被动了: %q", got)
	}
	if got := readFile(t, filepath.Join(appData, "fanqie-desktop-not-webview.exe", "keep.txt")); got != "keep" {
		t.Fatalf("非 WebView 同名目录被删了: %q", got)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "existing" {
		t.Fatalf("固定目录被动了: %q", got)
	}
}

func TestTargetOverrides(t *testing.T) {
	appData := t.TempDir()
	local := t.TempDir()

	t.Run("explicit FANQIE_WEBVIEW_DATA_DIR", func(t *testing.T) {
		clearTargetEnv(t)
		custom := filepath.Join(t.TempDir(), "custom-target")
		t.Setenv("FANQIE_WEBVIEW_DATA_DIR", custom)
		target, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: "fanqie-desktop.exe"})
		if err != nil {
			t.Fatal(err)
		}
		if target != custom {
			t.Fatalf("target = %q, want %q", target, custom)
		}
		if got := os.Getenv("WEBVIEW2_USER_DATA_FOLDER"); got != custom {
			t.Fatalf("env = %q, want %q", got, custom)
		}
	})

	t.Run("existing WEBVIEW2_USER_DATA_FOLDER preserved", func(t *testing.T) {
		clearTargetEnv(t)
		custom := filepath.Join(t.TempDir(), "webview2-target")
		t.Setenv("WEBVIEW2_USER_DATA_FOLDER", custom)
		target, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: "fanqie-desktop.exe"})
		if err != nil {
			t.Fatal(err)
		}
		if target != custom {
			t.Fatalf("target = %q, want %q", target, custom)
		}
	})
}

func TestCopyDirFallbackPreservesContents(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "copied")
	writeFile(t, filepath.Join(src, "Default", "Cookies"), "cookie")
	writeFile(t, filepath.Join(src, "Local Storage", "leveldb", "001.log"), "ls")
	if err := copyDir(src, dst); err != nil {
		t.Fatalf("copyDir: %v", err)
	}
	if got := readFile(t, filepath.Join(dst, "Default", "Cookies")); got != "cookie" {
		t.Fatalf("cookie = %q", got)
	}
	if got := readFile(t, filepath.Join(dst, "Local Storage", "leveldb", "001.log")); got != "ls" {
		t.Fatalf("local storage = %q", got)
	}
	if !strings.Contains(dst, "copied") {
		t.Fatal("unexpected dst")
	}
}
