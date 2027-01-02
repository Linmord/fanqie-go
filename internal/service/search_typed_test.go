package service

import "testing"

func TestNormalizeSearchType(t *testing.T) {
	cases := map[string]string{
		"":            SearchTypeAll,
		"all":         SearchTypeAll,
		"ALL":         SearchTypeAll,
		"novel":       SearchTypeNovel,
		"book":        SearchTypeNovel,
		"books":       SearchTypeNovel,
		"小说":          SearchTypeNovel,
		"drama":       SearchTypeDrama,
		"short":       SearchTypeDrama,
		"short_play":  SearchTypeDrama,
		"短剧":          SearchTypeDrama,
		"comic":       SearchTypeComic,
		"manhua":      SearchTypeComic,
		"漫画":          SearchTypeComic,
		"audio":       SearchTypeAudio,
		"listen":      SearchTypeAudio,
		"audiobook":   SearchTypeAudio,
		"听书":          SearchTypeAudio,
		"unknown-xyz": SearchTypeAll,
	}
	for in, want := range cases {
		if got := NormalizeSearchType(in); got != want {
			t.Errorf("NormalizeSearchType(%q)=%q want %q", in, got, want)
		}
	}
}

func TestClassifySearchItem(t *testing.T) {
	if got := classifySearchItem(map[string]any{"bookType": "1"}); got != SearchTypeAudio {
		t.Errorf("bookType=1 => %q want audio", got)
	}
	if got := classifySearchItem(map[string]any{"audio": true}); got != SearchTypeAudio {
		t.Errorf("audio=true => %q want audio", got)
	}
	if got := classifySearchItem(map[string]any{"comic": true}); got != SearchTypeComic {
		t.Errorf("comic=true => %q want comic", got)
	}
	if got := classifySearchItem(map[string]any{"drama": true}); got != SearchTypeDrama {
		t.Errorf("drama=true => %q want drama", got)
	}
	if got := classifySearchItem(map[string]any{"title": "剑来"}); got != SearchTypeNovel {
		t.Errorf("default => %q want novel", got)
	}
}

func TestSearchQueryMatchesAndPaginate(t *testing.T) {
	if !searchQueryMatches("斗破", "斗破苍穹·药老传", "作者") {
		t.Fatal("应匹配标题子串")
	}
	if searchQueryMatches("不存在的词", "剑来", "作者") {
		t.Fatal("不应匹配")
	}
	items := []any{}
	for i := 0; i < 23; i++ {
		items = append(items, map[string]any{"id": i})
	}
	p0, more0 := paginateItems(items, 0, 10)
	if len(p0) != 10 || !more0 {
		t.Fatalf("page0 len=%d more=%v", len(p0), more0)
	}
	p2, more2 := paginateItems(items, 2, 10)
	if len(p2) != 3 || more2 {
		t.Fatalf("page2 len=%d more=%v", len(p2), more2)
	}
	empty, more3 := paginateItems(items, 9, 10)
	if len(empty) != 0 || more3 {
		t.Fatalf("out of range len=%d more=%v", len(empty), more3)
	}
}

func TestTypedFeedItemsMarksType(t *testing.T) {
	raw := map[string]any{"books": []any{map[string]any{"id": "1", "title": "A"}}}
	items := typedFeedItems(raw, SearchTypeDrama)
	if len(items) != 1 {
		t.Fatalf("len=%d", len(items))
	}
	m := items[0].(map[string]any)
	if m["type"] != SearchTypeDrama || m["drama"] != true {
		t.Fatalf("unexpected item: %v", m)
	}
}
