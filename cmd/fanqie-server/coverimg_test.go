package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// coverKeyOf 与前端 coverSrc() 用的是同一套编码：去掉 query/fragment 后 base64url。
func coverKeyOf(t *testing.T, raw string) string {
	t.Helper()
	stripped := strings.SplitN(raw, "#", 2)[0]
	if i := strings.Index(stripped, "?"); i >= 0 {
		stripped = stripped[:i]
	}
	return base64.RawURLEncoding.EncodeToString([]byte(stripped))
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(20 + x*17), G: uint8(60 + y*13), B: 190, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

// allowLocalCoverHost 把回源域名检查放开到 127.0.0.1，才能用本地假 CDN 数回源次数。
func allowLocalCoverHost(t *testing.T) {
	t.Helper()
	old := coverHostAllowed
	coverHostAllowed = func(host string) bool {
		return host == "127.0.0.1" || imageHostAllowed(host)
	}
	t.Cleanup(func() { coverHostAllowed = old })
}

// 命中缓存后绝不能再回源：封面签名每集轮换，回源次数就是用户的卡顿次数。
func TestCoverImageServesFromDiskWithoutRefetch(t *testing.T) {
	isolateSettingsDirs(t)
	allowLocalCoverHost(t)
	body := jpegBytes(t, 6, 4)
	var hits int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(body)
	}))
	defer cdn.Close()

	stable := cdn.URL + "/novel-pic/abc~tplv-x.jpeg"
	key := coverKeyOf(t, stable)
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)

	// 第一次：未命中，回源一次
	req := httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+cdn.URL+"/novel-pic/abc~tplv-x.jpeg?x-expires=1", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("第一次应 200，得到 %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q", got)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("落盘的封面要长缓存，Cache-Control = %q", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatal("回源字节应原样吐出")
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("首次应回源 1 次，实际 %d", n)
	}

	// 第二次：换了一份签名参数（新 x-expires），key 不变 → 必须命中磁盘，不回源
	req2 := httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+cdn.URL+"/novel-pic/abc~tplv-x.jpeg?x-expires=2&x-signature=zz", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("命中缓存应 200，得到 %d", rec2.Code)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("命中缓存后不该再回源，实际回源 %d 次", n)
	}

	// 第三次：连 ?src= 都不带也要能出图（前端可能只剩缓存地址）
	req3 := httptest.NewRequest(http.MethodGet, "/cover-img/"+key, nil)
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("只给 key 也应命中，得到 %d", rec3.Code)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("回源次数被推高到 %d", n)
	}
}

// 稳定性：同一张封面换签名后 key 必须一致，不同封面必须不同。
func TestCoverKeyStableAcrossSignatureRotation(t *testing.T) {
	a := "https://p3-reading-sign.fqnovelpic.com/novel-pic/abc~tplv-noop.jpeg?lk3s=8d963091&x-expires=1&x-signature=x"
	b := "https://p3-reading-sign.fqnovelpic.com/novel-pic/abc~tplv-noop.jpeg?lk3s=8d963091&x-expires=999&x-signature=y"
	if coverKeyOf(t, a) != coverKeyOf(t, b) {
		t.Fatal("只换签名参数时 key 应保持不变")
	}
	if coverKeyOf(t, a) == coverKeyOf(t, "https://p3-reading-sign.fqnovelpic.com/novel-pic/xyz~tplv-noop.jpeg") {
		t.Fatal("不同封面不该共用 key")
	}
}

// 非法 key 必须挡掉：路径穿越、非 base64、解码出外部域、带 query 的地址。
func TestCoverImageRejectsBadKeys(t *testing.T) {
	isolateSettingsDirs(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)

	bad := []string{
		"",
		"not-a-base64-key!",
		base64.RawURLEncoding.EncodeToString([]byte("/etc/passwd")),
		base64.RawURLEncoding.EncodeToString([]byte("file:///etc/passwd")),
		base64.RawURLEncoding.EncodeToString([]byte("https://evil.example.com/a.jpg")),
		base64.RawURLEncoding.EncodeToString([]byte("https://p3-reading-sign.fqnovelpic.com/a.jpg?x-expires=1")),
		base64.RawURLEncoding.EncodeToString([]byte("http://127.0.0.1:1234/internal")),
	}
	for _, key := range bad {
		req := httptest.NewRequest(http.MethodGet, "/cover-img/"+key, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("key %q 应 400，得到 %d", key, rec.Code)
		}
	}

	// 路径穿越：ServeMux 会先把 /cover-img/../../../etc/passwd 清理成别的路径（307），
	// 但直接打到处理函数上也必须自己挡住，不能指望上层先洗一遍。
	for _, raw := range []string{"../../../../etc/passwd", "..%2f..%2fetc%2fpasswd"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = "/cover-img/" + raw
		rec := httptest.NewRecorder()
		serveCoverImage(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("路径穿越 %q 应 400，得到 %d", raw, rec.Code)
		}
	}
}

// 上游 404 要透出 404，别把「封面没有」说成网关挂了。
func TestCoverImageUpstreamNotFound(t *testing.T) {
	isolateSettingsDirs(t)
	allowLocalCoverHost(t)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer cdn.Close()
	key := coverKeyOf(t, cdn.URL+"/missing.jpg")
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)
	req := httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+cdn.URL+"/missing.jpg", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("上游 404 应透出 404，得到 %d", rec.Code)
	}
}

// 缓存文件落在数据目录下的 cover-cache，文件名与 key 一一对应且不含分隔符。
func TestCoverCacheFilePathIsSandboxed(t *testing.T) {
	root, _ := isolateSettingsDirs(t)
	key := base64.RawURLEncoding.EncodeToString([]byte("https://p3-reading-sign.fqnovelpic.com/novel-pic/abc~tplv-x.jpeg"))
	path := coverCacheFile(key)
	if strings.ContainsAny(path, "../\\") && !strings.HasPrefix(path, strings.TrimRight(root, "\\/")) {
		t.Fatalf("缓存路径跑出数据目录: %q", path)
	}
	if !strings.HasSuffix(path, ".img") {
		t.Fatalf("缓存文件名后缀不对: %q", path)
	}
	if _, err := os.Stat(coverCacheFile(key)); err == nil {
		t.Fatal("没落盘前不该存在")
	}
}
