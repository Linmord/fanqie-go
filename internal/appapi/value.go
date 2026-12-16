package appapi

// serde_json::Value 宽松取值的 Go 等价：嵌套安全取值、as_i64、UTF-16 长度、段评字段铺平。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"fanqie-go/internal/fcutil"
)

// at 按 key 链安全下钻；缺键或中间不是对象返回 nil（等价 Rust Value 索引缺失得 Null）
func at(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// atIdx 数组下标；越界或不是数组返回 nil（等价 Rust Value 的 usize 索引）
func atIdx(v any, i int) any {
	a, ok := v.([]any)
	if !ok || i >= len(a) {
		return nil
	}
	return a[i]
}

// arrAt 按 key 链下钻后取数组；不是数组返回 nil
func arrAt(v any, keys ...string) []any {
	a, _ := at(v, keys...).([]any)
	return a
}

// asI64 只认整型 json.Number（对齐 serde as_i64 对 1.5 / 字符串返回 None）
func asI64(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil {
		return 0, false
	}
	return i, true
}

// utf16Len JS 的字符串长度按 UTF-16 码元计
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// httpsOf 头像/图片地址 http 转 https（对应 appapi.rs https_）
func httpsOf(v any) string {
	s := fcutil.StrOf(v)
	if rest, ok := strings.CutPrefix(s, "http://"); ok {
		return "https://" + rest
	}
	return s
}

// parseJSON 响应体解析（对应 appapi.rs parse_json）
func parseJSON(body []byte) (any, error) {
	v, err := fcutil.DecodeJSON(body)
	if err != nil {
		return nil, fmt.Errorf("响应不是有效 JSON：%v", err)
	}
	return v, nil
}

// commentImages 配图：web_uri 是 300 宽的缩略图，web_url 是原图；动图（image_type 2）只有一个 dynamic_url
// （对应 appapi.rs comment_images）
func commentImages(content any) any {
	items := []any{}
	for _, im := range arrAt(content, "image_data_list", "image_data") {
		url := httpsOf(fcutil.StrOf(fcutil.Or(at(im, "dynamic_url"), at(im, "web_url"), at(im, "web_uri"))))
		thumbSrc := httpsOf(fcutil.StrOf(fcutil.Or(at(im, "dynamic_url"), at(im, "web_uri"))))
		if url == "" {
			continue
		}
		thumb := thumbSrc
		if thumb == "" {
			thumb = url
		}
		items = append(items, map[string]any{
			"thumb":  thumb,
			"url":    url,
			"width":  fcutil.NumJSON(fcutil.Num(at(im, "width"))),
			"height": fcutil.NumJSON(fcutil.Num(at(im, "height"))),
		})
	}
	return items
}

// flattenComment 把服务端评论结构铺平成前端字段（对应 appapi.rs flatten_comment）
func flattenComment(c any, isReply bool) any {
	cm := at(c, "common")
	if !fcutil.Truthy(cm) {
		cm = at(c, "Common")
	}
	user := at(cm, "user_info")
	base := at(user, "base_info")
	tag := at(user, "user_tag")
	stat := at(c, "stat")
	if !fcutil.Truthy(stat) {
		stat = at(c, "Stat")
	}
	replyTo := at(c, "reply_to_user_info", "base_info")
	// 回复里的 comment_id 是它所属的一级评论，自己的 id 在 reply_id
	ownID := any(at(c, "comment_id"))
	if isReply {
		ownID = fcutil.Or(at(c, "reply_id"), at(c, "comment_id"))
	}
	if !fcutil.Truthy(ownID) {
		ownID = at(c, "comment_id")
	}
	titles := []any{}
	for _, t := range arrAt(tag, "user_title_info") {
		if zt := at(t, "zh_title"); fcutil.Truthy(zt) {
			titles = append(titles, zt)
		}
	}
	serviceID := fcutil.Num(at(cm, "service_id"))
	if serviceID == 0 {
		// 短剧评论的 service_id 与 data_type 同源（2=剧评正文 / 3=纯评分 / 4=集评），
		// 上游偶发缺失时按 data_type 兜底，回退成 1（小说段评）会导致删除短剧评论类型不符。
		switch fcutil.Num(at(c, "data_type")) {
		case 2, 3, 4:
			serviceID = fcutil.Num(at(c, "data_type"))
		default:
			serviceID = 1
		}
	}
	score := fcutil.Num(at(c, "expand", "score"))
	if score == 0 {
		score = fcutil.Num(at(c, "score"))
	}
	scoreSuffix := fcutil.StrOf(fcutil.Or(at(c, "expand", "score_suffix_text"), at(c, "score_suffix_text"), nil))
	text := any("")
	if ct := at(cm, "content", "text"); fcutil.Truthy(ct) {
		text = ct
	}
	var userName any = "番茄用户"
	if un := at(base, "user_name"); fcutil.Truthy(un) {
		userName = un
	}
	var replyToName any = ""
	if rn := at(replyTo, "user_name"); fcutil.Truthy(rn) {
		replyToName = rn
	}
	out := map[string]any{
		"id":          fcutil.StrOf(ownID),
		"isReply":     isReply,
		"userId":      fcutil.StrOf(fcutil.Or(at(user, "user_id"), at(base, "user_id"), nil)),
		"serviceId":   fcutil.NumJSON(serviceID),
		"liked":       fcutil.Truthy(at(c, "user_action", "user_digg")),
		"text":        text,
		"images":      commentImages(at(cm, "content")),
		"time":        fcutil.NumJSON(fcutil.Num(at(cm, "create_timestamp"))),
		"userName":    userName,
		"avatar":      httpsOf(at(base, "user_avatar")),
		"isAuthor":    fcutil.Truthy(at(tag, "is_author")),
		"isVip":       fcutil.Truthy(at(tag, "is_vip")),
		"titles":      titles,
		"diggCount":   fcutil.NumJSON(fcutil.Num(at(stat, "digg_count"))),
		"replyCount":  fcutil.NumJSON(fcutil.Num(at(stat, "reply_count"))),
		"authorLiked": fcutil.Truthy(at(c, "user_action", "author")),
		"replyTo":     replyToName,
		"score":       fcutil.NumJSON(score),
		"scoreSuffix": scoreSuffix,
	}
	if canDelete := at(c, "can_user_del"); canDelete != nil {
		out["canDelete"] = fcutil.Truthy(canDelete)
	}
	return out
}

// paraBusiness 段评定位参数（对应 appapi.rs para_business）
func paraBusiness(bookID string, paraIndex int64, paraText string) map[string]any {
	return map[string]any{
		"book_id":      bookID,
		"item_version": "0",
		"para_content": paraText,
		"pos_v1": map[string]any{
			"start_para_index": paraIndex,
			"end_para_index":   paraIndex,
			// JS 的 length 按 UTF-16 码元计
			"start_word_pos":    0,
			"end_word_pos":      utf16Len(paraText),
			"start_media_index": 0,
			"end_media_index":   0,
		},
	}
}
