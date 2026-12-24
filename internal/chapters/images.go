package chapters

// 漫画图片本地缓存：按 md5 落盘，网关用 /offline-img/<md5> 直接把文件吐给前端。
//
// 为什么按 md5 而不是按书/章存：同一张图在多个章节、甚至多本书里会重复出现
// （漫画的分镜复用），按内容寻址天然去重，离线下载也只下一次。
//
// 目录：<root>/offline/images/<md5前两位>/<md5>.img；旧版平铺继续兼容。
// 不挂在章节缓存下，是因为章节缓存会被 Prune 按 2000 章上限淘汰，
// 而图片属于离线下载资产，由离线模块自己管。

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

// ImageDir 图片缓存目录
func ImageDir() string { return filepath.Join(fcutil.OfflineDir(), "images") }

func safeImageID(md5 string) bool {
	return md5 != "" && md5 != "." && md5 != ".." && filepath.Base(md5) == md5 && !strings.ContainsRune(md5, 0)
}

func shardedImagePath(md5, ext string) string {
	if !safeImageID(md5) {
		return ""
	}
	if len(md5) >= 2 {
		return filepath.Join(ImageDir(), md5[:2], md5+ext)
	}
	return filepath.Join(ImageDir(), md5+ext)
}

func existingOrPreferredImagePath(md5, ext string) string {
	preferred := shardedImagePath(md5, ext)
	if preferred == "" {
		return ""
	}
	if _, err := os.Stat(preferred); err == nil {
		return preferred
	}
	legacy := filepath.Join(ImageDir(), md5+ext)
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return preferred
}

// ImageCacheID 是一张图按画质落盘的逻辑 id。原画仍用 md5；流畅档如果
// 本来就是另一张图（md5 不同）直接用低清 md5，只有当高低清共享 md5 时
// 才加 _low 后缀，避免两档互相覆盖。
func ImageCacheID(im appapi.ComicImage, quality string) string {
	_, _, md5, _, _ := im.Variant(quality)
	base := strings.ToLower(strings.TrimSpace(md5))
	if base == "" {
		base = strings.ToLower(strings.TrimSpace(im.MD5))
	}
	if !safeImageID(base) {
		return ""
	}
	if appapi.NormalizeComicQuality(quality) != "low" || strings.TrimSpace(im.LowURL) == "" {
		return base
	}
	high := strings.ToLower(strings.TrimSpace(im.MD5))
	if high == "" || base != high {
		return base
	}
	return base + "_low"
}

// ImageFile 单张图片的落盘路径；已有旧平铺文件时继续使用旧路径。
func ImageFile(md5 string) string {
	return existingOrPreferredImagePath(md5, ".img")
}

// ImageFiles 返回同一 MD5 可能存在的新旧图片路径，删除时全部覆盖。
func ImageFiles(md5 string) []string {
	if !safeImageID(md5) {
		return nil
	}
	return []string{shardedImagePath(md5, ".img"), filepath.Join(ImageDir(), md5+".img")}
}

// ImageLocal 这张图是否已经在本地，且是能直接显示的明文图片。
//
// 老版本把 AES-256-GCM 密文原样落了盘（128 万字节的随机数据），那些一律当「没有」，
// 交给离线下载重新解一次；SaveImage 会把它覆盖掉。
func ImageLocal(md5 string) bool {
	p := ImageFile(md5)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	if err != nil && n < 4 {
		return false
	}
	return appapi.LooksLikeImage(head[:n])
}

