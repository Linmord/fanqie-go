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
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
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

var (
	dramaIdxMu  sync.Mutex
	dramaTabIdx = -1 // 看剧 tab 在 tab_item 里的下标，-1 = 还没定位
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
	idx, err := resolveDramaTabIndex(api, cookie)
	if err != nil {
		return nil, err
	}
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

	raw, err := api.DramaFeed(idx, 0, cookie)
	if err != nil {
		forgetDramaTabIndex()
		return nil, err
	}
	page, _, cursor, err := parseDramaTabPage(raw, idx)
	if err != nil {
		forgetDramaTabIndex()
		return nil, err
	}
	appendPage(page)
	if len(shows) >= target || cursor <= 0 {
		return dramaBoardResult(b, shows), nil
	}

	// The API returns six cards and next_offset=6. Advance by the real page
	// size for each parallel request; this is the cursor increment seen in the
	// feed, not fabricated content.
	type feedResult struct {
		shows []any
		err   error
	}
	pageSize := len(page)
	if pageSize <= 0 {
		pageSize = 6
	}
	var lastErr error
	for wave := 0; wave < dramaFeedWaves && len(shows) < target; wave++ {
		results := make([]feedResult, dramaFeedBatchSize)
		var wg sync.WaitGroup
		for i := 0; i < dramaFeedBatchSize; i++ {
			at := i
			next := cursor + (wave*dramaFeedBatchSize+i)*pageSize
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
	}
	if len(shows) == 0 {
		if lastErr != nil {
			forgetDramaTabIndex()
			return nil, lastErr
		}
		return nil, fmt.Errorf("短剧流这次没有下发内容，过一会儿再点换一批")
	}
	if len(shows) > target {
		shows = shows[:target]
	}
	return dramaBoardResult(b, shows), nil
}

func dramaBoardResult(b RankBoard, shows []any) map[string]any {
	return map[string]any{
		"id": b.ID, "name": b.Name, "desc": b.Desc,
		"books": shows, "total": len(shows), "hasMore": true,
	}
}

// resolveDramaTabIndex 定位看剧 tab 的下标（进程内缓存）。
func resolveDramaTabIndex(api *appapi.AppApi, cookie string) (int, error) {
	dramaIdxMu.Lock()
	defer dramaIdxMu.Unlock()
	if dramaTabIdx >= 0 {
		return dramaTabIdx, nil
	}
	raw, err := api.DramaFeed(0, 0, cookie)
	if err != nil {
		return 0, err
	}
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return 0, err
	}
	items, _ := at(at(v, "data"), "tab_item").([]any)
	for i, it := range items {
		if int(fcutil.Num(at(it, "tab_type"))) == appapi.BookstoreTabTypeDrama {
			dramaTabIdx = i
			return i, nil
		}
	}
	return 0, fmt.Errorf("当前账号没有下发看剧 tab，书城里看不到这个入口")
}

func forgetDramaTabIndex() {
	dramaIdxMu.Lock()
	dramaTabIdx = -1
	dramaIdxMu.Unlock()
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
	if _, ok := dramavid.LocalPath(filepath.Join(fcutil.DataDir(), "drama"), pick); !ok {
		play, err = loadDramaModel(api, pick, cookie)
		if err != nil {
			return nil, err
		}
	}
	// 源是 HEVC + CENC 加密，浏览器既解不了 DRM 也基本不支持 HEVC；
	// 统一走网关同源流，由网关解密转成 H.264 再喂 <video>。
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
	}
	if detail.book != nil {
		out["book"] = detail.book
	}
	if id := fcutil.StrOf(at(info, "related_novel_book_id")); id != "" && id != "0" {
		out["relatedNovelBookId"] = id
	}
	out["contentType"] = int(fcutil.Num(at(info, "content_type")))
	out["videoCategory"] = fcutil.StrOf(at(info, "video_category_type"))
	out["dramaType"] = classifyDrama(int(fcutil.Num(at(info, "content_type"))), fcutil.StrOf(at(info, "video_category_type")))
	out["defaultResolution"] = play.quality
	out["resolutions"] = play.resolutionList()
	return out, nil
}

