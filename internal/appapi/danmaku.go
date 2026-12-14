package appapi

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"fanqie-go/internal/fcutil"
)

const (
	// 短剧弹幕复用评论列表接口，但官方客户端走 b 域。
	DANMAKU_COMMENT_HOST = "https://api5-normal-sinfonlineb.fqnovel.com"
	DANMAKU_COMMENT_BASE = DANMAKU_COMMENT_HOST + "/novel/commentapi"
)

// DramaDanmaku 取某一集的弹幕。startOffsetMS 和 durationMS 都是毫秒，
// 与官方 DanmakuRequestHelper 的 business_param 一致。
func (a *AppApi) DramaDanmaku(videoID, seriesID string, startOffsetMS, durationMS int64, cursor, cookie string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	seriesID = strings.TrimSpace(seriesID)
	if videoID == "" {
		return nil, errors.New("video_id 不能为空")
	}
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if startOffsetMS < 0 {
		startOffsetMS = 0
	}
	if durationMS < 0 {
		durationMS = 0
	}

	body := map[string]any{
		"business_param": map[string]any{
			"book_id":               seriesID,
			"playlet_item_duration": durationMS,
			"start_offset_time":     startOffsetMS,
		},
		"comment_source": 601,
		"comment_type":   20,
		"count":          90,
		"group_id":       videoID,
		"group_type":     30,
		"server_channel": 1000,
		"sort":           1,
	}
	if cursor = strings.TrimSpace(cursor); cursor != "" {
		body["cursor"] = cursor
	}

	data, err := a.commentCall(
		fmt.Sprintf("/comment/list/%s/v1/", url.PathEscape(videoID)),
		marshalBody(body),
		false,
		DANMAKU_COMMENT_BASE,
		cookie,
	)
	if err != nil {
		return nil, err
	}
	return flattenDramaDanmaku(data), nil
}

// flattenDramaDanmaku 把服务端弹幕结构转成播放器直接可用的扁平结构。
// offset_time 是毫秒，前端统一按秒消费。
func flattenDramaDanmaku(data any) any {
	items := []any{}
	seenIDs := map[string]bool{}
	lastTextAt := map[string]int64{}
	const duplicateWindowMS int64 = 1800
	for _, row := range arrAt(data, "data_list") {
		comment := at(row, "comment")
		if !fcutil.Truthy(comment) {
			continue
		}
		text := strings.Join(strings.Fields(fcutil.StrOf(at(comment, "common", "content", "text"))), " ")
		if text == "" {
			continue
		}
		id := fcutil.StrOf(at(comment, "comment_id"))
		if id != "" && seenIDs[id] {
			continue
		}
		offsetMS := int64(fcutil.Num(at(comment, "expand", "offset_time")))
		if prev, ok := lastTextAt[text]; ok && offsetMS >= prev && offsetMS-prev <= duplicateWindowMS {
			continue
		}
		lastTextAt[text] = offsetMS
		if id != "" {
			seenIDs[id] = true
		}
		item := map[string]any{
			"id":   id,
			"time": float64(offsetMS) / 1000,
			"text": text,
		}
		if color := fcutil.StrOf(at(comment, "common", "content", "color")); color != "" && color != "0" {
			item["color"] = color
		}
		items = append(items, item)
	}

	info := at(data, "common_list_info")
	cursor := fcutil.StrOf(at(data, "cursor"))
	if fcutil.Truthy(at(info, "cursor")) {
		cursor = fcutil.StrOf(at(info, "cursor"))
	}
	hasMore := at(info, "has_more")
	if hasMore == nil {
		hasMore = at(data, "has_more")
	}

	return map[string]any{
		"items":   items,
		"cursor":  cursor,
		"hasMore": fcutil.Truthy(hasMore),
	}
}
