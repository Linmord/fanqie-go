package appapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestCollectAudioTonesMergesAndDedupes(t *testing.T) {
	novel := map[string]any{
		"data": map[string]any{
			"audio_tones": []any{},
			"tts_tones": []any{
				map[string]any{"id": json.Number("74"), "title": "成熟大叔音升级版", "description": "超自然"},
				map[string]any{"id": json.Number("4"), "title": "成熟大叔音", "description": "经典"},
			},
		},
	}
	abook := map[string]any{
		"data": map[string]any{
			"audio_tones": []any{
				map[string]any{"abook_id": json.Number("7626977993176386584"), "title": "空格键，狩生崎"},
			},
			"tts_tones": []any{},
		},
	}
	got := collectAudioTones(novel, abook)
	if len(got) != 3 {
		t.Fatalf("want 3 tones (narrator + 2 tts), got %d: %#v", len(got), got)
	}
	if fcutil.StrOf(at(got[0], "kind")) != "narrator" {
		t.Fatalf("narrator should come first, got %#v", got[0])
	}
	keys := map[string]bool{}
	for _, item := range got {
		keys[fcutil.StrOf(at(item, "key"))] = true
	}
	for _, want := range []string{"abook:7626977993176386584", "74", "4"} {
		if !keys[want] {
			t.Fatalf("missing key %q in %#v", want, got)
		}
	}
}

func TestCollectAudioTonesAddsDefaultTTS(t *testing.T) {
	abook := map[string]any{
		"data": map[string]any{
			"audio_tones": []any{
				map[string]any{"abook_id": json.Number("7626977993176386584"), "title": "空格键，狩生崎"},
			},
		},
	}
	got := collectAudioTones(abook)
	if len(got) != 1+len(defaultTTSTones()) {
		t.Fatalf("narrator + default tts expected, got %d", len(got))
	}
	if fcutil.StrOf(at(got[0], "kind")) != "narrator" {
		t.Fatalf("narrator should come first, got %#v", got[0])
	}
}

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