// DramaSeriesInfo 是给「这本书有没有改编短剧」用的轻量探活：
// 只读短剧详情（自带 TTL 缓存），不取播放地址、不预热、不触发转码。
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
	info := detail.info
	count := int(fcutil.Num(at(info, "episode_cnt")))
	if count == 0 {
		count = len(detail.episodes)
	}
	out := map[string]any{
		"seriesId":      seriesID,
		"title":         fcutil.StrOf(at(info, "series_title")),
		"episodeCount":  count,
		"playable":      len(detail.episodes) > 0,
		"contentType":   int(fcutil.Num(at(info, "content_type"))),
		"videoPlatform": int(fcutil.Num(at(info, "video_platform"))),
	}
	if id := fcutil.StrOf(at(info, "related_novel_book_id")); id != "" && id != "0" {
		out["relatedNovelBookId"] = id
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
			"index":      idx,
			"videoId":    vid,
			"title":      fcutil.StrOf(at(it, "title")),
			"duration":   fcutil.Num(at(it, "duration")), // 秒
			"needUnlock": locked[vid] || fcutil.Truthy(at(it, "need_unlock")),
			"cover":      fcutil.StrOf(at(it, "cover")),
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
	// duration 是源片时长（秒）。VVC 那条转码路要用它反算帧率，缺了就按 30fps 猜。
	duration float64
	// quality 是默认选的清晰度；resolutions 只用于前端展示，不暴露多路直链。
	quality     string
	resolutions []dramaResolution
}

func (u dramaURL) resolutionList() []any {
	out := make([]any, 0, len(u.resolutions))
	for _, r := range u.resolutions {
		out = append(out, map[string]any{
			"label":   r.label,
			"width":   r.width,
			"height":  r.height,
			"bitrate": r.bitrate,
			"codec":   r.codec,
			"default": r.label == u.quality,
		})
	}
	return out
}

