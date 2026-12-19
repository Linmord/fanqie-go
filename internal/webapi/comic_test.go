package webapi

import "testing"

// comicTabPayload 漫画页的一页：tab_index 指向漫画那一页，书在 book_data 里。
const comicTabPayload = `{
	"code": 0,
	"message": "SUCCESS",
	"data": {
		"tab_index": 1,
		"tab_item": [
			{"tab_type": 2, "title": "推荐", "cell_data": []},
			{
				"tab_type": 9,
				"title": "漫画",
				"cell_data": [
					{
						"show_type": 187,
						"cell_name": "漫画",
						"cell_abstract": "每天更新的漫画推荐",
						"book_data": [
							{
								"book_id": "7012223489562119199",
								"book_name": "拒绝暴君专宠：凶猛王妃",
								"author": "南风未起",
								"thumb_url": "https://p3-reading-sign.fqnovelpic.com/cover.jpg",
								"abstract": "简介",
								"category": "宫斗",
								"creation_status": "0",
								"word_number": "389471",
								"read_count": "2109",
								"last_chapter_title": "第134章"
							}
						]
					}
				]
			}
		]
	}
}`

// 漫画页的书放在 book_data（不是 books），整形错了前端就是一屏空白卡片。
func TestParseComicTab(t *testing.T) {
	books, desc, err := parseComicTab(comicTabPayload, 1)
	if err != nil {
		t.Fatalf("应解析成功: %v", err)
	}
	if len(books) != 1 {
		t.Fatalf("应有 1 本书，得到 %d", len(books))
	}
	b, _ := books[0].(map[string]any)
	if b == nil {
		t.Fatalf("书不是 map: %#v", books[0])
	}
	if got := b["id"]; got != "7012223489562119199" {
		t.Fatalf("id 保精度失败: %v", got)
	}
	if b["title"] != "拒绝暴君专宠：凶猛王妃" || b["author"] != "南风未起" {
		t.Fatalf("书名/作者不对: %v / %v", b["title"], b["author"])
	}
	if b["cover"] == "" || b["category"] != "宫斗" {
		t.Fatalf("封面/分类缺失: %v / %v", b["cover"], b["category"])
	}
	// creation_status=0 是已完结，漫画 tab 里完结作品不少
	if b["status"] != "已完结" {
		t.Fatalf("完结状态不对: %v", b["status"])
	}
	if desc != "每天更新的漫画推荐" {
		t.Fatalf("说明取 cell_abstract，得到 %q", desc)
	}
	if b["comic"] != true {
		t.Fatalf("漫画 tab 的书应直接标 comic: %v", b["comic"])
	}
	if _, ok := b["comicCandidate"]; ok {
		t.Fatalf("漫画 tab 的书不该再带 comicCandidate，否则会逐本查详情")
	}
}

// 服务端会按 tab_type 选页并回传实际 tab_index，网关直接用这次响应解析，不再二次请求。
func TestParseComicTabServer(t *testing.T) {
	books, _, err := parseComicTabServer(comicTabPayload)
	if err != nil {
		t.Fatalf("按服务端 tab_index 解析应成功: %v", err)
	}
	if len(books) != 1 {
		t.Fatalf("应有 1 本书，得到 %d", len(books))
	}
}

// 服务端没开漫画页时会静默回退到别的页，必须当成失败，不能把推荐页的书当漫画发出去。
func TestParseComicTabFallback(t *testing.T) {
	raw := `{"code":0,"data":{"tab_index":0,"tab_item":[{"tab_type":2,"cell_data":[{"books":[{"book_id":"1","book_name":"推荐书"}]}]}]}}`
	if _, _, err := parseComicTab(raw, 1); err == nil {
		t.Fatalf("tab_index 回退应报错")
	}
}

// 下标对上了但那一页不是漫画（顺序变了），也要拦住。
func TestParseComicTabWrongPage(t *testing.T) {
	if _, _, err := parseComicTab(comicTabPayload, 0); err == nil {
		t.Fatalf("非漫画页应报错")
	}
}

// 空 cell 不算错：交给前端显示「暂时没有数据」，不要把整榜打成失败。
func TestParseComicTabEmpty(t *testing.T) {
	raw := `{"code":0,"data":{"tab_index":0,"tab_item":[{"tab_type":9,"cell_data":[{"show_type":187}]}]}}`
	books, _, err := parseComicTab(raw, 0)
	if err != nil {
		t.Fatalf("空 cell 不应报错: %v", err)
	}
	if len(books) != 0 {
		t.Fatalf("空 cell 应返回 0 本，得到 %d", len(books))
	}
}
