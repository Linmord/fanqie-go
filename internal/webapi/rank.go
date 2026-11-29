package webapi

// 书城榜单。App 的「排行榜」是一个 show_type=117 的 cell，一个 cell 下按 cell_sub_id
// 分成多个榜；每个榜固定 30 本，offset/limit/cell_gender 对服务端都无效（实测返回同一批），
// 所以榜内不翻页，只有「换一批」走 ranklist/random 才能换出别的书。
//
// 主榜全部来自同一个 cell（rankCellID），男频女频的「高分佳作 / 最新上架」各是独立 cell。
// cell_id 必须用 19 位全值：JSON 里当数字解析会丢精度，前端传回来的 id 一律按字符串拼。

import (
	"fmt"

	"fanqie-go/internal/fcutil"
)

const (
	rankCellID  = "6800923207869136909" // 排行榜：推荐/完本/番茄/黑马/热搜
	audioCellID = "6812858334333370375" // 听书榜：热播
)

// RankBoard 前端可见的一个榜单。cell/sub 是内部字段，不对外序列化。
type RankBoard struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Desc  string `json:"desc"`
	Group string `json:"group"` // main 主榜 / pick 男频女频精选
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
	{ID: "top", Name: "巅峰榜", Desc: "番茄综合得分排行", Group: "main"},
	{ID: "male_pick", Name: "男频高分", Desc: "男频口碑好书", Group: "pick", cell: "6862907148259557384"},
	{ID: "male_new", Name: "男频新上", Desc: "最新上架 · 热门飙升", Group: "pick", cell: "6862911337765273608"},
	{ID: "female_pick", Name: "女频高分", Desc: "女频口碑好书", Group: "pick", cell: "6862908054241804295"},
	{ID: "female_new", Name: "女频新上", Desc: "最新上架 · 热门飙升", Group: "pick", cell: "6862913558984785934"},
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

// GetRankBoard 取一个榜单的书。limit 只对「换一批」生效，cell 榜固定 30 本。
func GetRankBoard(id string, limit int64) (any, error) {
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
	return fetchRankCell(b)
}

// fetchRankCell 取 cell 榜：书在 cell_data[0].book_data，或（男频女频的精选 cell）直接在 cell_view.book_data。
func fetchRankCell(b RankBoard) (any, error) {
	path := fmt.Sprintf("/reading/bookapi/bookmall/cell/change/v:version/?aid=1967&iid=0&version_code=57700&update_version_code=57700&cell_gender=1&change_type=1&cell_id=%s&cell_sub_id=%d&offset=0&limit=30",
		b.cell, b.sub)
	text, _, err := webRequest(path)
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
			if n, ok := normalizeWebBook(it); ok {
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
		// 男频女频那几个 cell 没有 cell_alias，用我们自己的说明
		desc = b.Desc
	}
	return map[string]any{
		"id": b.ID, "name": name, "desc": desc,
		"books": books, "total": len(books), "hasMore": false,
	}, nil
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
		"id": "random", "name": "换一批", "desc": "随机交换一批热门书 | 每次不同",
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}
