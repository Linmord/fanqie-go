package appapi

import (
	"encoding/json"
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
	bookReviewCommentGroup  = 2 // UgcCommentGroupType.Book：书评点赞 service_id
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

// BookReviewSortModes 是书评页四种真实排序（2026-01 7.5.1 抓包确认）：
//   - all：全部，sort=1，fold_type=1
//   - latest：最新，sort=3，fold_type=0
//   - likes：最多赞，不传 sort，fold_type=0 + business_param.tag_id=888273007
//   - long：长评，不传 sort，fold_type=0 + business_param.tag_id=-5888420563323975634
const (
	bookReviewSortTagLikes = "888273007"
	bookReviewSortTagLong  = "-5888420563323975634"
)

// NormalizeBookReviewSortMode 归一化书评排序参数。
func NormalizeBookReviewSortMode(sort string) string {
	s := strings.ToLower(strings.TrimSpace(sort))
	switch s {
	case "likes", "like", "most_liked", "mostliked", "digg", "hot_like", "最多赞", "最热", "热评":
		return "likes"
	case "long", "long_review", "longreview", "长评":
		return "long"
	case "latest", "new", "newest", "time", "time_desc", "3", "最新":
		return "latest"
	default:
		return "all"
	}
}

// BookReviews 书评列表（旧签名兼容）：sort: 1 全部/热门（默认），3 最新。
// 返回 {items, cursor, hasMore, total}；cursor 原样回传 common_list_info.cursor。
func (a *AppApi) BookReviews(bookID, cursor string, sort int64, count int64, cookie string) (any, error) {
	mode := "all"
	if sort == 3 {
		mode = "latest"
	}
	return a.BookReviewsBySort(bookID, cursor, mode, count, cookie)
}

// BookReviewsBySort 按真实排序模式取书评（all/latest/likes/long）。
func (a *AppApi) BookReviewsBySort(bookID, cursor, sort string, count int64, cookie string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	mode := NormalizeBookReviewSortMode(sort)
	if count <= 0 {
		count = bookReviewDefaultCount
	}
	if count > bookReviewMaxCount {
		count = bookReviewMaxCount
	}
	data, err := a.bookReviewsDataMode(id, strings.TrimSpace(cursor), mode, count, cookie)
	if err != nil {
		return nil, err
	}
	out := parseBookReviewsData(data)
	out["sort"] = mode
	return out, nil
}

// BookReviewSorts 书评排序目录，供前端渲染筛选 chips。
func BookReviewSorts() []any {
	return []any{
		map[string]any{"key": "all", "name": "全部"},
		map[string]any{"key": "latest", "name": "最新"},
		map[string]any{"key": "likes", "name": "最多赞"},
		map[string]any{"key": "long", "name": "长评"},
	}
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
		"distNote":      "APP 7.5.1 只提供总分与点评数，未发现评分分布接口",
		"sorts":         BookReviewSorts(),
	}, nil
}

func (a *AppApi) bookReviewsData(bookID, cursor string, sort, count int64, cookie string) (any, error) {
	mode := "all"
	if sort == 3 {
		mode = "latest"
	}
	return a.bookReviewsDataMode(bookID, cursor, mode, count, cookie)
}

