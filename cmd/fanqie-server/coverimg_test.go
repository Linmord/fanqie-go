package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
	oldPort := coverPortAllowed
	coverHostAllowed = func(host string) bool {
		return host == "127.0.0.1" || imageHostAllowed(host)
	}
	// httptest 用随机端口，单测里放开端口限制；生产仍只允许省略/80/443
	coverPortAllowed = func(string) bool { return true }
	t.Cleanup(func() {
		coverHostAllowed = old
		coverPortAllowed = oldPort
	})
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

// key-only 未命中时绝不能拿去掉签名的地址去回源：CDN 会 403，必须明确 400。
// 带了合法 ?src= 才回源并落盘，之后 key-only 命中仍能出图。
func TestCoverImageKeyOnlyMissRequiresSignedSrc(t *testing.T) {
	isolateSettingsDirs(t)
	allowLocalCoverHost(t)
	body := jpegBytes(t, 5, 4)
	var hits int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Query().Get("x-signature") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(body)
	}))
	defer cdn.Close()

	stable := cdn.URL + "/novel-pic/keyonly~tplv-x.jpeg"
	key := coverKeyOf(t, stable)
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)

	// key-only + 空磁盘：400，且不发起任何回源
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cover-img/"+key, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("key-only 未命中应 400，得到 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "src") {
		t.Fatalf("错误文案应说明需要 src，得到 %q", rec.Body.String())
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("key-only 未命中不该回源，实际 %d 次", n)
	}

	// 非法 src 同样拒绝回源
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src=http://evil.example.com/a.jpg", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("非法 src 应 400，得到 %d", recBad.Code)
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("非法 src 不该回源，实际 %d 次", n)
	}

	// with-src：200 并落盘
	recHit := httptest.NewRecorder()
	mux.ServeHTTP(recHit, httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+cdn.URL+"/novel-pic/keyonly~tplv-x.jpeg?x-signature=ok", nil))
	if recHit.Code != http.StatusOK {
		t.Fatalf("with-src 应 200，得到 %d %s", recHit.Code, recHit.Body.String())
	}
	if !bytes.Equal(recHit.Body.Bytes(), body) {
		t.Fatal("回源字节应原样吐出")
	}
	if _, err := os.Stat(coverCacheFile(key)); err != nil {
		t.Fatalf("with-src 成功后应落盘: %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("with-src 应回源 1 次，实际 %d", n)
	}

	// 之后 key-only 命中 → 200，不回源
	recAgain := httptest.NewRecorder()
	mux.ServeHTTP(recAgain, httptest.NewRequest(http.MethodGet, "/cover-img/"+key, nil))
	if recAgain.Code != http.StatusOK {
		t.Fatalf("落盘后 key-only 应 200，得到 %d", recAgain.Code)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("命中缓存后不该回源，实际 %d 次", n)
	}
}

// 非图片响应不能落盘；上游错误细节不能泄漏给客户端。
func TestCoverImageRejectsNonImageAndHidesUpstreamDetail(t *testing.T) {
	isolateSettingsDirs(t)
	allowLocalCoverHost(t)
	var hits int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>not an image</html>"))
	}))
	defer cdn.Close()
	stable := cdn.URL + "/novel-pic/html~tplv-x.jpeg"
	key := coverKeyOf(t, stable)
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+stable, nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("非图片应 502，得到 %d %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "not an image") {
			t.Fatalf("不该把上游内容或错误细节回给客户端: %q", rec.Body.String())
		}
	}
	if _, err := os.Stat(coverCacheFile(key)); err == nil {
		t.Fatal("非图片结果不该落盘")
	}
	if n := atomic.LoadInt32(&hits); n != 2 {
		t.Fatalf("非图片未落盘，第二次仍应回源，实际回源 %d 次", n)
	}

	// 上游 500：固定文案，不泄漏错误细节
	cdn500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-upstream-detail", http.StatusInternalServerError)
	}))
	defer cdn500.Close()
	key500 := coverKeyOf(t, cdn500.URL+"/novel-pic/err~tplv-x.jpeg")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cover-img/"+key500+"?src="+cdn500.URL+"/novel-pic/err~tplv-x.jpeg", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("上游 500 应 502，得到 %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret-upstream-detail") || strings.Contains(rec.Body.String(), "上游返回") {
		t.Fatalf("不该把 err.Error() 回给客户端: %q", rec.Body.String())
	}
}

