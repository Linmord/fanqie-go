package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"fanqie-go/internal/webapi"
)

func TestProxyDramaStreamPassesRange(t *testing.T) {
	var gotRange string
	payload := bytes.Repeat([]byte("x"), 100)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 100-199/1000")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	g := &gateway{}
	req := httptest.NewRequest(http.MethodGet, "/drama-stream/123", nil)
	req.Header.Set("Range", "bytes=100-199")
	rec := httptest.NewRecorder()
	if !g.proxyDramaStream(rec, req, "123", "", webapi.DramaSource{URL: upstream.URL, Direct: true}) {
		t.Fatal("明文片源应被代理接管")
	}
	if gotRange != "bytes=100-199" {
		t.Errorf("转发给上游的 Range = %q", gotRange)
	}
	if rec.Code != http.StatusPartialContent {
		t.Errorf("状态码 = %d，想要 206", rec.Code)
	}
	if rec.Header().Get("Content-Range") != "bytes 100-199/1000" {
		t.Errorf("Content-Range = %q", rec.Header().Get("Content-Range"))
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Errorf("透传正文长度 = %d，想要 %d", rec.Body.Len(), len(payload))
	}
}

func TestProxyDramaStreamHead(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("上游方法 = %s，想要 HEAD", r.Method)
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "1234")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	g := &gateway{}
	req := httptest.NewRequest(http.MethodHead, "/drama-stream/123", nil)
	rec := httptest.NewRecorder()
	if !g.proxyDramaStream(rec, req, "123", "", webapi.DramaSource{URL: upstream.URL, Direct: true}) {
		t.Fatal("HEAD 也应被代理接管")
	}
	if rec.Code != http.StatusOK {
		t.Errorf("状态码 = %d，想要 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("HEAD 不应有正文，实际 %d 字节", rec.Body.Len())
	}
}

func TestProxyDramaStreamFallsBackBeforeWriting(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer upstream.Close()

	g := &gateway{}
	req := httptest.NewRequest(http.MethodGet, "/drama-stream/123", nil)
	req.Header.Set("Range", "bytes=0-99")
	rec := httptest.NewRecorder()
	if g.proxyDramaStream(rec, req, "123", "", webapi.DramaSource{URL: upstream.URL, Direct: true}) {
		t.Fatal("上游 500 时不应接管响应，应该落回转码兜底")
	}
	if rec.Body.Len() != 0 {
		t.Errorf("回落前不应写任何响应，实际写了 %d 字节", rec.Body.Len())
	}
}