func (a *AppApi) bookReviewsDataMode(bookID, cursor, mode string, count int64, cookie string) (any, error) {
	foldType := 0
	tagID := ""
	switch mode {
	case "latest":
		foldType = 0
	case "likes":
		foldType = 0
		tagID = bookReviewSortTagLikes
	case "long":
		foldType = 0
		tagID = bookReviewSortTagLong
	default:
		foldType = 1
	}
	bp := map[string]any{
		"book_id":                           bookID,
		"comment_sort_debug":                false,
		"end_offset_time":                   0,
		"fold_type":                         foldType,
		"hit_interaction_data_migration_ab": false,
		"is_last_episode":                   false,
		"item_count":                        0,
		"max_item_count":                    0,
		"need_count":                        true,
		"need_danmaku_occlusion_face_data":  false,
		"outflow_comment_count":             0,
		"para_index":                        0,
		"playlet_consume_duration_ms":       0,
		"playlet_item_consume_duration_ms":  0,
		"read_item_count":                   0,
		"req_type":                          0,
		"start_offset_time":                 0,
		"tag_type":                          0,
		"playlet_item_duration":             0,
	}
	if tagID != "" {
		bp["tag_id"] = tagID
	}
	bodyMap := map[string]any{
		"aid":               AID,
		"business_param":    bp,
		"comment_source":    bookReviewCommentSource,
		"comment_type":      bookReviewCommentType,
		"compliance_status": 0,
		"count":             count,
		"group_id":          bookID,
		"group_type":        bookReviewGroupType,
		"server_channel":    bookReviewChannel,
		"cursor":            cursor,
	}
	// 最多赞/长评走 tag_id 标签，不带 sort 字段（带 sort 会被当作普通排序）。
	if mode == "all" {
		bodyMap["sort"] = 1
	} else if mode == "latest" {
		bodyMap["sort"] = 3
	}
	body := marshalBody(bodyMap)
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
	serviceID := fcutil.Num(at(cm, "service_id"))
	if serviceID == 0 {
		serviceID = bookReviewCommentGroup
	}
	expand := at(c, "expand")
	bookID := strings.TrimSpace(fcutil.StrOf(at(expand, "book_id")))
	if bookID == "" {
		bookID = strings.TrimSpace(fcutil.StrOf(at(cm, "group_id")))
	}
	bookInfo := at(expand, "book_info")
	rating := fcutil.Num(at(expand, "score"))
	if rating == 0 {
		rating = fcutil.Num(at(c, "score"))
	}
	out := map[string]any{
		"id": fcutil.StrOf(at(c, "comment_id")),
		"user": map[string]any{
			"name":   name,
			"avatar": httpsOf(at(base, "user_avatar")),
			"userId": userID,
		},
		"userId":         userID,
		"serviceId":      fcutil.NumJSON(serviceID),
		"bookId":         bookID,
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
	if rating > 0 {
		out["rating"] = fcutil.NumJSON(rating)
	}
	if fcutil.Truthy(bookInfo) {
		out["bookTitle"] = strings.TrimSpace(fcutil.StrOf(at(bookInfo, "book_name")))
		out["bookAuthor"] = strings.TrimSpace(fcutil.StrOf(at(bookInfo, "author")))
		out["bookCover"] = httpsOf(at(bookInfo, "thumb_url"))
	}
	return out
}

// BookReviewDigg 书评点赞/取消点赞（写接口）。service_id 固定为 2（Book）。
// 返回 {liked, likedCount, status}；上游重复点赞（103010）按幂等成功处理。
func (a *AppApi) BookReviewDigg(bookID, reviewID string, like bool, cookie string) (map[string]any, error) {
	bookID = strings.TrimSpace(bookID)
	reviewID = strings.TrimSpace(reviewID)
	if bookID == "" || reviewID == "" {
		return nil, errors.New("book_id 与 review_id 都不能为空")
	}
	diggType := int64(3)
	if like {
		diggType = 1
	}
	body := marshalBody(map[string]any{
		"book_id":     bookID,
		"comment_id":  reviewID,
		"digg_type":   diggType,
		"target_type": 1, // DiggTargetType.Comment
		"service_id":  bookReviewCommentGroup,
	})
	data, err := a.commentCall("/reading/ugc/novel_comment/digg/v", body, true, COMMENT_HOST, cookie)
	if err != nil {
		if like && isCommentDuplicateDiggError(err) {
			return map[string]any{"liked": true, "likedCount": int64(0), "status": "already_liked"}, nil
		}
		return nil, err
	}
	status := "ok"
	if like {
		status = "liked"
	} else {
		status = "unliked"
	}
	out := map[string]any{"liked": like, "status": status}
	if cnt, ok := diggCountFromResponse(data); ok {
		out["likedCount"] = cnt
	}
	return out, nil
}

func diggCountFromResponse(data any) (int64, bool) {
	for _, p := range [][]any{
		{data, "reply", "stat", "digg_count"},
		{data, "comment", "stat", "digg_count"},
		{data, "stat", "digg_count"},
		{data, "digg_count"},
	} {
		v := diggAtPath(data, p[1:])
		if v == nil {
			continue
		}
		if fcutil.Truthy(v) || fcutil.Num(v) > 0 {
			return int64(fcutil.Num(v)), true
		}
	}
	return 0, false
}

func diggAtPath(root any, keys []any) any {
	cur := root
	for _, k := range keys {
		key, _ := k.(string)
		if key == "" {
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[key]
	}
	return cur
}

// BookReviewReplies 书评回复列表（只读）。上游 reply/list 第一页 cursor 传空。
// 返回 {items, cursor, hasMore, total}。
func (a *AppApi) BookReviewReplies(reviewID, cursor string, count int64, cookie string) (any, error) {
	reviewID = strings.TrimSpace(reviewID)
	if reviewID == "" {
		return nil, errors.New("review_id 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	body := marshalBody(map[string]any{
		"comment_id":     reviewID,
		"comment_source": 5,
		"comment_type":   1,
		"group_type":     15,
		"count":          count,
		"cursor":         strings.TrimSpace(cursor),
	})
	data, err := a.commentCall(fmt.Sprintf("/reply/list/%s/v1/", reviewID), body, false, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	info := at(data, "comment_list_info")
	items := []any{}
	for _, raw := range arrAt(data, "reply_list") {
		if item := flattenBookReviewReply(raw); item != nil {
			items = append(items, item)
		}
	}
	cursorOut := fcutil.StrOf(at(info, "cursor"))
	if cursorOut == "" {
		cursorOut = fcutil.StrOf(at(data, "cursor"))
	}
	hasMore := at(info, "has_more")
	if hasMore == nil {
		hasMore = at(data, "has_more")
	}
	return map[string]any{
		"items":   items,
		"cursor":  cursorOut,
		"hasMore": fcutil.Truthy(hasMore),
		"total":   fcutil.NumJSON(fcutil.Num(at(info, "total"))),
	}, nil
}

// flattenBookReviewReply 把 reply_list 单条回复整形成契约字段。
func flattenBookReviewReply(raw any) map[string]any {
	if !fcutil.Truthy(raw) {
		return nil
	}
	cm := at(raw, "common")
	if !fcutil.Truthy(cm) {
		cm = at(raw, "Common")
	}
	if !fcutil.Truthy(cm) {
		return nil
	}
	contentObj := at(cm, "content")
	user := at(cm, "user_info")
	base := at(user, "base_info")
	id := fcutil.StrOf(fcutil.Or(at(raw, "reply_id"), at(cm, "comment_id"), nil))
	if id == "" {
		return nil
	}
	name := strings.TrimSpace(fcutil.StrOf(at(base, "user_name")))
	if name == "" {
		name = "番茄用户"
	}
	userID := fcutil.StrOf(fcutil.Or(at(user, "user_id"), at(base, "user_id"), nil))
	stat := at(raw, "stat")
	if !fcutil.Truthy(stat) {
		stat = at(raw, "Stat")
	}
	ua := at(raw, "user_action")
	item := map[string]any{
		"id": id,
		"user": map[string]any{
			"id":       userID,
			"userId":   userID,
			"nickname": name,
			"name":     name,
			"avatar":   httpsOf(at(base, "user_avatar")),
		},
		"userId":     userID,
		"content":    fcutil.StrOf(at(contentObj, "text")),
		"images":     commentImages(contentObj),
		"timestamp":  fcutil.NumJSON(fcutil.Num(at(cm, "create_timestamp"))),
		"liked":      fcutil.Truthy(at(ua, "user_digg")),
		"likedCount": fcutil.NumJSON(fcutil.Num(at(stat, "digg_count"))),
		"replyCount": fcutil.NumJSON(fcutil.Num(at(stat, "reply_count"))),
	}
	if replyTo := at(raw, "reply_to_user_info"); fcutil.Truthy(replyTo) {
		rb := at(replyTo, "base_info")
		rName := strings.TrimSpace(fcutil.StrOf(at(rb, "user_name")))
		rID := fcutil.StrOf(fcutil.Or(at(replyTo, "user_id"), at(rb, "user_id"), nil))
		if rName != "" || rID != "" {
			item["replyTo"] = map[string]any{"userId": rID, "nickname": rName}
		}
	}
	if v := strings.TrimSpace(fcutil.StrOf(at(raw, "reply_to_comment_id"))); v != "" && v != id {
		item["replyToCommentId"] = v
	}
	if v := strings.TrimSpace(fcutil.StrOf(at(raw, "reply_to_reply_id"))); v != "" {
		item["replyToReplyId"] = v
	}
	return item
}

// UserReviews 用户点评列表（tab_type=18 书评）；上游 commentapi/user/profile。
func (a *AppApi) UserReviews(userID, cursor string, count int64, cookie string) (any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	body := marshalBody(map[string]any{
		"comment_source":    1505,
		"target_user_id":    userID,
		"tab_type":          18,
		"count":             count,
		"cursor":            strings.TrimSpace(cursor),
		"profile_user_type": 0,
		"server_channel":    6,
	})
	data, err := a.commentCall(fmt.Sprintf("/user/profile/%s/v1/", userID), body, false, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	info := at(data, "common_list_info")
	items := []any{}
	for _, raw := range arrAt(data, "data_list") {
		c := at(raw, "comment")
		if !fcutil.Truthy(c) {
			continue
		}
		items = append(items, flattenBookReview(c))
	}
	cursorOut := fcutil.StrOf(at(info, "cursor"))
	hasMore := fcutil.Truthy(at(info, "has_more"))
	if cursorOut != "" {
		var cm map[string]any
		if err := json.Unmarshal([]byte(cursorOut), &cm); err == nil {
			if m, ok := cm["has_more"].(bool); ok && !m {
				hasMore = false
			}
		}
	}
	total := 0.0
	for _, t := range arrAt(data, "tabs") {
		if fcutil.Num(at(t, "tab_type")) == 18 {
			for _, st := range arrAt(t, "sub_tabs") {
				if n := fcutil.Num(at(st, "total")); n > 0 {
					total = n
				}
			}
			if total == 0 {
				total = fcutil.Num(at(t, "total"))
			}
		}
	}
	return map[string]any{
		"items":   items,
		"cursor":  cursorOut,
		"hasMore": hasMore,
		"total":   fcutil.NumJSON(total),
	}, nil
}
