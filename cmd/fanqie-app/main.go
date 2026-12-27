package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	webview "github.com/webview/webview_go"

	"fanqie-go/internal/webviewdata"
)

const appTitle = "番茄小说"

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	initDesktopLog()
	// 固定 WebView2 用户数据目录，所有窗口（主窗、错误窗、画中画）共用同一份登录态。
	webviewdata.Prepare()
	webviewArgs := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	if webviewArgs == "" {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--autoplay-policy=no-user-gesture-required")
	} else if !strings.Contains(webviewArgs, "--autoplay-policy") {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", strings.TrimSpace(webviewArgs)+" --autoplay-policy=no-user-gesture-required")
	}
	log.Printf("壳启动 pid=%d exe=%s", os.Getpid(), os.Args[0])
	defer log.Printf("壳退出 pid=%d", os.Getpid())

	// 1. 找一个空闲端口
	port, err := freePort()
	if err != nil {
		fatal("分配端口失败: %v", err)
	}

	// 2. 生成一次性令牌（前端用它连 WS）
	token, err := randomToken()
	if err != nil {
		fatal("生成令牌失败: %v", err)
	}

	// 3. 把内嵌的服务端释放到缓存目录
	serverPath, err := materializeServer()
	if err != nil {
		fatal("释放服务端失败: %v", err)
	}

	// 4. 起服务端（不开浏览器，端口与令牌由壳指定）
	cmd, err := startServer(serverPath, port, token)
	if err != nil {
		fatal("启动服务端失败: %v", err)
	}
	defer stopServer(cmd)
	log.Printf("服务端已启动 pid=%d 端口=%d 路径=%s", cmd.Process.Pid, port, serverPath)

	url := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
	if err := waitHealthy(port, 30*time.Second); err != nil {
		// 起不来也给个窗口说明，而不是静默退出
		showError(url, err)
		return
	}

	// 5. 开窗口
	w := webview.New(false)
	defer w.Destroy()
	w.SetTitle(appTitle)
	w.SetSize(1280, 820, webview.HintNone)
	// webview 建窗口时用的是系统默认图标，得自己发 WM_SETICON 换掉
	applyWindowIcon(w)
	// 真全屏：把窗口切进系统级全屏的绑定，必须在 Navigate 之前挂上
	installShell(w)
	// 自建无边框画中画窗口的桥接
	bindPip(w)
	w.Navigate(url)
	// 页面加载后再补注一次桥接：第二个实例共用固定 WebView2 用户数据目录、或首个导航早于
	// 绑定脚本注册提交时，AddScriptToExecuteOnDocumentCreated 注册的绑定会整体缺失。
	stopShellRecovery := startShellBridgeRecovery(w)
	defer stopShellRecovery()
	log.Printf("窗口已创建，进入 webview.Run")
	w.Run()
	pipMgr.shutdown(1500 * time.Millisecond)
	log.Printf("webview.Run 返回（窗口已被关闭或消息循环结束）")
}

// initDesktopLog 把壳日志落到 fanqie-app 缓存目录，GUI 进程没有控制台也能事后排查退出原因。
func initDesktopLog() {
	dir := cacheDir()
	path := filepath.Join(dir, "desktop.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(f)
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func waitHealthy(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 900 * time.Millisecond}
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	var last error
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
			last = fmt.Errorf("healthz 返回 %d", resp.StatusCode)
		} else {
			last = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	if last == nil {
		last = fmt.Errorf("超时")
	}
	return last
}

func showError(url string, cause error) {
	html := fmt.Sprintf("<html><body style=\"font-family:sans-serif;padding:40px\">"+
		"<h2>本地服务没有起来</h2><p>%v</p><p>可以手动访问：<a href=\"%s\">%s</a></p></body></html>",
		cause, url, url)
	w := webview.New(false)
	defer w.Destroy()
	w.SetTitle(appTitle)
	w.SetSize(820, 420, webview.HintNone)
	applyWindowIcon(w)
	w.Navigate("data:text/html;charset=utf-8," + html)
	w.Run()
	os.Exit(1)
}

func fatal(format string, args ...any) {
	showError("about:blank", fmt.Errorf(format, args...))
}
