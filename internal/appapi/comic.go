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
	Width     int64  `json:"width"`
	Height    int64  `json:"height"`
	// EncryptKey 这张图所在章节的 AES-256-GCM 密钥（hex）。
	// 番茄自有漫画（encrypt=true）从 CDN 拿到的是密文，必须用它解密；
	// 媒体库漫画（XHTML 型）没有这个字段，图片本身就是明文。
	EncryptKey string `json:"encryptKey,omitempty"`
	// Encrypted 这一章是不是加密图（章节 JSON 里 encrypt=true / 有 encrypt_key）。
	// 加密章缺 EncryptKey 就等于取不回来，必须重拉正文补上密钥——
	// 老版本落的缓存正是这种形态，以前被当成「可解析」，于是每张图都 502。
	Encrypted bool `json:"encrypted,omitempty"`
}

// ComicWordsPerChapter 书级漫画判定的阈值：每章平均字数低于它才算漫画。
//
// 实测（2026-12）：漫画 14~56 字/章，小说最低 1530 字/章（绝世唐门霍雨浩 1 章），
// 取 500 两头都留足余量。注意这个判据只对没有 comic_book_type / img_number 的
// 媒体库漫画有效——番茄自有漫画的 word_number 是「图片体积折算」的假字数
// （微信连三界 3404 字/章、晚上才是女孩子 8927 字/章），靠字数判不出来。
const ComicWordsPerChapter = 500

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

// newComicImage 归一化一张图：地址补 https、md5 缺失时从地址里取、补原图地址。
func newComicImage(rawURL string, w, h int64, md5 string) (ComicImage, bool) {
	u := strings.TrimSpace(rawURL)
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
		img.OriginURL = OriginImageURL(md5)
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
// 主路径是顶层 picInfos；另外兼容两种可能出现的包装（data.picInfos / data.imageList），
// 真机数据里没见过，纯兜底。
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
	candidates := [][]any{
		arrAt(v, "picInfos"),
		arrAt(v, "data", "picInfos"),
		arrAt(v, "data", "imageList"),
		arrAt(v, "images"),
	}
	for _, arr := range candidates {
		if len(arr) == 0 {
			continue
		}
		out := make([]ComicImage, 0, len(arr))
		for _, it := range arr {
			u := fcutil.StrOf(fcutil.Or(at(it, "picUrl"), at(it, "url"), at(it, "src")))
			img, ok := newComicImage(u, intOf(at(it, "width")), intOf(at(it, "height")), fcutil.StrOf(at(it, "md5")))
			if ok {
				img.EncryptKey = encKey
				img.Encrypted = encrypted || strings.Contains(img.URL, "/tos-cn-i-")
				out = append(out, img)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// IsComicBook 书级漫画判定（只用于封面「漫」角标，不用于阅读器）。
//
// serial_count < 2 的（单章短篇）一律当小说，避免误伤。
func IsComicBook(wordNum, serialCount float64) bool {
	if serialCount < 2 || wordNum <= 0 {
		return false
	}
	return wordNum/serialCount < ComicWordsPerChapter
}

// IsComicInfo 从书目详情判断是不是漫画。多个信号取或，任命中即漫画：
//
//  1. comic_book_type 有值（番茄自有漫画独有，小说实测一律没有）；
//  2. img_number > 0（同上）；
//  3. genre 为 "1" 或 "6" —— 这是 /api/bookshelf/multidetail（书架、历史条目走的就是它）
//     唯一稳定的漫画信号。实测：书架/历史里 genre="1" 的条目章节名都是「第N话」，
//     genre="6" 的是媒体库漫画（罗小黑、避风岛），genre="0" 的全是「第N章」小说。
//     multidetail 不返回 comic_book_type / word_number，所以这一条不能省。
//  4. 每章平均字数低于阈值（书级兜底，判据见 IsComicBook）。
func IsComicInfo(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	if fcutil.StrOf(at(m, "comic_book_type")) != "" {
		return true
	}
	if g := strings.TrimSpace(fcutil.StrOf(at(m, "genre"))); g == "1" || g == "6" {
		return true
	}
	if intOf(at(m, "img_number")) > 0 {
		return true
	}
	return IsComicBook(fcutil.Num(at(m, "word_number")), fcutil.Num(at(m, "serial_count")))
}

// IsComicInfoStrict 只按书目详情里的漫画专有信号判断，供搜索、详情与网页书目整形使用。
//
// 与 IsComicInfo 的区别是不看 genre：搜索列表里 genre="1" 只能说明「可能是漫画」，
// genre="6" 也可能是普通小说（实测《丰乳肥臀》详情 genre=6），直接拿来判会大面积误伤。
// 书架/历史仍用宽松的 IsComicInfo，因为 multidetail 不返回 comic_book_type，
// 那些条目只能靠 genre 兜底。
func IsComicInfoStrict(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	// 有声书（book_type=1）的 word_number 往往只是朗读稿字数，按「每章平均字数」
	// 判漫画会把《白鹿原》这类出版小说误伤，必须先排除。
	if strings.TrimSpace(fcutil.StrOf(at(m, "book_type"))) == "1" {
		return false
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "comic_book_type"))) != "" {
		return true
	}
	if intOf(at(m, "img_number")) > 0 {
		return true
	}
	return IsComicBook(fcutil.Num(at(m, "word_number")), fcutil.Num(at(m, "serial_count")))
}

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
