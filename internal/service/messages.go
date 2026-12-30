package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
)

const (
	msgCenterCacheTTL = 10 * time.Second
	convInfoCacheTTL  = 5 * time.Minute
	convInfoNegTTL    = 30 * time.Second
)

type messageCenterCacheEntry struct {
	at     time.Time
	cookie string
	data   *MessageCenterResult
}

type convInfoCacheEntry struct {
	at          time.Time
	ok          bool
	name        string
	avatar      string
	memberCount int64
	shortID     string
}

// MessageCenterResult 是 messageCenter 的返回结构。
type MessageCenterResult struct {
	Unread               MessageCenterUnread `json:"unread"`
	NotificationsSummary MessageSummaryCard  `json:"notificationsSummary"`
	GroupsSummary        GroupSummaryCard    `json:"groupsSummary"`
	FansSummary          MessageSummaryCard  `json:"fansSummary"`
	UGC                  MessageCenterUGC    `json:"ugc"`
}

type MessageCenterUnread struct {
	Total         int64 `json:"total"`
	Group         int64 `json:"group"`
	Comments      int64 `json:"comments"`
	Topics        int64 `json:"topics"`
	Likes         int64 `json:"likes"`
	Fans          int64 `json:"fans"`
	Notifications int64 `json:"notifications"`
}

type MessageSummaryCard struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Time    int64  `json:"time"`
	Unread  int64  `json:"unread"`
	Count   int64  `json:"count"`
}

type GroupSummaryCard struct {
	Title          string `json:"title"`
	Summary        string `json:"summary"`
	Time           int64  `json:"time"`
	Unread         int64  `json:"unread"`
	Count          int64  `json:"count"`
	ConversationID string `json:"conversationId"`
	Avatar         string `json:"avatar"`
}

type MessageCenterUGC struct {
	CommentsUnread int64 `json:"commentsUnread"`
	TopicsUnread   int64 `json:"topicsUnread"`
	LikesUnread    int64 `json:"likesUnread"`
}

// MessageListItem 是 messageList 的返回项。
type MessageListItem struct {
	ID             string   `json:"id"`
	Kind           string   `json:"kind"`
	Title          string   `json:"title"`
	Text           string   `json:"text"`
	SenderName     string   `json:"senderName"`
	SenderAvatar   string   `json:"senderAvatar"`
	Time           int64    `json:"time"`
	Cover          string   `json:"cover"`
	Images         []string `json:"images"`
	Unread         int64    `json:"unread"`
	ConversationID string   `json:"conversationId"`
	GroupID        string   `json:"groupId"`
	Schema         string   `json:"schema"`
}

// MessageListResult 是 messageList 的返回结构。
type MessageListResult struct {
	Items   []MessageListItem `json:"items"`
	Cursor  string            `json:"cursor"`
	HasMore bool              `json:"hasMore"`
	Total   int64             `json:"total"`
}

// ---- 宽松 JSON 取值工具 ----

func mStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	}
	return ""
}

func mMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func mSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func mInt(v any) int64 {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case string:
		s := strings.TrimSpace(t)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	case bool:
		if t {
			return 1
		}
	}
	return 0
}

func mBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case json.Number:
		n, _ := t.Int64()
		return n != 0
	case float64:
		return t != 0
	case int64:
		return t != 0
	case int:
		return t != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}

func mFirst(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func mFirstAny(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			if s, ok := v.(string); !ok || s != "" {
				return v
			}
		}
	}
	return nil
}

func mAny(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func mHTTPURL(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
			return v
		}
	}
	return ""
}

// mIsPlaceholderCoverURL 判断是否为上游统一的默认占位封面（橙色 # 图），
// 这类 URL 不代表帖子/话题真实封面，应让前端回退到文字封面或真实图片。
func mIsPlaceholderCoverURL(u string) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	if l == "" {
		return true
	}
	return strings.Contains(l, "img_unlimited_topic_v1") ||
		strings.Contains(l, "img_unlimited_topic")
}