// SaveImage 落盘（已存在且非空则跳过，天然幂等，断点续传就是再跑一遍）
func SaveImage(md5 string, body []byte) error {
	if md5 == "" || len(body) == 0 {
		return errors.New("图片内容为空")
	}
	p := ImageFile(md5)
	if p == "" {
		return errors.New("图片 md5 无效")
	}
	// ImageLocal 已经过滤掉老版本落盘的密文，所以这里遇到密文会正常覆盖
	if ImageLocal(md5) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".part"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ImageSource 一张图"怎么才能取回来"的全部信息。
//
// 为什么要落盘：番茄自有漫画的图是 AES-256-GCM 密文，直接给前端 <img> 一个 CDN 地址
// 只会得到一张打不开的图（用户看到的就是空白）。所以网关统一走 /comic-img/<md5>，
// 由后端取回、解密、缓存后再吐出去；下次再来直接读盘，不再回源。
// 密钥和签名地址都有时效，落一份侧车（<md5>.meta）就不怕重启丢了。
type ImageSource struct {
	URL        string `json:"url"`
	OriginURL  string `json:"originUrl"`
	EncryptKey string `json:"encryptKey"`
}

// SourceFile 侧车路径，与图片一样按 MD5 前两位分桶并兼容旧平铺。
func SourceFile(md5 string) string {
	return existingOrPreferredImagePath(md5, ".meta")
}

// SourceFiles 返回同一 MD5 可能存在的新旧侧车路径。
func SourceFiles(md5 string) []string {
	if !safeImageID(md5) {
		return nil
	}
	return []string{shardedImagePath(md5, ".meta"), filepath.Join(ImageDir(), md5+".meta")}
}

// SaveImageSource 记下取图信息（best-effort，失败不影响看章节）
func SaveImageSource(md5 string, src ImageSource) error {
	p := SourceFile(md5)
	if p == "" {
		return errors.New("图片 md5 无效")
	}
	// 先解 HTML 转义、重算原图域：这里存的地址会被网关直接拿去做 HTTP 请求
	src.URL, src.OriginURL = appapi.NormalizeImageURLs(src.URL, src.OriginURL)
	if src.URL == "" && src.OriginURL == "" {
		return errors.New("没有可用地址")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

// SaveImageSourceQuality 按画质把「怎么取这张图」记到对应缓存 id 的侧车里。
func SaveImageSourceQuality(im appapi.ComicImage, quality string) error {
	id := ImageCacheID(im, quality)
	if id == "" {
		return errors.New("图片 md5 无效")
	}
	rawURL, originURL, _, _, _ := im.Variant(quality)
	return SaveImageSource(id, ImageSource{
		URL:        rawURL,
		OriginURL:  originURL,
		EncryptKey: im.EncryptKey,
	})
}

// LoadImageSource 读回取图信息
func LoadImageSource(md5 string) (ImageSource, bool) {
	p := SourceFile(md5)
	if p == "" {
		return ImageSource{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return ImageSource{}, false
	}
	var src ImageSource
	if err := json.Unmarshal(b, &src); err != nil {
		return ImageSource{}, false
	}
	// 老侧车存的是 HTML 原文（&amp; 未解），读的时候就地修正，
	// 否则网关拿着错地址回源，CDN 一律 403 —— 用户看到的就是「502 图片地址返回 404」。
	src.URL, src.OriginURL = appapi.NormalizeImageURLs(src.URL, src.OriginURL)
	return src, src.URL != "" || src.OriginURL != ""
}

// ImagesResolvable 这一章的图是不是都能取回来。
//
// 判据只有一条：每张图要么本地已经有明文，要么手上有解密密钥，要么本来就是明文图。
// 老版本落的缓存是加密章却没有 encrypt_key（那个字段是后加的），侧车里的 key 也是空的——
// 以前这里只检查「侧车里有没有地址」，于是坏缓存被当成可用，每张图都 502。
func ImagesResolvable(images []appapi.ComicImage) bool {
	for _, im := range images {
		if !ImageResolvable(im) {
			return false
		}
	}
	return true
}

// ImageResolvable 单张图能不能取回来（批量版复用它，避免一章几十张图反复读盘）
func ImageResolvable(im appapi.ComicImage) bool {
	if im.MD5 == "" {
		// 没有 md5 就没法走网关，只能碰运气直连；有地址就算可用
		return im.URL != "" || im.OriginURL != ""
	}
	if ImageLocal(im.MD5) {
		return true
	}
	needKey := im.Encrypted || im.EncryptKey != "" || strings.Contains(im.URL, "/tos-cn-i-")
	if needKey {
		// 正文里有密钥、又有地址，就能取回来
		if im.EncryptKey != "" && (im.URL != "" || im.OriginURL != "") {
			return true
		}
		// 正文丢了密钥，但侧车里有（上次打开时记下的）
		if src, ok := LoadImageSource(im.MD5); ok && src.EncryptKey != "" {
			return true
		}
		return false
	}
	return im.URL != "" || im.OriginURL != ""
}

// ImageResolvableQuality 判断指定画质这一页能不能取回来。
func ImageResolvableQuality(im appapi.ComicImage, quality string) bool {
	id := ImageCacheID(im, quality)
	if id == "" {
		return false
	}
	rawURL, originURL, _, _, _ := im.Variant(quality)
	clone := im
	clone.MD5 = id
	clone.URL = rawURL
	clone.OriginURL = originURL
	clone.LowURL = ""
	clone.LowMD5 = ""
	clone.LowOriginURL = ""
	return ImageResolvable(clone)
}

// imageClient 图片下载用的 HTTP 客户端（单张 30 秒够，图片最大也就几 MB）。
//
// 图片 CDN 不认桌面环境继承的本地代理：同一个签名地址直连是 200，经 SOCKS
// 代理却会返回 404。这里显式关闭代理解析，其他接口仍走系统代理。
var imageClient = func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &http.Client{Timeout: 30 * time.Second, Transport: tr}
}()

// FetchImage 下载一张图并解出**明文图片**：先试签名地址，失败回落原图。
//
// 签名地址（p*-novel*-sign.byteimg.com）带 ~tplv-... 后缀，是压缩过的版本，
// 体积约为原图的一半；原图域（p3-novel.byteimg.com/origin/novel-pic/<md5>）不接受后缀。
//
// 番茄自有漫画的图片是 AES-256-GCM 密文（encrypt=true），img.EncryptKey 非空时
// 这里直接解开，调用方拿到的永远是能直接显示的标准图片字节。
func FetchImage(img appapi.ComicImage) ([]byte, error) {
	return FetchImageVariant(img, "high")
}

// FetchImageVariant 按画质下载并解密图片。低清地址失败时仍会回退原图，
// 优先保证页面能显示，而不是卡死在空白。
func FetchImageVariant(img appapi.ComicImage, quality string) ([]byte, error) {
	rawURL, originURL, _, _, _ := img.Variant(quality)
	// 走到这里可能是一张从老缓存/老侧车拿到的图，地址里可能还带着 &amp;。
	// 所有候选统一走 NormalizeImageURLs：解 HTML 转义并重算原图域，
	// 避免发出去的地址不是合法查询串导致 CDN 回 403/404。
	rawURL, originURL = appapi.NormalizeImageURLs(rawURL, originURL)
	baseURL, baseOriginURL := appapi.NormalizeImageURLs(img.URL, img.OriginURL)
	candidates := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, u := range []string{rawURL, originURL, baseURL, baseOriginURL} {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		candidates = append(candidates, u)
	}
	var lastErr error
	for _, u := range candidates {
		body, err := fetchOne(u)
		if err != nil || len(body) == 0 {
			if err != nil {
				lastErr = err
			}
			continue
		}
		// 已经带图片魔数（媒体库漫画/回落原图）就不用解；否则按密文处理。
		if appapi.LooksLikeImage(body) {
			return body, nil
		}
		// 没有密钥又拿不到图片魔数：这个地址给的不是能显示的图（媒体库漫画的签名地址
		// 偶尔会回 application/octet-stream 的私有封装），换下一个地址（原图域）重试。
		// 以前这里直接 return，把一坨乱码当图落了盘，前端 <img> 全空白。
		if img.EncryptKey == "" {
			lastErr = errors.New("下载到的不是图片")
			continue
		}
		plain, derr := appapi.DecryptComicImage(img.EncryptKey, body)
		if derr != nil {
			lastErr = fmt.Errorf("解密失败: %w", derr)
			continue
		}
		if !appapi.LooksLikeImage(plain) {
			lastErr = errors.New("解密结果不是图片")
			continue
		}
		return plain, nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的图片地址")
	}
	return nil, lastErr
}

func fetchOne(rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	req.Header.Set("Referer", "https://fanqienovel.com/")
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	resp, err := imageClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("图片地址返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, errors.New("图片内容为空")
	}
	return body, nil
}

// ValidImageMD5 校验 md5 形态（网关路由用它挡掉路径穿越）
func ValidImageMD5(md5 string) bool {
	if len(md5) != 32 {
		return false
	}
	for _, r := range md5 {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// ValidImageID 允许原画 md5 与同 md5 的 _low 派生缓存 id。
func ValidImageID(id string) bool {
	id = strings.TrimSpace(id)
	id = strings.TrimSuffix(id, "_low")
	return ValidImageMD5(id)
}

// ImagePathOf 供网关路由用：把 URL 里的 md5 段变成磁盘路径，非法返回空串。
func ImagePathOf(md5 string) string {
	m := strings.ToLower(strings.TrimSpace(md5))
	if !ValidImageID(m) {
		return ""
	}
	return ImageFile(m)
}
