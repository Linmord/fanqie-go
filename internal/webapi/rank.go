package webapi

// 书城榜单。
//
// 数据来源有两条通道，不能混用：
//   - App 签名通道（reading.snssdk.com + SM3/SPECK 签名）：推荐/完本/番茄/黑马/热搜/听书，
//     拿到的是与 App 内看到的同一批个性化榜。网页通道（fanqienovel.com + Cookie）返回的是
//     公共兜底榜，和 App 里的完全不同批次，所以 cell 榜必须走这条。
//   - 网页通道（fanqienovel.com + Cookie）：巅峰榜、换一批。
//
// App 的「排行榜」是一个 show_type=117 的 cell，一个 cell 下按 cell_sub_id 分成多个榜；
// 每个榜固定 30 本，offset/limit/cell_gender 对服务端都无效，所以榜内不翻页，
// 只有「换一批」走 ranklist/random 才能换出别的书。
//
// cell_id 必须用 19 位全值：JSON 里当数字解析会丢精度，前端传回来的 id 一律按字符串拼。

import (
	"fmt"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	rankCellID  = "6800923207869136909" // 完整榜单页：推荐/完本/番茄/黑马/热搜
	audioCellID = "6812858334333370375" // 听书榜：热播
)

// RankBoard 前端可见的一个榜单。cell/sub 是内部字段，不对外序列化。
type RankBoard struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Desc  string `json:"desc"`
	Group string `json:"group"` // main 主榜 / pick 其它榜
	cell  string
	sub   int64
}

var rankBoards = []RankBoard{
	{ID: "recommend", Name: "推荐榜", Desc: "根据实时阅读热度排行 | 实时更新", Group: "main", cell: rankCellID, sub: 0},
	{ID: "finish", Name: "完本榜", Desc: "根据实时阅读人气排行 | 实时更新", Group: "main", cell: rankCellID, sub: 1},
	{ID: "tomato", Name: "番茄榜", Desc: "番茄小说官方权威榜单", Group: "main", cell: rankCellID, sub: 2},
	{ID: "dark_horse", Name: "黑马榜", Desc: "根据昨日新增阅读人数排行", Group: "main", cell: rankCellID, sub: 3},
	{ID: "hot_search", Name: "热搜榜", Desc: "根据昨日搜索次数排行", Group: "main", cell: rankCellID, sub: 4},
	{ID: "audio_hot", Name: "听书榜", Desc: "根据实时听书热度排行 | 实时更新", Group: "main", cell: audioCellID, sub: 0},
	{ID: "top", Name: "巅峰榜", Desc: "番茄综合得分排行", Group: "pick"},
	{ID: "random", Name: "换一批", Desc: "随机换一批热门书 | 每次不同", Group: "pick"},
}

// GetRankBoards 榜单目录（不含书），前端据此渲染 tab。
func GetRankBoards() any {
	out := make([]any, 0, len(rankBoards))
	for _, b := range rankBoards {
		out = append(out, map[string]any{"id": b.ID, "name": b.Name, "desc": b.Desc, "group": b.Group})
	}
	return out
}

func findRankBoard(id string) (RankBoard, bool) {
	for _, b := range rankBoards {
		if b.ID == id {
			return b, true
		}
	}
	return RankBoard{}, false
}

// GetRankBoard 取一个榜单的书。api 是 App 签名通道的客户端（各 cell 榜要用），
// 传 nil 时只影响 cell 榜，巅峰榜与换一批走网页通道不受影响。
// cookie 是网页登录的 Cookie，带上后榜单按账号个性化。
func GetRankBoard(api *appapi.AppApi, id string, limit int64, cookie string) (any, error) {
	b, ok := findRankBoard(id)
	if !ok {
		return nil, fmt.Errorf("未知榜单: %s", id)
	}
	switch b.ID {
	case "top":
		return fetchTopRank()
	case "random":
		return fetchRankRandom(limit)
	}
	if api == nil {
		return nil, fmt.Errorf("榜单 %s 需要 APP 通道，客户端未初始化", id)
	}
	return fetchRankCell(api, b, cookie)
}