// mRealCoverURL 返回第一个非占位、合法的 http(s) 封面地址。
func mRealCoverURL(vals ...string) string {
	for _, v := range vals {
		u := mHTTPURL(v)
		if u != "" && !mIsPlaceholderCoverURL(u) {
			return u
		}
	}
	return ""
}

func mSeconds(v any) int64 {
	n := mInt(v)
	if n <= 0 {
		return 0
	}
	if n > 1e12 {
		return n / 1000
	}
	return n
}

func mStringList(v any) []string {
	out := []string{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	switch t := v.(type) {
	case []any:
		for _, it := range t {
			switch e := it.(type) {
			case string:
				add(e)
			case map[string]any:
				add(mFirst(
					mStr(e["url"]), mStr(e["image_url"]), mStr(e["imageUrl"]),
					mStr(e["web_url"]), mStr(e["web_uri"]), mStr(e["expand_web_url"]),
					mStr(e["dynamic_url"]), mStr(e["picture"]), mStr(e["thumb_url"]),
				))
			}
		}
	case string:
		add(t)
	}
	return out
}

func mParseJSONMap(s string) map[string]any {
	s = strings.TrimSpace(s)
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return mMap(v)
}

// mContent 从 content 字段（字符串/对象）里提取标题、正文、封面与图片。
func mContent(v any) (title, text, cover string, images []string) {
	images = []string{}
	if v == nil {
		return
	}
	var cm map[string]any
	switch t := v.(type) {
	case map[string]any:
		cm = t
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return
		}
		if parsed := mParseJSONMap(s); parsed != nil {
			cm = parsed
		} else {
			text = s
			return
		}
	default:
		text = mStr(t)
		return
	}
	title = mFirst(mStr(cm["title"]), mStr(cm["content_title"]), mStr(cm["headline"]))
	// 正文优先级：pure_content / pure_text / text / content / sub_title / desc
	text = mFirst(mStr(cm["pure_content"]), mStr(cm["pure_text"]), mStr(cm["text"]), mStr(cm["content"]), mStr(cm["sub_title"]), mStr(cm["desc"]), mStr(cm["summary"]))
	if text == "" {
		if nested := mMap(cm["content"]); nested != nil {
			text = mFirst(mStr(nested["pure_content"]), mStr(nested["pure_text"]), mStr(nested["text"]))
		}
	}
	if text == "" && title == "" {
		title = mStr(cm["title"])
	}
	cover = mRealCoverURL(
		mStr(cm["img"]), mStr(cm["image"]), mStr(cm["cover"]), mStr(cm["cover_url"]),
		mStr(cm["icon"]), mStr(cm["icon_url"]), mStr(cm["image_url"]),
	)
	for _, k := range []string{"images", "image_list", "pic_list", "picture_data", "image_data_list", "image_data"} {
		if arr := cm[k]; arr != nil {
			for _, u := range mStringList(arr) {
				if !mIsPlaceholderCoverURL(u) {
					images = append(images, u)
				}
			}
		}
	}
	// 嵌套 materials
	if mats := mSlice(cm["materials"]); len(mats) > 0 {
		var parts []string
		for _, it := range mats {
			mm := mMap(it)
			if mm == nil {
				continue
			}
			dm := mMap(mm["data"])
			if dm == nil {
				dm = mm
			}
			if tx := mStr(dm["text"]); tx != "" {
				parts = append(parts, tx)
			}
			if u := mHTTPURL(mStr(dm["web_url"]), mStr(dm["expand_web_url"]), mStr(dm["dynamic_url"]), mStr(dm["web_uri"]), mStr(dm["url"])); u != "" && !mIsPlaceholderCoverURL(u) {
				images = appendUnique(images, u)
			}
		}
		if text == "" && len(parts) > 0 {
			text = strings.Join(parts, "")
		}
	}
	if cover == "" && len(images) > 0 {
		for _, u := range images {
			if real := mRealCoverURL(u); real != "" {
				cover = real
				break
			}
		}
	}
	return
}

