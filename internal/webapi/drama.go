package webapi

// 书城「短剧」推荐（看剧 tab，tab_type=8）。
//
// 结构比漫画多一层：外层 cell（show_type=506）是分类 chips，内层是 6 个 show_type=339 的小卡，
// 每张小卡的 video_data[0] 才是一部短剧。这一页是无限流——offset>0 直接报 101116，
// 换一批只能动 unlimited_short_series_next_offset，而且每次固定回 6 条，
// 所以这里连拉几轮去重凑一屏，进程内记着用过多少轮，点「换一批」会接着往后走。
//
// 播放走 video_detail + video_model：主链是渐进式 mp4（mime_type=video_mp4），
// 实测只带 UA 就能 200 / Range 206，前端 <video src> 直接播，不用经网关中转。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"golang.org/x/sync/singleflight"
)

const (
	dramaBoardID = "drama"
	// The feed returns six cards per response. next_offset advances in page
	// units, so a short parallel run fills a home board without fake entries.
	dramaFeedBatchSize     = 8
	dramaFeedWaves         = 3
	dramaBoardDefaultLimit = 24
	dramaBoardMaxLimit     = 48
)

func dramaBoardLimit(limit int64) int {
	if limit <= 0 {
		return dramaBoardDefaultLimit
	}
	if limit < dramaBoardDefaultLimit {
		return dramaBoardDefaultLimit
	}
	if limit > dramaBoardMaxLimit {
		return dramaBoardMaxLimit
	}
	return int(limit)
}

// fetchDramaBoard pulls the first page, then follows the real cursor returned
// by the API. Results are de-duplicated before they reach the home board.
func fetchDramaBoard(api *appapi.AppApi, b RankBoard, limit int64, cookie string) (any, error) {
	target := dramaBoardLimit(limit)
	shows := make([]any, 0, target)
	seen := make(map[string]bool, target)
	appendPage := func(page []any) int {
		added := 0
		for _, it := range page {
			m, _ := it.(map[string]any)
			if m == nil {
				continue
			}
			id := fcutil.StrOf(m["id"])
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			shows = append(shows, m)
			added++
		}
		return added
	}

	// 第一次先拿游标并验证看剧页；tab_index=0 时服务端按 tab_type 选页并回传实际下标，
	// 不必再单独发一次定位请求。后面的页只补还差的那几页（多要 1 页垫去重）。
	raw, err := api.DramaFeed(0, 0, cookie)
	if err != nil {
		return nil, err
	}
	idx, page, _, cursor, err := parseDramaTabAuto(raw)
	if err != nil {
		return nil, err
	}
	appendPage(page)
	if len(shows) >= target || cursor <= 0 {
		return dramaBoardResult(b, shows), nil
	}
	type feedResult struct {
		shows []any
		err   error
	}
	pageSize := len(page)
	if pageSize <= 0 {
		pageSize = 6
	}
	var lastErr error
	pagesRequested := 0
	for wave := 0; wave < dramaFeedWaves && len(shows) < target; wave++ {
		need := (target - len(shows) + pageSize - 1) / pageSize
		batch := need + 1
		if batch < 1 {
			break
		}
		if batch > dramaFeedBatchSize {
			batch = dramaFeedBatchSize
		}
		results := make([]feedResult, batch)
		var wg sync.WaitGroup
		for i := 0; i < batch; i++ {
			at := i
			next := cursor + (pagesRequested+i)*pageSize
			wg.Add(1)
			go func() {
				defer wg.Done()
				raw, err := api.DramaFeed(idx, next, cookie)
				if err != nil {
					results[at] = feedResult{err: err}
					return
				}
				got, _, _, err := parseDramaTabPage(raw, idx)
				results[at] = feedResult{shows: got, err: err}
			}()
		}
		wg.Wait()
		for _, result := range results {
			if result.err != nil {
				lastErr = result.err
				continue
			}
			appendPage(result.shows)
			if len(shows) >= target {
				break
			}
		}
		pagesRequested += batch
	}
	if len(shows) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("短剧流这次没有下发内容，过一会儿再点换一批")
	}
	if len(shows) > target {
		shows = shows[:target]
	}
	return dramaBoardResult(b, shows), nil
}

// parseDramaTabAuto 按服务端回传的 tab_index 解析看剧页（tab_index=0 请求时服务端会选对页）。
func parseDramaTabAuto(raw string) (int, []any, string, int, error) {
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return 0, nil, "", 0, err
	}
	idx := int(fcutil.Num(at(at(v, "data"), "tab_index")))
	if idx < 0 {
		idx = 0
	}
	shows, desc, cursor, err := parseDramaTabPage(raw, idx)
	return idx, shows, desc, cursor, err
}

func dramaBoardResult(b RankBoard, shows []any) map[string]any {
	return map[string]any{
		"id": b.ID, "name": b.Name, "desc": b.Desc,
		"books": shows, "total": len(shows), "hasMore": true,
	}
}

// parseDramaTab 从 tab 流响应里取出第 idx 页（看剧页）的短剧。
// idx 必须与服务端本次选中的 tab_index 一致，否则说明服务端回退了。
func parseDramaTab(raw string, idx int) ([]any, string, error) {
	shows, desc, _, err := parseDramaTabPage(raw, idx)
	return shows, desc, err
}

// parseDramaTabPage also returns the cursor emitted by the infinite feed.
func parseDramaTabPage(raw string, idx int) ([]any, string, int, error) {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, "", 0, err
	}
	if code := fcutil.Num(at(payload, "code")); code != 0 {
		return nil, "", 0, fmt.Errorf("看剧 tab 接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
	}
	if sel := int(fcutil.Num(at(at(payload, "data"), "tab_index"))); sel != idx {
		return nil, "", 0, fmt.Errorf("服务端把 tab_index 回退成了 %d（要的是 %d）", sel, idx)
	}
	items, _ := at(at(payload, "data"), "tab_item").([]any)
	if idx < 0 || idx >= len(items) {
		return nil, "", 0, fmt.Errorf("下发列表里没有第 %d 页（共 %d 页）", idx, len(items))
	}
	item := items[idx]
	if t := int(fcutil.Num(at(item, "tab_type"))); t != appapi.BookstoreTabTypeDrama {
		return nil, "", 0, fmt.Errorf("第 %d 页是 tab_type=%d，不是看剧", idx, t)
	}

	cells, _ := at(item, "cell_data").([]any)
	shows := make([]any, 0, 8)
	desc := ""
	nextOffset := 0
	for _, c := range cells {
		if desc == "" {
			desc = fcutil.StrOf(at(c, "cell_abstract"))
		}
		if nextOffset <= 0 {
			nextOffset = int(fcutil.Num(at(c, "next_offset")))
		}
		// 外层 cell 的 cell_data 才是小卡；小卡里 video_data[0] 是一部短剧。
		// 个别 tab 直接把 video_data 挂在 cell 上，所以两条路都试。
		if subs, ok := at(c, "cell_data").([]any); ok && len(subs) > 0 {
			for _, s := range subs {
				shows = appendDramaShows(shows, s)
			}
			continue
		}
		shows = appendDramaShows(shows, c)
	}
	return shows, desc, nextOffset, nil
}

// appendDramaShows 从一张小卡里取短剧（video_data 数组，通常只有第一部）。
func appendDramaShows(dst []any, cell any) []any {
	arr, _ := at(cell, "video_data").([]any)
	for _, raw := range arr {
		if n, ok := normalizeDrama(raw); ok {
			dst = append(dst, n)
		}
	}
	return dst
}

// normalizeDrama 把短剧条目整形成前端 Book 形状（多带 drama / seriesId / vid / episodeCount）。
// author 放出品方，readCount 放播放量，卡片就能照榜单那套渲染。
func normalizeDrama(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	seriesID := firstNonEmpty(fcutil.StrOf(at(v, "series_id")), fcutil.StrOf(at(v, "seriesId")))
	if seriesID == "" {
		return nil, false
	}
	status := "连载中"
	if s := int(fcutil.Num(at(v, "series_status"))); s == 2 {
		status = "已完结"
	}
	out := map[string]any{
		"id":            seriesID,
		"title":         firstNonEmpty(fcutil.StrOf(at(v, "title")), fcutil.StrOf(at(v, "series_title"))),
		"author":        fcutil.StrOf(at(v, "copyright")),
		"cover":         fcutil.StrOf(at(v, "cover")),
		"description":   fcutil.StrOf(at(v, "video_desc")),
		"category":      fcutil.StrOf(at(v, "category")),
		"wordCount":     0,
		"status":        status,
		"latestChapter": "",
		"drama":         true,
		"seriesId":      seriesID,
		"vid":           fcutil.StrOf(at(v, "vid")),
		"episodeCount":  int(fcutil.Num(at(v, "episode_cnt"))),
		"episodeMs":     fcutil.Num(at(v, "duration")),
		"score":         fcutil.StrOf(at(v, "score")),
		"vertical":      fcutil.Truthy(at(v, "vertical")),
		"contentType":   int(fcutil.Num(at(v, "content_type"))),
		"videoCategory": fcutil.StrOf(at(v, "video_category_type")),
		"dramaType":     classifyDrama(int(fcutil.Num(at(v, "content_type"))), fcutil.StrOf(at(v, "video_category_type"))),
	}
	if pc := fcutil.Num(at(v, "play_cnt")); pc > 0 {
		out["readCount"] = fcutil.NumJSON(pc)
	}
	return out, true
}

// classifyDrama 对齐 App 的标签逻辑：content_type=1 是真人剧；1004 默认漫剧，
// 只有服务端明确下发 video_category_type=ai_video 时才是 AI 剧。
func classifyDrama(contentType int, videoCategory string) string {
	switch contentType {
	case 1:
		return "真人剧"
	case 1002:
		return "AI短剧"
	case 1004:
		if strings.EqualFold(strings.TrimSpace(videoCategory), "ai_video") {
			return "AI剧"
		}
		return "漫剧"
	case 1007:
		return "AI漫剧"
	default:
		return ""
	}
}

