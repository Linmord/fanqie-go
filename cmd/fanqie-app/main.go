package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	webview "github.com/webview/webview_go"
)

const appTitle = "番茄小说"

func main() {
	log.SetFlags(0)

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
	w.Navigate(url)
	w.Run()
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