func appendUnique(list []string, s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return list
	}
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func mUserInfo(m map[string]any, keys ...string) (name, avatar string) {
	if m == nil {
		return
	}
	for _, k := range keys {
		u := mMap(m[k])
		if u == nil {
			continue
		}
		base := mMap(u["base_info"])
		if base == nil {
			base = u
		}
		if name == "" {
			name = mFirst(mStr(base["user_name"]), mStr(base["name"]), mStr(base["nickname"]), mStr(u["user_name"]), mStr(u["name"]), mStr(u["nickname"]))
		}
		if avatar == "" {
			avatar = mHTTPURL(
				mStr(base["user_avatar"]), mStr(base["avatar"]), mStr(base["avatar_url"]), mStr(base["head_url"]), mStr(base["medium_avatar_url"]),
				mStr(u["user_avatar"]), mStr(u["avatar"]), mStr(u["avatar_url"]),
			)
		}
	}
	if name == "" {
		name = mFirst(mStr(m["author_name"]), mStr(m["sender_name"]), mStr(m["user_name"]), mStr(m["nickname"]))
	}
	if avatar == "" {
		avatar = mHTTPURL(mStr(m["author_avatar"]), mStr(m["sender_avatar"]), mStr(m["user_avatar"]), mStr(m["avatar"]))
	}
	return
}

// ---- messageCenter ----

func (s *Service) MessageCenter(refresh bool) (any, error) {
	cookie := account.GetCookieHeader()
	if !refresh {
		s.msgCacheMu.Lock()
		if c := s.msgCenterCache; c != nil && c.cookie == cookie && time.Since(c.at) < msgCenterCacheTTL {
			data := *c.data
			s.msgCacheMu.Unlock()
			return &data, nil
		}
		s.msgCacheMu.Unlock()
	}

	var wg sync.WaitGroup
	var cnt map[string]any
	var cntErr error
	var list0, list2 map[string]any
	var list0Err, list2Err error
	var imRes *appapi.IMConversationListResult
	var imErr error
	wg.Add(4)
	go func() {
		defer wg.Done()
		cnt, cntErr = s.api.MsgNewGroupCount(cookie, refresh)
	}()
	go func() {
		defer wg.Done()
		list0, list0Err = s.api.MsgGroupList(cookie, 0, refresh)
	}()
	go func() {
		defer wg.Done()
		list2, list2Err = s.api.MsgGroupList(cookie, 2, refresh)
	}()
	go func() {
		defer wg.Done()
		imRes, imErr = s.api.IMConversationList(cookie, "", 20)
	}()
	wg.Wait()

	if cntErr != nil && list0Err != nil && list2Err != nil && imErr != nil {
		return nil, fmt.Errorf("加载消息中心失败: %w", cntErr)
	}
	out := normalizeMessageCenter(cnt, list0, list2, imRes)
	if out.GroupsSummary.ConversationID != "" && (out.GroupsSummary.Summary == "" || out.GroupsSummary.Time == 0) && imRes != nil && len(imRes.Groups) > 0 {
		if summary, t, _ := s.latestMessageOfGroup(cookie, imRes.Groups[0]); summary != "" || t != 0 {
			if out.GroupsSummary.Summary == "" {
				out.GroupsSummary.Summary = summary
			}
			if out.GroupsSummary.Time == 0 {
				out.GroupsSummary.Time = t
			}
		}
	}
	s.msgCacheMu.Lock()
	s.msgCenterCache = &messageCenterCacheEntry{at: time.Now(), cookie: cookie, data: out}
	s.msgCacheMu.Unlock()
	return out, nil
}

