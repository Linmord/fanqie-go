package appapi

// 漫画支持：章节正文有两种格式，两种都要能解析出图片。
//
//  1. JSON（picInfos）——番茄自有漫画，形如
//     {"itemId":7078977960149156382,"picInfos":[{"picUrl":"https://p3-novel1-sign.byteimg.com/tos-cn-i-7vwuozyx5p/<md5>~tplv-7vwuozyx5p-image.image?...","width":800,"height":1422,"md5":"431e..."}]}
//     代表书：我的微信连三界(7012223492590406663)、晚上才是女孩子(7012223795180080136)。
//
//  2. XHTML（<p class="picture"><img>）——媒体库漫画，形如
//     <p class="picture" idx="20000"><img src="http://p6-novel-sign.byteimg.com/novel-pic/<md5>~tplv-...image?..." img-width="1700" img-height="2353"/></p>
//     代表书：罗小黑战记1(6993297551990459399)、避风岛(7629283270051499033)。
//
// 图片地址有两条路：
//   - 签名地址（p*-novel*-sign.byteimg.com/...，约 126KB，x-expires 到 2027 年）优先用，省一半流量；
//   - 原图 https://p3-novel.byteimg.com/origin/novel-pic/<md5>（约 282KB，实测 200）作为回落。
//     注意 tplv 后缀只在 -sign 域生效，原图域带后缀会 403。

import (
	"regexp"
	"strconv"
	"strings"

	"fanqie-go/internal/fcutil"
)

// ComicImage 漫画章的一页（一张图）
type ComicImage struct {
	MD5       string `json:"md5"`
	URL       string `json:"url"`
	OriginURL string `json:"originUrl,omitempty"`
	// App 漫画阅读器有「原画 / 流畅(480p)」两档，接口把低清版本放在
	// lowPicInfos 里；两边 md5 可能不同，所以低清单独保存，不能只改 URL 后缀。
	LowMD5       string `json:"lowMd5,omitempty"`
	LowURL       string `json:"lowUrl,omitempty"`
	LowOriginURL string `json:"lowOriginUrl,omitempty"`
	Width        int64  `json:"width"`
	Height       int64  `json:"height"`
	LowWidth     int64  `json:"lowWidth,omitempty"`
	LowHeight    int64  `json:"lowHeight,omitempty"`
	// EncryptKey 这张图所在章节的 AES-256-GCM 密钥（hex）。
	// 番茄自有漫画（encrypt=true）从 CDN 拿到的是密文，必须用它解密；
	// 媒体库漫画（XHTML 型）没有这个字段，图片本身就是明文。
	EncryptKey string `json:"encryptKey,omitempty"`
	// Encrypted 这一章是不是加密图（章节 JSON 里 encrypt=true / 有 encrypt_key）。
	// 加密章缺 EncryptKey 就等于取不回来，必须重拉正文补上密钥——
	// 老版本落的缓存正是这种形态，以前被当成「可解析」，于是每张图都 502。
	Encrypted bool `json:"encrypted,omitempty"`
}

// NormalizeComicQuality 把前端画质选项归一成 high / low。
func NormalizeComicQuality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low", "480", "480p", "p480", "smooth", "flow", "流畅":
		return "low"
	default:
		return "high"
	}
}

// Variant 返回指定画质下应下载的图片信息。低清缺失时回退原画，
// 老缓存没有 lowUrl 也能正常继续阅读。
func (im ComicImage) Variant(quality string) (rawURL, originURL, md5 string, width, height int64) {
	if NormalizeComicQuality(quality) == "low" && strings.TrimSpace(im.LowURL) != "" {
		rawURL = im.LowURL
		originURL = im.LowOriginURL
		if originURL == "" {
			originURL = im.OriginURL
		}
		md5 = im.LowMD5
		if md5 == "" {
			md5 = im.MD5
		}
		width, height = im.LowWidth, im.LowHeight
		if width <= 0 {
			width = im.Width
		}
		if height <= 0 {
			height = im.Height
		}
		return
	}
	return im.URL, im.OriginURL, im.MD5, im.Width, im.Height
}

// 漫画模式（决定客户端允不允许左右翻页）
const (
	// ComicLayoutAll 三种模式都允许（上下 / 日漫 / 普通）
	ComicLayoutAll = "all"
	// ComicLayoutVertical 只允许上下滚动（条漫）
	ComicLayoutVertical = "vertical"
)

