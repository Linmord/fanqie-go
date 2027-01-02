package appapi

// serde_json::Value 宽松取值的 Go 等价：嵌套安全取值、as_i64、UTF-16 长度、段评字段铺平。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	rawImgs := arrAt(content, "image_data_list")
	if len(rawImgs) == 0 {
		rawImgs = arrAt(content, "image_data")
	}
	for _, im := range rawImgs {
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
	titleBadges := commentTitleBadges(tag)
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
	userID := fcutil.StrOf(fcutil.Or(at(user, "user_id"), at(base, "user_id"), nil))
	creatorID := commentBookAuthorUserID(c)
	bookID := strings.TrimSpace(fcutil.StrOf(at(c, "expand", "book_id")))
	platformWriter := commentHasWriterTitle(tag)
	out := map[string]any{
		"id":               fcutil.StrOf(ownID),
		"isReply":          isReply,
		"userId":           userID,
		"serviceId":        fcutil.NumJSON(serviceID),
		"liked":            fcutil.Truthy(at(c, "user_action", "user_digg")),
		"text":             text,
		"images":           commentImages(at(cm, "content")),
		"time":             fcutil.NumJSON(fcutil.Num(at(cm, "create_timestamp"))),
		"userName":         userName,
		"avatar":           httpsOf(at(base, "user_avatar")),
		"isAuthor":         fcutil.Truthy(at(tag, "is_author")),
		"isPlatformWriter": platformWriter,
		"bookId":           bookID,
		"creatorId":        creatorID,
		"isVip":            fcutil.Truthy(at(tag, "is_vip")),
		"titles":           titles,
		"titleBadges":      titleBadges,
		"sticker":          commentSticker(tag),
		"fanRankNum":       fcutil.NumJSON(fcutil.Num(at(tag, "fan_rank_num"))),
		"fanRankTitle":     strings.TrimSpace(fcutil.StrOf(at(tag, "fan_ranklist_title"))),
		"isOwner":          fcutil.Num(at(tag, "owner_type")) == 2,
		"blueVip":          fcutil.Truthy(at(tag, "is_blue_vip")),
		"officialCert":     fcutil.Truthy(at(tag, "is_official_cert")),
		"cp":               fcutil.Truthy(at(tag, "is_cp")),
		"authorReplied":    fcutil.Num(fcutil.Or(at(c, "author_reply_time"), at(c, "user_action", "author_reply_time"), at(c, "expand", "author_reply_time"))) > 0,
		"pinned":           fcutil.Num(fcutil.Or(at(c, "stick_position"), at(c, "user_action", "stick_position"), at(c, "expand", "stick_position"))) > 0,
		"diggCount":        fcutil.NumJSON(fcutil.Num(at(stat, "digg_count"))),
		"replyCount":       fcutil.NumJSON(fcutil.Num(at(stat, "reply_count"))),
		"authorLiked":      fcutil.Truthy(at(c, "user_action", "author")),
		"replyTo":          replyToName,
		"score":            fcutil.NumJSON(score),
		"scoreSuffix":      scoreSuffix,
	}
	if canDelete := at(c, "can_user_del"); canDelete != nil {
		out["canDelete"] = fcutil.Truthy(canDelete)
	}
	if creatorID != "" {
		// 榜单/段评顶层响应里的 expand.creator_id 是平台标注的本书作者用户 ID。
		// 作者身份只认这个结构化字段，不用显示名或平台作家称号猜测。
		out["isBookAuthor"] = creatorID == userID
	}
	return out
}

// parseJSONField 上游把 label/icon/intro 这类结构塞在 JSON 字符串里
func parseJSONField(v any) any {
	s := strings.TrimSpace(fcutil.StrOf(v))
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil
	}
	parsed, err := fcutil.DecodeJSON([]byte(s))
	if err != nil {
		return nil
	}
	return parsed
}

// commentTitleBadges 把 user_title_info 铺平：活动称号可以有多个，
// 文字取 label.title_text（缺省回退 zh_title），图标取 icon.icon_default_url。
func commentTitleBadges(tag any) []any {
	out := []any{}
	for _, t := range arrAt(tag, "user_title_info") {
		label := parseJSONField(at(t, "label"))
		icon := parseJSONField(at(t, "icon"))
		text := strings.TrimSpace(fcutil.StrOf(at(label, "title_text")))
		if text == "" {
			text = strings.TrimSpace(fcutil.StrOf(at(t, "zh_title")))
		}
		iconURL := httpsOf(at(icon, "icon_default_url"))
		if text == "" && iconURL == "" {
			continue
		}
		enTitle := strings.TrimSpace(fcutil.StrOf(at(t, "en_title")))
		vipLevel := ""
		if fcutil.Truthy(at(t, "is_vip_title")) {
			vipLevel = "vip"
			for _, raw := range []string{enTitle, fcutil.StrOf(at(t, "zh_title"))} {
				if strings.EqualFold(raw, "svip") {
					vipLevel = "svip"
				}
			}
		}
		badge := map[string]any{
			"text":     text,
			"enTitle":  enTitle,
			"isAuthor": fcutil.Truthy(at(t, "is_author_title")),
			"isVip":    fcutil.Truthy(at(t, "is_vip_title")),
		}
		if vipLevel != "" {
			badge["vipLevel"] = vipLevel
		}
		if iconURL != "" {
			badge["icon"] = iconURL
			if w := fcutil.Num(at(icon, "icon_width")); w > 0 {
				badge["iconWidth"] = fcutil.NumJSON(w)
			}
			if h := fcutil.Num(at(icon, "icon_height")); h > 0 {
				badge["iconHeight"] = fcutil.NumJSON(h)
			}
		}
		if bg := strings.TrimSpace(fcutil.StrOf(at(label, "bg_default_color"))); bg != "" {
			badge["bgColor"] = bg
		}
		if color := strings.TrimSpace(fcutil.StrOf(at(label, "title_default_color"))); color != "" {
			badge["color"] = color
		}
		out = append(out, badge)
	}
	return out
}

