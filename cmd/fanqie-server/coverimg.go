package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

// 封面转发缓存：短剧/书籍封面的签名参数（x-expires / x-signature）会轮换，
// <img> 和 CSS 背景图靠浏览器原生缓存每次都换 URL，于是每集切换都要重新打
// p3-reading-sign.fqnovelpic.com。这里按「去掉 query/fragment 的地址」做稳定 key
// 落盘，前端只用 /cover-img/<key> 这一个地址，换集不再摸源站。
//
//	GET /cover-img/<base64url(去签名的 url)>[?src=<当前签名 url>]
//
// key 里的地址永远是去签名形态（稳定）；?src= 只是回源提示，命中的时候完全不看它。
const (
	coverCacheMaxBytes = 12 << 20
	// key 是 base64url 编的 URL，正常封面地址一两百字符，给到 4K 已经很宽
	coverKeyMaxLen = 4096
)

var coverFetchMu sync.Map

// imageHostAllowed 只放行番茄自家图片 CDN。
// /cover-img/ 与 /heic-img 都是替浏览器回源的代理，不设名单就等于一个任意地址转发器（SSRF）。
func imageHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, suffix := range []string{".fqnovelpic.com", ".byteimg.com", ".bytetos.com", ".bytegoofy.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// coverHostAllowed 是回源域名检查。单测把它放开，才能用本地假 CDN 验证「命中不回源」。
var coverHostAllowed = func(host string) bool { return imageHostAllowed(host) }

// parseCoverURL 只接受 http(s) 且域名在名单内的绝对地址。
func parseCoverURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	if !coverHostAllowed(u.Hostname()) {
		return "", false
	}
	return u.String(), true
}

// decodeCoverKey 校验 URL 里的 key 段并还原成回源地址。
//
// key 只允许 base64url 的字符集，所以 . / \ % 之类根本进不来；解出来的地址还必须
// 是「不带 query/fragment 的番茄 CDN 地址」，连 SSRF 也一并挡住。
func decodeCoverKey(raw string) (key, target string, ok bool) {
	key = strings.TrimSpace(raw)
	if key == "" || len(key) > coverKeyMaxLen {
		return "", "", false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return "", "", false
		}
	}
	plain, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		// 带 padding 的写法也认，前端删过 '=' 但外部脚本可能没删
		if plain, err = base64.URLEncoding.DecodeString(key); err != nil {
			return "", "", false
		}
	}
	stripped := strings.TrimSpace(string(plain))
	// key 里带 query 说明这不是稳定地址，直接拒（否则缓存永远命中不了）
	if stripped == "" || strings.ContainsAny(stripped, "?#") {
		return "", "", false
	}
	u, okURL := parseCoverURL(stripped)
	if !okURL {
		return "", "", false
	}
	return key, u, true
}

// coverCacheDir 封面落盘目录
func coverCacheDir() string { return filepath.Join(fcutil.DataDir(), "cover-cache") }

// coverCacheFile key → 磁盘文件名。文件名取 key 的 sha256 前缀，长度固定、
// 字符集固定，key 里就算混进奇怪字符也逃不出这个目录。
func coverCacheFile(key string) string {
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:20]) + ".img"
	return filepath.Join(coverCacheDir(), name)
}

// serveCoverImage 吐封面：本地有就直发（immutable 长缓存），没有就回源、落盘再发。
func serveCoverImage(w http.ResponseWriter, r *http.Request) {
	key, target, ok := decodeCoverKey(strings.TrimPrefix(r.URL.Path, "/cover-img/"))
	if !ok {
		http.Error(w, "封面 key 不合法", http.StatusBadRequest)
		return
	}
	path := coverCacheFile(key)
	if fileExists(path) {
		// immutable：key 里没有签名参数，同一个 key 永远对应同一张图
		writeImageFile(w, r, path, key, false)
		return
	}

	// 回源地址优先用前端带来的当前签名地址（签名会过期，磁盘命中时用不上它）
	fetchURL := target
	if hint := strings.TrimSpace(r.URL.Query().Get("src")); hint != "" {
		if u, okHint := parseCoverURL(hint); okHint {
			fetchURL = u
		}
	}

	// 同一个封面并发进来只回源一次，避免一屏封面把并发打满
	muAny, _ := coverFetchMu.LoadOrStore(key, &sync.Mutex{})
	mu := muAny.(*sync.Mutex)
	mu.Lock()
	defer func() {
		mu.Unlock()
		coverFetchMu.Delete(key)
	}()
	if fileExists(path) {
		writeImageFile(w, r, path, key, false)
		return
	}
	body, err := fetchCoverBytes(r, fetchURL)
	if err != nil {
		var se coverStatusError
		if errors.As(err, &se) && se.status == http.StatusNotFound {
			http.Error(w, "封面不存在", http.StatusNotFound)
			return
		}
		http.Error(w, "封面取回失败："+err.Error(), http.StatusBadGateway)
		return
	}
	if err := os.MkdirAll(coverCacheDir(), 0o755); err != nil {
		// 落不了盘也别让用户看不到封面
		writeImageBytes(w, body, key)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		_ = os.Remove(tmp)
		writeImageBytes(w, body, key)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		writeImageBytes(w, body, key)
		return
	}
	writeImageFile(w, r, path, key, false)
}

// coverStatusError 让上游 404 和上游挂掉区分开：前者回 404，后者回 502。
type coverStatusError struct{ status int }

func (e coverStatusError) Error() string { return fmt.Sprintf("上游返回 %d", e.status) }

func fetchCoverBytes(r *http.Request, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://fanqienovel.com/")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, coverStatusError{status: res.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, coverCacheMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > coverCacheMaxBytes {
		return nil, errors.New("封面太大")
	}
	if len(body) == 0 {
		return nil, errors.New("封面为空")
	}
	return body, nil
}
