// Package webviewdata 统一固定 WebView2 的用户数据目录，并把旧版本按 exe 文件名
// 散落在 %APPDATA% 下的 WebView2 登录态迁移到固定目录。
//
// 多进程注意：桌面壳（fanqie-app）、fanqie-dev 与 fanqie-reader 共用同一个固定
// profile，这里没有单实例锁；同时启动多个 GUI 进程可能争用同一个 WebView2 profile
// （浏览器进程占用、profile 并发读写）。同一时间只运行一个 GUI 进程；需要并行
// 调试时，用 FANQIE_WEBVIEW_DATA_DIR 或 WEBVIEW2_USER_DATA_FOLDER 指向独立目录。
package webviewdata

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	// AppName 同时作为 MyGO 应用名和固定目录在 LOCALAPPDATA 下的父目录名。
	// 固定成常量后，同一程序所有窗口、不同版本 exe 都共用同一个 profile。
	AppName = "fanqie-desktop"
	// UserDataFolder 是传给 WebView2 的 userDataFolder 子目录名。
	UserDataFolder = "WebView2"
	// ProfileDir 是 WebView2 在 userDataFolder 内实际保存 cookie、登录态的目录名。
	ProfileDir = "EBWebView"

	targetEnv   = "FANQIE_WEBVIEW_DATA_DIR"
	webview2Env = "WEBVIEW2_USER_DATA_FOLDER"
)

// Options 允许测试/调用方覆盖路径；零值表示使用当前进程的真实位置。
type Options struct {
	TargetDir    string
	AppDataDir   string // %APPDATA%：旧版 webview_go 按 exe 名建目录的父目录
	LocalAppData string // %LOCALAPPDATA%：固定目录的父目录
	ExeName      string // 当前 exe 文件名（含 .exe），用于识别旧目录

	// migrate 仅供测试注入迁移失败；为零值时使用 migrateEBWebView。
	migrate func(src, dst string) error
}

// FixedDir 返回默认固定 userDataFolder：%LOCALAPPDATA%\fanqie-desktop\WebView2。
func FixedDir() string {
	base := ""
	if dir, err := os.UserCacheDir(); err == nil {
		base = dir
	}
	if base == "" {
		base = os.Getenv("LocalAppData")
	}
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, AppName, UserDataFolder)
}

// Prepare 在创建任何 WebView2 / MyGO 窗口之前调用：确定固定 userDataFolder，
// 必要时迁移旧登录态、清理旧目录，并设置 WEBVIEW2_USER_DATA_FOLDER 让
// webview_go 和 MyGO 都落到同一个目录。失败只记日志，不阻断程序启动。
//
// 迁移失败时本次进程会把 WEBVIEW2_USER_DATA_FOLDER 回退到旧的 exe 同名目录；
// 固定目录保持为空，下次启动会重试迁移，只有迁移成功后才清理旧目录。
func Prepare() string {
	dir, err := PrepareWith(Options{})
	if err != nil {
		log.Printf("webviewdata: %v", err)
	}
	return dir
}

