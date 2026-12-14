package appapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestNormalizeSearchBookAudiobook(t *testing.T) {
	book := map[string]any{
		"book_id":            json.Number("7088215107158690853"),
		"book_name":          "我在精神病院学斩神",
		"author":             "三九音域",
		"thumb_url":          "https://example.com/cover.jpg",
		"abstract":           "简介",
		"category":           "都市",
		"book_type":          json.Number("1"),
		"creation_status":    json.Number("0"),
		"last_chapter_title": "第1766章",
	}
	got := normalizeSearchBook(book)
	if got == nil {
		t.Fatal("有声书不应被过滤")
	}
	if got["id"] != "7088215107158690853" || got["audio"] != true || got["bookType"] != "1" {
		t.Fatalf("有声书字段不符：%#v", got)
	}
	if got["status"] != "已完结" {
		t.Fatalf("完结状态不符：%#v", got["status"])
	}
}

func TestNormalizeSearchBookComicLayout(t *testing.T) {
	got := normalizeSearchBook(map[string]any{
		"book_id":         json.Number("1"),
		"comic_book_type": json.Number("1"),
	})
	if got == nil || got["comic"] != true || got["comicLayout"] != ComicLayoutVertical {
		t.Fatalf("竖屏漫画字段不符：%#v", got)
	}
	if _, ok := got["comicCandidate"]; ok {
		t.Fatalf("严格判定的漫画不应再留候选标记：%#v", got)
	}
}

