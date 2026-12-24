package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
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
	// 单张封面上限
	coverCacheMaxBytes = 12 << 20
	// 封面缓存目录总量上限：超出后按 mtime 淘汰最旧的文件，避免长期运行无限膨胀
	coverCacheMaxTotalBytes int64 = 256 << 20
	// 同一张封面最多跟随的重定向跳数
	coverMaxRedirects = 5
	// key 是 base64url 编的 URL，正常封面地址一两百字符，给到 4K 已经很宽
	coverKeyMaxLen = 4096
)

var (
	coverFetchMu sync.Map
	// 串行化淘汰，避免并发写入时同时扫描/删除
	coverCachePruneMu sync.Mutex
)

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

// coverPortAllowed 只允许省略端口或标准 80/443；单测用本地随机端口时可放开。
var coverPortAllowed = func(port string) bool {
	return port == "" || port == "80" || port == "443"
}

// parseCoverURL 只接受 http(s)、无 userinfo、端口为省略/80/443 且域名在名单内的绝对地址。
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
	if u.User != nil {
		return "", false
	}
	if !coverHostAllowed(u.Hostname()) {
		return "", false
	}
	if !coverPortAllowed(u.Port()) {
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
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "只支持 GET/HEAD", http.StatusMethodNotAllowed)
		return
	}
	key, _, ok := decodeCoverKey(strings.TrimPrefix(r.URL.Path, "/cover-img/"))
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

	// 回源必须带当前签名地址：key 里的是去签名地址，直接打 CDN 只会 403，
	// 所以没有合法 ?src= 就明确拒绝，绝不拿 target 去回源。命中缓存时完全不看 src。
	srcHint := strings.TrimSpace(r.URL.Query().Get("src"))
	if srcHint == "" {
		http.Error(w, "封面回源需要带签名的 src 地址", http.StatusBadRequest)
		return
	}
	fetchURL, okHint := parseCoverURL(srcHint)
	if !okHint {
		http.Error(w, "封面回源需要带签名的 src 地址", http.StatusBadRequest)
		return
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
		log.Printf("cover-img 回源失败 key=%s: %v", key, err)
		http.Error(w, "封面取回失败", http.StatusBadGateway)
		return
	}
	if err := os.MkdirAll(coverCacheDir(), 0o755); err != nil {
		// 落不了盘也别让用户看不到封面
		log.Printf("cover-img 创建缓存目录失败: %v", err)
		writeImageBytes(w, body, key)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		_ = os.Remove(tmp)
		log.Printf("cover-img 写缓存临时文件失败: %v", err)
		writeImageBytes(w, body, key)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		log.Printf("cover-img 提交缓存文件失败: %v", err)
		writeImageBytes(w, body, key)
		return
	}
	if err := pruneCoverCache(coverCacheDir(), coverCacheMaxTotalBytes); err != nil {
		log.Printf("cover-img 清理封面缓存失败: %v", err)
	}
	writeImageFile(w, r, path, key, false)
}

// pruneCoverCache 在缓存目录超过 limit 字节时按 mtime 淘汰最旧的文件。
// 只统计 .img 正式文件；临时文件与目录跳过。best-effort，删除失败不影响出图。
func pruneCoverCache(dir string, limit int64) error {
	if limit <= 0 {
		return nil
	}
	coverCachePruneMu.Lock()
	defer coverCachePruneMu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	type cacheEntry struct {
		path    string
		size    int64
		modTime time.Time
	}
	files := make([]cacheEntry, 0, len(entries))
	var total int64
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".img") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		files = append(files, cacheEntry{
			path:    filepath.Join(dir, ent.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		total += info.Size()
	}
	if total <= limit {
		return nil
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path < files[j].path
		}
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= limit {
			break
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}
		total -= f.size
	}
	return nil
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
	client := &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= coverMaxRedirects {
				return errors.New("封面回源重定向次数过多")
			}
			// 白名单必须对每一跳都重新校验，避免 CDN 302 把网关带去内网/非白名单地址
			if _, ok := parseCoverURL(req.URL.String()); !ok {
				return errors.New("封面回源重定向目标不允许")
			}
			return nil
		},
	}
	res, err := client.Do(req)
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
	if !appapi.LooksLikeImage(body) {
		return nil, errors.New("上游返回的不是图片")
	}
	return body, nil
}
