package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

var heicConvertMu sync.Map
var heicConvertSem = make(chan struct{}, 4)

// serveHeicImage 把评论里的 .heic 头像/配图转成 JPEG 再给 WebView。
// Chromium 不支持 HEIC（image/heic），而番茄评论的头像/配图签名 URL 都是 .heic。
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
	inPath := filepath.Join(dir, name+".heic")
	f, err := os.Create(inPath)
	if err != nil {
		http.Error(w, "io", http.StatusInternalServerError)
		return
	}
	_, copyErr := io.Copy(f, io.LimitReader(res.Body, 30<<20))
	_ = f.Close()
	if copyErr != nil {
		_ = os.Remove(inPath)
		http.Error(w, "io", http.StatusInternalServerError)
		return
	}
	defer os.Remove(inPath)

	ff, err := dramavid.FindFFmpeg()
	if err != nil {
		http.Error(w, "ffmpeg unavailable", http.StatusInternalServerError)
		return
	}
	cmd := exec.Command(ff, "-y", "-loglevel", "error", "-i", inPath, "-frames:v", "1", "-q:v", "3", outPath)
	fcutil.PrepareMediaCommand(cmd)
	if _, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(outPath)
		http.Error(w, "convert failed", http.StatusBadGateway)
		return
	}
	serveJpegFile(w, outPath)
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