// classifyDramaFromInfo 用短剧详情统一按 App 口径归类，播放页与系列探活共用：
// 基础分类之后，ai_usage_type 非 0 视为 AI 剧；content_type=1 且 video_platform=0
// 是真人讲书，其中部分 genre_type=180 的书目实际是 AI 剧。
func classifyDramaFromInfo(api *appapi.AppApi, seriesID string, info any) string {
	contentType := int(fcutil.Num(at(info, "content_type")))
	videoPlatform := int(fcutil.Num(at(info, "video_platform")))
	videoCategory := fcutil.StrOf(at(info, "video_category_type"))
	dramaType := classifyDrama(contentType, videoCategory)
	if fcutil.Truthy(at(info, "ai_usage_type")) {
		dramaType = "AI剧"
	}
	if contentType == 1 && videoPlatform == 0 {
		dramaType = "真人讲书"
	}
	if dramaType == "真人讲书" && api != nil {
		if bookInfo, err := api.BookInfo(seriesID); err == nil &&
			strings.TrimSpace(fcutil.StrOf(at(bookInfo, "genre_type"))) == "180" {
			dramaType = "AI剧"
		}
	}
	return dramaType
}

func relatedAlbumIDOf(info any) string {
	album := strings.TrimSpace(fcutil.StrOf(at(info, "related_album_id")))
	if album == "0" {
		return ""
	}
	return album
}

// GetDramaPlay 取一部短剧的分集列表和某一集的播放地址。
// videoID 为空时从第一集开始（跳过要解锁的集）；传进来时按它定位第几集。
func GetDramaPlay(api *appapi.AppApi, seriesID, videoID, cookie string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("series_id 不能为空")
	}
	if api == nil {
		return nil, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	videoID = strings.TrimSpace(videoID)
	// 分集表、简介这些不会变：缓存起来，换集和回看同一部剧就不用再拉一次 520KB 的详情。
	detail, err := loadDramaDetail(api, seriesID, cookie)
	if err != nil {
		return nil, err
	}
	info, episodes := detail.info, detail.episodes

	pick := ""
	index := 0
	for _, it := range episodes {
		ep, _ := it.(map[string]any)
		if ep == nil {
			continue
		}
		vid, _ := ep["videoId"].(string)
		idx, _ := ep["index"].(int)
		locked, _ := ep["needUnlock"].(bool)
		if videoID == "" {
			if locked {
				continue
			}
			pick, index = vid, idx
			break
		}
		if vid == videoID {
			pick, index = vid, idx
			break
		}
	}
	if pick == "" {
		if len(episodes) == 0 {
			return nil, fmt.Errorf("这部剧没有下发分集")
		}
		return nil, fmt.Errorf("这部剧没有可直接播放的分集（可能整季都要解锁）")
	}
	play := dramaURL{}
	// 本地已经有转好的成品就不用再取一次播放地址：断网时换集也能直接播。
	if _, ok := CachedDramaVariantPath(filepath.Join(fcutil.DataDir(), "drama"), pick, ""); !ok {
		play, err = loadDramaModel(api, pick, "", cookie)
		if err != nil && isWebDramaUnavailable(err) {
			// 有些剧官网公开回退只认 v1_… 视频 id：用官网详情页的 vid_list 按集数顺序对齐后再试。
			if perr := PrimeDramaWebVids(seriesID, episodes); perr == nil {
				if again, aerr := loadDramaModel(api, pick, "", cookie); aerr == nil {
					play, err = again, nil
				}
			}
		}
		if err != nil && isWebDramaUnavailable(err) {
			// 这一集不在官网游客可播范围：最后再走一次 App 接口兜底，兼容其它内容类型。
			if appPlay, aerr := loadDramaAppModel(api, pick, "", cookie); aerr == nil {
				play, err = appPlay, nil
			}
		}
		if err != nil {
			if IsTransientDramaError(err) {
				return nil, fmt.Errorf("这一集暂时取不到片源（片方接口限流或网络超时，请稍后重试）: %w", err)
			}
			if isWebDramaUnavailable(err) {
				return nil, fmt.Errorf("这一集暂不可播：官网公开片源没有开放这一集，App 通道也无法取到片源: %w", err)
			}
			return nil, err
		}
	} else if meta := readDramaQualityMeta(pick); len(meta) > 0 {
		// 已缓存时用上次记下的清晰度列表，不必为了列表再联网；
		// 真实切档时 handleDramaStream 会按需重新取地址。
		play.resolutions = meta
		if idx := pickDramaResolution(meta); idx >= 0 {
			chosen := meta[idx]
			play.quality = chosen.label
			play.width = chosen.width
			play.height = chosen.height
			play.codec = chosen.codec
		}
	} else {
		// 老缓存没有侧车文件：联网补一次，失败也让本地文件继续播
		if fetched, ferr := loadDramaModel(api, pick, "", cookie); ferr == nil {
			play = fetched
		}
	}
	// 官网回退是单路明文源，本身不返回清晰度列表；只要之前 App 通道记过这份
	// 列表（下载、切档或旧播放过的集），就补回响应，别让前端误以为只能播单路。
	hydrateDramaResolutionMeta(&play, pick)
	// 源是 HEVC/H.264/VVC + CENC 加密，浏览器既解不了 DRM 也未必支持编码；
	// 统一走网关同源流，由网关解密（VVC 额外无损标准化容器）再交给 libmedia。
	streamURL := "/drama-stream/" + pick
	status := "连载中"
	if s := int(fcutil.Num(at(info, "series_status"))); s == 2 {
		status = "已完结"
	}
	out := map[string]any{
		"seriesId":     seriesID,
		"title":        fcutil.StrOf(at(info, "series_title")),
		"intro":        fcutil.StrOf(at(info, "series_intro")),
		"cover":        fcutil.StrOf(at(info, "series_cover")),
		"status":       status,
		"episodeCount": int(fcutil.Num(at(info, "episode_cnt"))),
		"playCount":    fcutil.NumJSON(fcutil.Num(at(info, "series_play_cnt"))),
		"followCount":  fcutil.NumJSON(fcutil.Num(at(info, "followed_cnt"))),
		"rightText":    fcutil.StrOf(at(info, "episode_right_text")),
		"episodes":     episodes,
		"index":        index,
		"videoId":      pick,
		"playUrl":      streamURL,
		"backupUrl":    "",
		"expireAt":     play.expireAt,
		"width":        play.width,
		"height":       play.height,
		"drm":          play.spadeA != "",
		"codec":        play.codec,
		"direct":       play.direct,
	}
	if detail.book != nil {
		out["book"] = detail.book
	}
	if id := fcutil.StrOf(at(info, "related_novel_book_id")); id != "" && id != "0" {
		out["relatedNovelBookId"] = id
	}
	if celebrities := normalizeDramaCelebrities(info); len(celebrities) > 0 {
		out["celebrities"] = celebrities
	}
	out["contentType"] = int(fcutil.Num(at(info, "content_type")))
	out["videoCategory"] = fcutil.StrOf(at(info, "video_category_type"))
	out["dramaType"] = classifyDramaFromInfo(api, seriesID, info)
	if album := relatedAlbumIDOf(info); album != "" {
		out["relatedAlbumId"] = album
	}
	defaultQuality := play.quality
	if best := bestDramaResolution(play.resolutions); best >= 0 {
		defaultQuality = play.resolutions[best].label
	}
	out["defaultResolution"] = defaultQuality
	out["playUrl"] = dramaStreamURL(pick, defaultQuality)
	out["resolutions"] = play.resolutionList(pick)
	return out, nil
}

func normalizeDramaCelebrities(info any) []any {
	raw, _ := at(info, "celebrities").([]any)
	out := make([]any, 0, len(raw))
	for _, item := range raw {
		name := firstNonEmpty(fcutil.StrOf(at(item, "nickname")), fcutil.StrOf(at(item, "name")))
		if name == "" {
			continue
		}
		role := firstNonEmpty(fcutil.StrOf(at(item, "role_name")), fcutil.StrOf(at(item, "roleName")))
		avatar := fcutil.StrOf(at(item, "avatar"))
		celeb := map[string]any{
			"name":   name,
			"role":   role,
			"avatar": avatar,
		}
		if id := fcutil.StrOf(at(item, "celebrity_id")); id != "" {
			celeb["id"] = id
		}
		out = append(out, celeb)
	}
	return out
}

const dramaRecommendationCellID = "7644549578355654718"

// GetDramaRecommendations 取短剧详情页的「猜你喜欢」推荐。
func GetDramaRecommendations(api *appapi.AppApi, seriesID, cookie string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("series_id 不能为空")
	}
	if api == nil {
		return nil, fmt.Errorf("短剧推荐需要 APP 通道，客户端未初始化")
	}
	params := [][2]string{
		{"cell_id", dramaRecommendationCellID},
		{"related_book_id", seriesID},
		{"limit", "10"},
		{"offset", "0"},
		{"screen_width_px", "1079"},
	}
	raw, err := api.CellChange("/bookapi/bookmall/cell/change/v1/", params, cookie)
	if err != nil {
		return nil, err
	}
	items, err := parseDramaRecommendations(raw, seriesID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"cellName": "猜你喜欢",
		"items":    items,
	}, nil
}

func parseDramaRecommendations(raw, currentSeriesID string) ([]any, error) {
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, err
	}
	if code := fcutil.Num(at(v, "code")); code != 0 {
		return nil, fmt.Errorf("短剧推荐接口返回 code=%d %s", int(code), fcutil.StrOf(at(v, "message")))
	}
	view := at(at(v, "data"), "cell_view")
	cells, _ := at(view, "cell_data").([]any)
	items := make([]any, 0, 8)
	seen := make(map[string]bool, 8)
	for _, cell := range cells {
		videos, _ := at(cell, "video_data").([]any)
		for _, video := range videos {
			item := normalizeDramaRecommendation(video)
			if item == nil {
				continue
			}
			sid := fcutil.StrOf(item["seriesId"])
			if sid == currentSeriesID || seen[sid] {
				continue
			}
			seen[sid] = true
			items = append(items, item)
		}
	}
	return items, nil
}

func normalizeDramaRecommendation(v any) map[string]any {
	seriesID := firstNonEmpty(fcutil.StrOf(at(v, "series_id")), fcutil.StrOf(at(v, "seriesId")))
	if seriesID == "" {
		return nil
	}
	title := firstNonEmpty(fcutil.StrOf(at(v, "title")), fcutil.StrOf(at(v, "series_title")))
	if title == "" {
		return nil
	}
	out := map[string]any{
		"seriesId":     seriesID,
		"title":        title,
		"cover":        fcutil.StrOf(at(v, "cover")),
		"episodeCount": int(fcutil.Num(at(v, "episode_cnt"))),
		"recText":      firstNonEmpty(fcutil.StrOf(at(v, "rec_text")), fcutil.StrOf(at(v, "recText"))),
		"score":        fcutil.Num(at(v, "score")),
		"playCount":    fcutil.NumJSON(fcutil.Num(at(v, "play_cnt"))),
		"vertical":     fcutil.Truthy(at(v, "vertical")),
		"contentType":  int(fcutil.Num(at(v, "content_type"))),
	}
	return out
}

