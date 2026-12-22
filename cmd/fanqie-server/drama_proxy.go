package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"fanqie-go/internal/webapi"
)

// dramaProxyClient 直连 CDN：不吃系统 HTTP 代理（HTTP 代理会掐断 CDN 的 TLS 握手），
// 也不设整体超时——一集要连续吐几十秒甚至几分钟的数据。
var dramaProxyClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
	},
}

const dramaProxyUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0"

// proxyDramaStream 把明文 H.264 片源按浏览器发来的 Range 原样透传；返回 true 表示已接管响应。
// 在拿到上游 2xx 之前失败会返回 false，让调用方落回本地解密成品兜底。
func (g *gateway) proxyDramaStream(w http.ResponseWriter, r *http.Request, videoID, quality string, src webapi.DramaSource) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "只支持 GET/HEAD", http.StatusMethodNotAllowed)
		return true
	}
	upstream, ok := g.openDramaRange(r, src)
	if !ok {
		// 直链可能刚过期：丢掉缓存重取一次再试。
		webapi.ForgetDramaModel(videoID)
		if g.svc != nil {
			if fresh, err := g.svc.DramaSource(videoID, quality); err == nil && fresh.Direct {
				upstream, ok = g.openDramaRange(r, fresh)
			}
		}
	}
	if !ok {
		return false
	}
	defer upstream.Body.Close()

	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := upstream.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "video/mp4")
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Drama-Codec", dramaCodecHeader(src.Codec))
	w.WriteHeader(upstream.StatusCode)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if r.Method == http.MethodHead {
		return true
	}
	if _, err := io.CopyBuffer(w, upstream.Body, make([]byte, 64*1024)); err != nil && !isCanceled(r.Context(), err) {
		// 暂停、切集、拖动进度会直接掐掉旧连接，属于常态，不当错误刷日志。
		log.Printf("短剧 %s 流代理中断: %v", videoID, err)
	}
	return true
}

func (g *gateway) openDramaRange(r *http.Request, src webapi.DramaSource) (*http.Response, bool) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, src.URL, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", dramaProxyUA)
	req.Header.Set("Accept", "*/*")
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	if ir := r.Header.Get("If-Range"); ir != "" {
		req.Header.Set("If-Range", ir)
	}
	resp, err := dramaProxyClient.Do(req)
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧流代理上游建连失败: %v", err)
		}
		return nil, false
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return resp, true
	default:
		resp.Body.Close()
		return nil, false
	}
}

func isCanceled(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
}
