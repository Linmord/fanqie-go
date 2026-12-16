package appapi

import (
	"encoding/json"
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

// DramaComments 取一部短剧的评论（不是弹幕）。短剧评论挂在剧集 series_id 下，
// server_channel=34 是 App 内评论列表，33 是详情页外层列表，46 是评论板。
func (a *AppApi) DramaComments(seriesID string, count int, channel int, cursor, cookie string) (any, error) {
	data, err := a.dramaCommentsData(seriesID, count, channel, cursor, cookie)
	if err != nil {
		return nil, err
	}
	return flattenDramaComments(data), nil
}

func (a *AppApi) dramaCommentsData(seriesID string, count int, channel int, cursor, cookie string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if channel <= 0 {
		channel = 34
	}
	body := map[string]any{
		"comment_source": 1,
		"comment_type":   2,
		"count":          count,
		"group_id":       seriesID,
		"group_type":     1,
		"server_channel": channel,
		"sort":           1,
		"business_param": map[string]any{
			"book_id":    seriesID,
			"need_count": false,
		},
	}
	if cursor = strings.TrimSpace(cursor); cursor != "" {
		body["cursor"] = cursor
	}
	return a.commentCall(
		fmt.Sprintf("/comment/list/%s/v1/", url.PathEscape(seriesID)),
		marshalBody(body),
		false,
		DANMAKU_COMMENT_BASE,
		cookie,
	)
}

// DramaCommentsJSON 供诊断工具输出原始 data。
func (a *AppApi) DramaCommentsJSON(seriesID string, count, channel int, cursor, cookie string) (string, error) {
	data, err := a.dramaCommentsData(seriesID, count, channel, cursor, cookie)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// flattenDramaComments 把短剧评论列表转成前端结构；短剧评论是挂在 series_id 下的
// 书籍评论，不是带时间轴的弹幕。
// RawComments is the generic comment call: source/type/group/channel are all
// caller-supplied, for episode-level playlet comments (NovelItemComment=4).
func (a *AppApi) RawComments(itemID string, source, ctype, gtype, channel, count int, cursor, cookie string) (string, error) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return "", errors.New("item_id empty")
	}
	if count <= 0 {
		count = 20
	}
	if channel <= 0 {
		channel = 34
	}
	body := map[string]any{
		"comment_source": source,
		"comment_type":   ctype,
		"count":          count,
		"group_id":       itemID,
		"group_type":     gtype,
		"server_channel": channel,
		"sort":           1,
		"business_param": map[string]any{
			"book_id":    itemID,
			"need_count": false,
		},
	}
	if cursor = strings.TrimSpace(cursor); cursor != "" {
		body["cursor"] = cursor
	}
	data, err := a.commentCall(
		fmt.Sprintf("/comment/list/%s/v1/", url.PathEscape(itemID)),
		marshalBody(body),
		false,
		DANMAKU_COMMENT_BASE,
		cookie,
	)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RawReplies is the reply-list counterpart of RawComments
// (POST /novel/commentapi/reply/list/<comment_id>/v1/).
func (a *AppApi) RawReplies(commentID, groupID string, source, ctype, gtype, channel, count int, cursor, cookie string) (string, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return "", errors.New("comment_id empty")
	}
	if count <= 0 {
		count = 20
	}
	if channel <= 0 {
		channel = 50
	}
	body := map[string]any{
		"comment_id":     commentID,
		"group_id":       groupID,
		"comment_source": source,
		"comment_type":   ctype,
		"group_type":     gtype,
		"server_channel": channel,
		"count":          count,
		"sort":           1,
		"business_param": map[string]any{
			"book_id":    groupID,
			"need_count": false,
		},
	}
	if cursor = strings.TrimSpace(cursor); cursor != "" {
		body["cursor"] = cursor
	}
	data, err := a.commentCall(
		fmt.Sprintf("/reply/list/%s/v1/", url.PathEscape(commentID)),
		marshalBody(body),
		false,
		DANMAKU_COMMENT_BASE,
		cookie,
	)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func flattenDramaComments(data any) any {
	items := []any{}
	for _, row := range arrAt(data, "data_list") {
		comment := at(row, "comment")
		if !fcutil.Truthy(comment) {
			continue
		}
		flat, _ := flattenDramaComment(comment, false).(map[string]any)
		if flat == nil || strings.TrimSpace(fcutil.StrOf(flat["text"])) == "" {
			continue
		}
		if n := fcutil.Num(at(comment, "expand", "score")); n > 0 {
			flat["score"] = fcutil.NumJSON(n)
			if s := fcutil.StrOf(at(comment, "expand", "score_suffix_text")); s != "" {
				flat["scoreSuffix"] = s
			}
		}
		items = append(items, flat)
	}
	info := at(data, "common_list_info")
	hasMore := fcutil.Truthy(at(info, "has_more"))
	if at(info, "has_more") == nil {
		hasMore = fcutil.Truthy(at(data, "has_more"))
	}
	return map[string]any{
		"items":   items,
		"cursor":  fcutil.StrOf(at(info, "cursor")),
		"hasMore": hasMore,
		"total":   fcutil.NumJSON(fcutil.Num(at(info, "total"))),
	}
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
