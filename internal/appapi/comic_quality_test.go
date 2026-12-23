package appapi

import (
	"strings"
	"testing"
)

func TestComicImagesParseLowQualityVariant(t *testing.T) {
	highMD5 := strings.Repeat("a", 32)
	lowMD5 := strings.Repeat("b", 32)
	raw := `{
		"encrypt": false,
		"picInfos": [{"picUrl":"https://example.com/high.jpg","width":1000,"height":1500,"md5":"` + highMD5 + `"}],
		"lowPicInfos": [{"picUrl":"https://example.com/low.jpg","width":480,"height":720,"md5":"` + lowMD5 + `"}]
	}`
	images := comicImagesFromJSON(raw)
	if len(images) != 1 {
		t.Fatalf("want 1 image, got %d", len(images))
	}
	url, _, md5, width, height := images[0].Variant("low")
	if md5 != lowMD5 || url != "https://example.com/low.jpg" || width != 480 || height != 720 {
		t.Fatalf("unexpected low variant: url=%q md5=%q size=%dx%d", url, md5, width, height)
	}
	url, _, md5, width, height = images[0].Variant("high")
	if md5 != highMD5 || url != "https://example.com/high.jpg" || width != 1000 || height != 1500 {
		t.Fatalf("unexpected high variant: url=%q md5=%q size=%dx%d", url, md5, width, height)
	}
}

func TestComicLowVariantFallsBackToOriginal(t *testing.T) {
	highMD5 := strings.Repeat("c", 32)
	im := ComicImage{MD5: highMD5, URL: "https://example.com/high.jpg", Width: 900, Height: 1200}
	url, _, md5, width, height := im.Variant("low")
	if md5 != highMD5 || url != im.URL || width != 900 || height != 1200 {
		t.Fatalf("low without lowPicInfos should fall back to original: %q %q %dx%d", url, md5, width, height)
	}
}

// 漫画正文是 XHTML，<img src> 里的 & 都被转义成 &amp;。老版本原样存进缓存，
// 网关拿 "amp;x-expires=…" 去请求，CDN 回 403，回落到原图域又 404，
// 用户看到「图片取回失败：图片地址返回 404」。这个用例盯住解转义这一步。
func TestNewComicImageUnescapesHTMLEntities(t *testing.T) {
	md5 := "c3d33c6337855e05a012a2178edf343c"
	raw := "https://p3-reading-sign.fqnovelpic.com/novel-pic-r/" + md5 +
		"~tplv-noop.jpeg?lk3s=8d963091&amp;x-expires=1892670771&amp;x-signature=rL1cI9n%2FbLHzifd9qMt8WWw4CRk%3D"
	img, ok := newComicImage(raw, 621, 932, "")
	if !ok {
		t.Fatal("should parse")
	}
	if strings.Contains(img.URL, "&amp;") {
		t.Fatalf("URL 里还留着 HTML 转义，CDN 会回 403: %q", img.URL)
	}
	if strings.Contains(img.URL, "amp;x-expires") {
		t.Fatalf("查询串被污染: %q", img.URL)
	}
	if !strings.Contains(img.URL, "&x-expires=1892670771&") {
		t.Fatalf("签名参数没还原成正常查询串: %q", img.URL)
	}
	if md5FromImageURL(img.URL) != md5 {
		t.Fatalf("md5 应能从地址里取到: %q", img.URL)
	}
}

// novel-pic-r 是另一套存储，没有可直连的原图入口；以前不看路径一律拼
// /origin/novel-pic/<md5>，那个地址是 404。回落地址干脆不给，别让网关白跑一趟。
func TestOriginImageURLFor(t *testing.T) {
	md5 := strings.Repeat("a", 32)
	if got := OriginImageURLFor("https://p3-reading-sign.fqnovelpic.com/novel-pic-r/"+md5+"~tplv-noop.jpeg?x=1", md5); got != "" {
		t.Fatalf("novel-pic-r 不该有原图回落地址，got %q", got)
	}
	// novel-pic / tos-cn-i 两种路径都能回落到 /origin/novel-pic/<md5>
	for _, u := range []string{
		"https://p6-novel-sign.byteimg.com/novel-pic/" + md5 + "~tplv-x.image?x=1",
		"https://p3-novel1-sign.byteimg.com/tos-cn-i-7vwuozyx5p/" + md5 + "~tplv-x.image?x=1",
	} {
		if got := OriginImageURLFor(u, md5); got != "https://p3-novel.byteimg.com/origin/novel-pic/"+md5 {
			t.Fatalf("原图地址不对: %q ← %q", got, u)
		}
	}
	// 非番茄域名不臆造原图地址
	if got := OriginImageURLFor("https://example.com/novel-pic/"+md5, md5); got != "" {
		t.Fatalf("外部域不该补原图地址，got %q", got)
	}
}

// 老缓存里的记录要在读出来时就修好，不能等用户手动清缓存。
func TestNormalizeComicImageFixesLegacyRecord(t *testing.T) {
	md5 := "7e54e0eb1899a25b461f2c09ae75bb81"
	legacy := ComicImage{
		MD5:       md5,
		URL:       "https://p3-reading-sign.fqnovelpic.com/novel-pic-r/" + md5 + "~tplv-noop.jpeg?lk3s=8d963091&amp;x-expires=1&amp;x-signature=a%2Bb%3D",
		OriginURL: "https://p3-novel.byteimg.com/origin/novel-pic/" + md5,
	}
	got := NormalizeComicImage(legacy)
	if strings.Contains(got.URL, "&amp;") {
		t.Fatalf("URL 没解转义: %q", got.URL)
	}
	if got.OriginURL != "" {
		t.Fatalf("novel-pic-r 的原图回落地址无效，应清空，got %q", got.OriginURL)
	}
	// 同一份记录反复过也不该变化（幂等）
	if again := NormalizeComicImage(got); again.URL != got.URL || again.OriginURL != got.OriginURL {
		t.Fatal("NormalizeComicImage 应当幂等")
	}
}
