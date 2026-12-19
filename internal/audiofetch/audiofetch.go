// Package audiofetch 用 uTLS 伪装浏览器指纹下载番茄 CDN 的音频。
//
// 番茄 CDN（v6-fq-tts 等节点）按 TLS 指纹挑客户端：Opus 节点认 Chrome 指纹，
// AAC 节点认 Go 指纹，失败时在 uTLS 指纹间切换即可。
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
	"os"
	"strconv"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
)

// UA 是番茄 App 的 UA，CDN 认它。
const UA = "com.dragon.read/70132 (Linux; U; Android 14; zh_CN; 23127PN0CC; Build/UKQ1.230804.001)"

// maxHops 跟随重定向的上限。
const maxHops = 5

// 某些 CDN 节点会静默断开单一 TLS 指纹；失败时换浏览器指纹再试。
var tlsProfiles = []utls.ClientHelloID{
	utls.HelloChrome_Auto,
	utls.HelloGolang,
	utls.HelloFirefox_Auto,
	utls.HelloSafari_Auto,
}

// Fetch 下载 url 的全部内容，自动跟随重定向（不带 Referer）。
// onProgress 可为 nil；有内容长度时按已读字节回调，用来给前端显示真实进度。
func Fetch(rawURL string, onProgress func(loaded, total int64)) ([]byte, error) {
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

		var hopErr error
		redirected := false
		for _, profile := range tlsProfiles {
			code, loc, body, err := get(host, port, path, profile, onProgress)
			if err != nil {
				hopErr = err
				continue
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
				redirected = true
				break
			}
			hopErr = fmt.Errorf("音频源站返回 HTTP %d", code)
			if code == 403 || code == 429 || code >= 500 {
				continue
			}
			return nil, hopErr
		}
		if redirected {
			continue
		}
		if hopErr != nil {
			return nil, hopErr
		}
	}
	return nil, errors.New("音频地址重定向次数过多")
}

// FetchToFile 用同一套 uTLS 通道把响应流式写入 path，自动跟随重定向。
func FetchToFile(rawURL, path string, onProgress func(loaded, total int64)) error {
	tmp := path + ".utls.part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		_ = f.Close()
		if !keep {
			_ = os.Remove(tmp)
		}
	}()
	cur := rawURL
	for hop := 0; hop < maxHops; hop++ {
		u, err := url.Parse(cur)
		if err != nil {
			return fmt.Errorf("下载地址不合法: %w", err)
		}
		if u.Scheme != "https" {
			return fmt.Errorf("下载地址协议不对：%s", u.Scheme)
		}
		host := u.Hostname()
		port := u.Port()
		if port == "" {
			port = "443"
		}
		var hopErr error
		redirected := false
		for _, profile := range tlsProfiles {
			_, _ = f.Seek(0, io.SeekStart)
			_ = f.Truncate(0)
			code, loc, err := getToFile(host, port, u.RequestURI(), profile, f, onProgress)
			if err != nil {
				hopErr = err
				continue
			}
			if code == 200 || code == 206 {
				if err := f.Close(); err != nil {
					return err
				}
				keep = true
				if err := os.Rename(tmp, path); err != nil {
					_ = os.Remove(path)
					if err := os.Rename(tmp, path); err != nil {
						return err
					}
				}
				return nil
			}
			if code >= 300 && code < 400 && loc != "" {
				next, err := u.Parse(loc)
				if err != nil {
					return fmt.Errorf("重定向地址无效: %w", err)
				}
				cur = next.String()
				redirected = true
				break
			}
			hopErr = fmt.Errorf("源站返回 HTTP %d", code)
			if code == 403 || code == 429 || code >= 500 {
				continue
			}
			return hopErr
		}
		if redirected {
			continue
		}
		if hopErr != nil {
			return hopErr
		}
	}
	return errors.New("下载地址重定向次数过多")
}

// get 用 uTLS + 手写 HTTP/1.1 请求，返回状态码、Location 和响应体。
func get(host, port, path string, profile utls.ClientHelloID, onProgress func(loaded, total int64)) (int, string, []byte, error) {
	d := &net.Dialer{Timeout: 20 * time.Second}
	raw, err := d.Dial("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return 0, "", nil, fmt.Errorf("连接音频 CDN 失败: %w", err)
	}
	defer raw.Close()

	// 关键：NextProtos 留空。设了 ALPN 会被 CDN 判成非浏览器客户端。
	cfg := &utls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	conn := utls.UClient(raw, cfg, profile)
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
		body, err = readChunked(br, onProgress)
	case contentLength >= 0:
		body = make([]byte, contentLength)
		if err = readFullProgress(br, body, onProgress); err != nil {
			return 0, "", nil, fmt.Errorf("音频下载不完整: %w", err)
		}
	default:
		body, err = readAllProgress(br, onProgress)
	}
	if err != nil {
		return 0, "", nil, err
	}
	return code, loc, body, nil
}

