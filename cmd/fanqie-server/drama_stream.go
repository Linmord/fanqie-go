package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func dramaCodecHeader(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "bytevc2", "bvc2", "h266", "vvc", "vvc1", "vvc2", "vvc3", "vvcc":
		return "vvc"
	case "bytevc1", "h265", "hevc", "hvc1", "hev1":
		return "hevc"
	case "", "h264", "avc1", "avc3":
		return "h264"
	default:
		return strings.ToLower(strings.TrimSpace(codec))
	}
}

// handleDramaStream 把一集短剧变成前端 libmedia 可解码的 MP4：
//
//	/drama-stream/<video_id>
//	/drama-stream/<video_id>?q=1080p
//
// 番茄下发的片源是 bytevc1(HEVC) / bytevc2(VVC) + CENC-AES-CTR 加密的。
// HEVC/H.264 源走 CENC 按 Range 就地解密；VVC 解密并无损标准化成 vvc1/vvcC 后落盘，
// 两者都交给前端 libmedia WASM 解码到 canvas，全程不转码、不依赖外部 ffmpeg。
//
// 官网回退通道下发的本来就是明文 H.264 MP4（支持 Range），这种片源不再下载转码，
// 直接透明代理给 libmedia canvas，首帧从半分钟降到一秒内；加密片源走纯 Go 解密直出。
func (g *gateway) handleDramaStream() http.HandlerFunc {
	return g.handleDramaStreamMode(false)
}

func (g *gateway) handleDramaSource() http.HandlerFunc {
	return g.handleDramaStreamMode(true)
}

func (g *gateway) handleDramaStreamMode(rawOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.denyDramaCrossSite(w, r) {
			return
		}
		prefix := "/drama-stream/"
		if rawOnly {
			prefix = "/drama-source/"
		}
		id := strings.TrimPrefix(r.URL.Path, prefix)
		id = strings.TrimSuffix(strings.TrimSpace(id), ".mp4")
		if !dramavid.ValidID(id) {
			http.Error(w, "视频 id 不合法", http.StatusBadRequest)
			return
		}
		quality := strings.TrimSpace(r.URL.Query().Get("q"))
		if quality != "" && !validQuality(quality) {
			http.Error(w, "清晰度参数不合法", http.StatusBadRequest)
			return
		}
		hevcNative := parseDramaHevcPref(r.URL.Query().Get("hevc"))
		if !rawOnly {
			if cached, ok := webapi.CachedDramaH264PathWithPref(fcutil.Paths().Drama, id, quality, hevcNative); ok {
				serveDramaFile(w, r, cached)
				return
			}
		}
		path, ok := g.svc.CachedDramaVideoQualityWithPref(id, quality, hevcNative)
		if !ok {
			src, serr := g.svc.DramaSourceWithPref(id, quality, hevcNative)
			if serr == nil && src.Direct {
				if g.proxyDramaStream(w, r, id, quality, src) {
					return
				}
			}
			if serr == nil && src.Encrypt {
				if rawOnly {
					// /drama-source 给转码器用：VVC/HEVC/H.264 都允许流式 CENC 解密输出。
					if g.proxyDramaCencStreamWithOptions(w, r, id, quality, src, dramaCencStreamOptions{
						hevcNative: hevcNative,
						allowCodec: isDramaPlayableSourceCodec,
					}) {
						return
					}
				} else if g.proxyDramaCencStreamWithOptions(w, r, id, quality, src, dramaCencStreamOptions{
					hevcNative: hevcNative,
					allowCodec: isBrowserPlayableDramaCodec,
				}) {
					return
				}
			}
			if serr != nil {
				log.Printf("短剧 %s 取片源失败: %s", id, redactDramaErr(serr))
				if webapi.IsTransientDramaError(serr) {
					http.Error(w, "这一集暂时取不到片源（片方接口限流或网络超时），请稍后重试", http.StatusBadGateway)
					return
				}
				if webapi.IsWebDramaUnavailable(serr) {
					http.Error(w, "这一集暂不可播：官网公开片源没有开放这一集", http.StatusBadGateway)
					return
				}
				if webapi.IsPermanentDramaError(serr) && strings.Contains(serr.Error(), "不提供指定清晰度") {
					http.Error(w, serr.Error(), http.StatusBadGateway)
					return
				}
				http.Error(w, "这一集暂时取不到片源，请稍后重试", http.StatusBadGateway)
				return
			}
			var err error
			path, err = g.svc.PrepareDramaVideoQuality(id, quality)
			if err != nil {
				log.Printf("短剧 %s 准备片源失败: %s", id, redactDramaErr(err))
				http.Error(w, "这一集暂时准备不出来，请稍后重试", http.StatusBadGateway)
				return
			}
		}
		serveDramaFile(w, r, path)
	}
}

