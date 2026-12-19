package webapi

// 书城榜单。
//
// 数据来源有三条，按榜单分通道，不能混用：
//   - App 签名通道（reading.snssdk.com + SM3/SPECK 签名）：主排行榜 cell，以及听书 tab 的排行榜 cell。
//     同一 cell_id 在这条通道上返回的是 App 内看到的那批个性化榜；换成网页通道（fanqienovel.com + Cookie）
//     会拿到完全不同的公共兜底榜，所以 cell 榜必须走这条。
//   - 网页通道（fanqienovel.com + Cookie）：巅峰榜（官网首页综合得分）。
//   - App 签名通道 + 随机：换一批（ranklist/random）。
//   - App 签名通道 + 书城 tab 流：漫画推荐（bookmall/tab，见 comic.go）、短剧推荐（tab_type=8，见 drama.go）。
//
// App 的「排行榜」是一个 show_type=117 的 cell，主榜按 cell_sub_id 分多个榜，听书榜按 algo_type 分多个榜；每榜固定 30 本，
// offset/limit/cell_gender 对服务端都无效，榜内不翻页。但同一个榜每次重新请求都会给新的一批书，
// 所以「换一批」在前端就是重拉当前榜。
//
// cell_id 必须按字符串传：19 位数值在 JSON 里当数字解析会丢精度。

import (
	"fmt"
	"strings"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	rankCellID   = "6800923207869136909" // 完整榜单页：推荐/完本/番茄/黑马/热搜
	audioCellID  = "7098235271900037133" // 完整榜单「听书」cell（App 7.3.9.32 实测）
	audioHotAlgo = 201                   // 听书榜（实时听书热度排行）；同 cell 的 105/132/133/134 是推荐/热播/高分/完本

	rankBoardSize    = "30" // cell 榜每榜固定 30 本，服务端不接受别的 limit
	rankCellAttempts = 3
	rankCellMinBooks = 10
)

// RankBoard 前端可见的一个榜单。cell/sub/algo/gender 是内部字段，不对外序列化。
type RankBoard struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Desc   string `json:"desc"`
	Group  string `json:"group"` // 目前只有 main；保留字段方便以后分组
	cell   string
	sub    int64
	algo   int64
	gender int64
}