func normalizeMessageCenter(cnt, list0, list2 map[string]any, imRes *appapi.IMConversationListResult) *MessageCenterResult {
	out := &MessageCenterResult{}
	out.Unread = MessageCenterUnread{}
	out.NotificationsSummary = MessageSummaryCard{}
	out.GroupsSummary = GroupSummaryCard{}
	out.FansSummary = MessageSummaryCard{}
	out.UGC = MessageCenterUGC{}

	// 未读汇总
	cd := mMap(cnt["data"])
	if cd == nil {
		cd = cnt
	}
	u := &out.Unread
	u.Group = mInt(mFirstAny(cd["im_conversation_msg_count"], cd["im_msg_count"], cd["group_unread_count"]))
	u.Comments = mInt(mFirstAny(cd["comment_and_at_me_count"], cd["comment_count"]))
	u.Topics = mInt(mFirstAny(cd["topic_comment_count"], cd["topic_count"]))
	u.Likes = mInt(mFirstAny(cd["im_digg_count"], cd["digg_count"], cd["praise_count"]))
	u.Fans = mInt(mFirstAny(cd["fans_count"], cd["interactivation_count"]))
	u.Notifications = mInt(mFirstAny(cd["notification_count"], cd["system_notification_count"]))
	u.Total = mInt(cd["total"])
	if u.Total == 0 {
		u.Total = u.Group + u.Comments + u.Topics + u.Likes + u.Fans + u.Notifications
	}

	// 消息分组卡片
	items := collectGroupListItems(list0, list2)
	var notifCard, fansCard map[string]any
	for _, it := range items {
		if it == nil {
			continue
		}
		switch mInt(it["type"]) {
		case 5:
			if notifCard == nil {
				notifCard = it
			}
		case 4:
			if fansCard == nil {
				fansCard = it
			}
		}
	}
	if notifCard != nil {
		out.NotificationsSummary = MessageSummaryCard{
			Title:   mStr(mFirstAny(notifCard["title"], notifCard["name"])),
			Summary: mStr(mFirstAny(notifCard["sub_title"], notifCard["summary"])),
			Time:    mSeconds(mFirstAny(notifCard["timestamp"], notifCard["time"], notifCard["msg_time"])),
			Unread:  mInt(notifCard["unread_count"]),
			Count:   mInt(mFirstAny(notifCard["count"], notifCard["msg_count"])),
		}
		if out.NotificationsSummary.Unread > 0 && out.NotificationsSummary.Count == 0 {
			out.NotificationsSummary.Count = out.NotificationsSummary.Unread
		}
		if sw, ok := notifCard["show_unread_count"]; ok && !mBool(sw) {
			out.NotificationsSummary.Unread = 0
		}
	}
	if fansCard != nil {
		out.FansSummary = MessageSummaryCard{
			Title:   mStr(mFirstAny(fansCard["title"], fansCard["name"])),
			Summary: mStr(mFirstAny(fansCard["sub_title"], fansCard["summary"])),
			Time:    mSeconds(mFirstAny(fansCard["timestamp"], fansCard["time"], fansCard["msg_time"])),
			Unread:  mInt(fansCard["unread_count"]),
		}
		if sw, ok := fansCard["show_unread_count"]; ok && !mBool(sw) {
			out.FansSummary.Unread = 0
		}
	}

	// 群聊摘要来自 IM conversation/list（摘要/时间取第一个群，与 imGroups 一致）
	if imRes != nil && len(imRes.Groups) > 0 {
		sum := int64(0)
		for _, g := range imRes.Groups {
			sum += g.Unread
		}
		first := imRes.Groups[0]
		out.GroupsSummary = GroupSummaryCard{
			Title:          "群聊",
			Summary:        first.Summary,
			Time:           first.Time,
			Unread:         sum,
			Count:          int64(len(imRes.Groups)),
			ConversationID: first.ID,
			Avatar:         first.Avatar,
		}
	}

	out.UGC = MessageCenterUGC{
		CommentsUnread: u.Comments,
		TopicsUnread:   u.Topics,
		LikesUnread:    u.Likes,
	}
	return out
}