// hydrateDramaResolutionMeta 把已落盘的清晰度列表补回单路直连模型；列表里的
// default 仍按 720p 回退档标记，defaultResolution 由调用方按最高档单独给出。
func hydrateDramaResolutionMeta(play *dramaURL, videoID string) {
	if play == nil || len(play.resolutions) > 0 {
		return
	}
	meta := readDramaQualityMeta(videoID)
	if len(meta) == 0 {
		return
	}
	play.resolutions = meta
	if idx := pickDramaResolution(meta); idx >= 0 {
		play.quality = meta[idx].label
	}
	if idx := bestDramaResolution(meta); idx >= 0 {
		chosen := meta[idx]
		play.width = chosen.width
		play.height = chosen.height
		play.codec = chosen.codec
	}
}

// GetDramaResolutions 返回一集当前可切换的清晰度列表。已有本地元数据时直接返回；
// 没有时走 App 多清晰度通道补一次并落盘，网页回退的单路源不能冒充多档。
func GetDramaResolutions(api *appapi.AppApi, videoID, cookie string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return nil, fmt.Errorf("video_id 不能为空")
	}
	meta := readDramaQualityMeta(videoID)
	if len(meta) == 0 {
		model, err := fetchDramaAppMultiURL(api, videoID, "", cookie)
		if err != nil {
			return nil, err
		}
		meta = model.resolutions
		if len(meta) == 0 {
			meta = readDramaQualityMeta(videoID)
		}
	}
	model := dramaURL{resolutions: meta}
	if idx := pickDramaResolution(meta); idx >= 0 {
		model.quality = meta[idx].label
	}
	bestLabel := model.quality
	if idx := bestDramaResolution(meta); idx >= 0 {
		bestLabel = meta[idx].label
	}
	return map[string]any{
		"resolutions":       model.resolutionList(videoID),
		"defaultResolution": bestLabel,
	}, nil
}

// DramaSeriesInfo 是给「这本书有没有改编短剧」用的轻量探活：
// 只读短剧详情（自带 TTL 缓存），不取播放地址、不预热、不触发解密任务。
// 正文里的「剧」入口先用它确认，避免没有改编剧的书点进去报 101121。
func DramaSeriesInfo(api *appapi.AppApi, seriesID, cookie string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("series_id 不能为空")
	}
	if api == nil {
		return nil, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	detail, err := loadDramaDetail(api, seriesID, cookie)
	if err != nil {
		return nil, err
	}
	return buildDramaSeriesInfo(api, seriesID, detail), nil
}

func buildDramaSeriesInfo(api *appapi.AppApi, seriesID string, detail dramaDetailEntry) map[string]any {
	info := detail.info
	count := int(fcutil.Num(at(info, "episode_cnt")))
	if count == 0 {
		count = len(detail.episodes)
	}
	contentType := int(fcutil.Num(at(info, "content_type")))
	videoPlatform := int(fcutil.Num(at(info, "video_platform")))
	videoCategory := fcutil.StrOf(at(info, "video_category_type"))
	dramaType := classifyDramaFromInfo(api, seriesID, info)
	out := map[string]any{
		"seriesId":      seriesID,
		"title":         fcutil.StrOf(at(info, "series_title")),
		"episodeCount":  count,
		"playable":      len(detail.episodes) > 0,
		"contentType":   contentType,
		"videoPlatform": videoPlatform,
		"videoCategory": videoCategory,
		"dramaType":     dramaType,
	}
	if id := fcutil.StrOf(at(info, "related_novel_book_id")); id != "" && id != "0" {
		out["relatedNovelBookId"] = id
	}
	if album := relatedAlbumIDOf(info); album != "" {
		out["relatedAlbumId"] = album
	}
	return out
}