// fetchDramaURL 取一集的 mp4 直链。data.video_model 是 JSON 字符串，必须二次解析。
func fetchDramaURL(api *appapi.AppApi, videoID, cookie string) (dramaURL, error) {
	var out dramaURL
	raw, err := api.VideoPlay(videoID, cookie)
	if err != nil {
		return out, err
	}
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return out, err
	}
	if code := fcutil.Num(at(v, "code")); code != 0 {
		return out, fmt.Errorf("播放信息接口返回 code=%d %s", int(code), fcutil.StrOf(at(v, "message")))
	}
	data := at(v, "data")
	model := at(data, "video_model")
	if s, ok := model.(string); ok {
		if strings.TrimSpace(s) == "" {
			return out, fmt.Errorf("这一集没有播放地址")
		}
		inner, err := decodeStrict([]byte(s))
		if err != nil {
			return out, fmt.Errorf("播放地址解析失败: %w", err)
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
		out.resolutions = append(out.resolutions, dramaResolution{
			label:   label,
			width:   int(fcutil.Num(at(meta, "vwidth"))),
			height:  height,
			bitrate: int64(fcutil.Num(at(meta, "bitrate"))),
			codec:   fcutil.StrOf(at(meta, "codec_type")),
			url:     url,
		})
	}
	if len(out.resolutions) == 0 {
		return out, fmt.Errorf("这一集没给主链（可能要解锁）")
	}
	pick := pickDramaResolution(out.resolutions)
	chosen := out.resolutions[pick]
	out.url = chosen.url
	out.width = chosen.width
	out.height = chosen.height
	out.codec = chosen.codec
	out.quality = chosen.label
	for _, rawItem := range list {
		if fcutil.StrOf(at(rawItem, "main_url")) != chosen.url {
			continue
		}
		enc := at(rawItem, "encrypt_info")
		if fcutil.Truthy(at(enc, "encrypt")) {
			out.spadeA = fcutil.StrOf(at(enc, "spade_a"))
			out.kid = fcutil.StrOf(at(enc, "kid"))
		}
		meta := at(rawItem, "video_meta")
		out.size = int64(fcutil.Num(at(meta, "size")))
		out.backup = fcutil.StrOf(at(rawItem, "backup_url"))
		break
	}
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

// pickDramaResolution 默认 720p，正好是现有转码链路的档位；没有 720p 就选不高于
// 720p 的最高档，最后才退回最高档。1080p 不默认用，避免首次转码更慢、占更多磁盘。
func pickDramaResolution(list []dramaResolution) int {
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
	dramaModelMinLife = 2 * time.Minute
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
	dramaDetailMu sync.Mutex
	dramaDetails  = make(map[string]dramaDetailEntry)
	dramaModelMu  sync.Mutex
	dramaModels   = make(map[string]dramaModelEntry)
)

// loadDramaDetail 拿分集表和简介，命中缓存就不再发那 520KB 的详情请求。
// 注意：缓存按 seriesID 存，请求里的 from_video_id 只是个推荐上下文提示，不影响分集本身。
func loadDramaDetail(api *appapi.AppApi, seriesID, cookie string) (dramaDetailEntry, error) {
	dramaDetailMu.Lock()
	if e, ok := dramaDetails[seriesID]; ok && time.Since(e.at) < dramaDetailTTL {
		dramaDetailMu.Unlock()
		return e, nil
	}
	dramaDetailMu.Unlock()

	raw, err := api.VideoSeriesV2(seriesID, "", 0, cookie)
	if err != nil {
		raw, err = api.VideoSeries(seriesID, "", cookie)
	}
	if err != nil {
		return dramaDetailEntry{}, err
	}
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
	entry := dramaDetailEntry{info: info, episodes: episodes, book: book, at: time.Now()}

	dramaDetailMu.Lock()
	dramaDetails[seriesID] = entry
	dropStaleDramaDetailsLocked()
	dramaDetailMu.Unlock()
	return entry, nil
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
func loadDramaModel(api *appapi.AppApi, videoID, cookie string) (dramaURL, error) {
	now := time.Now()
	dramaModelMu.Lock()
	if e, ok := dramaModels[videoID]; ok && now.Sub(e.at) < dramaModelTTL &&
		e.url.url != "" && e.url.expireAt-now.Unix() > int64(dramaModelMinLife/time.Second) {
		dramaModelMu.Unlock()
		return e.url, nil
	}
	dramaModelMu.Unlock()

	u, err := fetchDramaURL(api, videoID, cookie)
	if err != nil {
		return dramaURL{}, err
	}
	dramaModelMu.Lock()
	dramaModels[videoID] = dramaModelEntry{url: u, at: time.Now()}
	for k, e := range dramaModels {
		if time.Since(e.at) > 2*dramaModelTTL {
			delete(dramaModels, k)
		}
	}
	dramaModelMu.Unlock()
	return u, nil
}

// ForgetDramaModel 丢掉一集的地址缓存。直链提前失效时（比如 403）流处理器会用它。
func ForgetDramaModel(videoID string) {
	dramaModelMu.Lock()
	delete(dramaModels, videoID)
	dramaModelMu.Unlock()
}

// DramaSource 是一集的原始片源：直链 + 解密要的密钥材料。
// 网关拿它去本地下载、解密、转码，前端从不接触这些字段。
type DramaSource struct {
	VideoID string
	URL     string
	SpadeA  string
	Kid     string
	Codec   string
	Size    int64
	Encrypt bool
	// Duration 是源片时长（秒），VVC 转码靠它算帧率。
	Duration float64
}

// GetDramaSource 取某一集的原始片源信息。
func GetDramaSource(api *appapi.AppApi, videoID, cookie string) (DramaSource, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return DramaSource{}, fmt.Errorf("video_id 不能为空")
	}
	if api == nil {
		return DramaSource{}, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	play, err := loadDramaModel(api, videoID, cookie)
	if err != nil {
		return DramaSource{}, err
	}
	return DramaSource{
		VideoID:  videoID,
		URL:      play.url,
		SpadeA:   play.spadeA,
		Kid:      play.kid,
		Codec:    play.codec,
		Size:     play.size,
		Encrypt:  play.spadeA != "",
		Duration: play.duration,
	}, nil
}
