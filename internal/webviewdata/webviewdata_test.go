package webviewdata

import (
	"errors"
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
	if got := readFile(t, filepath.Join(legacyEB(appData, exeName), "Default", "Cookies")); got != "stale-cookie" {
		t.Fatalf("跳过迁移时旧目录不应被删除/修改，得到 %q", got)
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

	// 应清理的旧 WebView 目录
	legacyNames := []string{
		"fanqie-desktop-1.0.0.exe",
		"fanqie-desktop.exe",
		"fanqie-server-1.2.3.exe",
		"fanqie-app.exe",
		"fanqie-dev.exe",
		"fanqie-reader-1.2.3.exe",
	}
	for _, name := range legacyNames {
		writeFile(t, filepath.Join(legacyEB(appData, name), "Default", "Cookies"), "old-"+name)
	}
	// 不应触碰的东西
	writeFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies"), "other")
	writeFile(t, filepath.Join(appData, "fanqie-go", "config", "account.json"), "cfg")
	writeFile(t, filepath.Join(appData, "fanqie-desktop-not-webview.exe", "keep.txt"), "keep")
	writeFile(t, filepath.Join(appData, "fanqie-dev-not-webview.exe", "keep.txt"), "keep-dev")
	writeFile(t, filepath.Join(appData, "fanqie-reader-not-webview.exe", "keep.txt"), "keep-reader")

	if _, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: "fanqie-desktop-1.0.0.exe"}); err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	for _, name := range legacyNames {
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
	if got := readFile(t, filepath.Join(appData, "fanqie-dev-not-webview.exe", "keep.txt")); got != "keep-dev" {
		t.Fatalf("非 WebView 的 dev 目录被删了: %q", got)
	}
	if got := readFile(t, filepath.Join(appData, "fanqie-reader-not-webview.exe", "keep.txt")); got != "keep-reader" {
		t.Fatalf("非 WebView 的 reader 目录被删了: %q", got)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "old-fanqie-desktop-1.0.0.exe" {
		t.Fatalf("固定目录应包含迁移后的 profile，得到: %q", got)
	}
}

func TestMigrateSuccessCleanupDeletesOnlyLegacyWebViewDirs(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	currentExe := "fanqie-desktop-2.0.3.exe"

	// 当前 exe 的旧目录会被真正迁移，用来触发本次的 cleanupLegacy。
	writeFile(t, filepath.Join(legacyEB(appData, currentExe), "Default", "Cookies"), "current-login")

	// 同批其它变体旧目录都带 EBWebView：迁移成功后应被清理。
	legacyVariants := []string{
		"fanqie-desktop.exe",
		"fanqie-desktop-1.0.0.exe",
		"fanqie-dev.exe",
		"fanqie-dev-1.2.3.exe",
		"fanqie-reader.exe",
		"fanqie-reader-1.2.3.exe",
	}
	for _, name := range legacyVariants {
		writeFile(t, filepath.Join(legacyEB(appData, name), "Default", "Cookies"), "cookie-"+name)
	}

	// 其它程序目录不能动。
	writeFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies"), "magpie-cookie")
	writeFile(t, filepath.Join(appData, "magpie.exe", "keep.txt"), "magpie-keep")

	// 无 EBWebView 的同名/变体目录也不能动。
	notWebView := []string{
		"fanqie-desktop-not-webview.exe",
		"fanqie-dev-not-webview.exe",
		"fanqie-reader-not-webview.exe",
	}
	for _, name := range notWebView {
		writeFile(t, filepath.Join(appData, name, "keep.txt"), "keep-"+name)
	}

	target, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: currentExe})
	if err != nil {
		t.Fatalf("PrepareWith: %v", err)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "current-login" {
		t.Fatalf("固定目录应包含当前 exe 迁移后的 cookie，得到 %q", got)
	}

	for _, name := range append([]string{currentExe}, legacyVariants...) {
		if _, err := os.Stat(filepath.Join(appData, name)); !os.IsNotExist(err) {
			t.Fatalf("%s 应在迁移成功后被清理: %v", name, err)
		}
	}

	if got := readFile(t, filepath.Join(legacyEB(appData, "magpie.exe"), "Default", "Cookies")); got != "magpie-cookie" {
		t.Fatalf("magpie 的 EBWebView 被动了: %q", got)
	}
	if got := readFile(t, filepath.Join(appData, "magpie.exe", "keep.txt")); got != "magpie-keep" {
		t.Fatalf("magpie 目录其它文件被动了: %q", got)
	}
	for _, name := range notWebView {
		if got := readFile(t, filepath.Join(appData, name, "keep.txt")); got != "keep-"+name {
			t.Fatalf("非 WebView 同名目录 %s 被改动了: %q", name, got)
		}
	}
}