var (
	reComicImgTag  = regexp.MustCompile(`(?is)<img[^>]*>`)
	reComicImgSrc  = regexp.MustCompile(`(?i)\ssrc="([^"]+)"`)
	reComicImgW    = regexp.MustCompile(`(?i)\simg-width="(\d+)"`)
	reComicImgH    = regexp.MustCompile(`(?i)\simg-height="(\d+)"`)
	reComicImgData = regexp.MustCompile(`(?i)\sdata-src="([^"]+)"`)
)

// md5FromImageURL 从图片地址里取出 md5（图片在 CDN 上按 md5 命名）。
//
// 两种形态：
//
//	https://p3-novel1-sign.byteimg.com/tos-cn-i-7vwuozyx5p/<md5>~tplv-7vwuozyx5p-image.image?...
//	https://p6-novel-sign.byteimg.com/novel-pic/<md5>~tplv-snk2bdmkp8-31.image?...
//
// 取法：去掉 query，取最后一段路径，再截掉 ~ 之后的后缀。
func md5FromImageURL(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.Index(s, "~"); i >= 0 {
		s = s[:i]
	}
	if len(s) != 32 {
		return ""
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return ""
		}
	}
	return strings.ToLower(s)
}

// OriginImageURL 由 md5 拼原图地址（签名地址失效时的回落）。
func OriginImageURL(md5 string) string {
	if md5 == "" {
		return ""
	}
	return "https://p3-novel.byteimg.com/origin/novel-pic/" + md5
}

// UnescapeImageURL 把 HTML 实体还原成真实地址。
//
// 漫画正文是 XHTML，图片地址写在 <img src="…"> 里，查询串里的 & 一律被转义成 &amp;。
// 老版本原样存下来，请求时参数就变成 "amp;x-expires=…"，CDN 直接回 403，
// 再回落到原图域又是 404，用户看到的就是「图片取回失败：图片地址返回 404」。
func UnescapeImageURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" || !strings.Contains(u, "&") {
		return u
	}
	// &amp; 必须先换（&amp;lt; 这种双重转义才有可能被继续展开，顺序反过来会误伤）
	u = strings.ReplaceAll(u, "&amp;", "&")
	u = strings.ReplaceAll(u, "&#38;", "&")
	u = strings.ReplaceAll(u, "&#x26;", "&")
	u = strings.ReplaceAll(u, "&#x2F;", "/")
	u = strings.ReplaceAll(u, "&#47;", "/")
	u = strings.ReplaceAll(u, "&lt;", "<")
	u = strings.ReplaceAll(u, "&gt;", ">")
	u = strings.ReplaceAll(u, "&quot;", "\"")
	u = strings.ReplaceAll(u, "&#39;", "'")
	u = strings.ReplaceAll(u, "&#x27;", "'")
	return u
}

