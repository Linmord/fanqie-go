package main

// audio_stream.go 把听书音频转给前端。
//
// 两件事必须网关来做：
//  1. CDN 挑 TLS 指纹——Go 默认的 HTTP/2、Windows curl、Edge 的 Chromium 都会被断连，
//     只有 HTTP/1.1 加特定 ClientHello 能过；
//  2. 音频本身是 CENC-AES-CTR 密文（moov 明文、mdat 密文），直接播是满幅噪声，
//     而且「MP4 里的 Opus」浏览器支持也不稳，所以统一解密后转成 AAC/M4A。
//
// 成品落在 <数据目录>/audio/ 下，第二次起直接发文件（ServeContent 自带 Range）。

import (
	"log"
	"net/http"
	"os"
	"strings"
)

func (g *gateway) handleAudioStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID := strings.TrimPrefix(r.URL.Path, "/audio/")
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
		w.Header().Set("Content-Type", "audio/mp4")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	}
}

// audioIDValid 章节 id 与音色 id 都是数字/短横线，挡掉路径穿越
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
