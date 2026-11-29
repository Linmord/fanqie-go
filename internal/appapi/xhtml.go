package appapi

// 章节正文 XHTML 解析（对应 appapi.rs clean_fragment 与 parse_chapter_xhtml）。

import (
	"regexp"
	"strconv"
	"strings"
)

// Chapter 解析结果：段落文本与段评定位 idx（没有时 -1）
type Chapter struct {
	Paragraphs []string
	ParaIdx    []int64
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

// cleanFragment 去标签、解实体、去零宽字符、压空白（顺序与 Rust 一致）
func cleanFragment(fragment string) string {
	text := reTag.ReplaceAllString(fragment, "")
	text = strings.ReplaceAll(text, "&amp;", "&")
	text = strings.ReplaceAll(text, "&lt;", "<")
	text = strings.ReplaceAll(text, "&gt;", ">")
	text = strings.ReplaceAll(text, "&quot;", "\"")
	text = strings.ReplaceAll(text, "&#39;", "'")
	text = strings.ReplaceAll(text, "&#x27;", "'")
	text = strings.ReplaceAll(text, "&nbsp;", " ")
	text = strings.ReplaceAll(text, "\u200b", "")
	text = strings.ReplaceAll(text, "\ufeff", "")
	text = strings.ReplaceAll(text, "\u3000", " ")
	text = reWS.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

// ParseChapterXhtml 解析章节 XHTML（对应 appapi.rs parse_chapter_xhtml）
func ParseChapterXhtml(xhtml string) Chapter {
	out := Chapter{Paragraphs: []string{}, ParaIdx: []int64{}}
	if xhtml == "" {
		return out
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
	return out
}
