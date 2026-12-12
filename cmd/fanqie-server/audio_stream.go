package main

// audio_stream.go 代理番茄 TTS 音频。
//
// 直接让 <audio> 去拉 CDN 是不行的：那个域名对 TLS 指纹挑得很严，
// 实测 Go 默认的 HTTP/2、Windows curl、Edge 的 Chromium 全被断连，
// 只有 openssl 那样的 ClientHello 能过。所以由网关下载、再喂给前端。
//
// 下载本身是普通 HTTP 响应：body 就是标准 MP4（ftypisom / moov / mvhd），
// 接口上的 is_encrypt 只是标记，没有逐样本加密。

import (
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// audioClient 只走 HTTP/1.1：CDN 在 h2 上会直接断，Range 需要原样透传。
var audioClient = &http.Client{
	Transport: &http.Transport{
		ForceAttemptHTTP2:     false,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

func (g *gateway) handleAudioStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID := strings.TrimPrefix(r.URL.Path, "/audio/")
		itemID = strings.TrimSuffix(strings.TrimSpace(itemID), ".mp4")
		tone := r.URL.Query().Get("tone")
		if itemID == "" || tone == "" {
			http.Error(w, "缺少 item 或 tone", http.StatusBadRequest)
			return
		}
		v, err := g.svc.AudioPlay(itemID, tone)
		if err != nil {
			log.Printf("音频 %s/%s 取地址失败: %v", itemID, tone, err)
			http.Error(w, "取音频地址失败："+err.Error(), http.StatusBadGateway)
			return
		}
		m, _ := v.(map[string]any)
		src, _ := m["url"].(string)
		if src == "" {
			http.Error(w, "这一章没有音频地址", http.StatusBadGateway)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), "GET", src, nil)
		if err != nil {
			http.Error(w, "音频地址不合法", http.StatusBadGateway)
			return
		}
		if hv := r.Header.Get("Range"); hv != "" {
			req.Header.Set("Range", hv)
		}
		if hv := r.Header.Get("If-Range"); hv != "" {
			req.Header.Set("If-Range", hv)
		}
		req.Header.Set("User-Agent", "com.dragon.read/70132 (Linux; U; Android 14; zh_CN; 23127PN0CC; Build/UKQ1.230804.001)")
		res, err := audioClient.Do(req)
		if err != nil {
			log.Printf("音频 %s/%s 源站连接失败: %v", itemID, tone, err)
			http.Error(w, "音频源连接失败："+err.Error(), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-MD5", "Last-Modified"} {
			if hv := res.Header.Get(h); hv != "" {
				w.Header().Set(h, hv)
			}
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "audio/mp4")
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.WriteHeader(res.StatusCode)
		if _, err := io.Copy(w, res.Body); err != nil {
			log.Printf("音频 %s/%s 转发中断: %v", itemID, tone, err)
		}
	}
}
