package appapi

import (
	"errors"
	"strconv"
	"strings"
	"sync"

	"fanqie-go/internal/fcutil"
)

// BookstoreTabTypeDrama 书城「看剧」tab（App 端 tab_type=8，本机在 tab_item 里的下标是 5）。
const BookstoreTabTypeDrama = 8

const (
	// VideoDetailPath 短剧详情 + 分集列表。
	VideoDetailPath = "/bookapi/video_tab/video_detail/v1/"
	// VideoDetailPathV2 新版短剧详情，返回 video_relate_book（原著）等老接口没有的字段。
	VideoDetailPathV2 = "/novel/player/video_detail/v1/"
	// VideoModelPath 单集播放信息（mp4 直链藏在 data.video_model 这个 JSON 字符串里）。
	VideoModelPath = "/bookapi/video_tab/video_model/v1/"
	// VideoModelPathV2 新版单集播放信息，支持 need_all_video_definition 请求多档清晰度。
	VideoModelPathV2 = "/novel/player/video_model/v1/"
	// VideoContentTypeDrama 短剧的内容类型，App 端固定 1004。
	VideoContentTypeDrama = 1004
	// DramaActionSetPath 短剧分集点赞/取消点赞。
	DramaActionSetPath = "/reading/ugc/action/set/v1/"
)

// PLAYER_HOST 新版播放 RPC 的部署域名；a/b/c 三个入口实测都可用，固定 b 减少漂移。
const PLAYER_HOST = "https://api5-normal-sinfonlineb.fqnovel.com"

// IsDramaInfo 判断一份书目数据其实是短剧，而不是可阅读的小说。
//
// 旧版把短剧 series_id 当普通书加进小说书架后，multidetail / BookInfo 仍会返回
// 一份「书」：word_number=0、最新章节叫「第N集」，正文接口则是一段带 vid /
// video_size 的 JSON。genre=205 是番茄给短剧的专用分类；app_record_number 里的
// 「网微剧备字」是更直接的备案信号。两项任一命中即可，最后再用「0 字 + 第N集」
// 兜底，避免个别短剧没有 genre。
func IsDramaInfo(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "genre"))) == "205" {
		return true
	}
	if strings.Contains(fcutil.StrOf(at(m, "app_record_number")), "网微剧备字") {
		return true
	}
	if strings.TrimSpace(fcutil.StrOf(at(m, "book_type"))) != "0" {
		return false
	}
	latest := strings.TrimSpace(fcutil.StrOf(at(m, "last_chapter_title")))
	return strings.TrimSpace(fcutil.StrOf(at(m, "word_number"))) == "0" &&
		strings.HasSuffix(latest, "集")
}

// DramaFeed 拉书城「看剧」tab 的短剧流，返回原始 JSON 文本。
//
// 这一页是无限流而不是分页列表：offset 传 >0 会报 101116 SERVICE_ERROR，
// 换一批只能动 unlimited_short_series_next_offset；每次固定回 6 张卡，
// 想凑满一屏要自己循环几次 nextOffset 再去重。
func (a *AppApi) DramaFeed(tabIndex, nextOffset int, cookie string) (string, error) {
	if nextOffset < 0 {
		nextOffset = 0
	}
	extra := [][2]string{
		{"tab_type", strconv.Itoa(BookstoreTabTypeDrama)},
		{"tab_index", strconv.Itoa(tabIndex)},
		{"offset", "0"},
		{"stream_count", "10"},
		{"client_req_type", "1"},
		{"ecom_page_name", "bookmall"},
		// 无限流三件套：少了它们服务端只给第一屏，翻不动
		{"client_fetch_unlimited_mode", "1"},
		{"unlimited_short_series_change_type", "1"},
		{"unlimited_short_series_next_offset", strconv.Itoa(nextOffset)},
		{"version_code", "73932"},
		{"version_name", "7.3.9.32"},
		{"os_version", "15"},
		{"resolution", "1080*2460"},
		{"dpi", "440"},
		{"language", "zh"},
		{"region", "CN"},
	}
	return a.CellChange(BookmallTabPath, extra, cookie)
}

// VideoSeries 取短剧详情（含全部分集）。fromVID 传进来那集的 vid 时，服务端会连推荐位一起调整。
func (a *AppApi) VideoSeries(seriesID, fromVID, cookie string) (string, error) {
	extra := [][2]string{
		{"video_series_id", seriesID},
		{"vs_id_type", "1"},
		{"content_type", strconv.Itoa(VideoContentTypeDrama)},
		{"source", "1"},
	}
	if fromVID != "" {
		extra = append(extra, [2]string{"from_video_id", fromVID})
	}
	return a.CellChange(VideoDetailPath, extra, cookie)
}

// VideoSeriesV2 用新版 POST 接口取短剧详情。contentType 为空时按真人剧 1 请求；
// 漫剧/AI 剧应传卡片上的 content_type（目前实测 1004）。
func (a *AppApi) VideoSeriesV2(seriesID, fromVID string, contentType int, cookie string) (string, error) {
	return a.VideoSeriesV2Host(seriesID, fromVID, contentType, PLAYER_HOST, cookie)
}

