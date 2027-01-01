package appapi

import (
	"errors"
	"fmt"
	"strings"

	"fanqie-go/internal/fcutil"
)

// 书评列表请求的枚举（2026-12 抓包 00980/05654 确认）：
// 段评是 comment_source=2, comment_type=1, group_type=15, chapter_id=itemID；
// 书评是 comment_source=1, comment_type=2, group_type=1, group_id=book_id。
// 排序 UgcSortEnum：SmartHot=1、TimeAsc=2、TimeDesc=3；旧抓包全部为 sort=1。
const (
	bookReviewCommentSource = 1
	bookReviewCommentType   = 2
	bookReviewGroupType     = 1
	bookReviewChannel       = 6
	bookReviewDefaultCount  = 20
	bookReviewMaxCount      = 50
)

// bookReviewCommentCall 便于单测替换网络调用；生产路径走 commentCall（新版 appsign）。
var bookReviewCommentCall = func(a *AppApi, path string, body []byte, cookie string) (any, error) {
	return a.commentCall(path, body, false, COMMENT_BASE, cookie)
}

// bookReviewBookInfo 便于单测替换详情调用；生产路径走 BookInfo。
var bookReviewBookInfo = func(a *AppApi, id string) (any, error) {
	return a.BookInfo(id)
}

// BookReviews 书评列表（只读）。sort: 1 全部/热门（默认），3 最新。
// 返回 {items, cursor, hasMore, total}；cursor 原样回传 common_list_info.cursor。
func (a *AppApi) BookReviews(bookID, cursor string, sort int64, count int64, cookie string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	if sort != 3 {
		sort = 1
	}
	if count <= 0 {
		count = bookReviewDefaultCount
	}
	if count > bookReviewMaxCount {
		count = bookReviewMaxCount
	}
	data, err := a.bookReviewsData(id, strings.TrimSpace(cursor), sort, count, cookie)
	if err != nil {
		return nil, err
	}
	return parseBookReviewsData(data), nil
}

// BookReviewSummary 书评摘要：score 取详情真实字段，点评数取书评列表 total；
// 上游未提供评分分布，dist 返回空数组且 distAvailable=false（不伪造）。
func (a *AppApi) BookReviewSummary(bookID, cookie string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	raw, err := a.bookReviewsData(id, "", 1, 1, cookie)
	if err != nil {
		return nil, err
	}
	total := fcutil.Num(at(at(raw, "common_list_info"), "total"))

	score := ""
	if info, ierr := bookReviewBookInfo(a, id); ierr == nil {
		score = strings.TrimSpace(fcutil.StrOf(at(info, "score")))
	}
	if score == "" {
		// 详情取不到时才尝试书评首条里的书分；expand.score 是用户打分，不能当书分。
		if list := arrAt(raw, "data_list"); len(list) > 0 {
			c := at(list[0], "comment")
			score = strings.TrimSpace(fcutil.StrOf(at(c, "expand", "book_info", "score")))
		}
	}
	return map[string]any{
		"score":         score,
		"total":         fcutil.NumJSON(total),
		"scoreCount":    fcutil.NumJSON(total),
		"dist":          []any{},
		"distAvailable": false,
	}, nil
}

func (a *AppApi) bookReviewsData(bookID, cursor string, sort, count int64, cookie string) (any, error) {
	body := marshalBody(map[string]any{
		"business_param": map[string]any{
			"book_id":                           bookID,
			"comment_sort_debug":                false,
			"end_offset_time":                   0,
			"hit_interaction_data_migration_ab": false,
			"is_last_episode":                   false,
			"item_count":                        0,
			"max_item_count":                    0,
			"need_count":                        false,
			"need_danmaku_occlusion_face_data":  false,
			"outflow_comment_count":             0,
			"para_index":                        0,
			"playlet_consume_duration_ms":       0,
			"playlet_item_consume_duration_ms":  0,
			"read_item_count":                   0,
			"req_type":                          0,
			"start_offset_time":                 0,
			"playlet_item_duration":             0,
		},
		"comment_source": bookReviewCommentSource,
		"comment_type":   bookReviewCommentType,
		"count":          count,
		"group_id":       bookID,
		"group_type":     bookReviewGroupType,
		"server_channel": bookReviewChannel,
		"sort":           sort,
		"cursor":         cursor,
	})
	paths := []string{
		fmt.Sprintf("/comment/list/%s/v1/", bookID),
		fmt.Sprintf("/comment/list/%s/v1", bookID),
	}
	var lastErr error
	for _, p := range paths {
		data, err := bookReviewCommentCall(a, p, body, cookie)
		if err == nil {
			return data, nil
		}
		lastErr = err
		var apiErr *commentAPIError
		if errors.As(err, &apiErr) {
			return nil, err
		}
		if strings.Contains(err.Error(), "登录已失效") {
			return nil, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("书评接口返回空响应")
	}
	return nil, lastErr
}

// parseBookReviewsData 把 comment/list 的 data 解析为统一书评页。
func parseBookReviewsData(data any) map[string]any {
	info := at(data, "common_list_info")
	items := []any{}
	for _, x := range arrAt(data, "data_list") {
		c := at(x, "comment")
		if !fcutil.Truthy(c) {
			continue
		}
		items = append(items, flattenBookReview(c))
	}
	cursor := fcutil.StrOf(at(info, "cursor"))
	if cursor == "" {
		cursor = fcutil.StrOf(at(data, "cursor"))
	}
	return map[string]any{
		"items":   items,
		"cursor":  cursor,
		"hasMore": fcutil.Truthy(at(info, "has_more")),
		"total":   fcutil.NumJSON(fcutil.Num(at(info, "total"))),
	}
}

// flattenBookReview 把服务端单条书评铺平为前端契约字段；全部来自真实响应，缺字段不报错。
func flattenBookReview(c any) map[string]any {
	cm := at(c, "common")
	if !fcutil.Truthy(cm) {
		cm = at(c, "Common")
	}
	contentObj := at(cm, "content")
	user := at(cm, "user_info")
	base := at(user, "base_info")
	name := strings.TrimSpace(fcutil.StrOf(at(base, "user_name")))
	if name == "" {
		name = "番茄用户"
	}
	userID := fcutil.StrOf(fcutil.Or(at(user, "user_id"), at(base, "user_id"), nil))
	stat := at(c, "stat")
	if !fcutil.Truthy(stat) {
		stat = at(c, "Stat")
	}
	ua := at(c, "user_action")
	authorLiked := fcutil.Truthy(at(ua, "author")) || fcutil.Truthy(at(ua, "is_author_stick"))
	return map[string]any{
		"id": fcutil.StrOf(at(c, "comment_id")),
		"user": map[string]any{
			"name":   name,
			"avatar": httpsOf(at(base, "user_avatar")),
			"userId": userID,
		},
		"content":        fcutil.StrOf(at(contentObj, "text")),
		"images":         commentImages(contentObj),
		"timestamp":      fcutil.NumJSON(fcutil.Num(at(cm, "create_timestamp"))),
		"authorLiked":    authorLiked,
		"liked":          fcutil.Truthy(at(ua, "user_digg")),
		"likedCount":     fcutil.NumJSON(fcutil.Num(at(stat, "digg_count"))),
		"replyCount":     fcutil.NumJSON(fcutil.Num(at(stat, "reply_count"))),
		"readDuration":   fcutil.NumJSON(fcutil.Num(at(stat, "read_duration"))),
		"listenDuration": fcutil.NumJSON(fcutil.Num(at(stat, "listen_duration"))),
		"readBookCount":  fcutil.NumJSON(fcutil.Num(at(stat, "read_book_count"))),
	}
}
