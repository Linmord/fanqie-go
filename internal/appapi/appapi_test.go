package appapi

import (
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
