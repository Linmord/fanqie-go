package service

import "testing"

// 历史页与书架页共用同一形状，itemBook 必须能稳定取出 book 子对象。
func TestItemBook(t *testing.T) {
	book := map[string]any{"id": "1", "title": "十日终焉"}
	if b, ok := itemBook(map[string]any{"book": book}); !ok || b["title"] != "十日终焉" {
		t.Fatalf("itemBook = %v %v", b, ok)
	}
	if _, ok := itemBook(map[string]any{"book": "不是对象"}); ok {
		t.Fatal("book 不是对象时应返回 false")
	}
	if _, ok := itemBook([]any{}); ok {
		t.Fatal("非对象应返回 false")
	}
}
