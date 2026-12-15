package main

import (
	"log"
	"net/http"
	"os"
	"strings"

	"fanqie-go/internal/dramavid"
)

// handleDramaStream 把一集短剧变成浏览器能直接播的 H.264：
//
//	/drama-stream/<video_id>
//
// 番茄下发的片源是 bytevc1(HEVC) / bytevc2(VVC) + CENC-AES-CTR 加密的，<video> 拿到只会黑屏。
// 这里先看本地有没有转好的成品，没有就下载密文、用 spade_a 推密钥、ffmpeg 解密转
// H.264/AAC 落盘，再按 Range 吐给前端。整段是阻塞的：首次点开要等十几秒，第二次
// 起就是本地读文件。
func (g *gateway) handleDramaStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/drama-stream/")
		id = strings.TrimSuffix(strings.TrimSpace(id), ".mp4")
		if !dramavid.ValidID(id) {
			http.Error(w, "视频 id 不合法", http.StatusBadRequest)
			return
		}
		path, ok := g.svc.CachedDramaVideo(id)
		if !ok {
			var err error
			path, err = g.svc.PrepareDramaVideo(id)
			if err != nil {
				log.Printf("短剧 %s 转码失败: %v", id, err)
				http.Error(w, "这一集转不出来："+err.Error(), http.StatusBadGateway)
				return
			}
		}
		serveDramaFile(w, r, path)
	}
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