func getToFile(host, port, requestPath string, profile utls.ClientHelloID, dst io.Writer, onProgress func(loaded, total int64)) (int, string, error) {
	d := &net.Dialer{Timeout: 20 * time.Second}
	raw, err := d.Dial("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return 0, "", fmt.Errorf("连接 CDN 失败: %w", err)
	}
	defer raw.Close()

	cfg := &utls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	conn := utls.UClient(raw, cfg, profile)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		return 0, "", fmt.Errorf("CDN TLS 握手失败: %w", err)
	}

	req := "GET " + requestPath + " HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"User-Agent: " + UA + "\r\n" +
		"Accept: */*\r\n" +
		"Connection: close\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, "", fmt.Errorf("请求发送失败: %w", err)
	}

	br := bufio.NewReaderSize(conn, 1<<16)
	line, err := br.ReadString('\n')
	if err != nil {
		return 0, "", fmt.Errorf("响应读取失败: %w", err)
	}
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 {
		return 0, "", fmt.Errorf("响应格式不对: %s", strings.TrimSpace(line))
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, "", fmt.Errorf("响应状态码不对: %s", strings.TrimSpace(line))
	}
	var loc string
	contentLength := int64(-1)
	chunked := false
	for {
		h, err := br.ReadString('\n')
		if err != nil {
			return 0, "", fmt.Errorf("响应头读取失败: %w", err)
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
		return code, loc, nil
	}

	switch {
	case chunked:
		err = copyChunkedToFile(br, dst, onProgress)
	case contentLength >= 0:
		err = copyKnownLength(br, dst, contentLength, onProgress)
	default:
		err = copyUnknownLength(br, dst, onProgress)
	}
	if err != nil {
		return code, loc, fmt.Errorf("下载不完整: %w", err)
	}
	return code, loc, nil
}

func copyKnownLength(r io.Reader, dst io.Writer, total int64, onProgress func(loaded, total int64)) error {
	var loaded int64
	buf := make([]byte, 64<<10)
	for loaded < total {
		want := int64(len(buf))
		if rest := total - loaded; rest < want {
			want = rest
		}
		n, err := r.Read(buf[:want])
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			loaded += int64(n)
			if onProgress != nil {
				onProgress(loaded, total)
			}
		}
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyUnknownLength(r io.Reader, dst io.Writer, onProgress func(loaded, total int64)) error {
	var loaded int64
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			loaded += int64(n)
			if onProgress != nil {
				onProgress(loaded, -1)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func copyChunkedToFile(br *bufio.Reader, dst io.Writer, onProgress func(loaded, total int64)) error {
	var loaded int64
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		var n int64
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "%x", &n); err != nil {
			return fmt.Errorf("chunk 长度不对: %s", strings.TrimSpace(line))
		}
		if n == 0 {
			return nil
		}
		written, err := io.CopyN(dst, br, n)
		if err != nil {
			return err
		}
		loaded += written
		if onProgress != nil {
			onProgress(loaded, -1)
		}
		if _, err := br.ReadString('\n'); err != nil {
			return err
		}
	}
}

// readFullProgress 按 64KB 块把 n 字节读满，边读边回调进度。
func readFullProgress(r io.Reader, buf []byte, onProgress func(int64, int64)) error {
	total := int64(len(buf))
	var done int64
	for done < total {
		n := int64(64 << 10)
		if rest := total - done; rest < n {
			n = rest
		}
		m, err := io.ReadFull(r, buf[done:done+n])
		done += int64(m)
		if onProgress != nil {
			onProgress(done, total)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// readAllProgress 读到底，长度未知时 total 给 -1。
func readAllProgress(r io.Reader, onProgress func(int64, int64)) ([]byte, error) {
	var out []byte
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			if onProgress != nil {
				onProgress(int64(len(out)), -1)
			}
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// readChunked 解 chunked 响应体，长度未知时 total 给 -1。
func readChunked(br *bufio.Reader, onProgress func(int64, int64)) ([]byte, error) {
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
		if onProgress != nil {
			onProgress(int64(len(out)), -1)
		}
		if _, err := br.ReadString('\n'); err != nil {
			return nil, err
		}
	}
}