// PrepareWith 与 Prepare 相同，但允许指定根目录并返回错误，供测试隔离真实 AppData。
func PrepareWith(o Options) (string, error) {
	localAppData := strings.TrimSpace(o.LocalAppData)
	if localAppData == "" && runtime.GOOS == "windows" {
		if dir, err := os.UserCacheDir(); err == nil {
			localAppData = dir
		}
	}
	appData := strings.TrimSpace(o.AppDataDir)
	if appData == "" && runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil {
			appData = dir
		}
	}
	exeName := strings.TrimSpace(o.ExeName)
	if exeName == "" {
		if exe, err := os.Executable(); err == nil {
			exeName = filepath.Base(exe)
		}
	}

	target := resolveTarget(o.TargetDir, localAppData)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return target, fmt.Errorf("解析 WebView2 固定目录失败: %w", err)
	}
	target = absTarget

	if err := os.MkdirAll(target, 0o755); err != nil {
		if ferr := fallbackLegacyEnv(appData, exeName, ""); ferr != nil {
			return target, fmt.Errorf("创建 WebView2 固定目录 %s 失败: %w；回退旧目录环境变量也失败: %v", target, err, ferr)
		}
		return target, fmt.Errorf("创建 WebView2 固定目录 %s 失败: %w", target, err)
	}

	empty, err := targetIsEmpty(target)
	if err != nil {
		if ferr := fallbackLegacyEnv(appData, exeName, ""); ferr != nil {
			return target, fmt.Errorf("检查 WebView2 固定目录失败: %w；回退旧目录环境变量也失败: %v", err, ferr)
		}
		return target, fmt.Errorf("检查 WebView2 固定目录失败: %w", err)
	}

	migrated := false
	if empty && appData != "" {
		src, err := findLegacyEBWebView(appData, exeName)
		if err != nil {
			if ferr := fallbackLegacyEnv(appData, exeName, ""); ferr != nil {
				return target, fmt.Errorf("扫描旧 WebView2 目录失败: %w；回退旧目录环境变量也失败: %v", err, ferr)
			}
			return target, fmt.Errorf("扫描旧 WebView2 目录失败: %w", err)
		}
		if src != "" {
			dst := filepath.Join(target, ProfileDir)
			migrate := o.migrate
			if migrate == nil {
				migrate = migrateEBWebView
			}
			if err := migrate(src, dst); err != nil {
				// 迁移失败时本次启动回退到旧 userDataFolder（src 的父目录，即
				// %APPDATA%\<旧 exe 名>，里面就是原 EBWebView），绝不能把
				// WEBVIEW2_USER_DATA_FOLDER 继续指向空的固定目录，否则 WebView2
				// 会往新目录写一个全新 profile，下次启动 targetIsEmpty 为 false
				// 跳过迁移。migrateEBWebView 失败不会留下半截 EBWebView，且临时
				// 目录在目标目录外，所以 target 仍为空，下次启动会重新尝试迁移；
				// 在真正成功迁移之前一律不清理任何旧目录。
				if ferr := fallbackLegacyEnv(appData, exeName, src); ferr != nil {
					return target, fmt.Errorf("迁移旧 WebView2 数据 %s 到 %s 失败: %w；回退旧目录环境变量也失败: %v", src, dst, err, ferr)
				}
				return target, fmt.Errorf("迁移旧 WebView2 数据 %s 到 %s 失败: %w", src, dst, err)
			}
			migrated = true
			log.Printf("webviewdata: 已迁移 WebView2 数据 %s -> %s", src, dst)
		}
	}

	// 迁移成功或无需迁移（固定目录本来就有 profile）时才让 WebView2 使用固定目录。
	if err := os.Setenv(webview2Env, target); err != nil {
		return target, fmt.Errorf("设置 %s 失败: %w", webview2Env, err)
	}

	// 只有本次确实成功迁移过才清理旧目录；如果固定目录本来就有 profile
	// （跳过迁移）或迁移失败，一律不删任何旧目录，避免误删唯一旧登录态。
	if migrated && appData != "" {
		if err := cleanupLegacy(appData, target); err != nil {
			return target, fmt.Errorf("清理旧 WebView2 目录失败: %w", err)
		}
	}
	return target, nil
}

// fallbackLegacyEnv 把 WEBVIEW2_USER_DATA_FOLDER 指向旧版默认 userDataFolder，
// 即旧 EBWebView 的父目录（%APPDATA%\<exe名>），让本次启动不往空的固定目录建新 profile。
func fallbackLegacyEnv(appData, exeName, legacySrc string) error {
	if legacySrc != "" {
		return os.Setenv(webview2Env, filepath.Dir(legacySrc))
	}
	if appData != "" && exeName != "" {
		return os.Setenv(webview2Env, filepath.Join(appData, exeName))
	}
	return os.Unsetenv(webview2Env)
}

func resolveTarget(explicit, localAppData string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv(targetEnv)); s != "" {
		if abs, err := filepath.Abs(s); err == nil {
			return abs
		}
		return s
	}
	if s := strings.TrimSpace(os.Getenv(webview2Env)); s != "" {
		if filepath.IsAbs(s) {
			return s
		}
		// WebView2/MyGO 对相对路径按 exe 所在目录解析，这里也转成绝对路径。
		if exe, err := os.Executable(); err == nil {
			return filepath.Join(filepath.Dir(exe), s)
		}
		if abs, err := filepath.Abs(s); err == nil {
			return abs
		}
		return s
	}
	if localAppData == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			localAppData = dir
		}
	}
	if localAppData == "" {
		localAppData = os.TempDir()
	}
	return filepath.Join(localAppData, AppName, UserDataFolder)
}

// targetIsEmpty 判断固定目录是否不存在或没有任何文件（可能只留下空目录骨架）。
// 只有空目录时清掉骨架重建，便于后续把旧 EBWebView 原子迁移进来。
func targetIsEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return true, nil
	}
	hasFile, err := dirHasAnyFile(dir)
	if err != nil {
		return false, err
	}
	if hasFile {
		return false, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	return true, nil
}