// DramaSeriesInfoBatch 一次探活多部改编剧：已有缓存直接命中，未缓存的并发拉详情。
// 失败的条目不出现在结果里，调用方可按缺失键回退到单条探活。
func DramaSeriesInfoBatch(api *appapi.AppApi, seriesIDs []string, cookie string) (map[string]any, error) {
	if api == nil {
		return nil, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	ids := make([]string, 0, len(seriesIDs))
	seen := make(map[string]bool, len(seriesIDs))
	for _, raw := range seriesIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	out := make(map[string]any, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	now := time.Now()
	missing := make([]string, 0, len(ids))
	details := make(map[string]dramaDetailEntry, len(ids))
	for _, id := range ids {
		if entry, ok := cachedDramaDetail(id, now); ok {
			details[id] = entry
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) > 0 {
		results := api.VideoSeriesV2Batch(missing, cookie, 6)
		for _, id := range missing {
			result, ok := results[id]
			if !ok || result.Err != nil || strings.TrimSpace(result.Raw) == "" {
				continue
			}
			entry, err := parseDramaDetail(id, result.Raw)
			if err != nil {
				continue
			}
			storeDramaDetail(id, entry)
			details[id] = entry
		}
	}
	for id, entry := range details {
		out[id] = buildDramaSeriesInfo(api, id, entry)
	}
	return out, nil
}

// buildDramaEpisodes 拼分集：分集本体在 video_data.video_list，解锁标记在 dir_data.item_list。
func buildDramaEpisodes(info, dir any) []any {
	locked := make(map[string]bool)
	if arr, ok := at(dir, "item_list").([]any); ok {
		for _, it := range arr {
			vid := fcutil.StrOf(at(it, "video_id"))
			if vid == "" {
				continue
			}
			locked[vid] = fcutil.Truthy(at(it, "need_unlock"))
		}
	}
	list, _ := at(info, "video_list").([]any)
	out := make([]any, 0, len(list))
	for i, it := range list {
		vid := firstNonEmpty(fcutil.StrOf(at(it, "vid")), fcutil.StrOf(at(it, "video_id")))
		if vid == "" {
			continue
		}
		idx := int(fcutil.Num(at(it, "vid_index")))
		if idx <= 0 {
			idx = i + 1
		}
		out = append(out, map[string]any{
			"index":       idx,
			"videoId":     vid,
			"title":       fcutil.StrOf(at(it, "title")),
			"duration":    fcutil.Num(at(it, "duration")), // 秒
			"needUnlock":  locked[vid] || fcutil.Truthy(at(it, "need_unlock")),
			"cover":       fcutil.StrOf(at(it, "cover")),
			"diggedCount": fcutil.NumJSON(fcutil.Num(at(it, "digged_count"))),
			"liked":       fcutil.Truthy(at(it, "user_digg")),
		})
	}
	return out
}

type dramaResolution struct {
	label   string
	width   int
	height  int
	bitrate int64
	codec   string
	url     string
	backup  string
	spadeA  string
	kid     string
	size    int64
}

type dramaURL struct {
	url      string
	backup   string
	expireAt int64
	width    int
	height   int
	// spadeA 是 CENC 密钥材料，kid 是密钥 id；codec 是服务端给的编码（现只给 bytevc1）
	spadeA string
	kid    string
	codec  string
	size   int64
	// duration 是源片时长（秒）。
	duration float64
	// quality 是默认选的清晰度；resolutions 只用于前端展示，不暴露多路直链。
	quality     string
	resolutions []dramaResolution
	// direct 表示片源是可直接播放的明文 H.264 MP4（官网回退通道），
	// /drama-stream 用 Range 透明代理，无需下载解密转码。
	direct bool
}

func (u dramaURL) resolutionList(videoID string) []any {
	out := make([]any, 0, len(u.resolutions))
	for _, r := range u.resolutions {
		out = append(out, map[string]any{
			"label":   r.label,
			"width":   r.width,
			"height":  r.height,
			"bitrate": r.bitrate,
			"codec":   r.codec,
			"default": r.label == u.quality,
			"url":     dramaStreamURL(videoID, r.label),
		})
	}
	return out
}

// dramaStreamURL 指向网关的指定清晰度。q 为空时仍走原来的默认档。
func dramaStreamURL(videoID, quality string) string {
	if strings.TrimSpace(quality) == "" {
		return "/drama-stream/" + videoID
	}
	return "/drama-stream/" + videoID + "?q=" + url.QueryEscape(quality)
}

// dramaPlayAPI 抽象 App 播放接口，方便单测注入假的 v5 / 旧接口错误。
// *appapi.AppApi 在运行时满足这个接口。
type dramaPlayAPI interface {
	VideoPlay(videoID, cookie string) (string, error)
	VideoPlayOnce(videoID, cookie string) (string, error)
	VideoPlayV5(videoID string) (string, error)
}

// fetchDramaURL 取一集的播放地址：先走官网网页播放器的公开回退通道（明文 H.264 + Range，
// 可直接透明代理秒开）。官网明确不放开这一集时把 typed 错误交给调用方——GetDramaPlay 会
// 先用官网详情页的 vid_list 建映射再重试；官网失败后始终再走 App 兜底，
// 两边都失败时保留两份原因，不再让官网 403 把 App 的限流/超时错误盖掉。
func fetchDramaURL(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
	return fetchDramaURLContext(context.Background(), api, videoID, quality, cookie)
}

func fetchDramaURLContext(ctx context.Context, api dramaPlayAPI, videoID, quality, cookie string) (dramaURL, error) {
	explicitQuality := strings.TrimSpace(quality) != ""
	// 明确选了档位时先走 App 多清晰度通道：官网回退只有单路明文源，
	// 拿它冒充 480p/720p/1080p 会让菜单和实际画质对不上。
	if explicitQuality {
		u, err := fetchDramaAppMultiURLContext(ctx, api, videoID, quality, cookie)
		if err != nil {
			return dramaURL{}, err
		}
		return u, nil
	}
	// ① 官网公开回退（明文 H.264，秒开；游客只开放前几集）
	web, webErr := fetchDramaWebDirectContext(ctx, videoID)
	if webErr == nil {
		return web, nil
	}
	log.Printf("短剧 %s 官网公开回退失败: %v，改走 App 多清晰度通道", videoID, webErr)
	// ② App 多清晰度通道：官网被限流/游客未开放时仍可能成功。
	app, appErr := fetchDramaAppMultiURLContext(ctx, api, videoID, quality, cookie)
	if appErr == nil {
		return app, nil
	}
	return dramaURL{}, mergeDramaErrors("官网公开通道与 App 通道均取址失败", webErr, appErr)
}

// fetchDramaWebDirectContext 只取官网单路明文回退；先试已映射的 v1_ 视频 id，再试原 id。
func fetchDramaWebDirectContext(ctx context.Context, videoID string) (dramaURL, error) {
	if mapped := lookupWebVid(videoID); mapped != "" {
		web, err := fetchDramaWebURLContext(ctx, mapped)
		if err == nil {
			return web, nil
		}
		web, err2 := fetchDramaWebURLContext(ctx, videoID)
		if err2 == nil {
			return web, nil
		}
		return dramaURL{}, mergeDramaErrors("官网公开取址失败（映射 id 与原 id 均失败）", err, err2)
	}
	return fetchDramaWebURLContext(ctx, videoID)
}

// callDramaAPIWithGate 在全局取址闸门内调用 App 接口，并把普通错误归类。
func callDramaAPIWithGate(ctx context.Context, subject string, fn func() (string, error)) (string, error) {
	release, err := dramaFetchGate.acquire(ctx)
	if err != nil {
		return "", classifyDramaTransportError(subject, err)
	}
	defer release()
	raw, err := fn()
	if err != nil {
		msg := err.Error()
		if errors.Is(err, context.Canceled) {
			return "", permanentDramaError(msg, err)
		}
		if IsTransientDramaError(err) {
			return "", transientDramaError(msg, err)
		}
		return "", permanentDramaError(msg, err)
	}
	return raw, nil
}

// fetchDramaAppMultiURL 优先走番茄 App v5 签名 video_tab GET 门（任意集可用，
// CENC/HEVC 走本地解密转码），失败再用旧 App 接口兜底。
func fetchDramaAppMultiURL(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
	return fetchDramaAppMultiURLContext(context.Background(), api, videoID, quality, cookie)
}

func fetchDramaAppMultiURLContext(ctx context.Context, api dramaPlayAPI, videoID, quality, cookie string) (dramaURL, error) {
	raw, verr := callDramaAPIWithGate(ctx, "App v5 取流", func() (string, error) {
		return api.VideoPlayV5(videoID)
	})
	var v5Err error
	if verr == nil {
		if u, perr := parseDramaPlayResponse(raw, videoID, quality); perr == nil {
			return u, nil
		} else {
			v5Err = fmt.Errorf("v5 取流响应解析失败: %w", perr)
			log.Printf("短剧 %s %v", videoID, v5Err)
		}
	} else {
		v5Err = fmt.Errorf("v5 取流失败: %w", verr)
		log.Printf("短剧 %s %v", videoID, v5Err)
	}
	if ctx.Err() != nil {
		return dramaURL{}, v5Err
	}
	u, aerr := fetchDramaAppURLContext(ctx, api, videoID, quality, cookie, false)
	if aerr == nil {
		return u, nil
	}
	return dramaURL{}, mergeDramaErrors("App 通道取址失败（v5 与旧接口均失败）", v5Err, aerr)
}

// fetchDramaAppURL 走 App 的旧播放信息接口。
func fetchDramaAppURL(api *appapi.AppApi, videoID, quality, cookie string, once bool) (dramaURL, error) {
	return fetchDramaAppURLContext(context.Background(), api, videoID, quality, cookie, once)
}

func fetchDramaAppURLContext(ctx context.Context, api dramaPlayAPI, videoID, quality, cookie string, once bool) (dramaURL, error) {
	var raw string
	var err error
	if once {
		raw, err = callDramaAPIWithGate(ctx, "App 旧接口取流", func() (string, error) {
			return api.VideoPlayOnce(videoID, cookie)
		})
	} else {
		raw, err = callDramaAPIWithGate(ctx, "App 旧接口取流", func() (string, error) {
			return api.VideoPlay(videoID, cookie)
		})
	}
	if err != nil {
		return dramaURL{}, err
	}
	return parseDramaPlayResponse(raw, videoID, quality)
}

// parseDramaPlayResponse 解析播放信息响应：旧接口是 data.video_model（JSON 字符串），
// v5 video_tab 门是 data.video_model_data.<videoID>.video_model。两者内部结构相同。
func parseDramaPlayResponse(raw, videoID, quality string) (dramaURL, error) {
	var out dramaURL
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return out, transientDramaError(fmt.Sprintf("播放地址响应解析失败: %v", err), err)
	}
	if code := fcutil.Num(at(v, "code")); code != 0 {
		msg := fmt.Sprintf("播放信息接口返回 code=%d %s", int(code), fcutil.StrOf(at(v, "message")))
		return out, classifyDramaMessageError(msg, nil)
	}
	data := at(v, "data")
	model := at(data, "video_model")
	if model == nil || !fcutil.Truthy(model) {
		if vm := at(at(at(data, "video_model_data"), videoID), "video_model"); fcutil.Truthy(vm) {
			model = vm
		}
	}
	if model == nil {
		return out, permanentDramaError("这一集没有播放地址", nil)
	}
	if s, ok := model.(string); ok {
		if strings.TrimSpace(s) == "" {
			return out, permanentDramaError("这一集没有播放地址", nil)
		}
		inner, err := decodeStrict([]byte(s))
		if err != nil {
			return out, transientDramaError(fmt.Sprintf("播放地址解析失败: %v", err), err)
		}
		model = inner
	}
	list, _ := at(model, "video_list").([]any)
	for _, rawItem := range list {
		meta := at(rawItem, "video_meta")
		height := int(fcutil.Num(at(meta, "vheight")))
		label := strings.TrimSpace(fcutil.StrOf(at(meta, "definition")))
		if label == "" && height > 0 {
			label = fmt.Sprintf("%dp", height)
		}
		url := fcutil.StrOf(at(rawItem, "main_url"))
		if url == "" {
			continue
		}
		enc := at(rawItem, "encrypt_info")
		spadeA, kid := "", ""
		if fcutil.Truthy(at(enc, "encrypt")) {
			spadeA = fcutil.StrOf(at(enc, "spade_a"))
			kid = fcutil.StrOf(at(enc, "kid"))
		}
		out.resolutions = append(out.resolutions, dramaResolution{
			label:   label,
			width:   int(fcutil.Num(at(meta, "vwidth"))),
			height:  height,
			bitrate: int64(fcutil.Num(at(meta, "bitrate"))),
			codec:   fcutil.StrOf(at(meta, "codec_type")),
			url:     url,
			backup:  fcutil.StrOf(at(rawItem, "backup_url")),
			spadeA:  spadeA,
			kid:     kid,
			size:    int64(fcutil.Num(at(meta, "size"))),
		})
	}
	if len(out.resolutions) == 0 {
		return out, permanentDramaError("这一集没给主链（可能要解锁）", nil)
	}
	writeDramaQualityMeta(videoID, out.resolutions)
	pick := selectDramaResolution(out.resolutions, quality)
	if pick < 0 {
		return out, permanentDramaError(fmt.Sprintf("这一集不提供 %s 清晰度", strings.TrimSpace(quality)), nil)
	}
	chosen := out.resolutions[pick]
	out.url = chosen.url
	out.width = chosen.width
	out.height = chosen.height
	out.codec = chosen.codec
	out.quality = chosen.label
	out.backup = chosen.backup
	out.spadeA = chosen.spadeA
	out.kid = chosen.kid
	out.size = chosen.size
	out.expireAt = int64(fcutil.Num(at(model, "url_expire")))
	out.duration = fcutil.Num(at(model, "video_duration"))
	if out.width <= 0 {
		out.width = int(fcutil.Num(at(data, "video_width")))
	}
	if out.height <= 0 {
		out.height = int(fcutil.Num(at(data, "video_height")))
	}
	return out, nil
}

// selectDramaResolution 优先用调用方指定的档位；明确指定的档位不存在时返回 -1，
// 不再偷偷降级成 720p 冒充用户选中的画质。空档位才走默认 720p 策略。
func selectDramaResolution(list []dramaResolution, quality string) int {
	want := strings.ToLower(strings.TrimSpace(quality))
	if want != "" {
		for i, r := range list {
			if strings.ToLower(strings.TrimSpace(r.label)) == want {
				return i
			}
		}
		return -1
	}
	return pickDramaResolution(list)
}

func isDramaBrowserPlayableCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "", "h264", "avc1", "avc3", "hevc", "h265", "hvc1", "hev1", "bytevc1":
		return true
	}
	return false
}

func isDramaVVCCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "bytevc2", "bvc2", "h266", "vvc", "vvc1", "vvi1", "vvc2", "vvc3":
		return true
	}
	return false
}

// isDramaPlayableSourceCodec 判断某一档能否由网关生成可播放成品：
// HEVC/H.264 纯 Go 解密直出，VVC 解密并标准化成 vvc1 后交给前端 WASM。
func isDramaPlayableSourceCodec(codec string) bool {
	return isDramaBrowserPlayableCodec(codec) || isDramaVVCCodec(codec)
}

// dramaCodecFamily 把各种别名归一到三种编码族，供缓存变体键区分同档位不同编码。
func dramaCodecFamily(codec string) string {
	c := strings.ToLower(strings.TrimSpace(codec))
	switch {
	case c == "h264" || c == "avc1" || c == "avc3":
		return "h264"
	case c == "hevc" || c == "h265" || c == "hvc1" || c == "hev1" || c == "bytevc1":
		return "hevc"
	case isDramaVVCCodec(c):
		return "vvc"
	}
	return ""
}

// dramaCodecRank 越小越优先：H.264 永远优先；原生支持 HEVC 时 HEVC 次之，
// 否则 HEVC 与 VVC 同档（都需要前端软解/转码，再按码率与高度挑负担小的）。
func dramaCodecRank(codec string, hevcNative bool) int {
	c := strings.ToLower(strings.TrimSpace(codec))
	switch {
	case c == "h264" || c == "avc1" || c == "avc3":
		return 0
	case c == "hevc" || c == "h265" || c == "hvc1" || c == "hev1" || c == "bytevc1":
		if hevcNative {
			return 1
		}
		return 2
	case isDramaVVCCodec(c):
		return 2
	default:
		// 空 codec 历史上当成可播放源；排在明确编码之后兜底。
		return 3
	}
}

