package chapters

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

// 老侧车（.meta）里存的是 XHTML 原文，签名参数带着 &amp;。
// 网关直接拿去回源，CDN 回 403，再回落原图域又 404 —— 这就是用户报的 502。
// LoadImageSource 必须在读的时候把它修好，不用重下章节。
func TestLoadImageSourceUnescapesLegacyMeta(t *testing.T) {
	dir := t.TempDir()
	fcutil.SetRoot(dir)
	md5 := "c3d33c6337855e05a012a2178edf343c"
	legacy := `{"url":"https://p3-reading-sign.fqnovelpic.com/novel-pic-r/` + md5 +
		`~tplv-noop.jpeg?lk3s=8d963091\u0026amp;x-expires=1892670771\u0026amp;x-signature=rL1cI9n%2FbLHzifd9qMt8WWw4CRk%3D",` +
		`"originUrl":"https://p3-novel.byteimg.com/origin/novel-pic/` + md5 + `","encryptKey":""}`
	p := SourceFile(md5)
	if p == "" {
		t.Fatal("sidecar path empty")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	src, ok := LoadImageSource(md5)
	if !ok {
		t.Fatal("sidecar should load")
	}
	if strings.Contains(src.URL, "&amp;") || strings.Contains(src.URL, "amp;x-expires") {
		t.Fatalf("读出来的地址还是 HTML 转义形态，CDN 会 403: %q", src.URL)
	}
	if !strings.Contains(src.URL, "&x-expires=1892670771&") {
		t.Fatalf("签名参数没还原: %q", src.URL)
	}
	// novel-pic-r 没有原图入口，这个 404 回落地址要清掉
	if src.OriginURL != "" {
		t.Fatalf("novel-pic-r 原图地址无效，应为空，got %q", src.OriginURL)
	}
}

// SaveImageSource 是网关请求的地址来源，存进去之前必须先解转义。
func TestSaveImageSourceSanitizes(t *testing.T) {
	dir := t.TempDir()
	fcutil.SetRoot(dir)
	md5 := "00070f8b5188a8ea0a4982664e69b5b6"
	if err := SaveImageSource(md5, ImageSource{
		URL:       "https://p9-novel-sign.byteimg.com/novel-pic/" + md5 + "~tplv-snk2bdmkp8-31.image?lk3s=8d963091&amp;x-expires=1&amp;x-signature=x%3D",
		OriginURL: "https://p3-novel.byteimg.com/origin/novel-pic/" + md5,
	}); err != nil {
		t.Fatal(err)
	}
	src, ok := LoadImageSource(md5)
	if !ok {
		t.Fatal("sidecar should load")
	}
	if strings.Contains(src.URL, "&amp;") {
		t.Fatalf("落盘的地址还带 HTML 转义: %q", src.URL)
	}
	if src.OriginURL != "https://p3-novel.byteimg.com/origin/novel-pic/"+md5 {
		t.Fatalf("novel-pic 的原图回落应保留，got %q", src.OriginURL)
	}
}

// 章节缓存里的图片地址同样要修：在线读正文走这条路。
func TestNormalizeImagesFixesChapterCache(t *testing.T) {
	md5 := "7e54e0eb1899a25b461f2c09ae75bb81"
	imgs := []appapi.ComicImage{{
		MD5:       md5,
		URL:       "https://p3-reading-sign.fqnovelpic.com/novel-pic-r/" + md5 + "~tplv-noop.jpeg?a=1&amp;x-expires=1",
		OriginURL: "https://p3-novel.byteimg.com/origin/novel-pic/" + md5,
	}}
	normalizeImages(imgs)
	if strings.Contains(imgs[0].URL, "&amp;") {
		t.Fatalf("URL 没解转义: %q", imgs[0].URL)
	}
	if imgs[0].OriginURL != "" {
		t.Fatalf("novel-pic-r 的原图回落地址无效，应清空，got %q", imgs[0].OriginURL)
	}
}