// VideoSeriesV2Host 允许临时指定 host，便于确认新版 RPC 的部署域名。
func (a *AppApi) VideoSeriesV2Host(seriesID, fromVID string, contentType int, host, cookie string) (string, error) {
	body := videoSeriesV2Body(seriesID, fromVID, contentType)
	if host == "" {
		host = PLAYER_HOST
	}
	return a.PostAPPBase(host, VideoDetailPathV2, nil, marshalBody(body), cookie)
}

// DramaLike 给短剧当前分集点赞或取消点赞（object_type=6 为 Item，action_type=3/4）。
func (a *AppApi) DramaLike(videoID string, like bool, cookie string) error {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return errors.New("video_id 不能为空")
	}
	actionType := 4
	if like {
		actionType = 3
	}
	body := marshalBody(map[string]any{
		"object_id":       videoID,
		"object_type":     6,
		"action_type":     actionType,
		"action_category": 1,
	})
	_, err := a.PostAPPBase(COMMENT_HOST, DramaActionSetPath, nil, body, cookie)
	if err != nil && like && isDramaLikeDuplicateError(err) {
		return nil
	}
	return err
}

func isDramaLikeDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "DIGG_DUPLICATE_ADD_ERROR")
}

func videoSeriesV2Body(seriesID, fromVID string, contentType int) map[string]any {
	if contentType <= 0 {
		contentType = 1
	}
	body := map[string]any{
		"series_id":    seriesID,
		"content_type": contentType,
		"biz_param": map[string]any{
			"video_id_type":             1,
			"source":                    5,
			"detail_page_version":       1,
			"disable_video_relate_book": false,
		},
	}
	if fromVID != "" {
		body["biz_param"].(map[string]any)["from_video_id"] = fromVID
	}
	return body
}

type VideoSeriesV2BatchResult struct {
	Raw string
	Err error
}

// VideoSeriesV2Batch 并发取多部短剧详情，跳过全局 1 秒节流。
// 供「其他改编」批量探活使用；并发有上限，空响应仍走统一恢复流程。
func (a *AppApi) VideoSeriesV2Batch(seriesIDs []string, cookie string, concurrency int) map[string]VideoSeriesV2BatchResult {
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
	out := make(map[string]VideoSeriesV2BatchResult, len(ids))
	if len(ids) == 0 {
		return out
	}
	if concurrency <= 0 {
		concurrency = 6
	}
	if concurrency > 8 {
		concurrency = 8
	}
	results := make([]VideoSeriesV2BatchResult, len(ids))
	jobs := make(chan int, len(ids))
	for i := range ids {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for worker := 0; worker < concurrency && worker < len(ids); worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				seriesID := ids[index]
				body := marshalBody(videoSeriesV2Body(seriesID, "", 0))
				raw, err := a.withEmptyRecovery(func() (string, error) {
					return a.postAPPOnceMode(PLAYER_HOST, VideoDetailPathV2, nil, body, cookie, false)
				})
				results[index] = VideoSeriesV2BatchResult{Raw: raw, Err: err}
			}
		}()
	}
	wg.Wait()
	for i, id := range ids {
		out[id] = results[i]
	}
	return out
}

// VideoPlay 取某一集的播放信息。返回的 data.video_model 是 JSON 字符串，调用方要二次解析。
func (a *AppApi) VideoPlay(videoID, cookie string) (string, error) {
	extra := [][2]string{
		{"video_id", videoID},
		{"content_type", strconv.Itoa(VideoContentTypeDrama)},
		// 不带这个开关只回一路 720p；带上才会给 360/480/540/720/1080 全档。
		{"need_all_video_definition", "1"},
	}
	return a.withEmptyRecovery(func() (string, error) {
		return a.legacyCellChangeOnce(VideoModelPath, extra, cookie)
	})
}

// VideoPlayOnce 只发一次旧播放信息请求，不做空响应退避/换设备重试。
// 用于官网公开通道明确不放开某一集时的快速兜底：老链路还能用就拿到，不能用也立刻失败。
func (a *AppApi) VideoPlayOnce(videoID, cookie string) (string, error) {
	extra := [][2]string{
		{"video_id", videoID},
		{"content_type", strconv.Itoa(VideoContentTypeDrama)},
		{"need_all_video_definition", "1"},
	}
	return a.legacyCellChangeOnce(VideoModelPath, extra, cookie)
}

// VideoPlayV2Host 用新版 POST 接口取播放信息。allDefinitions=true 时请求全部清晰度，
// 用于确认 App 是否真的下发多路；实际更新后的片源仍只取首选一路。
func (a *AppApi) VideoPlayV2Host(videoID string, contentType int, allDefinitions bool, host, cookie string) (string, error) {
	body := map[string]any{
		"video_id": videoID,
		"biz_param": map[string]any{
			"video_platform":            3,
			"need_all_video_definition": allDefinitions,
			"need_mp4_align":            allDefinitions,
			"use_os_player":             false,
			"video_id_type":             0,
			"device_level":              3,
		},
	}
	if contentType > 0 {
		body["content_type"] = contentType
	}
	if host == "" {
		return a.PostAPP(VideoModelPathV2, nil, marshalBody(body), cookie)
	}
	return a.PostAPPBase(host, VideoModelPathV2, nil, marshalBody(body), cookie)
}
