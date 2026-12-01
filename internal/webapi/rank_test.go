package webapi

import "testing"

// 榜单目录是前端 tab 的唯一来源，id/名字/分组错了会直接让页面显示错的榜。
func TestRankBoardsCatalog(t *testing.T) {
	list, ok := GetRankBoards().([]any)
	if !ok {
		t.Fatalf("GetRankBoards 应返回切片")
	}
	if len(list) != len(rankBoards) {
		t.Fatalf("目录条目 %d，期望 %d", len(list), len(rankBoards))
	}
	seen := map[string]bool{}
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			t.Fatalf("条目不是 map: %#v", it)
		}
		id, _ := m["id"].(string)
		if id == "" || seen[id] {
			t.Fatalf("id 缺失或重复: %q", id)
		}
		seen[id] = true
		for _, k := range []string{"name", "desc", "group"} {
			if s, _ := m[k].(string); s == "" {
				t.Fatalf("榜单 %s 缺字段 %s", id, k)
			}
		}
	}
	for _, id := range []string{"recommend", "comic", "finish", "tomato", "dark_horse", "hot_search", "audio_hot", "top", "random"} {
		if !seen[id] {
			t.Fatalf("目录里缺 %s", id)
		}
	}
}

// cell 榜靠 cell/sub 定位，cell 写错就是空榜，所以这里把映射关系钉住。
func TestRankBoardCells(t *testing.T) {
	b, ok := findRankBoard("recommend")
	if !ok || b.cell != rankCellID || b.sub != 0 {
		t.Fatalf("推荐榜映射不对: %+v", b)
	}
	if b, ok := findRankBoard("hot_search"); !ok || b.sub != 4 {
		t.Fatalf("热搜榜 sub 应为 4: %+v", b)
	}
	if b, ok := findRankBoard("audio_hot"); !ok || b.cell != audioCellID {
		t.Fatalf("听书榜应走听书 cell: %+v", b)
	}
	// 走网页通道的两个榜不该有 cell
	for _, id := range []string{"top", "random"} {
		if b, ok := findRankBoard(id); !ok || b.cell != "" {
			t.Fatalf("%s 不该带 cell: %+v", id, b)
		}
	}
	// 漫画榜走书城 tab 流，不靠 cell 定位
	if b, ok := findRankBoard(comicBoardID); !ok || b.cell != "" || b.sub != 0 {
		t.Fatalf("漫画榜不该带 cell: %+v", b)
	}
	if _, ok := findRankBoard("nope"); ok {
		t.Fatalf("未知 id 不该命中")
	}
}

func TestGetRankBoardUnknown(t *testing.T) {
	if _, err := GetRankBoard(nil, "nope", 0, ""); err == nil {
		t.Fatalf("未知榜单应报错")
	}
	// cell 榜在没有 APP 客户端时要说清楚原因，而不是空榜
	if _, err := GetRankBoard(nil, "recommend", 0, ""); err == nil {
		t.Fatalf("缺 APP 客户端时 cell 榜应报错")
	}
}

// APP 榜单的 book_data 字段名与网页端不同，整形错了前端就显示空白。
func TestNormalizeRankBook(t *testing.T) {
	v := mustParse(t, `{
		"book_id": "7654510742967684120",
		"book_name": "名义：同伟他死了！你选的嘛瑞金",
		"author": "不二的神",
		"thumb_url": "https://example.com/c.jpg",
		"abstract": "简介",
		"category": "男频衍生",
		"word_number": "334",
		"creation_status": "1",
		"last_chapter_title": "书封页",
		"read_count": "9131000",
		"all_bookshelf_count": 1200
	}`)
	n, ok := normalizeRankBook(v)
	if !ok {
		t.Fatalf("应整形成功")
	}
	if got := n["id"]; got != "7654510742967684120" {
		t.Fatalf("id 保精度失败: %v", got)
	}
	if n["title"] != "名义：同伟他死了！你选的嘛瑞金" || n["author"] != "不二的神" {
		t.Fatalf("书名/作者不对: %v / %v", n["title"], n["author"])
	}
	if n["status"] != "连载中" {
		t.Fatalf("creation_status=1 应为连载中，得到 %v", n["status"])
	}
	if n["readCount"] == nil || n["shelfCount"] == nil {
		t.Fatalf("readCount/shelfCount 应保留: %v", n)
	}
	if got := n["wordCount"]; got == nil {
		t.Fatalf("wordCount 缺失")
	}

	// 缺 book_id 的直接丢弃，别让前端拿到没有 id 的卡片
	if _, ok := normalizeRankBook(mustParse(t, `{"book_name":"无 id"}`)); ok {
		t.Fatalf("缺 id 应丢弃")
	}
	if _, ok := normalizeRankBook(nil); ok {
		t.Fatalf("nil 应丢弃")
	}
}

func TestNormalizeRankBookFinished(t *testing.T) {
	v := mustParse(t, `{"book_id":"1","book_name":"完结书","creation_status":"0"}`)
	n, ok := normalizeRankBook(v)
	if !ok || n["status"] != "已完结" {
		t.Fatalf("creation_status=0 应为已完结: %+v", n)
	}
}