func dramaBitrateOrder(bitrate int64) int64 {
	if bitrate <= 0 {
		return int64(^uint64(0) >> 1)
	}
	return bitrate
}

func dramaQualityHeight(label string, height int) int {
	if height > 0 {
		return height
	}
	lower := strings.ToLower(strings.TrimSpace(label))
	if strings.Contains(lower, "4k") {
		return 2160
	}
	n, has := 0, false
	for _, r := range lower {
		if r >= '0' && r <= '9' {
			has = true
			n = n*10 + int(r-'0')
			continue
		}
		if has {
			break
		}
	}
	if has {
		return n
	}
	return 0
}

// pickPlayableDramaResolution 为播放/下载选一条能出成品的档位（默认视为客户端原生支持 HEVC，
// 保持旧的自动选档行为）。
func pickPlayableDramaResolution(list []dramaResolution, quality string) int {
	return pickPlayableDramaResolutionPref(list, quality, true)
}

// pickPlayableDramaResolutionPref 按编码优先级挑档：
//   - 同一目标 label 内：H.264 > HEVC（hevcNative）/ VVC；helvNative=false 时 HEVC 与 VVC 同档，
//     再优先低码率、合适高度，避免挑高码率源。
//   - 目标 label 没有可播放编码时，按高度距离找最接近的可播放档；
//   - 自动档（quality 为空）仍取最高可播放档，同高度时按编码优先级。
func pickPlayableDramaResolutionPref(list []dramaResolution, quality string, hevcNative bool) int {
	want := strings.ToLower(strings.TrimSpace(quality))
	if want != "" {
		// 先在同一 label 的候选里挑编码最优的一条。
		best := -1
		for i, r := range list {
			if strings.ToLower(strings.TrimSpace(r.label)) != want || !isDramaPlayableSourceCodec(r.codec) {
				continue
			}
			if best < 0 {
				best = i
				continue
			}
			if dramaPickBetterSameLabel(r, list[best], hevcNative) {
				best = i
			}
		}
		if best >= 0 {
			return best
		}
	}
	target := 0
	if want != "" {
		for _, r := range list {
			if strings.ToLower(strings.TrimSpace(r.label)) != want {
				continue
			}
			target = dramaQualityHeight(r.label, r.height)
			break
		}
		if target <= 0 {
			target = dramaQualityHeight(want, 0)
		}
	}
	best := -1
	bestHeight := 0
	bestDistance := int(^uint(0) >> 1)
	bestRank := 0
	for i, r := range list {
		if !isDramaPlayableSourceCodec(r.codec) {
			continue
		}
		h := dramaQualityHeight(r.label, r.height)
		rank := dramaCodecRank(r.codec, hevcNative)
		if target <= 0 {
			if best < 0 || h > bestHeight ||
				(h == bestHeight && (rank < bestRank || (rank == bestRank && r.bitrate > list[best].bitrate))) {
				best, bestHeight, bestRank = i, h, rank
			}
			continue
		}
		if h <= 0 {
			continue
		}
		distance := h - target
		if distance < 0 {
			distance = -distance
		}
		if best < 0 || distance < bestDistance ||
			(distance == bestDistance && (rank < bestRank ||
				(rank == bestRank && (h > bestHeight ||
					(h == bestHeight && dramaBitrateOrder(r.bitrate) < dramaBitrateOrder(list[best].bitrate)))))) {
			best, bestHeight, bestDistance, bestRank = i, h, distance, rank
		}
	}
	return best
}

func dramaPickBetterSameLabel(a, b dramaResolution, hevcNative bool) bool {
	ra, rb := dramaCodecRank(a.codec, hevcNative), dramaCodecRank(b.codec, hevcNative)
	if ra != rb {
		return ra < rb
	}
	// 同编码优先级：码率低的负担小；未知码率排在有码率之后。
	return dramaBitrateOrder(a.bitrate) < dramaBitrateOrder(b.bitrate)
}

func dramaPlayableVariant(u dramaURL, quality string) (dramaURL, error) {
	return dramaPlayableVariantWithPref(u, quality, true)
}

func pickExplicitDramaResolution(list []dramaResolution, want string, hevcNative bool) int {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" {
		return -1
	}
	best := -1
	for i, r := range list {
		if strings.ToLower(strings.TrimSpace(r.label)) != want || !isDramaPlayableSourceCodec(r.codec) {
			continue
		}
		if best < 0 || dramaPickBetterSameLabel(r, list[best], hevcNative) {
			best = i
		}
	}
	return best
}

func dramaPlayableVariantWithPref(u dramaURL, quality string, hevcNative bool) (dramaURL, error) {
	want := strings.ToLower(strings.TrimSpace(quality))
	if want != "" {
		// 显式档位只接受 App 多清晰度源里标签完全一致且可播放的那一路；
		// 官网公开回退/直连/无档位/标签不符一律失败，绝不降级冒充。
		if u.direct {
			return dramaURL{}, permanentDramaError(fmt.Sprintf("片源不提供指定清晰度 %s（官网公开回退只有自动画质）", strings.TrimSpace(quality)), nil)
		}
		if len(u.resolutions) == 0 {
			return dramaURL{}, permanentDramaError(fmt.Sprintf("片源不提供指定清晰度 %s", strings.TrimSpace(quality)), nil)
		}
		idx := pickExplicitDramaResolution(u.resolutions, want, hevcNative)
		if idx < 0 {
			return dramaURL{}, permanentDramaError(fmt.Sprintf("片源不提供指定清晰度 %s", strings.TrimSpace(quality)), nil)
		}
		chosen := u.resolutions[idx]
		out := u
		out.url = chosen.url
		out.backup = chosen.backup
		out.width = chosen.width
		out.height = chosen.height
		out.codec = chosen.codec
		out.spadeA = chosen.spadeA
		out.kid = chosen.kid
		out.size = chosen.size
		out.quality = chosen.label
		return out, nil
	}
	if u.direct || len(u.resolutions) == 0 {
		if u.direct || isDramaPlayableSourceCodec(u.codec) {
			return u, nil
		}
		return dramaURL{}, fmt.Errorf("这一集只提供 %s 编码，无法生成可播放的成品", u.codec)
	}
	idx := pickPlayableDramaResolutionPref(u.resolutions, "", hevcNative)
	if idx < 0 {
		return dramaURL{}, fmt.Errorf("这一集没有可识别的清晰度编码，暂时无法播放")
	}
	chosen := u.resolutions[idx]
	out := u
	out.url = chosen.url
	out.backup = chosen.backup
	out.width = chosen.width
	out.height = chosen.height
	out.codec = chosen.codec
	out.spadeA = chosen.spadeA
	out.kid = chosen.kid
	out.size = chosen.size
	out.quality = chosen.label
	return out, nil
}

// bestDramaResolution 返回最高一档（按分辨率，其次码率）。「自动」默认取它。
func bestDramaResolution(list []dramaResolution) int {
	best := -1
	for i, r := range list {
		if best < 0 || r.height > list[best].height ||
			(r.height == list[best].height && r.bitrate > list[best].bitrate) {
			best = i
		}
	}
	return best
}

