package appapi

import (
	"strconv"
	"strings"

	"fanqie-go/internal/fcutil"
)

// BookstoreTabTypeDrama 书城「看剧」tab（App 端 tab_type=8，本机在 tab_item 里的下标是 5）。
const BookstoreTabTypeDrama = 8

const (
	// VideoDetailPath 短剧详情 + 分集列表。
	VideoDetailPath = "/bookapi/video_tab/video_detail/v1/"
	// VideoModelPath 单集播放信息（mp4 直链藏在 data.video_model 这个 JSON 字符串里）。
	VideoModelPath = "/bookapi/video_tab/video_model/v1/"
	// VideoContentTypeDrama 短剧的内容类型，App 端固定 1004。
	VideoContentTypeDrama = 1004
)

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

// VideoPlay 取某一集的播放信息。返回的 data.video_model 是 JSON 字符串，调用方要二次解析。
func (a *AppApi) VideoPlay(videoID, cookie string) (string, error) {
	extra := [][2]string{
		{"video_id", videoID},
		{"content_type", strconv.Itoa(VideoContentTypeDrama)},
	}
	return a.CellChange(VideoModelPath, extra, cookie)
}
