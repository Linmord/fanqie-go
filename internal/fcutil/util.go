// Package fcutil 公共工具：数据目录、JS 风格的 JSON 取值、HTTP 客户端。
// 从 fanqie-desktop 的 util.rs（Rust）移植，JSON 语义与 JS 保持一致。
package fcutil

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WEB_UA 官网网页接口用的 UA
const WEB_UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ---------------------------------------------------------------- 数据目录

var (
	rootMu   sync.Mutex
	rootSet  bool
	rootPath string
)

// InitRoot 设置数据根目录（只认第一次）
func InitRoot(root string) { SetRoot(root) }

// SetRoot 强制设置数据根目录（设置页迁移数据目录后调用）。
func SetRoot(root string) {
	rootMu.Lock()
	defer rootMu.Unlock()
	rootSet = true
	rootPath = root
}

func rootDir() string {
	rootMu.Lock()
	defer rootMu.Unlock()
	if rootSet {
		return rootPath
	}
	return filepath.Join(os.TempDir(), "fanqie-desktop")
}

// DataDir 书架、设置、设备信息、账号
func DataDir() string { return filepath.Join(rootDir(), "data") }

// ChapterCacheDir 章节正文缓存
func ChapterCacheDir() string { return filepath.Join(rootDir(), "cache", "chapters") }

// OfflineDir 离线下载的书索引（章节正文仍落在 ChapterCacheDir，靠索引把这些章标成受保护）
func OfflineDir() string { return filepath.Join(rootDir(), "offline") }

// ---------------------------------------------------------------- JSON 取值（照 JS 的宽松语义）

// StrOf JS 的 String(v)：字符串原样，数字按原字面量，布尔小写，null 记空串
func StrOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// Num JS 的 Number(v) || 0
func Num(v any) float64 {
	var f float64
	switch t := v.(type) {
	case json.Number:
		parsed, err := t.Float64()
		if err != nil {
			return 0
		}
		f = parsed
	case float64:
		f = t
	case bool:
		if t {
			return 1
		}
		return 0
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0
		}
		f = parsed
	default:
		return 0
	}
	if f != f { // NaN
		return 0
	}
	return f
}

// Truthy JS 的真值判断：null/false/0/NaN/空串为假，对象数组恒真
func Truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return true
		}
		return f != 0 && f == f
	case float64:
		return t != 0 && t == t
	case string:
		return t != ""
	default:
		return true
	}
}

// Or JS 的 a || b || c：取第一个真值，都不是则返回最后一个（空参返回 nil）
func Or(vals ...any) any {
	for _, v := range vals {
		if Truthy(v) {
			return v
		}
	}
	if len(vals) == 0 {
		return nil
	}
	return vals[len(vals)-1]
}

// NumJSON 数字按 JS 的 Number() 转成 JSON 数值：整数优先；NaN/Inf 记 null
func NumJSON(f float64) any {
	if f != f || f > 1.7976931348623157e308 || f < -1.7976931348623157e308 {
		return nil
	}
	if f == float64(int64(f)) && f > -9.0e15 && f < 9.0e15 {
		return json.Number(strconv.FormatInt(int64(f), 10))
	}
	return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
}

// DecodeJSON 用 UseNumber 解析，保证数字走 json.Number（JS 语义取值的前提）
func DecodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// ---------------------------------------------------------------- HTTP

// Resp HTTP 响应
type Resp struct {
	Status int
	Header http.Header
	Body   []byte
}

// Text 正文按 UTF-8 字符串
func (r *Resp) Text() string { return string(r.Body) }

// Req 链式请求构造器（对应 Rust 的 util::Req）
type Req struct {
	method   string
	rawURL   string
	headers  [][2]string
	body     []byte
	bodySet  bool
	timeout  time.Duration
	follow   bool
	compress bool
}

// Get GET 请求，默认 15s 超时、跟随重定向、不压缩
func Get(rawURL string) *Req {
	return &Req{method: "GET", rawURL: rawURL, timeout: 15 * time.Second, follow: true}
}

// Header 追加一个请求头
func (r *Req) Header(k, v string) *Req {
	r.headers = append(r.headers, [2]string{k, v})
	return r
}

// Headers 批量追加请求头
func (r *Req) Headers(hs [][2]string) *Req {
	r.headers = append(r.headers, hs...)
	return r
}

// Post 改为 POST 并携带请求体（空 body 传 []byte{}，与 Rust Some(vec![]) 语义对齐）
func (r *Req) Post(body []byte) *Req {
	r.method = "POST"
	r.body = body
	r.bodySet = true
	return r
}

// Timeout 整体超时（秒）
func (r *Req) Timeout(secs uint64) *Req {
	r.timeout = time.Duration(secs) * time.Second
	return r
}

// Compress 请求 gzip 压缩的响应并自动解压；仅用于官网网页这类普通接口
// （签名过的 App 接口对请求头敏感，带 Accept-Encoding 后正文解不开，不要开）
func (r *Req) Compress() *Req {
	r.compress = true
	return r
}

// ManualRedirect 不跟随重定向
func (r *Req) ManualRedirect() *Req {
	r.follow = false
	return r
}

var clients sync.Map

func client(follow bool) *http.Client {
	if c, ok := clients.Load(follow); ok {
		return c.(*http.Client)
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		DialContext:         (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	c := &http.Client{Transport: tr}
	if !follow {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	clients.Store(follow, c)
	return c
}

// Send 发送请求
func (r *Req) Send() (*Resp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	var bodyReader io.Reader
	if r.bodySet {
		bodyReader = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, r.rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	for _, h := range r.headers {
		req.Header.Set(h[0], h[1])
	}
	if r.compress && req.Header.Get("Accept-Encoding") == "" {
		req.Header.Set("Accept-Encoding", "gzip")
	}
	res, err := client(r.follow).Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			return nil, errors.New("timeout")
		}
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if r.compress && res.Header.Get("Content-Encoding") == "gzip" {
		gz, gzErr := gzip.NewReader(bytes.NewReader(body))
		if gzErr == nil {
			if body2, gzErr2 := io.ReadAll(gz); gzErr2 == nil {
				body = body2
			}
		}
	}
	return &Resp{Status: res.StatusCode, Header: res.Header, Body: body}, nil
}

// FormEncode 对应 JS 的 URLSearchParams.toString()，保持插入顺序
func FormEncode(pairs [][2]string) string {
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(p[0]))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(p[1]))
	}
	return b.String()
}