func TestMigrateFailureFallsBackAndRetries(t *testing.T) {
	clearTargetEnv(t)
	appData := t.TempDir()
	local := t.TempDir()
	exeName := "fanqie-desktop-2.0.3.exe"
	srcCookie := filepath.Join(legacyEB(appData, exeName), "Default", "Cookies")
	writeFile(t, srcCookie, "login-cookie")

	// 第一次启动：模拟旧目录被占用/锁定导致迁移失败。
	attempts := 0
	failed := Options{
		AppDataDir: appData, LocalAppData: local, ExeName: exeName,
		migrate: func(src, dst string) error {
			attempts++
			return errors.New("simulated locked legacy profile")
		},
	}
	target, err := PrepareWith(failed)
	if err == nil {
		t.Fatal("首次迁移失败应返回错误")
	}
	if attempts != 1 {
		t.Fatalf("迁移尝试次数 = %d, want 1", attempts)
	}
	if got := readFile(t, srcCookie); got != "login-cookie" {
		t.Fatalf("迁移失败后旧目录数据应保留，得到 %q", got)
	}
	if _, err := os.Stat(filepath.Join(target, ProfileDir)); !os.IsNotExist(err) {
		t.Fatalf("迁移失败后固定目录不应出现新 profile: %v", err)
	}
	if has, err := dirHasAnyFile(target); err != nil || has {
		t.Fatalf("迁移失败后固定目录应保持可重试的空状态: has=%v err=%v", has, err)
	}
	if got, want := os.Getenv("WEBVIEW2_USER_DATA_FOLDER"), filepath.Join(appData, exeName); got != want {
		t.Fatalf("迁移失败应回退旧 userDataFolder %q，实际 %q", want, got)
	}

	// 第二次启动（模拟新进程）：环境变量恢复默认，固定目录仍为空，重试成功。
	clearTargetEnv(t)
	gotTarget, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: exeName})
	if err != nil {
		t.Fatalf("第二次启动重试迁移: %v", err)
	}
	if gotTarget != target {
		t.Fatalf("target = %q, want %q", gotTarget, target)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "login-cookie" {
		t.Fatalf("重试后固定目录 cookie = %q", got)
	}
	if _, err := os.Stat(filepath.Join(appData, exeName)); !os.IsNotExist(err) {
		t.Fatalf("迁移成功旧目录应已清理: %v", err)
	}
	if got := os.Getenv("WEBVIEW2_USER_DATA_FOLDER"); got != target {
		t.Fatalf("迁移成功后 env = %q, want %q", got, target)
	}

	// 第三次启动：固定目录非空，跳过迁移且保持登录态。
	clearTargetEnv(t)
	if _, err := PrepareWith(Options{AppDataDir: appData, LocalAppData: local, ExeName: exeName}); err != nil {
		t.Fatalf("第三次启动: %v", err)
	}
	if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "login-cookie" {
		t.Fatalf("第三次启动后 cookie = %q", got)
	}
	if got := os.Getenv("WEBVIEW2_USER_DATA_FOLDER"); got != target {
		t.Fatalf("第三次启动 env = %q, want %q", got, target)
	}
}

func TestMigrateDevAndReaderLegacyProfiles(t *testing.T) {
	for _, legacyExe := range []string{
		"fanqie-dev.exe",
		"fanqie-dev-1.2.3.exe",
		"fanqie-reader.exe",
		"fanqie-reader-1.2.3.exe",
	} {
		t.Run(legacyExe, func(t *testing.T) {
			clearTargetEnv(t)
			appData := t.TempDir()
			local := t.TempDir()
			writeFile(t, filepath.Join(legacyEB(appData, legacyExe), "Default", "Cookies"), "old-login")

			target, err := PrepareWith(Options{
				AppDataDir: appData, LocalAppData: local,
				// 当前 exe 目录不存在，必须靠白名单选中 dev/reader 旧目录。
				ExeName: "fanqie-desktop-2.0.0.exe",
			})
			if err != nil {
				t.Fatalf("PrepareWith: %v", err)
			}
			if got := readFile(t, filepath.Join(target, ProfileDir, "Default", "Cookies")); got != "old-login" {
				t.Fatalf("迁移后的 cookie = %q", got)
			}
			if _, err := os.Stat(filepath.Join(appData, legacyExe)); !os.IsNotExist(err) {
				t.Fatalf("%s 旧目录应已清理: %v", legacyExe, err)
			}
		})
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
