package main

import (
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// startServer 以指定端口与令牌拉起服务端
func startServer(serverPath string, port int, token string) (*exec.Cmd, error) {
	cmd := exec.Command(serverPath,
		"-addr", fmt.Sprintf("127.0.0.1:%d", port),
		"-token", token,
		"-open=false",
	)
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// 壳挂了子进程也不能留（Windows 走 job object，其他平台靠显式 Kill）
	afterStart(cmd)
	return cmd, nil
}

func stopServer(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	log.Printf("停止服务端 pid=%d", cmd.Process.Pid)
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

// cacheDir 返回壳自己的缓存目录（服务端二进制与 WebView 数据都放这儿）
func cacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	out := filepath.Join(dir, "fanqie-app")
	_ = os.MkdirAll(out, 0o755)
	return out
}

// materializeServer 把内嵌的服务端写到缓存目录。
// 文件名带内容哈希：上一个实例还在跑时也能并存，不会因为「文件被占用」直接启动失败。
func materializeServer() (string, error) {
	out := cacheDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	path := filepath.Join(out, fmt.Sprintf("fanqie-server-%08x%s", hashBytes(serverBinary), ext))

	if st, err := os.Stat(path); err == nil && st.Size() == int64(len(serverBinary)) {
		return path, nil
	}
	if err := os.WriteFile(path, serverBinary, 0o755); err != nil {
		// 极端兜底：同哈希文件被占，就再取一个唯一名字
		alt := filepath.Join(out, fmt.Sprintf("fanqie-server-%08x-%d%s", hashBytes(serverBinary), time.Now().UnixNano(), ext))
		if err2 := os.WriteFile(alt, serverBinary, 0o755); err2 != nil {
			return "", err
		}
		path = alt
	}
	cleanStale(out, path)
	return path, nil
}

// cleanStale 删掉旧版本释放出来的服务端二进制（被占用时静默跳过）
func cleanStale(dir, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "fanqie-server") {
			continue
		}
		full := filepath.Join(dir, name)
		if full == keep {
			continue
		}
		_ = os.Remove(full)
	}
}

func hashBytes(b []byte) uint32 {
	h := fnv.New32a()
	_, _ = h.Write(b)
	return h.Sum32()
}
