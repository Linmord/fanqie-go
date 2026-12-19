package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/h265/heic"

	"fanqie-go/internal/fcutil"
)

var heicConvertMu sync.Map
var heicConvertSem = make(chan struct{}, 4)

// serveHeicImage 用纯 Go 把评论/封面里的 .heic 图片转成 WebView 可显示的格式。
// Chromium 不支持 HEIC（image/heic），而番茄的签名图片 URL 常带 .heic。
// CDN 有时会按后缀转换并直接返回 JPEG，所以这里必须按实际字节判断格式。
// 用法：/heic-img?url=<urlencoded signed URL>
func serveHeicImage(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}
	host := strings.ToLower(u.Hostname())
	allowed := false
	for _, suffix := range []string{".fqnovelpic.com", ".byteimg.com", ".bytetos.com", ".bytegoofy.com"} {
		if strings.HasSuffix(host, suffix) {
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "host not allowed", http.StatusForbidden)
		return
	}

	sum := sha256.Sum256([]byte(raw))
	name := hex.EncodeToString(sum[:16])
	dir := filepath.Join(fcutil.DataDir(), "heic-cache")
	outPath := filepath.Join(dir, name+".jpg")
	if fileExists(outPath) {
		serveJpegFile(w, outPath)
		return
	}
	muAny, _ := heicConvertMu.LoadOrStore(name, &sync.Mutex{})
	mu := muAny.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if fileExists(outPath) {
		serveJpegFile(w, outPath)
		return
	}
	select {
	case heicConvertSem <- struct{}{}:
		defer func() { <-heicConvertSem }()
	case <-r.Context().Done():
		return
	}
	_ = os.MkdirAll(dir, 0o755)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, raw, nil)
	if err != nil {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(res.Body, (30<<20)+1))
	if err != nil {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	if len(rawBody) > 30<<20 {
		http.Error(w, "image too large", http.StatusRequestEntityTooLarge)
		return
	}
	img, kind, err := prepareWebImage(rawBody)
	if err != nil {
		http.Error(w, "decode failed", http.StatusBadGateway)
		return
	}
	if kind == "webp" {
		serveImageBytes(w, img, "image/webp")
		return
	}
	tmp := outPath + ".tmp"
	if err := os.WriteFile(tmp, img, 0o644); err != nil {
		_ = os.Remove(tmp)
		http.Error(w, "io", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		http.Error(w, "io", http.StatusInternalServerError)
		return
	}
	serveJpegFile(w, outPath)
}

func prepareWebImage(raw []byte) ([]byte, string, error) {
	switch {
	case len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		return raw, "jpg", nil
	case len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}):
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, "", err
		}
		jpg, err := encodeImageJPEG(img)
		return jpg, "jpg", err
	case len(raw) >= 6 && (string(raw[:6]) == "GIF87a" || string(raw[:6]) == "GIF89a"):
		img, err := gif.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, "", err
		}
		jpg, err := encodeImageJPEG(img)
		return jpg, "jpg", err
	case len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		return raw, "webp", nil
	default:
		jpg, err := encodeHEICJPEG(raw)
		return jpg, "jpg", err
	}
}

func encodeHEICJPEG(raw []byte) ([]byte, error) {
	img, err := heic.Decode(bytes.NewReader(raw), heic.Options{AutoRotate: true, Threads: 2})
	if err != nil {
		return nil, err
	}
	return encodeImageJPEG(img)
}

func encodeImageJPEG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func serveJpegFile(w http.ResponseWriter, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "io", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = io.Copy(w, f)
}

func serveImageBytes(w http.ResponseWriter, data []byte, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}