func TestIsComicInfoOnlyUsesComicBookType(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]any
		want bool
	}{
		{
			name: "genre=6 不是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("700000"), "serial_count": json.Number("100"),
			},
			want: false,
		},
		{
			name: "genre=1 只能当搜索候选",
			m: map[string]any{
				"genre": json.Number("1"), "word_number": json.Number("1838222"), "serial_count": json.Number("540"),
			},
			want: false,
		},
		{
			name: "有插图不是漫画",
			m:    map[string]any{"img_number": json.Number("5552")},
			want: false,
		},
		{
			name: "每章平均字数低于阈值",
			m:    map[string]any{"word_number": json.Number("140"), "serial_count": json.Number("10")},
			want: false,
		},
		{
			name: "有声书字数低但不是漫画",
			m: map[string]any{
				"book_type": json.Number("1"), "word_number": json.Number("20265"), "serial_count": json.Number("118"),
			},
			want: false,
		},
		{
			name: "comic_book_type=0 不是漫画",
			m:    map[string]any{"comic_book_type": json.Number("0")},
			want: false,
		},
		{
			name: "未知 comic_book_type 不是漫画",
			m:    map[string]any{"comic_book_type": json.Number("3")},
			want: false,
		},
		{
			name: "comic_book_type=1 是条漫",
			m:    map[string]any{"comic_book_type": json.Number("1")},
			want: true,
		},
		{
			name: "comic_book_type=2 是普通漫画",
			m:    map[string]any{"comic_book_type": json.Number("2")},
			want: true,
		},
		{
			name: "媒体库图书 罗小黑是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("156"), "chapter_number": json.Number("11"),
			},
			want: true,
		},
		{
			name: "媒体库图书 避风岛是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("382"), "chapter_number": json.Number("6"),
			},
			want: true,
		},
		{
			name: "不白吃是带图正文不是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("32791"), "chapter_number": json.Number("67"),
			},
			want: false,
		},
		{
			name: "ReZero 是带图正文不是漫画",
			m: map[string]any{
				"genre": json.Number("6"), "word_number": json.Number("3599457"), "chapter_number": json.Number("318"),
			},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := IsComicInfo(tc.m); got != tc.want {
			t.Fatalf("%s: IsComicInfo = %v, want %v", tc.name, got, tc.want)
		}
		if got := IsComicInfoStrict(tc.m); got != tc.want {
			t.Fatalf("%s: IsComicInfoStrict = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestComicLayout(t *testing.T) {
	if got := ComicLayout(map[string]any{"comic_book_type": json.Number("1")}); got != ComicLayoutVertical {
		t.Fatalf("comic_book_type=1 layout = %q, want %q", got, ComicLayoutVertical)
	}
	if got := ComicLayout(map[string]any{"comic_book_type": json.Number("2")}); got != ComicLayoutAll {
		t.Fatalf("comic_book_type=2 layout = %q, want %q", got, ComicLayoutAll)
	}
	if got := ComicLayout(map[string]any{"comic_book_type": json.Number("0")}); got != "" {
		t.Fatalf("comic_book_type=0 layout = %q, want empty", got)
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

func TestNormalizeBookRejectsHeuristicComicSignals(t *testing.T) {
	got := NormalizeBook(map[string]any{
		"book_id":      json.Number("7352804755527191614"),
		"book_name":    "丰乳肥臀",
		"genre":        json.Number("6"),
		"img_number":   json.Number("4"),
		"word_number":  json.Number("120"),
		"serial_count": json.Number("10"),
	})
	if got == nil || got["comic"] != nil {
		t.Fatalf("genre / 插图 / 低字数都不能单独标漫画：%#v", got)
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

func TestParseChapterXhtmlTitleOnly(t *testing.T) {
	x := `<body class="cp2Bg"><h1 class="chapterTitle"><blk p_idx="10000">欧洲</blk></h1></body>`
	ch := ParseChapterXhtml(x)
	wantP := []string{"欧洲"}
	wantI := []int64{-1}
	if !reflect.DeepEqual(ch.Paragraphs, wantP) {
		t.Fatalf("纯标题页应保留标题：got=%q want=%q", ch.Paragraphs, wantP)
	}
	if !reflect.DeepEqual(ch.ParaIdx, wantI) {
		t.Fatalf("纯标题页索引不符：got=%v want=%v", ch.ParaIdx, wantI)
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

func TestNarrationTitleKey(t *testing.T) {
	cases := []struct {
		title string
		part  bool
		want  string
	}{
		{"第一章 开端的终结", true, "开端的终结"},
		{"001 开端的终结（一）", true, "开端的终结"},
		{"001 开端的终结（一）", false, "开端的终结一"},
		{"第12章：重逢", true, "重逢"},
		{"序章", true, "序章"},
		{"序章 开端的余热", false, "开端的余热"},
		{"尾声 未来", true, "未来"},
		{"幕间 月下的密谈", false, "月下的密谈"},
		{"后记", true, "后记"},
	}
	for _, c := range cases {
		if got := narrationTitleKey(c.title, c.part); got != c.want {
			t.Errorf("narrationTitleKey(%q,%v) = %q, want %q", c.title, c.part, got, c.want)
		}
	}
}

func TestMatchNarrationChapterNormalizesSpecialPrefixes(t *testing.T) {
	audio := []narrationChapter{
		{id: "a106", title: "106 月下的密谈", index: 106},
		{id: "a107", title: "107 愚者的固执", index: 107},
		{id: "a148", title: "148 骑士们的想法", index: 148},
	}
	for _, tc := range []struct {
		title string
		want  string
	}{
		{"幕间 月下的密谈", "a106"},
		{"序章 愚者的固执", "a107"},
		{"尾声 骑士们的想法", "a148"},
	} {
		body := narrationChapter{id: "b-" + tc.want, title: tc.title, index: 1}
		got, ok := matchNarrationChapter(body, []narrationChapter{body}, audio)
		if !ok || got.id != tc.want {
			t.Fatalf("%q 应匹配 %s：got=%+v ok=%v", tc.title, tc.want, got, ok)
		}
	}
}

func TestMatchNarrationPartsAllowsSingleEpisode(t *testing.T) {
	body := []narrationChapter{
		{id: "volume", title: "01归来的故事", index: 0},
		{id: "chapter", title: "第一章 归来", index: 1},
	}
	audio := []narrationChapter{{id: "a1", title: "001 归来（一）", index: 1}}
	hits, ok := matchNarrationParts(body[1], body, audio)
	if !ok || len(hits) != 1 || hits[0].id != "a1" {
		t.Fatalf("单个分集音频应可命中：%+v ok=%v", hits, ok)
	}
}

func TestNarrationTitleRejectsSpecialCollisionAndVolumeSteal(t *testing.T) {
	audio := []narrationChapter{{id: "a1", title: "001 月下的密谈", index: 1}}
	bodyAll := []narrationChapter{
		{id: "prologue", title: "序章 月下的密谈", index: 0},
		{id: "epilogue", title: "尾声 月下的密谈", index: 1},
	}
	for _, body := range bodyAll {
		if got, ok := matchNarrationChapter(body, bodyAll, audio); ok {
			t.Fatalf("不同特殊前缀的同名章节不能抢占同一集：%+v", got)
		}
	}

	volumeAndChapter := []narrationChapter{
		{id: "volume", title: "01从零开始的异世界生活", index: 0},
		{id: "chapter", title: "第五章 从零开始的异世界生活", index: 1},
	}
	one := []narrationChapter{{id: "single", title: "001 从零开始的异世界生活", index: 1}}
	if got, ok := matchNarrationChapter(volumeAndChapter[0], volumeAndChapter, one); ok {
		t.Fatalf("卷名不能抢走同名单集音频：%+v", got)
	}
	got, ok := matchNarrationChapter(volumeAndChapter[1], volumeAndChapter, one)
	if !ok || got.id != "single" {
		t.Fatalf("同名正文章应正常命中：%+v ok=%v", got, ok)
	}
}

func TestMatchNarrationChapter(t *testing.T) {
	audio := []narrationChapter{
		{id: "a0", title: "000 精彩片花", index: 0},
		{id: "a1", title: "001 开端的终结（一）", index: 1},
		{id: "a2", title: "002 开端的终结（二）", index: 2},
		{id: "a3", title: "003 王都", index: 3},
	}
	body := narrationChapter{id: "b4", title: "第一章 开端的终结（一）", index: 4}
	got, ok := matchNarrationChapter(body, []narrationChapter{body}, audio)
	if !ok || got.id != "a1" {
		t.Fatalf("正文第一章应匹配有声第一段：%#v %v", got, ok)
	}
	// 正文没写（一）/（二）时，有声侧两段都叫「开端的终结」，候选不唯一，
	// 必须判为不支持而不是挑第一段。
	ambiguous := narrationChapter{id: "b4x", title: "第一章 开端的终结", index: 4}
	if _, ok := matchNarrationChapter(ambiguous, []narrationChapter{ambiguous}, audio); ok {
		t.Fatal("候选不唯一时不应建立映射")
	}
	got, ok = matchNarrationChapter(narrationChapter{id: "b5", title: "第二章 王都"}, []narrationChapter{body}, audio)
	if !ok || got.id != "a3" {
		t.Fatalf("正文第二章应匹配王都：%#v %v", got, ok)
	}
}

func TestMatchNarrationChapterRejectsDuplicateAudio(t *testing.T) {
	bodyAll := []narrationChapter{
		{id: "b1", title: "第1章 开端", index: 0},
		{id: "b2", title: "第2章 开端", index: 1},
	}
	audio := []narrationChapter{{id: "a1", title: "001 开端", index: 0}}
	if _, ok := matchNarrationChapter(bodyAll[0], bodyAll, audio); !ok {
		t.Fatal("第一章应正常映射")
	}
	if _, ok := matchNarrationChapter(bodyAll[1], bodyAll, audio); ok {
		t.Fatal("同一集主播音频不应被第二章重复占用")
	}
}

func TestMatchNarrationChapterNoFuzzyFallback(t *testing.T) {
	bodyAll := []narrationChapter{
		{id: "b1", title: "第1章 每天一万潜能点", index: 0},
		{id: "b2", title: "第2章 实验小队", index: 1},
		{id: "b3", title: "第3章 大专生你当特种兵来训？", index: 2},
	}
	audio := []narrationChapter{
		{id: "a1", title: "001 每天一万潜能点", index: 0},
		{id: "a2", title: "002 大专生你当特种兵来训", index: 1},
	}
	if _, ok := matchNarrationChapter(bodyAll[1], bodyAll, audio); ok {
		t.Fatal("标题没有对应关系的章节不应按位置比例兜底")
	}
	got, ok := matchNarrationChapter(bodyAll[2], bodyAll, audio)
	if !ok || got.id != "a2" {
		t.Fatalf("第三章应精确匹配第二集：%#v %v", got, ok)
	}
}