// fetchRankCell 取 cell 榜：书在 cell_data[0].book_data。
// cookie 传登录态时榜单按账号个性化；未登录也能拿到公共档。
func fetchRankCell(api *appapi.AppApi, b RankBoard, cookie string) (any, error) {
	text, err := api.CellChange("/bookapi/bookmall/cell/change/v1/", [][2]string{
		{"cell_id", b.cell},
		{"cell_sub_id", fmt.Sprint(b.sub)},
		{"cell_gender", "1"},
		{"change_type", "1"},
		{"offset", "0"},
		{"limit", "30"},
		{"client_req_type", "0"},
	}, cookie)
	if err != nil {
		return nil, err
	}
	v, err := decodeStrict([]byte(text))
	if err != nil {
		return nil, err
	}
	view := at(at(v, "data"), "cell_view")
	first := atIdx(at(view, "cell_data"), 0)
	raw := at(first, "book_data")
	if !fcutil.Truthy(raw) {
		raw = at(view, "book_data")
	}
	books := []any{}
	if arr, ok := raw.([]any); ok {
		for _, it := range arr {
			if n, ok := normalizeRankBook(it); ok {
				books = append(books, n)
			}
		}
	}
	name := fcutil.StrOf(at(first, "cell_name"))
	if name == "" {
		name = fcutil.StrOf(at(view, "cell_name"))
	}
	if name == "" {
		name = b.Name
	}
	desc := fcutil.StrOf(at(first, "cell_alias"))
	if desc == "" {
		// 个别 cell 没有 cell_alias，用我们自己的说明
		desc = b.Desc
	}
	return map[string]any{
		"id": b.ID, "name": name, "desc": desc,
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}

// normalizeRankBook 把 App 榜单里的书整形为前端统一的 Book 形状。
// read_count 是「xx 人在读」的原始数，网页端没有这个字段。
func normalizeRankBook(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	id := fcutil.StrOf(at(v, "book_id"))
	if id == "" {
		return nil, false
	}
	status := "连载中"
	if fcutil.StrOf(at(v, "creation_status")) == "0" {
		status = "已完结"
	}
	out := map[string]any{
		"id":            id,
		"title":         fcutil.StrOf(at(v, "book_name")),
		"author":        fcutil.StrOf(at(v, "author")),
		"cover":         fcutil.StrOf(at(v, "thumb_url")),
		"description":   fcutil.StrOf(at(v, "abstract")),
		"category":      fcutil.StrOf(at(v, "category")),
		"wordCount":     fcutil.Num(at(v, "word_number")),
		"status":        status,
		"latestChapter": fcutil.StrOf(at(v, "last_chapter_title")),
	}
	if rc := fcutil.Num(at(v, "read_count")); rc > 0 {
		out["readCount"] = fcutil.NumJSON(rc)
	}
	if sc := fcutil.Num(at(v, "all_bookshelf_count")); sc > 0 {
		out["shelfCount"] = fcutil.NumJSON(sc)
	}
	return out, true
}

// fetchTopRank 巅峰榜：官网首页的综合得分排行，30 本、不分页、文字是明文。
func fetchTopRank() (any, error) {
	text, _, err := webRequest("/api/author/misc/top_book_list/v1/?limit=200&offset=0")
	if err != nil {
		return nil, err
	}
	v, err := decodeStrict([]byte(text))
	if err != nil {
		return nil, err
	}
	books := []any{}
	if arr, ok := at(v, "book_list").([]any); ok {
		for _, raw := range arr {
			if n, ok := normalizeWebBook(raw); ok {
				books = append(books, n)
			}
		}
	}
	return map[string]any{
		"id": "top", "name": "巅峰榜", "desc": "番茄综合得分排行 | 实时更新",
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}

// fetchRankRandom 「换一批」：ranklist/random 每次给一批不同的书（限 15 本），
// 所以这里按 limit 多拉几次再去重，凑够一屏。
func fetchRankRandom(limit int64) (any, error) {
	if limit <= 0 {
		limit = 15
	}
	books := []any{}
	seen := map[string]bool{}
	rounds := 1
	if limit > 15 {
		rounds = 3
	}
	for i := 0; i < rounds && len(books) < int(limit); i++ {
		path := "/reading/bookapi/ranklist/random/v:version/?aid=1967&iid=0&version_code=57700&update_version_code=57700&rank_name=popular&limit=15"
		text, _, err := webRequest(path)
		if err != nil {
			if len(books) > 0 {
				break
			}
			return nil, err
		}
		v, err := decodeStrict([]byte(text))
		if err != nil {
			break
		}
		arr, _ := at(v, "data").([]any)
		if len(arr) == 0 {
			if inner := at(at(v, "data"), "data"); inner != nil {
				arr, _ = inner.([]any)
			}
		}
		if len(arr) == 0 {
			break
		}
		for _, raw := range arr {
			n, ok := normalizeWebBook(raw)
			if !ok {
				continue
			}
			if m, ok := n.(map[string]any); ok {
				id := fcutil.StrOf(m["id"])
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
			}
			books = append(books, n)
		}
	}
	return map[string]any{
		"id": "random", "name": "换一批", "desc": "随机换一批热门书 | 每次不同",
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}
