package appapi

// 章节正文 XHTML 解析（对应 appapi.rs clean_fragment 与 parse_chapter_xhtml）。
//
// 2026-12 起支持漫画：漫画章有两种正文格式（见 comic.go），
//   - JSON picInfos：整个正文就是一段 JSON，直接交给 comicImagesFromJSON；
//   - XHTML：图片藏在 <p class="picture"><img .../></p> 里，cleanFragment 清完是空串，
//     原先会被当成空段落丢掉，导致「正文解析为空」。现在改成提取图片而不是丢弃。

import (
	"regexp"
	"strconv"
	"strings"
)

// LooksTruncated 判断章节正文是否明显不完整：番茄正文是完整 XHTML，
// 网络或服务端截断时会留下未闭合结构或缺失 </body></html> 收尾。
// 判定只用于「正文疑似被截断」的提醒与重试，不影响正常正文解析。
func LooksTruncated(xhtml string) bool {
	x := strings.TrimSpace(xhtml)
	if x == "" {
		return false
	}
	if strings.HasPrefix(x, "{") {
		return false // 漫画 JSON 形态不按 XHTML 结构判
	}
	openP := strings.Count(x, "<p")
	if openP == 0 {
		// 无段落标签（blk 回退等）不据此判断
		return false
	}
	// 有 <p 就必须有同数 </p>：被截断的响应会停在半个标签处
	closeP := strings.Count(x, "</p>")
	if closeP != openP {
		return true
	}
	// 收尾标记不作为判据：一部分书的 App 正文是 <header></header><article>…</article>
	// 的片段形态，本来就没有 </html>，按它判会把整章当成截断、退回网页只拿得到预览
	return false
}

// Chapter 解析结果：段落文本、段评定位 idx（没有时 -1），以及漫画图片
type Chapter struct {
	Paragraphs []string
	ParaIdx    []int64
	// Images 本章的漫画图片；非漫画章为空
	Images []ComicImage
	// Comic 本章是否含图片（图文混排的章也算）
	Comic bool
}

var (
	reTag   = regexp.MustCompile(`<[^>]+>`)
	reWS    = regexp.MustCompile(`[ \t\r\x0c\x0b\x{00a0}]+`)
	reStyle = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	reH1    = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	reP     = regexp.MustCompile(`(?is)<p(\s[^>]*)?>(.*?)</p>`)
	reIdx   = regexp.MustCompile(`\sidx="(\d+)"`)
	reBlk   = regexp.MustCompile(`(?is)<blk(?:\s[^>]*)?>(.*?)</blk>`)
)

// decodeHTMLEntity 解码单个实体（不含首尾的 & 与 ;）。
// 支持现有命名实体与十进制/十六进制数字实体；非法或超界码点返回 ok=false，
// 由调用方原样保留，避免误删正文。
func decodeHTMLEntity(entity string) (string, bool) {
	switch entity {
	case "amp":
		return "&", true
	case "lt":
		return "<", true
	case "gt":
		return ">", true
	case "quot":
		return "\"", true
	case "apos":
		return "'", true
	case "nbsp":
		return " ", true
	}
	if len(entity) < 2 || entity[0] != '#' {
		return "", false
	}
	digits := entity[1:]
	base := 10
	if digits[0] == 'x' || digits[0] == 'X' {
		base = 16
		digits = digits[1:]
	}
	if digits == "" {
		return "", false
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if base == 10 {
			if c < '0' || c > '9' {
				return "", false
			}
		} else if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", false
		}
	}
	cp, err := strconv.ParseUint(digits, base, 32)
	if err != nil || cp == 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff) {
		return "", false
	}
	return string(rune(cp)), true
}