func TestIsComicInfoStrictIgnoresGenre(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]any
		want bool
	}{
		{
			name: "genre=6 的小说不是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("700000"), "serial_count": json.Number("100"),
			},
			want: false,
		},
		{
			name: "genre=1 但无漫画专有字段，只能当候选",
			m: map[string]any{
				"genre": json.Number("1"), "word_number": json.Number("1838222"), "serial_count": json.Number("540"),
			},
			want: false,
		},
		{
			name: "comic_book_type 有值",
			m:    map[string]any{"comic_book_type": json.Number("2")},
			want: true,
		},
		{
			name: "img_number 大于 0",
			m:    map[string]any{"img_number": json.Number("5552")},
			want: true,
		},
		{
			name: "每章平均字数低于阈值",
			m:    map[string]any{"word_number": json.Number("140"), "serial_count": json.Number("10")},
			want: true,
		},
		{
			name: "有声书字数低但不是漫画",
			m: map[string]any{
				"book_type": json.Number("1"), "word_number": json.Number("20265"), "serial_count": json.Number("118"),
			},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := IsComicInfoStrict(tc.m); got != tc.want {
			t.Fatalf("%s: IsComicInfoStrict = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeSearchBookGenreCandidates(t *testing.T) {
	novel := normalizeSearchBook(map[string]any{
		"book_id":      json.Number("7352804755527191614"),
		"book_name":    "丰乳肥臀",
		"genre":        json.Number("6"),
		"word_number":  json.Number("700000"),
		"serial_count": json.Number("100"),
	})
	if novel == nil || novel["comic"] != nil || novel["comicCandidate"] != nil {
		t.Fatalf("genre=6 的小说不能标漫画或候选：%#v", novel)
	}

	comic := normalizeSearchBook(map[string]any{
		"book_id":      json.Number("7012223492590406663"),
		"book_name":    "我的微信连三界",
		"genre":        json.Number("1"),
		"word_number":  json.Number("1838222"),
		"serial_count": json.Number("540"),
	})
	if comic == nil || comic["comicCandidate"] != true || comic["comic"] != nil {
		t.Fatalf("搜索里的 genre=1 应只当漫画候选：%#v", comic)
	}
}

func TestNormalizeSearchBookSkipsMissingID(t *testing.T) {
	if got := normalizeSearchBook(map[string]any{"book_name": "无 id"}); got != nil {
		t.Fatalf("没有 book_id 的结果应跳过：%#v", got)
	}
}

func TestNormalizeBookAudiobook(t *testing.T) {
	got := NormalizeBook(map[string]any{
		"book_id":   json.Number("7088215107158690853"),
		"book_name": "我在精神病院学斩神",
		"book_type": json.Number("1"),
	})
	if got == nil || got["audio"] != true || got["bookType"] != "1" {
		t.Fatalf("详情有声书字段不符：%#v", got)
	}
}

func TestNormalizeBookGenreSixNotComic(t *testing.T) {
	got := NormalizeBook(map[string]any{
		"book_id":      json.Number("7352804755527191614"),
		"book_name":    "丰乳肥臀",
		"genre":        json.Number("6"),
		"word_number":  json.Number("700000"),
		"serial_count": json.Number("100"),
	})
	if got == nil || got["comic"] != nil {
		t.Fatalf("genre=6 的小说详情不能标漫画：%#v", got)
	}
}

func TestParseChapterXhtmlBasic(t *testing.T) {
	x := `<html><head><style type="text/css">p { color: red; }</style></head><body>` +
		`<h1>第一章 &amp; 起点</h1>` +
		`<p idx="0">第一段&nbsp;内容</p>` +
		`<p idx="12">第二段&lt;br&gt;转义</p>` +
		`<p></p><p>   </p>` +
		`<p>第三段</p>` +
		`</body></html>`
	ch := ParseChapterXhtml(x)
	wantP := []string{"第一段 内容", "第二段<br>转义", "第三段"}
	wantI := []int64{0, 12, -1}
	if !reflect.DeepEqual(ch.Paragraphs, wantP) {
		t.Fatalf("段落不符：got=%q want=%q", ch.Paragraphs, wantP)
	}
	if !reflect.DeepEqual(ch.ParaIdx, wantI) {
		t.Fatalf("段索引不符：got=%v want=%v", ch.ParaIdx, wantI)
	}
}

func TestParseChapterXhtmlEmpty(t *testing.T) {
	ch := ParseChapterXhtml("")
	if len(ch.Paragraphs) != 0 || len(ch.ParaIdx) != 0 {
		t.Fatalf("空输入应得空结果：got=%q", ch.Paragraphs)
	}
}

func TestParseChapterXhtmlBlkFallback(t *testing.T) {
	x := `<body><h1>书名</h1><blk>甲</blk><blk>书名</blk><blk><i>乙</i></blk><blk></blk></body>`
	ch := ParseChapterXhtml(x)
	wantP := []string{"甲", "乙"}
	wantI := []int64{-1, -1}
	if !reflect.DeepEqual(ch.Paragraphs, wantP) {
		t.Fatalf("blk 回退段落不符：got=%q want=%q", ch.Paragraphs, wantP)
	}
	if !reflect.DeepEqual(ch.ParaIdx, wantI) {
		t.Fatalf("blk 回退索引不符：got=%v want=%v", ch.ParaIdx, wantI)
	}
}

func TestParaBusinessUTF16WordPos(t *testing.T) {
	pb := paraBusiness("bk", 2, "a你😀b")
	pos := pb["pos_v1"].(map[string]any)
	if got := pos["end_word_pos"].(int); got != 5 { // a(1)+你(1)+😀(2)+b(1)
		t.Fatalf("end_word_pos 应按 UTF-16 码元计：got=%d want=5", got)
	}
}

func TestLooksTruncated(t *testing.T) {
	body := func(closed bool) string {
		p := ""
		for i := 0; i < 20; i++ {
			p += fmt.Sprintf(`<p idx="%d">para%d</p>`, i, i)
		}
		if closed {
			return `<html><body><h1>ch1</h1><p idx="0">first</p>` + p + `</body></html>`
		}
		return `<html><body><h1>ch1</h1><p idx="0">first</p>` + p + `<p idx="21">half-end`
	}
	if LooksTruncated(body(true)) {
		t.Fatalf("complete XHTML must not be flagged as truncated")
	}
	if !LooksTruncated(body(false)) {
		t.Fatalf("body missing closing tags must be flagged as truncated")
	}
	if LooksTruncated(`<html><body><p>short</p></body></html>`) {
		t.Fatalf("short chapter must not be flagged as truncated")
	}
	// App 接口的片段形态：没有 </html> 但段落成对，属于正常章节（如
	// <header></header><article>…</article><footer></footer>），不能判截断
	if LooksTruncated(`<html><body><h1>ch</h1><p>a</p><p>b</p><p>c</p><p>d</p><p>e</p>`) {
		t.Fatalf("fragment without </html> but balanced <p> must not be flagged as truncated")
	}
	if !LooksTruncated(`<header></header><article><p>a</p><p>b</p><p>half-end`) {
		t.Fatalf("unbalanced <p> must be flagged as truncated")
	}
	if LooksTruncated("") || LooksTruncated(`{"picInfos":[]}`) {
		t.Fatalf("empty and comic JSON must not be flagged as truncated")
	}
}
