package main

// audio_stream.go 把听书音频转给前端。
//
// 成品由 audiodrm 产出：优先纯 Go（uTLS 下载 + AES-CTR 解密 + Ogg Opus 封装），
// 失败才用 ffmpeg 兜底（拉流解密转 AAC）。Ogg 的 Content-Type 是 audio/ogg，
// M4A 是 audio/mp4，按文件后缀给。
//
// 成品落在 <数据目录>/audio/ 下，第二次起直接发文件（ServeContent 自带 Range）。

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"

	"fanqie-go/internal/audiodrm"
)

// handleAudioProgress 返回某一章某一音色的准备进度。
// 前端在「正在准备音频…」期间轮询它，把下载/解密换成真实百分比。
func (g *gateway) handleAudioProgress() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID := strings.TrimSpace(r.URL.Query().Get("item"))
		tone := strings.TrimSpace(r.URL.Query().Get("tone"))
		if !audioIDValid(itemID) || !audioIDValid(tone) {
			http.Error(w, "章节或音色 id 不合法", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(audiodrm.ProgressOf(itemID, tone))
	}
}

func (g *gateway) handleAudioStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID := strings.TrimPrefix(r.URL.Path, "/audio/")
		itemID = strings.TrimSuffix(strings.TrimSpace(itemID), ".ogg")
		itemID = strings.TrimSuffix(strings.TrimSpace(itemID), ".m4a")
		itemID = strings.TrimSuffix(strings.TrimSpace(itemID), ".mp4")
		tone := strings.TrimSpace(r.URL.Query().Get("tone"))
		if !audioIDValid(itemID) || !audioIDValid(tone) {
			http.Error(w, "章节或音色 id 不合法", http.StatusBadRequest)
			return
		}
		path, err := g.svc.PrepareAudio(itemID, tone)
		if err != nil {
			log.Printf("音频 %s/%s 准备失败: %v", itemID, tone, err)
			http.Error(w, "音频取不到："+err.Error(), http.StatusBadGateway)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, "音频文件打不开", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			http.Error(w, "音频文件读不了", http.StatusInternalServerError)
			return
		}
		ct := "audio/ogg"
		if strings.HasSuffix(path, ".m4a") {
			ct = "audio/mp4"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	}
}

// audioIDValid 章节 id 与音色 id 都是数字/短横线，挡掉路径穿越。
func audioIDValid(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for _, c := range s {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}
