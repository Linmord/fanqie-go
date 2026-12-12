// Package audiofetch 用 uTLS 伪装浏览器指纹下载番茄 CDN 的音频。
//
// 番茄 CDN（v6-fq-tts 等节点）按 TLS 指纹挑客户端：Go 的 crypto/tls 会被
// nginx 直接 403，而浏览器/ffmpeg/Node(OpenSSL) 能过。uTLS 用 Chrome 的
// ClientHello 指纹可以过。
//
// 还有两个必须照做的细节：
//  1. ALPN 不能设——设了 h2 或 http/1.1 都会被 403，不设（nil）才放行；
//  2. 重定向要手动跟，且不带 Referer——CDN 见 Referer 就 403，而 Go 的
//     http.Client 默认跟随时会自动补 Referer，所以不能直接用它的重定向。
package audiofetch

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
)

// UA 是番茄 App 的 UA，CDN 认它。
const UA = "com.dragon.read/70132 (Linux; U; Android 14; zh_CN; 23127PN0CC; Build/UKQ1.230804.001)"

// maxHops 跟随重定向的上限。
const maxHops = 5

// Fetch 下载 url 的全部内容，自动跟随重定向（不带 Referer）。
func Fetch(rawURL string) ([]byte, error) {
	cur := rawURL
	for hop := 0; hop < maxHops; hop++ {
		u, err := url.Parse(cur)
		if err != nil {
			return nil, fmt.Errorf("音频地址不合法: %w", err)
		}
		if u.Scheme != "https" {
			return nil, fmt.Errorf("音频地址协议不对：%s", u.Scheme)
		}
		host := u.Hostname()
		port := u.Port()
		if port == "" {
			port = "443"
		}
		path := u.RequestURI()

		code, loc, body, err := get(host, port, path)
		if err != nil {
			return nil, err
		}
		if code == 200 || code == 206 {
			return body, nil
		}
		if code >= 300 && code < 400 && loc != "" {
			next, err := u.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("重定向地址无效: %w", err)
			}
			cur = next.String()
			continue
		}
		return nil, fmt.Errorf("音频源站返回 HTTP %d", code)
	}
	return nil, errors.New("音频地址重定向次数过多")
}

// get 用 uTLS + 手写 HTTP/1.1 请求，返回状态码、Location 和响应体。
func get(host, port, path string) (int, string, []byte, error) {
	d := &net.Dialer{Timeout: 20 * time.Second}
	raw, err := d.Dial("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return 0, "", nil, fmt.Errorf("连接音频 CDN 失败: %w", err)
	}
	defer raw.Close()

	// 关键：NextProtos 留空。设了 ALPN 会被 CDN 判成非浏览器客户端。
	cfg := &utls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	conn := utls.UClient(raw, cfg, utls.HelloChrome_Auto)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		return 0, "", nil, fmt.Errorf("音频 CDN TLS 握手失败: %w", err)
	}

	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"User-Agent: " + UA + "\r\n" +
		"Accept: */*\r\n" +
		"Connection: close\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, "", nil, fmt.Errorf("音频请求发送失败: %w", err)
	}

	br := bufio.NewReaderSize(conn, 1<<16)
	line, err := br.ReadString('\n')
	if err != nil {
		return 0, "", nil, fmt.Errorf("音频响应读取失败: %w", err)
	}
	// 状态行形如 "HTTP/1.1 302 Moved Temporarily"
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 {
		return 0, "", nil, fmt.Errorf("音频响应格式不对: %s", strings.TrimSpace(line))
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, "", nil, fmt.Errorf("音频响应状态码不对: %s", strings.TrimSpace(line))
	}
	var loc string
	contentLength := int64(-1)
	chunked := false
	for {
		h, err := br.ReadString('\n')
		if err != nil {
			return 0, "", nil, fmt.Errorf("音频响应头读取失败: %w", err)
		}
		h = strings.TrimSpace(h)
		if h == "" {
			break
		}
		lower := strings.ToLower(h)
		switch {
		case strings.HasPrefix(lower, "location:"):
			loc = strings.TrimSpace(h[len("location:"):])
		case strings.HasPrefix(lower, "content-length:"):
			fmt.Sscanf(strings.TrimSpace(h[len("content-length:"):]), "%d", &contentLength)
		case strings.HasPrefix(lower, "transfer-encoding:") && strings.Contains(lower, "chunked"):
			chunked = true
		}
	}
	if code != 200 && code != 206 {
		_, _ = io.CopyN(io.Discard, br, 4096)
		return code, loc, nil, nil
	}

	var body []byte
	switch {
	case chunked:
		body, err = readChunked(br)
	case contentLength >= 0:
		body = make([]byte, contentLength)
		if _, err = io.ReadFull(br, body); err != nil {
			return 0, "", nil, fmt.Errorf("音频下载不完整: %w", err)
		}
	default:
		body, err = io.ReadAll(br)
	}
	if err != nil {
		return 0, "", nil, err
	}
	return code, loc, body, nil
}

// readChunked 解 chunked 响应体。
func readChunked(br *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		var n int64
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "%x", &n); err != nil {
			return nil, fmt.Errorf("chunk 长度不对: %s", strings.TrimSpace(line))
		}
		if n == 0 {
			return out, nil
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		out = append(out, buf...)
		if _, err := br.ReadString('\n'); err != nil {
			return nil, err
		}
	}
}
