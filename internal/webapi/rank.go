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
	// 7.5.1 真包完整榜单：genre 为 genre_tab（2 小说/3 出版/4 短剧/5 漫剧/6 听书/7 短篇）。
	genre   int
	v75     bool
	v75Home bool // 首页榜单卡片走 cell/change/v（无 v1），limit=16/show_type=511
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

	// ---- 7.5.1 真包完整榜单（cell_id=7098235271900037133；参数来自 2026-01 抓包）----
	{ID: "novel_recommend", Name: "小说推荐榜", Desc: "小说完整榜单 | 推荐榜", Group: "v75", cell: audioCellID, algo: 101, genre: 2, v75: true},
	{ID: "novel_finish", Name: "小说完本榜", Desc: "小说完整榜单 | 完本榜", Group: "v75", cell: audioCellID, algo: 100, genre: 2, v75: true},
	{ID: "novel_new", Name: "小说新书榜", Desc: "小说完整榜单 | 新书榜", Group: "v75", cell: audioCellID, algo: 108, genre: 2, v75: true},
	{ID: "novel_friend", Name: "书友榜", Desc: "小说完整榜单 | 书友榜", Group: "v75", cell: audioCellID, algo: 207, genre: 2, v75: true},
	{ID: "novel_update", Name: "追更榜", Desc: "小说完整榜单 | 追更榜", Group: "v75", cell: audioCellID, algo: 109, genre: 2, v75: true},
	{ID: "novel_dark_horse", Name: "小说黑马榜", Desc: "小说完整榜单 | 黑马榜", Group: "v75", cell: audioCellID, algo: 102, genre: 2, v75: true},
	{ID: "novel_peak", Name: "小说巅峰榜", Desc: "小说完整榜单 | 巅峰榜", Group: "v75", cell: audioCellID, algo: 200, genre: 2, v75: true},
	{ID: "novel_shortage", Name: "书荒榜", Desc: "小说完整榜单 | 书荒榜", Group: "v75", cell: audioCellID, algo: 208, genre: 2, v75: true},
	{ID: "novel_gift", Name: "礼物榜", Desc: "小说完整榜单 | 礼物榜", Group: "v75", cell: audioCellID, algo: 188, genre: 2, v75: true},
	{ID: "novel_read", Name: "阅读榜", Desc: "小说完整榜单 | 阅读榜", Group: "v75", cell: audioCellID, algo: 111, genre: 2, v75: true},
	{ID: "novel_author", Name: "作者榜", Desc: "小说完整榜单 | 作者榜", Group: "v75", cell: audioCellID, algo: 205, genre: 2, v75: true},
	{ID: "publish_rank", Name: "出版榜", Desc: "出版完整榜单", Group: "v75", cell: audioCellID, algo: 210, genre: 3, v75: true},
	{ID: "drama_recommend", Name: "短剧推荐榜", Desc: "短剧完整榜单 | 推荐榜", Group: "v75", cell: audioCellID, algo: 503, genre: 4, v75: true},
	{ID: "drama_hot", Name: "短剧热播榜", Desc: "短剧完整榜单 | 热播榜", Group: "v75", cell: audioCellID, algo: 504, genre: 4, v75: true},
	{ID: "drama_new", Name: "短剧新剧榜", Desc: "短剧完整榜单 | 新剧榜", Group: "v75", cell: audioCellID, algo: 506, genre: 4, v75: true},
	{ID: "drama_hot_search", Name: "短剧热搜榜", Desc: "短剧完整榜单 | 热搜榜", Group: "v75", cell: audioCellID, algo: 507, genre: 4, v75: true},
	{ID: "drama_must", Name: "短剧必看榜", Desc: "短剧完整榜单 | 必看榜", Group: "v75", cell: audioCellID, algo: 510, genre: 4, v75: true},
	{ID: "drama_collect", Name: "短剧收藏榜", Desc: "短剧完整榜单 | 收藏榜", Group: "v75", cell: audioCellID, algo: 511, genre: 4, v75: true},
	{ID: "drama_adapt", Name: "短剧改编榜", Desc: "短剧完整榜单 | 改编榜", Group: "v75", cell: audioCellID, algo: 509, genre: 4, v75: true},
	{ID: "manju_recommend", Name: "漫剧推荐榜", Desc: "漫剧完整榜单 | 推荐榜", Group: "v75", cell: audioCellID, algo: 550, genre: 5, v75: true},
	{ID: "manju_hot", Name: "漫剧热播榜", Desc: "漫剧完整榜单 | 热播榜", Group: "v75", cell: audioCellID, algo: 552, genre: 5, v75: true},
	{ID: "manju_new", Name: "漫剧新剧榜", Desc: "漫剧完整榜单 | 新剧榜", Group: "v75", cell: audioCellID, algo: 553, genre: 5, v75: true},
	{ID: "manju_hot_search", Name: "漫剧热搜榜", Desc: "漫剧完整榜单 | 热搜榜", Group: "v75", cell: audioCellID, algo: 554, genre: 5, v75: true},
	{ID: "manju_must", Name: "漫剧必看榜", Desc: "漫剧完整榜单 | 必看榜", Group: "v75", cell: audioCellID, algo: 555, genre: 5, v75: true},
	{ID: "manju_collect", Name: "漫剧收藏榜", Desc: "漫剧完整榜单 | 收藏榜", Group: "v75", cell: audioCellID, algo: 556, genre: 5, v75: true},
	{ID: "manju_adapt", Name: "漫剧改编榜", Desc: "漫剧完整榜单 | 改编榜", Group: "v75", cell: audioCellID, algo: 551, genre: 5, v75: true},
	{ID: "audio_full_rank", Name: "听书完整榜", Desc: "听书完整榜单", Group: "v75", cell: audioCellID, algo: 201, genre: 6, v75: true},
	{ID: "short_story_rank", Name: "短篇榜", Desc: "短篇完整榜单", Group: "v75", cell: audioCellID, algo: 601, genre: 7, v75: true},
	{ID: "home_finish", Name: "首页完本榜", Desc: "书城首页榜单 | 完本榜", Group: "v75", cell: audioCellID, algo: 100, v75: true, v75Home: true},
	{ID: "home_peak", Name: "首页巅峰榜", Desc: "书城首页榜单 | 巅峰榜", Group: "v75", cell: audioCellID, algo: 200, v75: true, v75Home: true},
	{ID: "home_new", Name: "首页新书榜", Desc: "书城首页榜单 | 新书榜", Group: "v75", cell: audioCellID, algo: 108, v75: true, v75Home: true},
	{ID: "home_manju", Name: "首页漫剧榜", Desc: "书城首页榜单 | 漫剧榜", Group: "v75", cell: audioCellID, algo: 550, genre: 5, v75: true, v75Home: true},
	{ID: "home_drama", Name: "首页短剧榜", Desc: "书城首页榜单 | 短剧榜", Group: "v75", cell: audioCellID, algo: 502, genre: 4, v75: true, v75Home: true},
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
		path := "/bookapi/bookmall/cell/change/v1/"
		params := rankCellParams(b)
		if b.v75Home {
			path = "/bookapi/bookmall/cell/change/v"
			params = v75HomeRankParams(b)
		} else if b.v75 {
			params = v75FullRankParams(b)
		}
		text, err := api.CellChange(path, params, cookie)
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
		addVideo := func(it any) {
			if n, ok := normalizeRankVideo(it, b); ok {
				id := fcutil.StrOf(n["id"])
				if id != "" && !seen[id] {
					seen[id] = true
					books = append(books, n)
				}
			}
		}
		addAuthor := func(it any) {
			if n, ok := normalizeRankAuthor(it); ok {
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
						if b.v75 && b.ID == "novel_author" {
							addAuthor(it)
						} else {
							addBook(it)
						}
					}
				case map[string]any:
					if b.v75 && b.ID == "novel_author" {
						addAuthor(bd)
					} else {
						addBook(bd)
					}
				}
				if vd := at(cellIt, "video_data"); vd != nil {
					switch arr := vd.(type) {
					case []any:
						for _, it := range arr {
							addVideo(it)
						}
					case map[string]any:
						addVideo(arr)
					}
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
		if b.v75 {
			// v75 完整榜单的 cell_name 统一是「排行榜」，用目录名更利于前端展示
			name = b.Name
			if alias := firstNonEmpty(fcutil.StrOf(at(first, "cell_alias")), fcutil.StrOf(at(view, "cell_alias"))); alias != "" {
				desc = alias
			}
		}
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

// v75FullRankParams 复刻 7.5.1 真包完整榜单页请求（cell/change/v1/）。
func v75FullRankParams(b RankBoard) [][2]string {
	limit := "12"
	mainAlgo, mainName := v75GenreMainAlgos(b.genre)
	return [][2]string{
		{"cell_id", audioCellID},
		{"algo_type", fmt.Sprint(b.algo)},
		{"genre_tab", fmt.Sprint(b.genre)},
		{"genre_tab_list", "2,3,4,5,6,7"},
		{"genre_tab_name_list", "小说,出版,短剧,漫剧,听书,短篇"},
		{"rank_sub_info_id", fmt.Sprint(b.genre)},
		{"rank_sub_info_type", "0"},
		{"rank_list_style_type", "1"},
		{"web_page_key", "common-rank-list-v1"},
		{"web_page_version_code", "1"},
		{"tab_type", "2"},
		{"limit", limit},
		{"offset", "0"},
		{"client_req_type", "4"},
		{"list_type", "daily"},
		{"gender", "2"},
		{"cell_gender", "2"},
		{"gender_list_type", "1"},
		{"list_gender", "1"},
		{"support_gender_list", "true"},
		{"book_type", "0"},
		{"change_type", "1"},
		{"main_algo_type", mainAlgo},
		{"main_algo_name", mainName},
	}
}

func v75GenreMainAlgos(genre int) (string, string) {
	switch genre {
	case 2:
		return "101,100,108,207,109,102,200,208,188,111,205", "推荐榜,完本榜,新书榜,书友榜,追更榜,黑马榜,巅峰榜,书荒榜,礼物榜,阅读榜,作者榜"
	case 3:
		return "210", "出版榜"
	case 4:
		return "503,504,506,507,510,511,509", "推荐榜,热播榜,新剧榜,热搜榜,必看榜,收藏榜,改编榜"
	case 5:
		return "550,552,553,554,555,556,551", "推荐榜,热播榜,新剧榜,热搜榜,必看榜,收藏榜,改编榜"
	case 6:
		return "201", "听书榜"
	case 7:
		return "601", "短篇榜"
	default:
		return "", ""
	}
}

// v75HomeRankParams 复刻 7.5.1 书城首页榜单卡片请求（cell/change/v，无 v1）。
func v75HomeRankParams(b RankBoard) [][2]string {
	return [][2]string{
		{"cell_id", audioCellID},
		{"cell_sub_id", "0"},
		{"algo_type", fmt.Sprint(b.algo)},
		{"rank_sub_info_id", "0"},
		{"web_page_version_code", "0"},
		{"tab_type", "2"},
		{"limit", "16"},
		{"offset", "0"},
		{"client_req_type", "4"},
		{"show_type", "511"},
		{"gender", "2"},
	}
}

// normalizeRankVideo 把短剧/漫剧榜的 video_data 转成前端 Book 形状。
func normalizeRankVideo(v any, b RankBoard) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil, false
	}
	if n, ok2 := normalizeDrama(v); ok2 {
		n["type"] = "drama"
		if pc := fcutil.Num(at(v, "play_cnt")); pc > 0 {
			n["playCount"] = fcutil.NumJSON(pc)
		}
		if n["description"] == "" {
			n["description"] = fcutil.StrOf(at(v, "video_desc"))
		}
		if b.genre == 5 {
			n["manju"] = true
			n["type"] = "manju"
		}
		return n, true
	}
	vid := firstNonEmpty(fcutil.StrOf(at(v, "vid")), fcutil.StrOf(at(v, "series_id")))
	title := firstNonEmpty(fcutil.StrOf(at(v, "title")), fcutil.StrOf(at(v, "series_title")))
	if vid == "" && title == "" {
		return nil, false
	}
	out := map[string]any{
		"id":            firstNonEmpty(fcutil.StrOf(at(v, "series_id")), vid),
		"title":         title,
		"author":        fcutil.StrOf(at(v, "copyright")),
		"cover":         fcutil.StrOf(at(v, "cover")),
		"description":   fcutil.StrOf(at(v, "video_desc")),
		"category":      fcutil.StrOf(at(v, "category")),
		"status":        "连载中",
		"latestChapter": "",
		"drama":         true,
		"seriesId":      fcutil.StrOf(at(v, "series_id")),
		"vid":           fcutil.StrOf(at(v, "vid")),
		"episodeCount":  int(fcutil.Num(at(v, "episode_cnt"))),
		"episodeMs":     fcutil.Num(at(v, "duration")),
		"score":         fcutil.StrOf(at(v, "score")),
	}
	if pc := fcutil.Num(at(v, "play_cnt")); pc > 0 {
		out["playCount"] = fcutil.NumJSON(pc)
		out["readCount"] = fcutil.NumJSON(pc)
	}
	out["type"] = "drama"
	if b.genre == 5 {
		out["manju"] = true
		out["type"] = "manju"
	}
	return out, true
}