// 回源跳转必须逐跳重新校验白名单，302 到非白名单/本地区域要被拒绝。
func TestCoverImageRedirectRevalidatesWhitelist(t *testing.T) {
	isolateSettingsDirs(t)
	allowLocalCoverHost(t)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://evil.example.com/steal.jpg", http.StatusFound)
	}))
	defer cdn.Close()
	stable := cdn.URL + "/novel-pic/redirect~tplv-x.jpeg"
	key := coverKeyOf(t, stable)
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cover-img/"+key+"?src="+stable, nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("跳转到非白名单应回源失败 502，得到 %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(coverCacheFile(key)); err == nil {
		t.Fatal("被拒绝的重定向结果不该落盘")
	}
}

func TestParseCoverURLRejectsUserinfoAndNonStandardPorts(t *testing.T) {
	oldHost := coverHostAllowed
	oldPort := coverPortAllowed
	coverHostAllowed = func(host string) bool { return host == "cdn.example.com" }
	coverPortAllowed = func(port string) bool { return port == "" || port == "80" || port == "443" }
	t.Cleanup(func() {
		coverHostAllowed = oldHost
		coverPortAllowed = oldPort
	})
	good := []string{
		"https://cdn.example.com/a.jpg",
		"https://cdn.example.com:443/a.jpg",
		"http://cdn.example.com:80/a.jpg",
		"https://cdn.example.com/a.jpg?x-expires=1&x-signature=x",
	}
	for _, raw := range good {
		if _, ok := parseCoverURL(raw); !ok {
			t.Errorf("正常地址应放行: %q", raw)
		}
	}
	bad := []string{
		"https://user:pass@cdn.example.com/a.jpg",
		"https://user@cdn.example.com/a.jpg",
		"https://cdn.example.com:8443/a.jpg",
		"http://cdn.example.com:8080/a.jpg",
		"https://cdn.example.com:0/a.jpg",
	}
	for _, raw := range bad {
		if _, ok := parseCoverURL(raw); ok {
			t.Errorf("危险地址应拒绝: %q", raw)
		}
	}
}

func TestCoverImageOnlyAllowsGetAndHead(t *testing.T) {
	isolateSettingsDirs(t)
	key := coverKeyOf(t, "https://p3-reading-sign.fqnovelpic.com/novel-pic/method~tplv-x.jpeg")
	mux := http.NewServeMux()
	mux.HandleFunc("/cover-img/", serveCoverImage)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/cover-img/"+key, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s 应 405，得到 %d", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") || !strings.Contains(allow, "HEAD") {
			t.Errorf("405 应带 Allow: GET, HEAD，得到 %q", allow)
		}
	}
}

// 超总量上限时按 mtime 淘汰最旧文件，且不碰临时文件。
func TestPruneCoverCacheRemovesOldestByMtime(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("1234")
	names := []string{"old.img", "mid.img", "new.img"}
	now := time.Now()
	for i, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(time.Duration(i-2) * time.Hour)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	tmp := filepath.Join(dir, "new.img.tmp")
	if err := os.WriteFile(tmp, bytes.Repeat([]byte("x"), 64), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pruneCoverCache(dir, 8); err != nil {
		t.Fatalf("pruneCoverCache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old.img")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("最旧文件应被淘汰")
	}
	for _, name := range []string{"mid.img", "new.img", filepath.Base(tmp)} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s 应保留: %v", name, err)
		}
	}
}