var rankBoards = []RankBoard{
	{ID: "recommend", Name: "推荐榜", Desc: "根据实时阅读热度排行 | 实时更新", Group: "main", cell: rankCellID, sub: 0},
	{ID: comicBoardID, Name: "漫画", Desc: "书城漫画推荐 | 每次换一批", Group: "main"},
	{ID: dramaBoardID, Name: "短剧", Desc: "书城看剧推荐 | 每次换一批", Group: "main"},
	{ID: audioBoardID, Name: "听书", Desc: "书城听书推荐 | 根据你的阅读画像", Group: "main"},
	{ID: "finish", Name: "完本榜", Desc: "根据实时阅读人气排行 | 实时更新", Group: "main", cell: rankCellID, sub: 1},
	{ID: "tomato", Name: "番茄榜", Desc: "番茄小说官方权威榜单", Group: "main", cell: rankCellID, sub: 2},
	{ID: "dark_horse", Name: "黑马榜", Desc: "根据昨日新增阅读人数排行", Group: "main", cell: rankCellID, sub: 3},
	{ID: "hot_search", Name: "热搜榜", Desc: "根据昨日搜索次数排行", Group: "main", cell: rankCellID, sub: 4},
	{ID: "audio_hot", Name: "听书榜", Desc: "根据实时听书热度排行", Group: "main", cell: audioCellID, sub: 0, algo: audioHotAlgo, gender: 2},
	{ID: "top", Name: "巅峰榜", Desc: "番茄综合得分排行", Group: "main"},
	{ID: "random", Name: "换一批", Desc: "随机换一批热门书 | 每次不同", Group: "main"},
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

// GetRankBoard 取一个榜单的书。
// api 是 App 签名通道的客户端（cell 榜要用），传 nil 时 cell 榜报错，巅峰榜与换一批不受影响。
// cookie 是网页登录的 Cookie，带上后榜单按账号个性化。
// limit 只对 random 生效：cell 榜固定 30 本。
func GetRankBoard(api *appapi.AppApi, id string, limit int64, cookie string) (any, error) {
	b, ok := findRankBoard(id)
	if !ok {
		return nil, fmt.Errorf("未知榜单: %s", id)
	}
	switch b.ID {
	case "top":
		return fetchTopRank()
	case "random":
		return fetchRankRandom(api, limit, cookie)
	}
	if api == nil {
		return nil, fmt.Errorf("榜单 %s 需要 APP 通道，客户端未初始化", id)
	}
	if b.ID == comicBoardID {
		return fetchComicBoard(api, b, cookie)
	}
	if b.ID == dramaBoardID {
		return fetchDramaBoard(api, b, limit, cookie)
	}
	if b.ID == audioBoardID {
		return fetchAudioFeed(api, b, cookie)
	}
	return fetchRankCell(api, b, cookie)
}

// fetchRankCell 取 cell 榜：书在 data.cell_view.cell_data[0].book_data。
// cookie 传登录态时按账号个性化；未登录也能拿到公共档。
func fetchRankCell(api *appapi.AppApi, b RankBoard, cookie string) (any, error) {
	var best map[string]any
	bestCount := -1
	for attempt := 0; attempt < rankCellAttempts; attempt++ {
		text, err := api.CellChange("/bookapi/bookmall/cell/change/v1/", rankCellParams(b), cookie)
		if err != nil {
			if best != nil {
				return best, nil
			}
			return nil, err
		}
		v, err := decodeStrict([]byte(text))
		if err != nil {
			if best != nil {
				return best, nil
			}
			return nil, err
		}
		view := at(at(v, "data"), "cell_view")
		first := atIdx(at(view, "cell_data"), 0)

		// 老格式：书在 cell_data[0].book_data（一个数组）；新格式（完整榜单 v1）：
		// cell_data 是多个条目，每个条目各自带 book_data。两种都要收。
		books := make([]any, 0, 30)
		seen := map[string]bool{}
		addBook := func(it any) {
			if n, ok := normalizeRankBook(it); ok {
				id := fcutil.StrOf(n["id"])
				if id != "" && !seen[id] {
					seen[id] = true
					books = append(books, n)
				}
			}
		}
		if cells, ok := at(view, "cell_data").([]any); ok {
			for _, cellIt := range cells {
				switch bd := at(cellIt, "book_data").(type) {
				case []any:
					for _, it := range bd {
						addBook(it)
					}
				case map[string]any:
					addBook(bd)
				}
			}
		}
		if len(books) == 0 {
			if arr, ok := at(view, "book_data").([]any); ok {
				for _, it := range arr {
					addBook(it)
				}
			}
		}

		name := firstNonEmpty(fcutil.StrOf(at(first, "cell_name")), fcutil.StrOf(at(view, "cell_name")), b.Name)
		// 个别 cell 没有 cell_alias，退回我们自己的说明
		desc := firstNonEmpty(fcutil.StrOf(at(first, "cell_alias")), fcutil.StrOf(at(view, "cell_alias")), b.Desc)
		result := map[string]any{
			"id": b.ID, "name": name, "desc": desc,
			"books": books, "total": len(books), "hasMore": false,
		}
		if len(books) > bestCount {
			best = result
			bestCount = len(books)
		}
		if len(books) >= rankCellMinBooks {
			return result, nil
		}
	}
	if best != nil {
		return best, nil
	}
	return nil, fmt.Errorf("榜单 %s 返回空数据", b.ID)
}

func rankCellParams(b RankBoard) [][2]string {
	if b.ID == "audio_hot" {
		return audioHotRankParams()
	}
	gender := b.gender
	if gender == 0 {
		gender = 1
	}
	params := [][2]string{
		{"cell_id", b.cell},
		{"cell_sub_id", fmt.Sprint(b.sub)},
		{"cell_gender", fmt.Sprint(gender)},
		{"change_type", "1"},
		{"offset", "0"},
		{"limit", rankBoardSize},
		{"client_req_type", "0"},
	}
	if b.algo != 0 {
		params = append(params,
			[2]string{"algo_type", fmt.Sprint(b.algo)},
			[2]string{"category_id", "0"},
			[2]string{"list_type", "daily"},
			[2]string{"genre_type", "1"},
			[2]string{"tab_type", "5"},
			[2]string{"tts", "1"},
		)
	}
	return params
}

// audioHotRankParams 复刻 App「书城-推荐-完整榜单-听书」的实际请求参数（2026-12-18 抓包）。
// 关键差异：genre_tab=6、rank_sub_info_id=6、rank_list_style_type=1、main_algo_type/name、
// web_page_key=common-rank-list-v1，且不发送 cell_sub_id/category_id/genre_type/tts。
func audioHotRankParams() [][2]string {
	return [][2]string{
		{"cell_id", audioCellID},
		{"cell_gender", "2"},
		{"algo_type", fmt.Sprint(audioHotAlgo)},
		{"tab_type", "2"},
		{"list_type", "daily"},
		{"genre_tab", "6"},
		{"genre_tab_list", "2,3,4,5,6,7"},
		{"genre_tab_name_list", "小说,出版,短剧,漫剧,听书,短篇"},
		{"gender_list_type", "1"},
		{"gender", "2"},
		{"list_gender", "1"},
		{"client_req_type", "1"},
		{"rank_sub_info_id", "6"},
		{"rank_sub_info_type", "0"},
		{"rank_list_style_type", "1"},
		{"web_page_key", "common-rank-list-v1"},
		{"web_page_version_code", "1"},
		{"support_gender_list", "true"},
		{"book_type", "0"},
		{"change_type", "1"},
		{"offset", "0"},
		{"limit", "12"},
		{"main_algo_type", "101,100,108,207,109,102,200,208,188,111,205"},
		{"main_algo_name", "推荐榜,完本榜,新书榜,书友榜,追更榜,黑马榜,巅峰榜,书荒榜,礼物榜,阅读榜,作者榜"},
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// normalizeRankBook 把 App 榜单里的书整形为前端统一的 Book 形状。
// read_count 是「xx 人在读」的原始数，网页通道没有这个字段。
func normalizeRankBook(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	if !ok {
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
	// 有声版 → 原小说 id：前端点击听书书时可直接进正文，不用等一次 audioOrigin 请求
	if nid := strings.TrimSpace(fcutil.StrOf(at(v, "related_novel_bookid"))); nid != "" && nid != "0" && nid != id {
		out["novelId"] = nid
	}
	if sc := fcutil.Num(at(v, "all_bookshelf_count")); sc > 0 {
		out["shelfCount"] = fcutil.NumJSON(sc)
	}
	if rs := strings.TrimSpace(fcutil.StrOf(at(v, "rank_score"))); rs != "" {
		out["rankScore"] = rs
	}
	if rt := strings.TrimSpace(fcutil.StrOf(at(v, "read_cnt_text"))); rt != "" {
		out["readCntText"] = rt
	}
	if bookType := strings.TrimSpace(fcutil.StrOf(at(v, "book_type"))); bookType != "" {
		out["bookType"] = bookType
		if bookType == "1" {
			out["audio"] = true
		}
	}
	if genre := strings.TrimSpace(fcutil.StrOf(at(v, "genre"))); genre != "" {
		out["genre"] = genre
	}
	if appapi.IsDramaInfo(m) {
		out["drama"] = true
		out["seriesId"] = id
	} else if appapi.IsComicInfoStrict(m) {
		out["comic"] = true
		if layout := appapi.ComicLayout(m); layout != "" {
			out["comicLayout"] = layout
		}
	} else if strings.TrimSpace(fcutil.StrOf(at(v, "book_type"))) != "1" &&
		strings.TrimSpace(fcutil.StrOf(at(v, "genre"))) == "1" {
		out["comicCandidate"] = true
	}
	return out, true
}

// fetchTopRank 巅峰榜：官网首页的综合得分排行，30 本、不分页。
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

// fetchRankRandom 「换一批」：ranklist/random 一次给 15 本，按 limit 多拉几次去重凑够一屏。
// 走 App 签名通道；cookie 有效时同样按账号个性化，无效也不影响出书。
func fetchRankRandom(api *appapi.AppApi, limit int64, cookie string) (any, error) {
	if limit <= 0 {
		limit = 15
	}
	rounds := 1
	if limit > 15 {
		rounds = 3
	}
	if api == nil {
		return nil, fmt.Errorf("换一批需要 APP 通道，客户端未初始化")
	}

	books := make([]any, 0, limit)
	seen := map[string]bool{}
	for i := 0; i < rounds && len(books) < int(limit); i++ {
		text, err := api.CellChange("/bookapi/ranklist/random/v1/", [][2]string{
			{"rank_name", "popular"},
			{"limit", "15"},
		}, cookie)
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
			n, ok := normalizeRankBook(raw)
			if !ok {
				continue
			}
			id := fcutil.StrOf(n["id"])
			if seen[id] {
				continue
			}
			seen[id] = true
			books = append(books, n)
		}
	}
	if len(books) > int(limit) {
		books = books[:limit]
	}
	return map[string]any{
		"id": "random", "name": "换一批", "desc": "随机换一批热门书 | 每次不同",
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}