func collectGroupListItems(lists ...map[string]any) []map[string]any {
	seen := map[string]bool{}
	var out []map[string]any
	for _, root := range lists {
		if root == nil {
			continue
		}
		d := mMap(root["data"])
		if d == nil {
			d = root
		}
		for _, key := range []string{"horizontal", "vertical", "im_mix_vertical"} {
			arr := mSlice(d[key])
			for _, it := range arr {
				m := mMap(it)
				if m == nil {
					continue
				}
				// 同一接口可能同时返回多组；按 type + title 去重，保留首次出现
				key := fmt.Sprintf("%d|%s", mInt(m["type"]), mStr(m["title"]))
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// ---- messageList ----

// MessageList 读取消息中心各 tab 列表（只读）。
func (s *Service) MessageList(kind, cursor string, count int, refresh bool) (any, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "notifications"
	}
	if count <= 0 {
		count = 20
	}
	if count > 100 {
		count = 100
	}
	cookie := account.GetCookieHeader()
	switch kind {
	case "notifications":
		offset := 0
		if c, err := strconv.Atoi(strings.TrimSpace(cursor)); err == nil && c > 0 {
			offset = c
		}
		root, err := s.api.MsgNotifications(cookie, 5, offset, count, "")
		if err != nil {
			return nil, fmt.Errorf("加载系统通知失败: %w", err)
		}
		return normalizeNotificationList(root, offset, cursor), nil
	case "comments", "topics", "likes":
		gt := map[string]int{"comments": 11, "topics": 12, "likes": 3}[kind]
		root, err := s.api.MsgUgcMessages(cookie, gt, count, strings.TrimSpace(cursor))
		if err != nil {
			return nil, fmt.Errorf("加载消息列表失败: %w", err)
		}
		return normalizeUGCList(root, kind, strings.TrimSpace(cursor)), nil
	case "fans":
		return &MessageListResult{Items: []MessageListItem{}, Cursor: "", HasMore: false, Total: 0}, nil
	case "groups":
		res, err := s.api.IMConversationList(cookie, strings.TrimSpace(cursor), count)
		if err != nil {
			return nil, fmt.Errorf("加载群聊列表失败: %w", err)
		}
		items := make([]MessageListItem, 0, len(res.Groups))
		for _, g := range res.Groups {
			g = s.enrichConversation(cookie, g, refresh)
			items = append(items, MessageListItem{
				ID:             g.ID,
				Kind:           "groups",
				Title:          g.Name,
				Text:           g.Summary,
				SenderName:     g.LatestSender,
				SenderAvatar:   g.Avatar,
				Time:           g.Time,
				Cover:          g.Avatar,
				Images:         []string{},
				Unread:         g.Unread,
				ConversationID: g.ID,
				GroupID:        g.ID,
				Schema:         "",
			})
		}
		return &MessageListResult{Items: items, Cursor: res.Cursor, HasMore: res.HasMore, Total: int64(len(items))}, nil
	default:
		return nil, fmt.Errorf("不支持的消息类型: %s", kind)
	}
}

func notificationItem(m map[string]any) MessageListItem {
	contentMap := mMap(m["Content"])
	if contentMap == nil {
		contentMap = mMap(m["content"])
	}
	if contentMap == nil {
		contentMap = m
	}
	title, text, cover, images := mContent(contentMap)
	if title == "" {
		title = mFirst(mStr(m["title"]), mStr(m["ContentTitle"]), mStr(m["msg_title"]))
	}
	if text == "" {
		text = mFirst(mStr(m["text"]), mStr(m["content_text"]), mStr(m["sub_title"]), mStr(m["desc"]))
	}
	name, avatar := mUserInfo(m, "user_info", "userInfo", "author", "from_user")
	if name == "" {
		name = mFirst(mStr(m["sender_name"]), mStr(m["from_user_name"]))
	}
	senderName := name
	unread := int64(0)
	if v := mAny(m, "IsNew", "is_new", "unread", "unread_count", "isNew"); v != nil {
		unread = mInt(v)
		if _, isBool := v.(bool); isBool && mBool(v) {
			unread = 1
		}
	}
	schema := mFirst(
		mStr(m["jump_schema"]), mStr(m["jump_bnt_schema"]), mStr(m["jumpBntSchema"]),
		mStr(m["saas_jump_schema"]), mStr(m["schema"]),
	)
	groupID := mFirst(mStr(m["group_id"]), mStr(m["groupId"]), mStr(m["relative_id"]), mStr(m["comment_id"]))
	return MessageListItem{
		ID:             mFirst(mStr(m["MsgId"]), mStr(m["msg_id"]), mStr(m["id"]), mStr(m["comment_id"])),
		Kind:           "notifications",
		Title:          title,
		Text:           text,
		SenderName:     senderName,
		SenderAvatar:   avatar,
		Time:           mSeconds(mFirstAny(m["CreateTime"], m["create_time"], m["timestamp"], m["msg_time"], m["time"])),
		Cover:          cover,
		Images:         images,
		Unread:         unread,
		ConversationID: mFirst(mStr(m["conversation_id"]), mStr(m["conversationId"])),
		GroupID:        groupID,
		Schema:         schema,
	}
}

func normalizeNotificationList(root map[string]any, offset int, inCursor string) *MessageListResult {
	d := mMap(root["data"])
	if d == nil {
		d = root
	}
	arr := mSlice(d["data"])
	if arr == nil {
		arr = mSlice(d["items"])
	}
	if arr == nil {
		arr = mSlice(d["messages"])
	}
	if arr == nil {
		arr = mSlice(d["notifications"])
	}
	items := make([]MessageListItem, 0, len(arr))
	for _, it := range arr {
		if m := mMap(it); m != nil {
			items = append(items, notificationItem(m))
		}
	}
	hasMore := mBool(d["has_more"])
	total := mInt(mFirstAny(d["total"], d["count"]))
	next := ""
	if hasMore {
		// 上游没有可透传的 cursor 时，只返回这一页，不再声称 hasMore（防止前端死循环）。
		next = strings.TrimSpace(mStr(mFirstAny(d["next_cursor"], d["next_offset"])))
		if next == "" || next == inCursor || len(items) == 0 {
			hasMore = false
			next = ""
		}
	}
	if len(items) == 0 {
		hasMore = false
		next = ""
	}
	return &MessageListResult{Items: items, Cursor: next, HasMore: hasMore, Total: total}
}

func normalizeUGCList(root map[string]any, kind, inCursor string) *MessageListResult {
	d := mMap(root["data"])
	if d == nil {
		d = root
	}
	arr := mSlice(d["messages"])
	if arr == nil {
		arr = mSlice(d["data"])
	}
	if arr == nil {
		arr = mSlice(d["items"])
	}
	items := make([]MessageListItem, 0, len(arr))
	for _, it := range arr {
		m := mMap(it)
		if m == nil {
			continue
		}
		// 兼容消息包一层 msg/message 的结构
		if inner := mMap(mFirstAny(m["msg"], m["message"])); inner != nil {
			for k, v := range m {
				if _, exists := inner[k]; !exists {
					inner[k] = v
				}
			}
			m = inner
		}
		contentRaw := mFirstAny(m["content"], m["Content"])
		title, text, cover, images := mContent(contentRaw)
		if title == "" {
			title = mFirst(mStr(m["title"]), mStr(m["comment_title"]), mStr(m["msg_title"]), mStr(m["group_title"]))
		}
		if text == "" {
			text = mFirst(mStr(m["pure_content"]), mStr(m["text"]), mStr(m["sub_title"]), mStr(m["desc"]), mStr(m["comment_text"]))
		}
		name, avatar := mUserInfo(m, "user_info", "userInfo", "from_user", "from_user_info", "author", "author_info")
		if name == "" {
			name = mFirst(mStr(m["sender_name"]), mStr(m["author_name"]), mStr(m["user_name"]))
		}
		if avatar == "" {
			avatar = mHTTPURL(mStr(m["sender_avatar"]), mStr(m["author_avatar"]), mStr(m["user_avatar"]), mStr(m["avatar"]))
		}
		if len(images) == 0 {
			for _, k := range []string{"images", "image_list", "pic_list", "pictures"} {
				if arr := mSlice(m[k]); len(arr) > 0 {
					images = append(images, mStringList(arr)...)
				}
			}
		}
		if cover == "" {
			cover = mHTTPURL(mStr(m["img"]), mStr(m["cover"]), mStr(m["icon"]), mStr(m["image_url"]), mStr(m["image"]))
		}
		if cover == "" && len(images) > 0 {
			cover = images[0]
		}
		unread := int64(0)
		if v := mAny(m, "is_new", "IsNew", "unread", "unread_count"); v != nil {
			unread = mInt(v)
			if _, isBool := v.(bool); isBool && mBool(v) {
				unread = 1
			}
		}
		schema := mFirst(
			mStr(m["jump_schema"]), mStr(m["jump_bnt_schema"]), mStr(m["saas_jump_schema"]),
			mStr(m["schema"]),
		)
		items = append(items, MessageListItem{
			ID:             mFirst(mStr(m["msg_id"]), mStr(m["MsgId"]), mStr(m["id"]), mStr(m["comment_id"]), mStr(m["group_id"])),
			Kind:           kind,
			Title:          title,
			Text:           text,
			SenderName:     name,
			SenderAvatar:   avatar,
			Time:           mSeconds(mFirstAny(m["create_time"], m["CreateTime"], m["timestamp"], m["msg_time"], m["time"])),
			Cover:          cover,
			Images:         images,
			Unread:         unread,
			ConversationID: mFirst(mStr(m["conversation_id"]), mStr(m["conversationId"])),
			GroupID:        mFirst(mStr(m["group_id"]), mStr(m["groupId"]), mStr(m["relative_id"]), mStr(m["comment_id"]), mStr(m["post_id"])),
			Schema:         schema,
		})
	}
	hasMore := mBool(d["has_more"])
	next := strings.TrimSpace(mFirst(
		mStr(d["next_cursor"]), mStr(d["cursor"]),
		zeroAsEmpty(mStr(d["next_max_msg_id"])),
	))
	if len(items) == 0 {
		return &MessageListResult{Items: []MessageListItem{}, Cursor: "", HasMore: false, Total: mInt(d["total"])}
	}
	if hasMore {
		if next == "" || next == inCursor {
			hasMore = false
			next = ""
		} else if len(arr) == 0 {
			hasMore = false
		}
	} else {
		next = ""
	}
	return &MessageListResult{Items: items, Cursor: next, HasMore: hasMore, Total: mInt(d["total"])}
}

func zeroAsEmpty(s string) string {
	s = strings.TrimSpace(s)
	if s == "0" {
		return ""
	}
	return s
}

// ---- imGroups / imMessages ----

// latestMessageOfGroup 取群最近消息作为摘要/时间/最近发言人，与 imGroups 保持一致。
func (s *Service) latestMessageOfGroup(cookie string, g appapi.IMGroup) (summary string, t int64, sender string) {
	if g.ID == "" {
		return "", 0, ""
	}
	mr, err := s.api.IMMessages(cookie, g.ID, g.ShortID, 2, 3, 0, 5, "")
	if err != nil || mr == nil || len(mr.Messages) == 0 {
		return "", 0, ""
	}
	// AppApi.IMMessages 已统一为时间升序（旧→新），最新消息在末尾。
	latest := mr.Messages[len(mr.Messages)-1]
	for i := len(mr.Messages) - 1; i >= 0; i-- {
		if strings.TrimSpace(mr.Messages[i].Text) != "" {
			latest = mr.Messages[i]
			break
		}
	}
	return latest.Text, latest.Time, latest.SenderName
}

// IMGroups 调用 IM conversation/list 并尝试补齐群名/头像/人数。
func (s *Service) IMGroups(cursor string, limit int, refresh bool) (any, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	cookie := account.GetCookieHeader()
	res, err := s.api.IMConversationList(cookie, strings.TrimSpace(cursor), limit)
	if err != nil {
		return nil, fmt.Errorf("加载群聊失败: %w", err)
	}
	for i := range res.Groups {
		g := s.enrichConversation(cookie, res.Groups[i], refresh)
		if g.Summary == "" && g.Time == 0 && g.ID != "" {
			if summary, t, sender := s.latestMessageOfGroup(cookie, g); summary != "" || t != 0 || sender != "" {
				g.Summary = summary
				g.LatestSender = sender
				g.Time = t
			}
		}
		res.Groups[i] = g
	}
	if res.Groups == nil {
		res.Groups = []appapi.IMGroup{}
	}
	if len(res.Groups) == 0 {
		res.HasMore = false
		res.Cursor = ""
	}
	return res, nil
}

func parseConvInfo(data map[string]any) (name, avatar string, memberCount int64, shortID string) {
	if data == nil {
		return
	}
	// 有些返回包在 conversation_info / con_info 下
	for _, k := range []string{"conversation_info", "con_info", "info"} {
		if sub := mMap(data[k]); sub != nil {
			data = sub
			break
		}
	}
	core := mMap(mFirstAny(data["conversation_core_info"], data["core_info"]))
	if core == nil {
		core = data
	}
	name = mFirst(mStr(core["name"]), mStr(data["name"]), mStr(data["title"]))
	avatar = mHTTPURL(mStr(core["icon"]), mStr(core["avatar"]), mStr(data["icon"]), mStr(data["avatar"]), mStr(data["icon_url"]))
	memberCount = mInt(mFirstAny(data["participants_count"], data["member_count"], data["member_num"], data["user_count"]))
	if memberCount == 0 {
		memberCount = mInt(mFirstAny(core["participants_count"], core["member_count"]))
	}
	shortID = mStr(mFirstAny(data["conversation_short_id"], core["conversation_short_id"]))
	return
}

func (s *Service) enrichConversation(cookie string, g appapi.IMGroup, refresh bool) appapi.IMGroup {
	if g.Name != "" && g.Avatar != "" && g.MemberCount > 0 {
		return g
	}
	now := time.Now()
	if !refresh && g.ID != "" {
		s.convInfoMu.Lock()
		if e, ok := s.convInfoCache[g.ID]; ok {
			ttl := convInfoCacheTTL
			if !e.ok {
				ttl = convInfoNegTTL
			}
			if now.Sub(e.at) < ttl {
				s.convInfoMu.Unlock()
				if g.Name == "" {
					g.Name = e.name
				}
				if g.Avatar == "" {
					g.Avatar = e.avatar
				}
				if g.MemberCount == 0 {
					g.MemberCount = e.memberCount
				}
				if g.ShortID == "" {
					g.ShortID = e.shortID
				}
				return g
			}
		}
		s.convInfoMu.Unlock()
	}
	data, err := s.api.UgcConversationInfo(cookie, g.ID, g.ShortID)
	entry := convInfoCacheEntry{at: now}
	if err == nil {
		entry.ok = true
		entry.name, entry.avatar, entry.memberCount, entry.shortID = parseConvInfo(data)
	}
	if g.ID != "" {
		s.convInfoMu.Lock()
		if s.convInfoCache == nil {
			s.convInfoCache = map[string]convInfoCacheEntry{}
		}
		s.convInfoCache[g.ID] = entry
		s.convInfoMu.Unlock()
	}
	if entry.ok {
		if g.Name == "" {
			g.Name = entry.name
		}
		if g.Avatar == "" {
			g.Avatar = entry.avatar
		}
		if g.MemberCount == 0 {
			g.MemberCount = entry.memberCount
		}
		if g.ShortID == "" {
			g.ShortID = entry.shortID
		}
	}
	return g
}

// IMMessages 读取指定会话的历史消息（只读）。
func (s *Service) IMMessages(conversationID, conversationShortID string, conversationType, direction int, anchorIndex int64, limit int, cursor string) (any, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil, errors.New("conversationId 不能为空")
	}
	res, err := s.api.IMMessages(account.GetCookieHeader(), conversationID, conversationShortID, conversationType, direction, anchorIndex, limit, cursor)
	if err != nil {
		return nil, fmt.Errorf("加载群聊消息失败: %w", err)
	}
	return res, nil
}