// commentSticker 对应 App u17.a.d：is_worn 且未过期（-1 表示永久）
func commentSticker(tag any) any {
	us := at(tag, "sticker")
	if !fcutil.Truthy(at(us, "is_worn")) {
		return nil
	}
	expire := int64(fcutil.Num(at(us, "expire_time")))
	if expire != -1 && expire*1000 <= time.Now().UnixMilli() {
		return nil
	}
	s := at(us, "sticker")
	name := strings.TrimSpace(fcutil.StrOf(at(s, "name")))
	url := httpsOf(at(s, "url"))
	if name == "" && url == "" {
		return nil
	}
	out := map[string]any{"name": name}
	if bg := strings.TrimSpace(fcutil.StrOf(at(s, "bg_color"))); bg != "" {
		out["bgColor"] = bg
	}
	if small := httpsOf(at(s, "small_url")); small != "" {
		out["smallUrl"] = small
	}
	if url != "" {
		out["url"] = url
	}
	if id := fcutil.Num(at(s, "id")); id != 0 {
		out["id"] = fcutil.NumJSON(id)
	}
	return out
}

func commentBookAuthorUserID(c any) string {
	id := strings.TrimSpace(fcutil.StrOf(at(c, "expand", "creator_id")))
	if id == "" || id == "0" {
		return ""
	}
	return id
}

func commentHasWriterTitle(tag any) bool {
	for _, raw := range arrAt(tag, "user_title_info") {
		if fcutil.Truthy(at(raw, "is_author_title")) {
			return true
		}
		zh := normalizeWriterTitle(fcutil.StrOf(at(raw, "zh_title")))
		en := strings.ToLower(strings.TrimSpace(fcutil.StrOf(at(raw, "en_title"))))
		if zh == "作家" || zh == "作者" || zh == "author" || en == "author" {
			return true
		}
		if strings.HasPrefix(zh, "作家lv") || strings.HasPrefix(zh, "作者lv") || strings.HasPrefix(zh, "作家ｌｖ") || strings.HasPrefix(zh, "作者ｌｖ") {
			return true
		}
		intro := jsonObject(at(raw, "intro"))
		if strings.EqualFold(fcutil.StrOf(at(intro, "title_id")), "author") {
			return true
		}
	}
	return false
}

func normalizeWriterTitle(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch {
		case r >= 'Ａ' && r <= 'Ｚ':
			r = r - 'Ａ' + 'a'
		case r >= 'ａ' && r <= 'ｚ':
			r = r - 'ａ' + 'a'
		case r >= '０' && r <= '９':
			r = r - '０' + '0'
		case r == '．':
			r = '.'
		case unicode.IsSpace(r):
			continue
		default:
			r = unicode.ToLower(r)
		}
		out.WriteRune(r)
	}
	return out.String()
}

func flattenDramaComment(c any, isReply bool) any {
	out := flattenComment(c, isReply)
	flat, ok := out.(map[string]any)
	if !ok {
		return out
	}
	cm := at(c, "common")
	if !fcutil.Truthy(cm) {
		cm = at(c, "Common")
	}
	tag := at(at(cm, "user_info"), "user_tag")
	writer := dramaCommentIsWriter(tag)
	vipLevel := dramaCommentVipLevel(tag)
	flat["isAuthor"] = writer
	flat["isWriter"] = writer
	flat["isVip"] = vipLevel != ""
	flat["vipLevel"] = vipLevel
	return flat
}

func dramaCommentIsWriter(tag any) bool {
	if fcutil.Truthy(at(tag, "is_author")) {
		return true
	}
	for _, raw := range arrAt(tag, "user_title_info") {
		if fcutil.Truthy(at(raw, "is_author_title")) {
			return true
		}
		zh := strings.ToLower(strings.TrimSpace(fcutil.StrOf(at(raw, "zh_title"))))
		en := strings.ToLower(strings.TrimSpace(fcutil.StrOf(at(raw, "en_title"))))
		if zh == "作家" || en == "author" {
			return true
		}
		intro := jsonObject(at(raw, "intro"))
		if strings.EqualFold(fcutil.StrOf(at(intro, "title_id")), "author") {
			return true
		}
	}
	return false
}

func dramaCommentVipLevel(tag any) string {
	level := ""
	for _, raw := range arrAt(tag, "user_title_info") {
		switch dramaTitleVipLevel(raw) {
		case "svip":
			return "svip"
		case "vip":
			level = "vip"
		}
	}
	if level != "" {
		return level
	}
	if fcutil.Truthy(at(tag, "is_vip")) {
		return "svip"
	}
	return ""
}

func dramaTitleVipLevel(raw any) string {
	values := []any{at(raw, "zh_title"), at(raw, "en_title")}
	intro := jsonObject(at(raw, "intro"))
	values = append(values, at(intro, "title_id"), at(intro, "title_name"))
	level := ""
	for _, v := range values {
		switch strings.ToLower(strings.TrimSpace(fcutil.StrOf(v))) {
		case "svip":
			return "svip"
		case "vip":
			level = "vip"
		}
	}
	if level != "" {
		return level
	}
	if fcutil.Truthy(at(raw, "is_vip_title")) {
		return "vip"
	}
	return ""
}

func jsonObject(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	s := strings.TrimSpace(fcutil.StrOf(v))
	if s == "" {
		return nil
	}
	parsed, err := parseJSON([]byte(s))
	if err != nil {
		return nil
	}
	m, _ := parsed.(map[string]any)
	return m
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