func transcodedDramaPathForRaw(rawPath string) string {
	ext := filepath.Ext(rawPath)
	base := strings.TrimSuffix(rawPath, ext)
	return base + ".h264.mp4"
}

const maxDramaH264Upload = 512 << 20

func (g *gateway) handleDramaCacheUpload() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.denyDramaCrossSite(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/drama-cache/")
		id = strings.TrimSuffix(strings.TrimSpace(id), ".mp4")
		quality := strings.TrimSpace(r.URL.Query().Get("q"))
		if !dramavid.ValidID(id) {
			http.Error(w, "invalid video id", http.StatusBadRequest)
			return
		}
		if quality != "" && !validQuality(quality) {
			http.Error(w, "invalid quality", http.StatusBadRequest)
			return
		}
		rawPath, ok := g.svc.CachedDramaVideoQuality(id, quality)
		if !ok {
			http.Error(w, "source not cached", http.StatusConflict)
			return
		}
		target := transcodedDramaPathForRaw(rawPath)
		body := http.MaxBytesReader(w, r.Body, maxDramaH264Upload)
		dir := filepath.Dir(target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			http.Error(w, "cache dir error", http.StatusInternalServerError)
			return
		}
		tmp, err := os.CreateTemp(dir, ".h264-*.part")
		if err != nil {
			http.Error(w, "cache temp error", http.StatusInternalServerError)
			return
		}
		tmpName := tmp.Name()
		cleanup := func() {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
		n, err := io.Copy(tmp, body)
		if err != nil || n < 12 {
			cleanup()
			http.Error(w, "invalid upload body", http.StatusBadRequest)
			return
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			cleanup()
			http.Error(w, "cache seek error", http.StatusInternalServerError)
			return
		}
		var head [12]byte
		if _, err := io.ReadFull(tmp, head[:]); err != nil || string(head[4:8]) != "ftyp" {
			cleanup()
			http.Error(w, "invalid mp4 upload", http.StatusBadRequest)
			return
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			http.Error(w, "cache close error", http.StatusInternalServerError)
			return
		}
		label := quality
		if label == "" {
			label = dramavid.ArtifactQualityLabel(target)
		}
		declaredHeight := webapi.DramaDeclaredHeight(id, label)
		if err := dramavid.FinalizeArtifactWithDeclaredHeight(tmpName, target, label, declaredHeight); err != nil {
			_ = os.Remove(tmpName)
			http.Error(w, "invalid mp4 upload: "+err.Error(), http.StatusBadRequest)
			return
		}
		dramavid.InvalidateDirCache(fcutil.Paths().Drama)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "bytes": n})
	}
}

// handleDramaProgress 返回某一集某一清晰度的准备进度。
// 前端在「正在准备这一集…」期间轮询它，把固定文案换成真实进度条。
func (g *gateway) handleDramaProgress() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.denyDramaCrossSite(w, r) {
			return
		}
		videoID := strings.TrimSpace(r.URL.Query().Get("videoId"))
		quality := strings.TrimSpace(r.URL.Query().Get("q"))
		if !dramavid.ValidID(videoID) {
			http.Error(w, "video id 不合法", http.StatusBadRequest)
			return
		}
		if quality != "" && !validQuality(quality) {
			http.Error(w, "清晰度参数不合法", http.StatusBadRequest)
			return
		}
		progress, err := g.svc.DramaProgress(videoID, quality)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(progress)
	}
}

// parseDramaHevcPref 解析前端传入的 hevc 能力标记：0/false 表示原生 <video> 不支持 HEVC，
// 其余（含不传）默认支持，保持向后兼容。
func parseDramaHevcPref(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false":
		return false
	default:
		return true
	}
}

// validQuality 只放行短标签（1080p/720p 这类），避免把任意字符串带进缓存键。
func validQuality(quality string) bool {
	if len(quality) > 16 {
		return false
	}
	for _, c := range quality {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		default:
			return false
		}
	}
	return true
}

// serveDramaFile 发成品文件。ServeContent 自带 Range，拖进度条靠它。
func serveDramaFile(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "视频文件打不开", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "视频文件读不了", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	if codec := dramavid.ProbeVideoCodec(path); codec != "" {
		w.Header().Set("X-Drama-Codec", codec)
	}
	// 成品是解密/标准化产物，片源过期后也不会变；要允许浏览器边下边播，不设 no-transform
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