// decodeHTMLEntities 单遍解码 HTML 实体：已解出的 & 不会再次参与解码，
// 因此 "&amp;#34;" 得到字面量 "&#34;" 而不是二次展开成引号。
func decodeHTMLEntities(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '&' {
			b.WriteByte(s[i])
			i++
			continue
		}
		// 实体体最长约 10 字节（&#x10FFFF;），在有限窗口内找分号，
		// 避免为不含分号的普通 & 扫描整段正文。
		semi := -1
		for j := i + 1; j < len(s) && j-i <= 16; j++ {
			if s[j] == ';' {
				semi = j
				break
			}
			if s[j] == '&' || s[j] == '<' {
				break
			}
		}
		if semi > i+1 {
			if decoded, ok := decodeHTMLEntity(s[i+1 : semi]); ok {
				b.WriteString(decoded)
				i = semi + 1
				continue
			}
		}
		b.WriteByte('&')
		i++
	}
	return b.String()
}

// cleanFragment 去标签、解实体、去零宽字符、压空白（顺序与 Rust 一致）
func cleanFragment(fragment string) string {
	text := reTag.ReplaceAllString(fragment, "")
	text = decodeHTMLEntities(text)
	text = strings.ReplaceAll(text, "\u200b", "")
	text = strings.ReplaceAll(text, "\ufeff", "")
	text = strings.ReplaceAll(text, "\u3000", " ")
	text = reWS.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

// ParseChapterXhtml 解析章节正文（XHTML 或漫画 JSON 两种形态都吃）
func ParseChapterXhtml(xhtml string) Chapter {
	out := Chapter{Paragraphs: []string{}, ParaIdx: []int64{}, Images: []ComicImage{}}
	trimmed := strings.TrimSpace(xhtml)
	if trimmed == "" {
		return out
	}
	// 漫画 JSON 形态：整段就是 picInfos，解析到图就直接返回
	if strings.HasPrefix(trimmed, "{") {
		if imgs := comicImagesFromJSON(trimmed); len(imgs) > 0 {
			out.Images = imgs
			out.Comic = true
			return out
		}
	}
	x := reStyle.ReplaceAllString(xhtml, "")
	title := ""
	if m := reH1.FindStringSubmatch(x); m != nil {
		title = cleanFragment(m[1])
	}
	// para_idx 是段落在原文里的 idx 属性，段评按它定位；没有时记 -1
	for _, m := range reP.FindAllStringSubmatch(x, -1) {
		text := cleanFragment(m[2])
		if text == "" {
			// 清完是空说明这个 <p> 里只有标签——漫画的 <p class="picture"><img/></p>
			// 就走这里。以前直接 continue 丢掉，于是整章解析成空。
			if strings.Contains(strings.ToLower(m[2]), "<img") {
				for _, tag := range reComicImgTag.FindAllString(m[2], -1) {
					if img, ok := comicImageFromTag(tag); ok {
						out.Images = append(out.Images, img)
					}
				}
			}
			continue
		}
		idx := int64(-1)
		if c := reIdx.FindStringSubmatch(m[1]); c != nil {
			if v, err := strconv.ParseInt(c[1], 10, 64); err == nil {
				idx = v
			}
		}
		out.Paragraphs = append(out.Paragraphs, text)
		out.ParaIdx = append(out.ParaIdx, idx)
	}
	// 无 <p> 时回退到 <blk>（跳过空块与标题块）
	if len(out.Paragraphs) == 0 {
		for _, m := range reBlk.FindAllStringSubmatch(x, -1) {
			text := cleanFragment(m[1])
			if text != "" && text != title {
				out.Paragraphs = append(out.Paragraphs, text)
				out.ParaIdx = append(out.ParaIdx, -1)
			}
		}
	}
	// 分卷/章节导览页常常整章只有一个标题（如「欧洲」「南极洲」），没有 <p>
	// 也没有图。以前这里解析成空，整本图解读物翻到导览页就报「未能获取正文」。
	// 把标题作为唯一内容返回，前端会识别为纯标题页并只显示章名。
	if len(out.Paragraphs) == 0 && len(out.Images) == 0 && title != "" {
		out.Paragraphs = append(out.Paragraphs, title)
		out.ParaIdx = append(out.ParaIdx, -1)
	}
	out.Comic = len(out.Images) > 0
	return out
}
