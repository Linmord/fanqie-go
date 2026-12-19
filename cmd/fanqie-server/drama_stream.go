package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/webapi"
)

// handleDramaStream 把一集短剧变成浏览器能直接播的 H.264：
//
//	/drama-stream/<video_id>
//	/drama-stream/<video_id>?q=1080p
//
// 番茄下发的片源是 bytevc1(HEVC) / bytevc2(VVC) + CENC-AES-CTR 加密的，<video> 拿到只会黑屏。
// 这里先看本地有没有转好的成品，没有就下载密文、用 spade_a 推密钥、ffmpeg 解密转
// H.264/AAC 落盘，再按 Range 吐给前端。整段是阻塞的：首次点开要等十几秒，第二次
// 起就是本地读文件。
//
// 官网回退通道下发的本来就是明文 H.264 MP4（支持 Range），这种片源不再下载转码，
// 直接透明代理给 <video>，首帧从半分钟降到一秒内；只有拿不到明文源时才走转码链路。
func (g *gateway) handleDramaStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/drama-stream/")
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
		path, ok := g.svc.CachedDramaVideoQuality(id, quality)
		if !ok {
			src, serr := g.svc.DramaSource(id, quality)
			if serr == nil && src.Direct {
				if g.proxyDramaStream(w, r, id, quality, src) {
					return
				}
			}
			if serr != nil {
				log.Printf("短剧 %s 取片源失败: %v", id, serr)
				if webapi.IsWebDramaUnavailable(serr) {
					http.Error(w, "这一集暂不可播：官网公开片源没有开放这一集", http.StatusBadGateway)
					return
				}
				http.Error(w, "这一集暂时取不到片源："+serr.Error(), http.StatusBadGateway)
				return
			}
			var err error
			path, err = g.svc.PrepareDramaVideoQuality(id, quality)
			if err != nil {
				log.Printf("短剧 %s 转码失败: %v", id, err)
				http.Error(w, "这一集转不出来："+err.Error(), http.StatusBadGateway)
				return
			}
		}
		serveDramaFile(w, r, path)
	}
}

// handleDramaProgress 返回某一集某一清晰度的准备/转码进度。
// 前端在「正在准备这一集…」期间轮询它，把固定文案换成真实进度条。
func (g *gateway) handleDramaProgress() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
	// 成品是转码产物，片源过期后也不会变；但要允许浏览器边下边播，不设 no-transform
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
