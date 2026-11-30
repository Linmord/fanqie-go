package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

// materializeServer 把内嵌的服务端写到缓存目录（同尺寸则复用）
func materializeServer() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	out := filepath.Join(dir, "fanqie-app")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	name := "fanqie-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(out, name)

	if st, err := os.Stat(path); err == nil && st.Size() == int64(len(serverBinary)) {
		return path, nil
	}
	if err := os.WriteFile(path, serverBinary, 0o755); err != nil {
		return "", err
	}
	return path, nil
}
