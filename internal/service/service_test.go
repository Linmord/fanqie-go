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

func TestApplyComicDetail(t *testing.T) {
	entry := map[string]any{"id": "7012223492590406663", "comicCandidate": true}
	applyComicDetail(entry, map[string]any{"comic": true, "comicLayout": "all"})
	if entry["comic"] != true || entry["comicLayout"] != "all" {
		t.Fatalf("漫画详情回填不符：%#v", entry)
	}

	plain := map[string]any{"id": "7352804755527191614", "comicCandidate": true}
	applyComicDetail(plain, map[string]any{"comic": false})
	if plain["comic"] != nil || plain["comicLayout"] != nil {
		t.Fatalf("非漫画详情不应回填：%#v", plain)
	}
}

func TestEnrichComicCandidates(t *testing.T) {
	s := &Service{detailCache: make(map[string]detailEntry)}
	s.storeDetail("comic", map[string]any{
		"comic":       true,
		"comicLayout": "all",
	})
	s.storeDetail("plain", map[string]any{"comic": false})

	comic := map[string]any{"id": "comic", "comicCandidate": true}
	plain := map[string]any{"id": "plain", "comicCandidate": true}
	s.enrichComicCandidates([]any{comic, plain})

	if comic["comic"] != true || comic["comicLayout"] != "all" {
		t.Fatalf("漫画候选未回填详情：%#v", comic)
	}
	if _, ok := comic["comicCandidate"]; ok {
		t.Fatalf("漫画候选标记未删除：%#v", comic)
	}
	if plain["comic"] != nil || plain["comicLayout"] != nil {
		t.Fatalf("非漫画候选不应回填漫画字段：%#v", plain)
	}
	if _, ok := plain["comicCandidate"]; ok {
		t.Fatalf("非漫画候选标记未删除：%#v", plain)
	}
}