func dirHasAnyFile(dir string) (bool, error) {
	has := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		has = true
		return fs.SkipAll
	})
	return has, err
}

func isFanqieLegacyDir(name string) bool {
	n := strings.ToLower(name)
	if !strings.HasSuffix(n, ".exe") {
		return false
	}
	switch n {
	case "fanqie-desktop.exe", "fanqie-server.exe", "fanqie-app.exe", "fanqie-dev.exe", "fanqie-reader.exe":
		return true
	}
	return strings.HasPrefix(n, "fanqie-desktop-") ||
		strings.HasPrefix(n, "fanqie-server-") ||
		strings.HasPrefix(n, "fanqie-app-") ||
		strings.HasPrefix(n, "fanqie-dev-") ||
		strings.HasPrefix(n, "fanqie-reader-")
}

type legacyCandidate struct {
	dir     string
	mod     time.Time
	current bool
}

// findLegacyEBWebView 找到最值得迁移的旧 EBWebView：优先当前 exe 同名目录，
// 其次是最新修改过的 fanqie-desktop/server/app/dev/reader 白名单 exe 目录。
func findLegacyEBWebView(appData, exeName string) (string, error) {
	entries, err := os.ReadDir(appData)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	var candidates []legacyCandidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		isCurrent := exeName != "" && strings.EqualFold(name, exeName)
		if !isCurrent && !isFanqieLegacyDir(name) {
			continue
		}
		eb := filepath.Join(appData, name, ProfileDir)
		info, err := os.Stat(eb)
		if err != nil || !info.IsDir() {
			continue
		}
		has, err := dirHasAnyFile(eb)
		if err != nil || !has {
			continue
		}
		candidates = append(candidates, legacyCandidate{
			dir:     eb,
			mod:     info.ModTime(),
			current: isCurrent,
		})
	}
	if len(candidates) == 0 {
		return "", nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].current != candidates[j].current {
			return candidates[i].current
		}
		if !candidates[i].mod.Equal(candidates[j].mod) {
			return candidates[i].mod.After(candidates[j].mod)
		}
		return candidates[i].dir < candidates[j].dir
	})
	return candidates[0].dir, nil
}

// migrateEBWebView 先尝试同盘 rename；跨盘/rename 失败时完整复制到临时目录，
// 复制成功后再原子改名，避免半截 profile 让下次启动误以为已经迁移过。
func migrateEBWebView(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("目标 profile 已存在: %s", dst)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// 临时目录放在 dst 所在固定目录的父目录（同一磁盘卷、但不进 target），
	// 这样失败/清理残留的临时文件不会让下次启动误判 target 非空而跳过重试。
	tmp := filepath.Join(filepath.Dir(filepath.Dir(dst)), fmt.Sprintf(".%s.migrating-%d", filepath.Base(dst), os.Getpid()))
	_ = os.RemoveAll(tmp)
	if err := copyDir(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	return nil
}

func copyDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(s)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, d); err != nil {
				return err
			}
			continue
		}
		if e.IsDir() {
			if err := copyDir(s, d); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(s, d, e); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, e os.DirEntry) error {
	info, err := e.Info()
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// cleanupLegacy 清理 %APPDATA% 下遗留的白名单 fanqie-*.exe 旧 WebView 目录。
// 只在本次 PrepareWith 确实成功迁移过时调用；只处理有 EBWebView 子目录或迁移后
// 变空的 exe 同名目录，绝不按通配符删其它程序。
func cleanupLegacy(appData, target string) error {
	entries, err := os.ReadDir(appData)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !isFanqieLegacyDir(name) {
			continue
		}
		dir := filepath.Join(appData, name)
		if pathsOverlap(dir, target) {
			continue
		}
		if !looksLikeLegacyWebViewDir(dir) {
			// 同名目录里没有 EBWebView 也不是空壳，防止误删用户数据。
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
		}
	}
	return errors.Join(errs...)
}

func looksLikeLegacyWebViewDir(dir string) bool {
	if info, err := os.Stat(filepath.Join(dir, ProfileDir)); err == nil && info.IsDir() {
		return true
	}
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

func pathsOverlap(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return true // 无法确认路径关系时保守跳过
	}
	if runtime.GOOS == "windows" {
		aa = strings.ToLower(aa)
		bb = strings.ToLower(bb)
	}
	aa = filepath.Clean(aa)
	bb = filepath.Clean(bb)
	if aa == bb {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(aa, bb+sep) || strings.HasPrefix(bb, aa+sep)
}