// normalizeRankAuthor 把作者榜条目（book_data 无 book_id，带 original_author_infos）转成作者卡。
func normalizeRankAuthor(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil, false
	}
	var info map[string]any
	if arr, ok := at(v, "original_author_infos").([]any); ok && len(arr) > 0 {
		if first, ok := arr[0].(map[string]any); ok {
			info = first
		}
	}
	if info == nil {
		return nil, false
	}
	aid := firstNonEmpty(fcutil.StrOf(at(info, "AuthorIdStr")), fcutil.StrOf(at(info, "AuthorId")), fcutil.StrOf(at(info, "author_id_str")), fcutil.StrOf(at(info, "author_id")))
	name := firstNonEmpty(fcutil.StrOf(at(info, "AuthorName")), fcutil.StrOf(at(info, "author_name")))
	if aid == "" && name == "" {
		return nil, false
	}
	tags := ""
	if arr, ok := at(v, "recommend_tags").([]any); ok {
		parts := make([]string, 0, len(arr))
		for _, x := range arr {
			if s := strings.TrimSpace(fcutil.StrOf(x)); s != "" {
				parts = append(parts, s)
			}
		}
		tags = strings.Join(parts, ",")
	}
	out := map[string]any{
		"id":          aid,
		"type":        "author",
		"title":       firstNonEmpty(name, fcutil.StrOf(at(v, "book_name"))),
		"name":        firstNonEmpty(name, fcutil.StrOf(at(v, "book_name"))),
		"author":      firstNonEmpty(name, fcutil.StrOf(at(v, "book_name"))),
		"cover":       fcutil.StrOf(at(v, "avatar_url")),
		"avatar":      fcutil.StrOf(at(v, "avatar_url")),
		"bookTitle":   fcutil.StrOf(at(v, "book_name")),
		"description": fcutil.StrOf(at(v, "abstract")),
		"tags":        tags,
		"isAuthor":    true,
	}
	return out, true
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
		"type":          "book",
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
		out["type"] = "drama"
		out["seriesId"] = id
	} else if appapi.IsComicInfoStrict(m) {
		out["comic"] = true
		out["type"] = "comic"
		if layout := appapi.ComicLayout(m); layout != "" {
			out["comicLayout"] = layout
		}
	} else if strings.TrimSpace(fcutil.StrOf(at(v, "book_type"))) != "1" &&
		strings.TrimSpace(fcutil.StrOf(at(v, "genre"))) == "1" {
		out["comicCandidate"] = true
		out["type"] = "comic"
	}
	if strings.TrimSpace(fcutil.StrOf(at(v, "book_type"))) == "1" {
		out["type"] = "audio"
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