// dramaQualityMeta 只存清晰度的静态信息；直链带签名，不落盘。
type dramaQualityMeta struct {
	Label   string `json:"label"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Bitrate int64  `json:"bitrate"`
	Codec   string `json:"codec"`
}

// DramaVariantID 把清晰度编进本地成品缓存键：空档位/默认下载仍用原始 video_id，
// 其他档加 `_1080p` 这类后缀，避免同一集不同清晰度互相覆盖。
func DramaVariantID(videoID, quality string) string {
	videoID = strings.TrimSpace(videoID)
	quality = strings.ToLower(strings.TrimSpace(quality))
	if quality == "" {
		return videoID
	}
	var b strings.Builder
	for _, c := range quality {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return videoID + "_" + b.String()
}

// DramaVariantCodecID 在档位后缀后追加编码族，仅用于同一 label 对应多种编码的歧义场景，
// 避免 H.264 / HEVC / VVC 成品落盘到同一个文件互相覆盖。
func DramaVariantCodecID(videoID, quality, codec string) string {
	base := DramaVariantID(videoID, quality)
	family := dramaCodecFamily(codec)
	if family == "" || strings.TrimSpace(quality) == "" {
		return base
	}
	return base + "_" + family
}

func dramaLabelHasMultipleCodecs(meta []dramaResolution, label string) bool {
	want := strings.ToLower(strings.TrimSpace(label))
	if want == "" {
		return false
	}
	seen := map[string]bool{}
	for _, r := range meta {
		if strings.ToLower(strings.TrimSpace(r.label)) != want {
			continue
		}
		if fam := dramaCodecFamily(r.codec); fam != "" {
			seen[fam] = true
		}
	}
	return len(seen) > 1
}

func dramaVariantIDForLabel(meta []dramaResolution, videoID, quality, codec string) string {
	if dramaLabelHasMultipleCodecs(meta, quality) {
		return DramaVariantCodecID(videoID, quality, codec)
	}
	return DramaVariantID(videoID, quality)
}

// DramaArtifactID 返回最终成品（及流式缓存转正）应使用的缓存键：
// 普通档位沿用 videoID[_label]；仅当同一 label 存在 H.264/HEVC/VVC 多种候选时
// 追加 `_<codec>`，保证不同请求选到不同编码时不会误用对方的成品。
func DramaArtifactID(videoID, quality, codec string) string {
	videoID = strings.TrimSpace(videoID)
	return dramaVariantIDForLabel(readDramaQualityMeta(videoID), videoID, quality, codec)
}

// dramaCachedVariantKeys 返回按优先级排列的本地成品缓存键，顺序本身可单测。
//
//   - 明确档位：先找该档独立成品；只有本地默认回退档（720p，或没有 720p 时
//     不高于 720p 的最高档）才兼容旧版/离线下载的无后缀成品。
//   - 自动/空档位：先按分辨率从高到低找独立成品，最后兼容无后缀成品。
//     断网时前端不带 q，也能播已经缓存的最高档。
func dramaCachedVariantKeys(videoID, quality string) []string {
	return dramaCachedVariantKeysPref(videoID, quality, true)
}

func dramaCachedVariantKeysPref(videoID, quality string, hevcNative bool) []string {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return nil
	}
	meta := readDramaQualityMeta(videoID)
	fallbackLabel := ""
	if idx := pickDramaResolution(meta); idx >= 0 {
		fallbackLabel = strings.ToLower(strings.TrimSpace(meta[idx].label))
	}
	want := strings.ToLower(strings.TrimSpace(quality))
	keys := make([]string, 0, len(meta)+3)
	seen := make(map[string]bool, len(meta)+3)
	add := func(key string) {
		if key == "" || seen[key] || !dramavid.ValidID(key) {
			return
		}
		seen[key] = true
		keys = append(keys, key)
	}
	addLabel := func(label, codec string) {
		label = strings.TrimSpace(label)
		if label == "" {
			return
		}
		if dramaLabelHasMultipleCodecs(meta, label) {
			add(DramaVariantCodecID(videoID, label, codec))
			return
		}
		add(DramaVariantID(videoID, label))
	}
	addOtherCodecs := func(label string) {
		if !dramaLabelHasMultipleCodecs(meta, label) {
			return
		}
		order := make([]int, 0, len(meta))
		for i, r := range meta {
			if strings.ToLower(strings.TrimSpace(r.label)) == strings.ToLower(strings.TrimSpace(label)) {
				order = append(order, i)
			}
		}
		sort.SliceStable(order, func(i, j int) bool {
			a, b := meta[order[i]], meta[order[j]]
			ra, rb := dramaCodecRank(a.codec, hevcNative), dramaCodecRank(b.codec, hevcNative)
			if ra != rb {
				return ra < rb
			}
			return dramaBitrateOrder(a.bitrate) < dramaBitrateOrder(b.bitrate)
		})
		for _, idx := range order {
			add(DramaVariantCodecID(videoID, label, meta[idx].codec))
		}
		// 兼容旧版本落盘的同名无编码后缀成品。
		add(DramaVariantID(videoID, label))
	}

	if want != "" {
		// 显式档位只接受标签严格等于 want 的候选，绝不把低档 fallback key 当 want 返回。
		if idx := pickExplicitDramaResolution(meta, want, hevcNative); idx >= 0 {
			actual := strings.ToLower(strings.TrimSpace(meta[idx].label))
			addLabel(actual, meta[idx].codec)
			addOtherCodecs(actual)
		} else {
			// 元数据缺失或未声明该档：只允许命中与 want 同名标签的独立成品。
			addLabel(want, "")
		}
		if (fallbackLabel != "" && want == fallbackLabel) || (fallbackLabel == "" && want == "720p") {
			add(videoID)
		}
		return keys
	}

	order := make([]int, len(meta))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := meta[order[i]], meta[order[j]]
		aPlayable, bPlayable := isDramaPlayableSourceCodec(a.codec), isDramaPlayableSourceCodec(b.codec)
		if aPlayable != bPlayable {
			return aPlayable
		}
		if a.height != b.height {
			return a.height > b.height
		}
		ra, rb := dramaCodecRank(a.codec, hevcNative), dramaCodecRank(b.codec, hevcNative)
		if ra != rb {
			return ra < rb
		}
		if a.bitrate != b.bitrate {
			return a.bitrate > b.bitrate
		}
		return a.label < b.label
	})
	for _, idx := range order {
		addLabel(meta[idx].label, meta[idx].codec)
	}
	for _, r := range meta {
		if dramaLabelHasMultipleCodecs(meta, r.label) {
			add(DramaVariantID(videoID, r.label))
		}
	}
	add(videoID)
	return keys
}

// CachedDramaVariantPath 在短剧成品目录里解析某一集对应清晰度的文件。
// 兼容旧无后缀成品和各清晰度独立成品；元数据缺失时，自动档会再扫一次同集
// 已存在的 `<videoID>_*.mp4`，避免已缓存却仍被当成未下载。
var (
	dramaLocalPath        = dramavid.LocalPathExisting
	dramaLocalPathVariant = dramavid.LocalPathVariant
	dramaLocalH264Variant = dramavid.LocalPathH264Variant
)

func CachedDramaVariantPath(dir, videoID, quality string) (string, bool) {
	return CachedDramaVariantPathWithPref(dir, videoID, quality, true)
}

// validateCachedDramaQuality 按候选成品自身的标签校验真实视频高度，只有候选
// 自身声明了显式数字档位却高度不足/损坏时才隔离；合法低档成品在请求更高档位时
// 不会被改名或误删。无后缀旧成品按默认档位（请求档位）校验，文件不存在一律失败。
// 若落盘元数据里上游自己声明的高度低于标签名义高度（如 1080p 档声明 720），
// 校验下限放宽到声明高度，使上游自标错档的成品可以命中而不是被隔离。
func validateCachedDramaQuality(path, quality, videoID string) bool {
	label := dramavid.ArtifactQualityLabel(path)
	if label == "" {
		label = quality
	}
	declaredHeight := DramaDeclaredHeight(videoID, label)
	if dramavid.QualityHeight(label) <= 0 {
		if err := dramavid.ValidateArtifactPath(path); err != nil {
			if _, statErr := os.Stat(path); statErr == nil {
				_, _ = dramavid.QuarantineArtifact(path)
			}
			return false
		}
		return true
	}
	if err := dramavid.ValidateArtifactQualityWithDeclaredHeight(path, label, declaredHeight); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			_, _ = dramavid.QuarantineArtifact(path)
		}
		return false
	}
	return true
}

// DramaDeclaredHeight 读取已落盘的清晰度元数据，返回上游给该标签声明的视频高度。
// 同标签只要有一条声明缺失/非正就返回 0（按未知走严格校验），否则取最小正高度。
func DramaDeclaredHeight(videoID, quality string) int {
	label := strings.ToLower(strings.TrimSpace(quality))
	if label == "" {
		return 0
	}
	found := false
	minHeight := 0
	for _, m := range LocalDramaResolutionMeta(videoID) {
		if strings.ToLower(strings.TrimSpace(m.Label)) != label {
			continue
		}
		found = true
		if m.Height <= 0 {
			return 0
		}
		if minHeight == 0 || m.Height < minHeight {
			minHeight = m.Height
		}
	}
	if !found {
		return 0
	}
	return minHeight
}

func CachedDramaVariantPathWithPref(dir, videoID, quality string, hevcNative bool) (string, bool) {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return "", false
	}
	for _, key := range dramaCachedVariantKeysPref(videoID, quality, hevcNative) {
		path, ok := dramaLocalPath(dir, key)
		if !ok {
			continue
		}
		if !validateCachedDramaQuality(path, quality, videoID) {
			continue
		}
		return path, true
	}
	if strings.TrimSpace(quality) != "" {
		return "", false
	}
	return dramaLocalPathVariant(dir, videoID)
}

func CachedDramaH264Path(dir, videoID, quality string) (string, bool) {
	return CachedDramaH264PathWithPref(dir, videoID, quality, true)
}

func CachedDramaH264PathWithPref(dir, videoID, quality string, hevcNative bool) (string, bool) {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return "", false
	}
	for _, key := range dramaCachedVariantKeysPref(videoID, quality, hevcNative) {
		path, ok := dramaLocalPath(dir, key+".h264")
		if !ok {
			continue
		}
		if !validateCachedDramaQuality(path, quality, videoID) {
			continue
		}
		return path, true
	}
	if strings.TrimSpace(quality) != "" {
		return "", false
	}
	return dramaLocalH264Variant(dir, videoID)
}

// CachedDramaVariantPaths 批量解析已缓存成品，目录索引复用 + 有限并发探测，
// 避免几百集恢复时逐集串行检查把 60 秒的 RPC 拖超时。
func CachedDramaVariantPaths(dir string, videoIDs []string, quality string) map[string]string {
	out := make(map[string]string)
	ids := make([]string, 0, len(videoIDs))
	seen := make(map[string]bool, len(videoIDs))
	for _, raw := range videoIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || !dramavid.ValidID(id) {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out
	}
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > 12 {
		workers = 12
	}
	if workers > len(ids) {
		workers = len(ids)
	}
	jobs := make(chan string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				found := ""
				for _, key := range dramaCachedVariantKeys(id, quality) {
					path, ok := dramaLocalPath(dir, key)
					if !ok {
						continue
					}
					if !validateCachedDramaQuality(path, quality, id) {
						continue
					}
					found = path
					break
				}
				if found == "" && strings.TrimSpace(quality) == "" {
					if path, ok := dramaLocalPathVariant(dir, id); ok {
						found = path
					}
				}
				if found != "" {
					mu.Lock()
					out[id] = found
					mu.Unlock()
				}
			}
		}()
	}
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	wg.Wait()
	return out
}

func dramaQualityMetaPath(videoID string) string {
	return filepath.Join(fcutil.DataDir(), "drama", "_qualities", videoID+".json")
}

func writeDramaQualityMeta(videoID string, list []dramaResolution) {
	if len(list) == 0 {
		return
	}
	meta := make([]dramaQualityMeta, 0, len(list))
	for _, r := range list {
		meta = append(meta, dramaQualityMeta{
			Label: r.label, Width: r.width, Height: r.height, Bitrate: r.bitrate, Codec: r.codec,
		})
	}
	path := dramaQualityMetaPath(videoID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	body, err := json.Marshal(meta)
	if err != nil {
		return
	}
	_ = os.WriteFile(path, body, 0o644)
}

func readDramaQualityMeta(videoID string) []dramaResolution {
	path := dramaQualityMetaPath(videoID)
	st, err := os.Stat(path)
	if err != nil || time.Since(st.ModTime()) > 7*24*time.Hour {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var meta []dramaQualityMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil
	}
	out := make([]dramaResolution, 0, len(meta))
	for _, m := range meta {
		label := strings.TrimSpace(m.Label)
		if label == "" {
			continue
		}
		out = append(out, dramaResolution{
			label: label, width: m.Width, height: m.Height, bitrate: m.Bitrate, codec: m.Codec,
		})
	}
	return out
}

// DramaResolutionMeta 是落盘的短剧清晰度元数据（不含直链和密钥）。
type DramaResolutionMeta struct {
	Label   string
	Width   int
	Height  int
	Bitrate int64
	Codec   string
}

// LocalDramaResolutionMeta 读取某集已落盘的清晰度元数据；不联网、不检查 TTL，
// 供离线回放重建清晰度菜单（是否真有本地文件由调用方另行判断）。
func LocalDramaResolutionMeta(videoID string) []DramaResolutionMeta {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return nil
	}
	body, err := os.ReadFile(dramaQualityMetaPath(videoID))
	if err != nil {
		return nil
	}
	var meta []dramaQualityMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil
	}
	out := make([]DramaResolutionMeta, 0, len(meta))
	for _, m := range meta {
		label := strings.TrimSpace(m.Label)
		if label == "" {
			continue
		}
		out = append(out, DramaResolutionMeta{
			Label:   label,
			Width:   m.Width,
			Height:  m.Height,
			Bitrate: m.Bitrate,
			Codec:   m.Codec,
		})
	}
	return out
}

// pickDramaResolution 默认 720p；没有 720p 就选不高于 720p 的最高档，最后才退回最高档。
func pickDramaResolution(list []dramaResolution) int {
	if len(list) == 0 {
		return -1
	}
	best := -1
	for i, r := range list {
		if r.label == "720p" {
			return i
		}
		if r.height > 0 && r.height <= 720 && (best < 0 || r.height > list[best].height) {
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	best = 0
	for i, r := range list {
		if r.height > list[best].height {
			best = i
		}
	}
	return best
}

// 详情（分集表 + 简介）和每集的播放地址都缓存一份：详情按 seriesID 存 30 分钟，
// 地址按 videoID 存 5 分钟。直链本身有约 6 小时有效期，这里再留 2 分钟余量，
// 快过期的不发出去。效果：换集只要一次请求，回看同一部剧一次都不用。
const (
	dramaDetailTTL    = 30 * time.Minute
	dramaModelTTL     = 5 * time.Minute
	dramaModelMaxTTL  = 6 * time.Hour
	dramaModelMinLife = 2 * time.Minute
	dramaModelCacheV  = 2
	dramaModelMaxSize = 1200
)

type dramaDetailEntry struct {
	info     any
	episodes []any
	book     any
	at       time.Time
}

type dramaModelEntry struct {
	url dramaURL
	at  time.Time
}

var (
	dramaDetailMu     sync.Mutex
	dramaDetails      = make(map[string]dramaDetailEntry)
	dramaDetailFlight singleflight.Group
	dramaModelMu      sync.Mutex
	dramaModels       = make(map[string]dramaModelEntry)
	dramaModelFlight  singleflight.Group
	dramaModelLoaded  string
)

// loadDramaDetail 拿分集表和简介，命中缓存就不再发那 520KB 的详情请求。
// 注意：缓存按 seriesID 存，请求里的 from_video_id 只是个推荐上下文提示，不影响分集本身。
func loadDramaDetail(api *appapi.AppApi, seriesID, cookie string) (dramaDetailEntry, error) {
	if e, ok := cachedDramaDetail(seriesID, time.Now()); ok {
		return e, nil
	}
	v, err, _ := dramaDetailFlight.Do(seriesID, func() (any, error) {
		if e, ok := cachedDramaDetail(seriesID, time.Now()); ok {
			return e, nil
		}
		raw, err := api.VideoSeriesV2(seriesID, "", 0, cookie)
		if err != nil {
			raw, err = api.VideoSeries(seriesID, "", cookie)
		}
		if err != nil {
			return nil, err
		}
		entry, err := parseDramaDetail(seriesID, raw)
		if err != nil {
			return nil, err
		}
		storeDramaDetail(seriesID, entry)
		return entry, nil
	})
	if err != nil {
		return dramaDetailEntry{}, err
	}
	return v.(dramaDetailEntry), nil
}

func parseDramaDetail(seriesID, raw string) (dramaDetailEntry, error) {
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return dramaDetailEntry{}, err
	}
	if code := fcutil.Num(at(v, "code")); code != 0 {
		return dramaDetailEntry{}, fmt.Errorf("短剧详情接口返回 code=%d %s", int(code), fcutil.StrOf(at(v, "message")))
	}
	data := at(v, "data")
	info := at(data, "video_data")
	if !fcutil.Truthy(info) {
		return dramaDetailEntry{}, fmt.Errorf("短剧详情没有 video_data")
	}
	episodes := buildDramaEpisodes(info, at(data, "dir_data"))
	book := normalizeDramaBook(at(at(data, "video_relate_book"), "book_info"), fcutil.StrOf(at(info, "related_novel_book_id")))
	return dramaDetailEntry{info: info, episodes: episodes, book: book, at: time.Now()}, nil
}

func storeDramaDetail(seriesID string, entry dramaDetailEntry) {
	dramaDetailMu.Lock()
	dramaDetails[seriesID] = entry
	dropStaleDramaDetailsLocked()
	dramaDetailMu.Unlock()
}

func cachedDramaDetail(seriesID string, now time.Time) (dramaDetailEntry, bool) {
	dramaDetailMu.Lock()
	defer dramaDetailMu.Unlock()
	e, ok := dramaDetails[seriesID]
	if !ok || now.Sub(e.at) >= dramaDetailTTL {
		return dramaDetailEntry{}, false
	}
	return e, true
}

// UpdateCachedDramaLike 把一次成功的分集点赞同步到内存详情缓存，切集返回时
// 仍能读到正确的已赞状态和数量。这里替换 slice/map，避免修改正在被读取的旧快照。
func UpdateCachedDramaLike(videoID string, liked bool) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return
	}
	dramaDetailMu.Lock()
	defer dramaDetailMu.Unlock()
	for seriesID, entry := range dramaDetails {
		changed := false
		episodes := make([]any, len(entry.episodes))
		copy(episodes, entry.episodes)
		for i, raw := range entry.episodes {
			ep, ok := raw.(map[string]any)
			if !ok || fcutil.StrOf(ep["videoId"]) != videoID {
				continue
			}
			prevLiked := fcutil.Truthy(ep["liked"])
			count := int64(fcutil.Num(ep["diggedCount"]))
			if liked && !prevLiked {
				count++
			}
			if !liked && prevLiked && count > 0 {
				count--
			}
			next := make(map[string]any, len(ep)+2)
			for key, value := range ep {
				next[key] = value
			}
			next["liked"] = liked
			next["diggedCount"] = fcutil.NumJSON(float64(count))
			episodes[i] = next
			changed = true
		}
		if changed {
			entry.episodes = episodes
			dramaDetails[seriesID] = entry
		}
	}
}

// normalizeDramaBook 把新版详情的 video_relate_book.book_info 整形成前端 Book。
// 这个字段是短剧 → 原著的唯一稳定入口；老详情接口完全不返回。
func normalizeDramaBook(v any, fallbackID string) any {
	if !fcutil.Truthy(v) {
		return nil
	}
	id := firstNonEmpty(fcutil.StrOf(at(v, "book_id")), strings.TrimSpace(fallbackID))
	if id == "" || id == "0" {
		return nil
	}
	status := "连载中"
	if s := fcutil.StrOf(at(v, "creation_status")); s == "0" {
		status = "已完结"
	}
	category := ""
	for _, it := range arrAtValue(at(v, "secondary_info")) {
		if int(fcutil.Num(at(it, "data_type"))) == 1 {
			category = fcutil.StrOf(at(it, "content"))
			break
		}
	}
	out := map[string]any{
		"id":          id,
		"title":       fcutil.StrOf(at(v, "book_name")),
		"author":      fcutil.StrOf(at(v, "author")),
		"cover":       fcutil.StrOf(at(v, "thumb_url")),
		"description": fcutil.StrOf(at(v, "abstract")),
		"category":    category,
		"tags":        fcutil.StrOf(at(v, "tags")),
		"status":      status,
	}
	if n := fcutil.Num(at(v, "read_count")); n > 0 {
		out["readCount"] = fcutil.NumJSON(n)
	}
	return out
}

func arrAtValue(v any) []any {
	a, _ := v.([]any)
	return a
}

func dropStaleDramaDetailsLocked() {
	for k, e := range dramaDetails {
		if time.Since(e.at) > 2*dramaDetailTTL {
			delete(dramaDetails, k)
		}
	}
}

// loadDramaModel 拿一集的直链（含解密材料），缓存期间换集/重播都不再请求播放接口。
func loadDramaModel(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
	cacheKey := videoID + "|" + strings.ToLower(strings.TrimSpace(quality))
	return loadDramaModelFrom(cacheKey, "web|"+cacheKey, func() (dramaURL, error) {
		return fetchDramaURL(api, videoID, quality, cookie)
	})
}

// loadDramaAppModel 官网明确不放开这一集时的最后兜底：跳过官网通道，直接走 App 接口。
func loadDramaAppModel(api *appapi.AppApi, videoID, quality, cookie string) (dramaURL, error) {
	cacheKey := videoID + "|" + strings.ToLower(strings.TrimSpace(quality))
	return loadDramaModelFrom(cacheKey, "app|"+cacheKey, func() (dramaURL, error) {
		return fetchDramaAppURL(api, videoID, quality, cookie, true)
	})
}

func loadDramaModelFrom(cacheKey, flightKey string, loader func() (dramaURL, error)) (dramaURL, error) {
	if u, ok := cachedDramaModel(cacheKey, time.Now()); ok {
		return u, nil
	}
	v, err, _ := dramaModelFlight.Do(flightKey, func() (any, error) {
		if u, ok := cachedDramaModel(cacheKey, time.Now()); ok {
			return u, nil
		}
		u, err := loader()
		if err != nil {
			return nil, err
		}
		now := time.Now()
		dramaModelMu.Lock()
		ensureDramaModelCacheLocked()
		dramaModels[cacheKey] = dramaModelEntry{url: u, at: now}
		pruneDramaModelsLocked(now)
		saveDramaModelsLocked()
		dramaModelMu.Unlock()
		return u, nil
	})
	if err != nil {
		return dramaURL{}, err
	}
	return v.(dramaURL), nil
}

func dramaModelCachePath() string {
	return filepath.Join(fcutil.DataDir(), "cache", "drama-models.json")
}

func dramaModelValid(e dramaModelEntry, now time.Time) bool {
	if e.url.url == "" || e.at.IsZero() {
		return false
	}
	if now.Sub(e.at) > dramaModelMaxTTL {
		return false
	}
	if e.url.expireAt > 0 {
		return e.url.expireAt-now.Unix() > int64(dramaModelMinLife/time.Second)
	}
	return now.Sub(e.at) < dramaModelTTL
}

func cachedDramaModel(cacheKey string, now time.Time) (dramaURL, bool) {
	dramaModelMu.Lock()
	defer dramaModelMu.Unlock()
	ensureDramaModelCacheLocked()
	if e, ok := dramaModels[cacheKey]; ok && dramaModelValid(e, now) {
		return e.url, true
	}
	videoID, quality, split := strings.Cut(cacheKey, "|")
	if !split {
		return dramaURL{}, false
	}
	for key, e := range dramaModels {
		if !dramaModelValid(e, now) {
			continue
		}
		id, _, ok := strings.Cut(key, "|")
		if !ok || id != videoID {
			continue
		}
		u, ok := dramaURLForQuality(e.url, quality)
		if !ok {
			continue
		}
		dramaModels[cacheKey] = dramaModelEntry{url: u, at: e.at}
		return u, true
	}
	return dramaURL{}, false
}

func dramaURLForQuality(u dramaURL, quality string) (dramaURL, bool) {
	return dramaURLForQualityPref(u, quality, true)
}

func dramaURLForQualityPref(u dramaURL, quality string, hevcNative bool) (dramaURL, bool) {
	want := strings.ToLower(strings.TrimSpace(quality))
	if u.direct {
		// 官网单路回退没有真实档位信息，只能用于「自动」；明确选 480p/720p
		// 等档位时必须另取多清晰度源，不能把低清直连错误复用过去。
		if want == "" {
			return u, true
		}
		return dramaURL{}, false
	}
	if len(u.resolutions) == 0 {
		if want == "" {
			return u, true
		}
		return dramaURL{}, false
	}
	var pick int
	if want != "" {
		pick = pickExplicitDramaResolution(u.resolutions, want, hevcNative)
	} else {
		pick = pickPlayableDramaResolutionPref(u.resolutions, "", hevcNative)
	}
	if pick < 0 || pick >= len(u.resolutions) {
		return dramaURL{}, false
	}
	chosen := u.resolutions[pick]
	out := u
	out.url = chosen.url
	out.backup = chosen.backup
	out.width = chosen.width
	out.height = chosen.height
	out.codec = chosen.codec
	out.spadeA = chosen.spadeA
	out.kid = chosen.kid
	out.size = chosen.size
	out.quality = chosen.label
	return out, true
}

func pruneDramaModelsLocked(now time.Time) {
	for k, e := range dramaModels {
		if !dramaModelValid(e, now) {
			delete(dramaModels, k)
		}
	}
	for len(dramaModels) > dramaModelMaxSize {
		oldestKey := ""
		var oldest time.Time
		for k, e := range dramaModels {
			if oldestKey == "" || e.at.Before(oldest) {
				oldestKey = k
				oldest = e.at
			}
		}
		if oldestKey == "" {
			break
		}
		delete(dramaModels, oldestKey)
	}
}

type dramaModelDiskFile struct {
	Version int                            `json:"version"`
	Entries map[string]dramaModelDiskEntry `json:"entries"`
}

type dramaModelDiskEntry struct {
	URL         string                     `json:"url"`
	Backup      string                     `json:"backup,omitempty"`
	ExpireAt    int64                      `json:"expire_at,omitempty"`
	Width       int                        `json:"width,omitempty"`
	Height      int                        `json:"height,omitempty"`
	SpadeA      string                     `json:"spade_a,omitempty"`
	Kid         string                     `json:"kid,omitempty"`
	Codec       string                     `json:"codec,omitempty"`
	Size        int64                      `json:"size,omitempty"`
	Duration    float64                    `json:"duration,omitempty"`
	Quality     string                     `json:"quality,omitempty"`
	Direct      bool                       `json:"direct,omitempty"`
	Resolutions []dramaResolutionDiskEntry `json:"resolutions,omitempty"`
	StoredAt    int64                      `json:"stored_at"`
}

type dramaResolutionDiskEntry struct {
	Label   string `json:"label"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Bitrate int64  `json:"bitrate,omitempty"`
	Codec   string `json:"codec,omitempty"`
	URL     string `json:"url,omitempty"`
	Backup  string `json:"backup,omitempty"`
	SpadeA  string `json:"spade_a,omitempty"`
	Kid     string `json:"kid,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

func dramaModelEntryToDisk(e dramaModelEntry) dramaModelDiskEntry {
	out := dramaModelDiskEntry{
		URL: e.url.url, Backup: e.url.backup, ExpireAt: e.url.expireAt,
		Width: e.url.width, Height: e.url.height, SpadeA: e.url.spadeA,
		Kid: e.url.kid, Codec: e.url.codec, Size: e.url.size,
		Duration: e.url.duration, Quality: e.url.quality, Direct: e.url.direct,
		StoredAt: e.at.Unix(),
	}
	for _, r := range e.url.resolutions {
		out.Resolutions = append(out.Resolutions, dramaResolutionDiskEntry{
			Label: r.label, Width: r.width, Height: r.height,
			Bitrate: r.bitrate, Codec: r.codec, URL: r.url,
			Backup: r.backup, SpadeA: r.spadeA, Kid: r.kid, Size: r.size,
		})
	}
	return out
}

func dramaModelDiskEntryToEntry(d dramaModelDiskEntry) dramaModelEntry {
	u := dramaURL{
		url: d.URL, backup: d.Backup, expireAt: d.ExpireAt,
		width: d.Width, height: d.Height, spadeA: d.SpadeA,
		kid: d.Kid, codec: d.Codec, size: d.Size, duration: d.Duration,
		quality: d.Quality, direct: d.Direct,
	}
	for _, r := range d.Resolutions {
		u.resolutions = append(u.resolutions, dramaResolution{
			label: r.Label, width: r.Width, height: r.Height,
			bitrate: r.Bitrate, codec: r.Codec, url: r.URL,
			backup: r.Backup, spadeA: r.SpadeA, kid: r.Kid, size: r.Size,
		})
	}
	return dramaModelEntry{url: u, at: time.Unix(d.StoredAt, 0)}
}

func ensureDramaModelCacheLocked() {
	path := dramaModelCachePath()
	if dramaModelLoaded == path {
		return
	}
	dramaModelLoaded = path
	dramaModels = make(map[string]dramaModelEntry)
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var disk dramaModelDiskFile
	if err := json.Unmarshal(raw, &disk); err != nil || disk.Version != dramaModelCacheV {
		return
	}
	now := time.Now()
	for k, item := range disk.Entries {
		entry := dramaModelDiskEntryToEntry(item)
		if dramaModelValid(entry, now) {
			dramaModels[k] = entry
		}
	}
}

func saveDramaModelsLocked() {
	path := dramaModelCachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("短剧取流缓存目录创建失败：%v", err)
		return
	}
	disk := dramaModelDiskFile{
		Version: dramaModelCacheV,
		Entries: make(map[string]dramaModelDiskEntry, len(dramaModels)),
	}
	for k, e := range dramaModels {
		disk.Entries[k] = dramaModelEntryToDisk(e)
	}
	raw, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		log.Printf("短剧取流缓存序列化失败：%v", err)
		return
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		log.Printf("短剧取流缓存写入失败：%v", err)
	}
}

// ForgetDramaModel 丢掉一集的地址缓存。直链提前失效时（比如 403）流处理器会用它。
func ForgetDramaModel(videoID string) {
	dramaModelMu.Lock()
	ensureDramaModelCacheLocked()
	for key := range dramaModels {
		if key == videoID || strings.HasPrefix(key, videoID+"|") {
			delete(dramaModels, key)
		}
	}
	saveDramaModelsLocked()
	dramaModelMu.Unlock()
}

// DramaSource 是一集的原始片源：直链 + 解密要的密钥材料。
// 网关拿它去本地下载、解密，前端从不接触这些字段。
type DramaSource struct {
	VideoID string
	Quality string
	URL     string
	Backup  string
	// Width/Height 是上游为该档位声明的视频宽高（可能低于标签名义高度，
	// 例如 label=1080p 但声明 1280x720）。
	Width   int
	Height  int
	SpadeA  string
	Kid     string
	Codec   string
	Size    int64
	Encrypt bool
	// Direct 为真表示明文 H.264 MP4（官网回退通道），网关直接 Range 代理，不用下载解密。
	Direct bool
	// Duration 是源片时长（秒）。
	Duration float64
}

// GetDramaSource 取某一集的原始片源信息。
func GetDramaSource(api *appapi.AppApi, videoID, quality, cookie string) (DramaSource, error) {
	return GetDramaSourceWithPref(api, videoID, quality, cookie, true)
}

// dramaSourceLoader 是取播放模型的测试钩子；生产默认走 loadDramaModel。
var dramaSourceLoader = loadDramaModel

// GetDramaSourceWithPref 取片源并按客户端是否原生支持 HEVC 选择同档位最优编码。
func GetDramaSourceWithPref(api *appapi.AppApi, videoID, quality, cookie string, hevcNative bool) (DramaSource, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return DramaSource{}, fmt.Errorf("video_id 不能为空")
	}
	if api == nil {
		return DramaSource{}, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	play, err := dramaSourceLoader(api, videoID, quality, cookie)
	if err != nil {
		return DramaSource{}, err
	}
	play, err = dramaPlayableVariantWithPref(play, quality, hevcNative)
	if err != nil {
		return DramaSource{}, err
	}
	if want := strings.TrimSpace(quality); want != "" && !strings.EqualFold(strings.TrimSpace(play.quality), want) {
		return DramaSource{}, permanentDramaError(fmt.Sprintf("片源不提供指定清晰度 %s", want), nil)
	}
	if nominal := dramavid.QualityHeight(play.quality); nominal > 0 && play.height > 0 && play.height < nominal {
		log.Printf("短剧 %s %s 档上游声明 %dx%d（低于名义 %dp），按上游声明高度放行", videoID, play.quality, play.width, play.height, nominal)
	}
	return DramaSource{
		VideoID:  videoID,
		Quality:  play.quality,
		URL:      play.url,
		Backup:   play.backup,
		Width:    play.width,
		Height:   play.height,
		SpadeA:   play.spadeA,
		Kid:      play.kid,
		Codec:    play.codec,
		Size:     play.size,
		Encrypt:  play.spadeA != "",
		Direct:   play.direct,
		Duration: play.duration,
	}, nil
}
