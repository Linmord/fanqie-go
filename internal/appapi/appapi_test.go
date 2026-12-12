package appapi

import (
	"fmt"
	"reflect"
	"testing"
)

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