// fanqieImageHost 判断是不是番茄的图片 CDN 域（补原图地址只对自家域有意义）
func fanqieImageHost(u string) bool {
	rest, ok := strings.CutPrefix(u, "https://")
	if !ok {
		return false
	}
	host := rest
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	for _, suffix := range []string{".fqnovelpic.com", ".byteimg.com", ".bytetos.com", ".bytegoofy.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// OriginImageURLFor 按签名地址的路径形态拼对应的原图地址。
//
// 实测三种形态（md5 相同，路径前缀不同，原图位置也不同）：
//
//	/novel-pic/<md5>       → /origin/novel-pic/<md5>        200
//	/tos-cn-i-<space>/<md5> → /origin/novel-pic/<md5>        200（同一份原图）
//	/novel-pic-r/<md5>     → 无原图入口：/origin/novel-pic-r 403、/origin/novel-pic 404
//
// 以前不看路径，一律拼 /origin/novel-pic/，于是 novel-pic-r（头部漫画、条漫的大量图）
// 永远回落 404；而签名地址又因为 &amp; 没解转义而 403，两个地址全废，图就是取不回来。
func OriginImageURLFor(rawURL, md5 string) string {
	if md5 == "" || !fanqieImageHost(rawURL) {
		return ""
	}
	// novel-pic-r 是另一套存储，没有可直连的原图入口，只能靠签名地址
	if strings.Contains(rawURL, "/novel-pic-r/") {
		return ""
	}
	return OriginImageURL(md5)
}

// NormalizeImageURLs 修正一对（签名地址，原图地址）：解 HTML 转义 + 按路径重算原图域。
// 老缓存和老侧车文件里存的都是没解转义的地址，读出来先过这里，不用重下章节。
func NormalizeImageURLs(rawURL, originURL string) (string, string) {
	u := UnescapeImageURL(rawURL)
	o := UnescapeImageURL(originURL)
	if u == "" {
		return u, o
	}
	md5 := md5FromImageURL(u)
	if md5 == "" {
		return u, o
	}
	if fixed := OriginImageURLFor(u, md5); fixed != o {
		o = fixed
	}
	return u, o
}

// NormalizeComicImage 修一份可能来自老缓存 / HTML 正文的图片记录。
func NormalizeComicImage(im ComicImage) ComicImage {
	im.URL, im.OriginURL = NormalizeImageURLs(im.URL, im.OriginURL)
	im.LowURL, im.LowOriginURL = NormalizeImageURLs(im.LowURL, im.LowOriginURL)
	return im
}

// newComicImage 归一化一张图：地址解转义、补 https、md5 缺失时从地址里取、补原图地址。
func newComicImage(rawURL string, w, h int64, md5 string) (ComicImage, bool) {
	// 先解 HTML 转义再判前缀：&amp; 不改掉的话签名参数全废，CDN 一定回 403
	u := UnescapeImageURL(rawURL)
	if u == "" {
		return ComicImage{}, false
	}
	if rest, ok := strings.CutPrefix(u, "http://"); ok {
		u = "https://" + rest
	}
	if !strings.HasPrefix(u, "https://") {
		return ComicImage{}, false
	}
	if md5 == "" {
		md5 = md5FromImageURL(u)
	}
	img := ComicImage{MD5: md5, URL: u, Width: w, Height: h}
	if md5 != "" {
		img.OriginURL = OriginImageURLFor(u, md5)
	}
	return img, true
}

// intOf 宽松取整数：JSON 数字走 asI64，字符串（HTML 属性）走 ParseFloat。
func intOf(v any) int64 {
	if i, ok := asI64(v); ok {
		return i
	}
	if s := strings.TrimSpace(fcutil.StrOf(v)); s != "" {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

// comicImageFromTag 从 <img ...> 标签里取出图片信息（XHTML 漫画用）。
func comicImageFromTag(tag string) (ComicImage, bool) {
	src := ""
	if m := reComicImgSrc.FindStringSubmatch(tag); m != nil {
		src = m[1]
	} else if m := reComicImgData.FindStringSubmatch(tag); m != nil {
		src = m[1]
	}
	if src == "" {
		return ComicImage{}, false
	}
	var w, h int64
	if m := reComicImgW.FindStringSubmatch(tag); m != nil {
		w, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if m := reComicImgH.FindStringSubmatch(tag); m != nil {
		h, _ = strconv.ParseInt(m[1], 10, 64)
	}
	return newComicImage(src, w, h, "")
}

// comicImagesFromJSON 解析 JSON 形态的漫画正文。
//
// 主路径是顶层 picInfos + lowPicInfos（App 的 EncryptImagePageData 就是按索引
// 分别取这两组）；另外兼容 data.picInfos / data.imageList 等旧包装。
func comicImagesFromJSON(text string) []ComicImage {
	v, err := parseJSON([]byte(text))
	if err != nil {
		return nil
	}
	// 章节级加密参数：encrypt=true 时图片是 AES-256-GCM 密文，key 在 encrypt_key。
	// 字段缺失或 encrypt=false 表示明文（媒体库漫画走这条）。
	encKey := ""
	if raw := strings.TrimSpace(fcutil.StrOf(at(v, "encrypt_key"))); raw != "" {
		encKey = raw
	}
	encrypted := encKey != ""
	if b, ok := at(v, "encrypt").(bool); ok && b {
		encrypted = true
	}
	candidates := []struct {
		high []any
		low  []any
	}{
		{arrAt(v, "picInfos"), arrAt(v, "lowPicInfos")},
		{arrAt(v, "data", "picInfos"), arrAt(v, "data", "lowPicInfos")},
		{arrAt(v, "data", "imageList"), arrAt(v, "data", "lowImageList")},
		{arrAt(v, "images"), arrAt(v, "lowImages")},
	}
	for _, pair := range candidates {
		if len(pair.high) == 0 {
			continue
		}
		out := make([]ComicImage, 0, len(pair.high))
		for i, it := range pair.high {
			u := fcutil.StrOf(fcutil.Or(at(it, "picUrl"), at(it, "url"), at(it, "src")))
			img, ok := newComicImage(u, intOf(at(it, "width")), intOf(at(it, "height")), fcutil.StrOf(at(it, "md5")))
			if ok {
				img.EncryptKey = encKey
				img.Encrypted = encrypted || strings.Contains(img.URL, "/tos-cn-i-")
				if i < len(pair.low) {
					lowRaw := fcutil.StrOf(fcutil.Or(
						at(pair.low[i], "picUrl"),
						at(pair.low[i], "url"),
						at(pair.low[i], "src"),
					))
					if low, lowOK := newComicImage(
						lowRaw,
						intOf(at(pair.low[i], "width")),
						intOf(at(pair.low[i], "height")),
						fcutil.StrOf(at(pair.low[i], "md5")),
					); lowOK {
						img.LowMD5 = low.MD5
						img.LowURL = low.URL
						img.LowOriginURL = low.OriginURL
						img.LowWidth = low.Width
						img.LowHeight = low.Height
					}
				}
				out = append(out, img)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// IsComicInfo 判断一本书是不是漫画。
//
// comic_book_type 是上游唯一可靠的漫画标记：
//   - "1"：条漫，只能上下滚；
//   - "2"：普通漫画，可上下 / 日漫 / 左右翻。
//
// genre、img_number、word_number 都不能单独判漫画：图文读物也会带插图，
// genre=1 只是搜索候选，低字数也可能是有声书或短篇。旧缓存里的 comic=true
// 不是原始书目字段，因此这里也不把布尔 comic 当判据。
func IsComicInfo(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	t := strings.TrimSpace(fcutil.StrOf(at(m, "comic_book_type")))
	return t == "1" || t == "2" || IsPictureBookInfo(m)
}

// IsPictureBookInfo 识别没有 comic_book_type 的媒体库图书（罗小黑、避风岛）。
// 它们和带插图的文字书（不白吃、Re:Zero）字段几乎一致，只能靠每章平均字数区分：
//   - 罗小黑 156/11 ≈ 14 字/章
//   - 避风岛 382/6 ≈ 64 字/章
//   - 不白吃 32791/67 ≈ 489 字/章
//   - Re:Zero 3599457/318 ≈ 11319 字/章
//
// 阈值取 200 字/章、总字数 2000，远离两侧真实样本。章数只认详情接口的
// chapter_number：搜索结果的 serial_count 在低字数条目上不可靠，不能拿来
// 把普通小说误判成媒体库漫画。
func IsPictureBookInfo(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "book_type"))) == "1" {
		return false
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "genre"))) != "6" {
		return false
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "comic_book_type"))) != "" {
		return false
	}
	words := fcutil.Num(at(m, "word_number"))
	if words <= 0 || words > 2000 {
		return false
	}
	chapters := fcutil.Num(at(m, "chapter_number"))
	if chapters < 2 {
		return false
	}
	return words/chapters < 200
}

// IsComicInfoStrict 兼容旧调用名；搜索、详情、书架与历史现在都走同一套判定。
func IsComicInfoStrict(m map[string]any) bool { return IsComicInfo(m) }

// ComicLayout 返回这本书允许的阅读模式：
//
//	comic_book_type == "1" → ComicLayoutVertical（只能上下，条漫）
//	comic_book_type == "2" → ComicLayoutAll（三种都行）
//	缺失                   → 空串，交给前端按图片高宽比判断
//
// 实测：我的微信连三界 = "2"（可切日漫/普通）、晚上才是女孩子 = "1"（只能上下），
// 与客户端行为完全一致；媒体库漫画（罗小黑、避风岛）没有这个字段。
func ComicLayout(m map[string]any) string {
	switch strings.TrimSpace(fcutil.StrOf(at(m, "comic_book_type"))) {
	case "1":
		return ComicLayoutVertical
	case "2":
		return ComicLayoutAll
	}
	return ""
}
