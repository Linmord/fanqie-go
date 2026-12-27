package service

import (
	"encoding/json"
	"strings"
	"testing"

	"fanqie-go/internal/appapi"
)

func fixtureObj(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("fixture json error: %v", err)
	}
	m, _ := v.(map[string]any)
	if m == nil {
		t.Fatalf("fixture is not object")
	}
	return m
}

func TestNormalizeMessageCenter(t *testing.T) {
	cnt := fixtureObj(t, `{"data":{
		"total":"9","im_conversation_msg_count":"2","comment_and_at_me_count":"3",
		"topic_comment_count":"1","im_digg_count":"2","interactivation_count":"1",
		"notification_count":"2"
	}}`)
	list0 := fixtureObj(t, `{"data":{
		"horizontal":[{"type":2,"title":"评论和@","unread_count":"3"}],
		"vertical":[{"type":4,"title":"粉丝","sub_title":"新粉丝","unread_count":"1","show_unread_count":"true","timestamp":1700000000}]
	}}`)
	list2 := fixtureObj(t, `{"data":{
		"vertical":[{"type":5,"title":"系统通知","sub_title":"新公告","unread_count":"2","show_unread_count":"true","timestamp":1700000001,"count":"4"}]
	}}`)
	im := &appapi.IMConversationListResult{Groups: []appapi.IMGroup{
		{ID: "g1", Name: "群一", Avatar: "https://a/1.png", Summary: "最近消息", Time: 1700000002, Unread: 2},
		{ID: "g2", Name: "群二", Summary: "消息2", Time: 1700000003, Unread: 1},
	}}
	out := normalizeMessageCenter(cnt, list0, list2, im)
	if out.Unread.Total != 9 || out.Unread.Group != 2 || out.Unread.Comments != 3 || out.Unread.Topics != 1 || out.Unread.Likes != 2 || out.Unread.Fans != 1 || out.Unread.Notifications != 2 {
		t.Fatalf("unexpected unread: %+v", out.Unread)
	}
	if out.UGC.CommentsUnread != 3 || out.UGC.TopicsUnread != 1 || out.UGC.LikesUnread != 2 {
		t.Fatalf("unexpected ugc: %+v", out.UGC)
	}
	if out.NotificationsSummary.Title != "系统通知" || out.NotificationsSummary.Summary != "新公告" || out.NotificationsSummary.Time != 1700000001 || out.NotificationsSummary.Unread != 2 || out.NotificationsSummary.Count != 4 {
		t.Fatalf("unexpected notifications summary: %+v", out.NotificationsSummary)
	}
	if out.FansSummary.Title != "粉丝" || out.FansSummary.Unread != 1 || out.FansSummary.Time != 1700000000 {
		t.Fatalf("unexpected fans summary: %+v", out.FansSummary)
	}
	if out.GroupsSummary.Count != 2 || out.GroupsSummary.Unread != 3 || out.GroupsSummary.ConversationID != "g1" || out.GroupsSummary.Avatar != "https://a/1.png" || out.GroupsSummary.Summary != "最近消息" || out.GroupsSummary.Time != 1700000002 {
		t.Fatalf("unexpected groups summary: %+v", out.GroupsSummary)
	}
}

func TestNormalizeMessageCenterDefaults(t *testing.T) {
	out := normalizeMessageCenter(nil, nil, nil, &appapi.IMConversationListResult{})
	if out.Unread != (MessageCenterUnread{}) || out.GroupsSummary.Title != "" || out.GroupsSummary.ConversationID != "" {
		t.Fatalf("unexpected defaults: %+v", out)
	}
	if out.UGC != (MessageCenterUGC{}) || out.NotificationsSummary != (MessageSummaryCard{}) {
		t.Fatalf("unexpected card defaults: %+v", out)
	}
}

func TestNormalizeUGCListAndPaginationGuard(t *testing.T) {
	root := fixtureObj(t, `{"data":{
		"messages":[{"msg_id":"m1","title":"评论","content":{"pure_content":"不错","img":"https://a/c.png"},
			"is_new":true,"create_time":"1700000000000","jump_schema":"app://x",
			"user_info":{"base_info":{"user_name":"书友","user_avatar":"https://a/u.png"}}}],
		"has_more":true,"next_max_msg_id":"123","total":"20"
	}}`)
	out := normalizeUGCList(root, "comments", "100")
	if len(out.Items) != 1 || !out.HasMore || out.Cursor != "123" || out.Total != 20 {
		t.Fatalf("unexpected page: %+v", out)
	}
	it := out.Items[0]
	if it.Kind != "comments" || it.Title != "评论" || it.Text != "不错" || it.Cover != "https://a/c.png" || it.Time != 1700000000 || it.Unread != 1 || it.SenderName != "书友" || it.SenderAvatar != "https://a/u.png" || it.Schema != "app://x" {
		t.Fatalf("unexpected item: %+v", it)
	}
	// 同一游标再次返回 -> 不得 hasMore=true 造成死循环
	same := normalizeUGCList(root, "comments", "123")
	if same.HasMore || same.Cursor != "" {
		t.Fatalf("expected loop guard, got %+v", same)
	}
	// 空列表即使上游 has_more=true 也必须停
	empty := fixtureObj(t, `{"data":{"messages":[],"has_more":true,"next_max_msg_id":"999"}}`)
	ep := normalizeUGCList(empty, "likes", "")
	if ep.HasMore || len(ep.Items) != 0 || ep.Cursor != "" {
		t.Fatalf("unexpected empty page: %+v", ep)
	}
}

func TestNormalizeNotificationList(t *testing.T) {
	root := fixtureObj(t, `{"data":{
		"data":[{"MsgId":"n1","MsgType":"system","CreateTime":1700000000,"IsNew":true,
			"Content":{"title":"公告","content":"内容","img":"https://a/n.png"},
			"jump_schema":"app://notice","user_info":{"user_name":"官方"}}],
		"has_more":false,"total":"1"
	}}`)
	out := normalizeNotificationList(root, 0, "")
	if len(out.Items) != 1 || out.HasMore || out.Total != 1 {
		t.Fatalf("unexpected page: %+v", out)
	}
	it := out.Items[0]
	if it.ID != "n1" || it.Kind != "notifications" || it.Title != "公告" || it.Text != "内容" || it.Cover != "https://a/n.png" || it.Unread != 1 || it.SenderName != "官方" || it.Schema != "app://notice" {
		t.Fatalf("unexpected notification item: %+v", it)
	}

	// 上游 has_more=true 但没有 cursor：只返回这一页，hasMore 必须为 false
	more := fixtureObj(t, `{"data":{"data":[{"msg_id":"n2"}],"has_more":true}}`)
	mp := normalizeNotificationList(more, 5, "5")
	if mp.HasMore || mp.Cursor != "" {
		t.Fatalf("expected hasMore=false when upstream gives no cursor: %+v", mp)
	}
	// 上游提供 cursor 时透传；同一 cursor 再次请求则停止
	withCursor := fixtureObj(t, `{"data":{"data":[{"msg_id":"n3"}],"has_more":true,"next_offset":"6"}}`)
	adv := normalizeNotificationList(withCursor, 0, "")
	if !adv.HasMore || adv.Cursor != "6" {
		t.Fatalf("expected upstream cursor to be passed through, got %+v", adv)
	}
	loop := normalizeNotificationList(withCursor, 0, "6")
	if loop.HasMore || loop.Cursor != "" {
		t.Fatalf("expected loop guard on same cursor, got %+v", loop)
	}
}

func TestNormalizeCommentPageCursorPassthrough(t *testing.T) {
	root := fixtureObj(t, `{"data":{
		"common_list_info":{"cursor":"{\"session_id\":\"s1\",\"offset\":4}","has_more":true,"total":"25"},
		"data_list":[{"comment":{"comment_id":"c1","common":{
			"content":{"text":"沙发","image_data_list":[{"web_url":"https://a/i.png"}]},
			"create_timestamp":1700000000,
			"user_info":{"base_info":{"user_name":"读者","user_avatar":"https://a/r.png"}}
		},"stat":{"digg_count":5,"reply_count":2}}}]
	}}`)
	out := normalizeCommentPage(root["data"].(map[string]any), "")
	if len(out.Items) != 1 || !out.HasMore || out.Cursor != `{"session_id":"s1","offset":4}` || out.Total != 25 {
		t.Fatalf("unexpected page: %+v", out)
	}
	c := out.Items[0]
	if c.ID != "c1" || c.Text != "沙发" || c.AuthorName != "读者" || c.AuthorAvatar != "https://a/r.png" || c.Time != 1700000000 || c.LikeCount != 5 || c.ReplyCount != 2 || len(c.Images) != 1 || c.Images[0] != "https://a/i.png" {
		t.Fatalf("unexpected comment: %+v", c)
	}
	// 原样 cursor 查询返回相同 cursor -> 停止翻页
	same := normalizeCommentPage(root["data"].(map[string]any), `{"session_id":"s1","offset":4}`)
	if same.HasMore || same.Cursor != "" {
		t.Fatalf("expected loop guard on same cursor, got %+v", same)
	}
	// has_more=false 时 cursor 透传为空
	last := fixtureObj(t, `{"data":{"common_list_info":{"cursor":"{\"offset\":9}","has_more":false,"total":"1"},"data_list":[{"comment":{"comment_id":"c2","common":{"content":{"text":"end"}}}}]}}`)
	lp := normalizeCommentPage(last["data"].(map[string]any), "")
	if lp.HasMore || lp.Cursor != "" || len(lp.Items) != 1 {
		t.Fatalf("unexpected last page: %+v", lp)
	}
	// 空列表保护
	empty := fixtureObj(t, `{"data":{"common_list_info":{"cursor":"{\"offset\":99}","has_more":true,"total":"0"},"data_list":[]}}`)
	em := normalizeCommentPage(empty["data"].(map[string]any), "")
	if em.HasMore || em.Cursor != "" || len(em.Items) != 0 {
		t.Fatalf("unexpected empty comment page: %+v", em)
	}
}

func TestNormalizePlazaFeedNestedCells(t *testing.T) {
	root := fixtureObj(t, `{
		"session_id":"sess-1","next_offset":5,"has_more":true,
		"tab_item":[{"tab_type":33,"title":"广场","cell_data":[
			{"show_type":384,"cell_name":"猜你喜欢","cell_id":"7571453529408159806","cell_sub_id":"3","cell_data":[
				{"show_type":385,"cell_data":[
					{"show_type":339,
					 "post_data":[
						{"post_id":"p1","title":"帖子标题","content":"{\"materials\":[{\"type\":1,\"data\":{\"text\":\"帖子正文\"}}]}",
						 "user_info":{"user_name":"作者","user_avatar":"https://a/p.png"},
						 "reply_cnt":2,"digg_cnt":3,"create_time":1700000000000,"post_schema":"app://p1"},
						{"post_id":"p2","content":"{\"pure_content\":\"纯文本\",\"materials\":[{\"data\":{\"web_url\":\"https://a/i.png\"}}]}"}
					 ],
					 "book_group_list":[
						{"id":"g1","booklist_type":2,"title":"话题标题","desc":"话题描述","schema":"app://g1"},
						{"id":"g2","booklist_type":1,"title":"书单标题","book_list":[{"book_id":"b1","book_name":"书一","author":"作者甲","thumb_url":"https://a/b.png"}]}
					 ]},
					{"show_type":999,"post_data":[{"post_id":"ignored"}]}
				]}
			]},
			{"show_type":100,"cell_name":"活动","picture_data":[
				{"activity_id":"act-1","title":"活动","sub_title":"副标题","picture":"https://a/banner.png","url":"app://act"}
			]},
			{"show_type":100,"cell_name":"空活动"}
		]}]
	}`)
	out := normalizePlazaFeed(root)
	if out.SessionID != "sess-1" || out.NextOffset != 5 || !out.HasMore {
		t.Fatalf("unexpected pagination: %+v", out)
	}
	if len(out.Cells) != 2 {
		t.Fatalf("want 2 cells, got %d: %+v", len(out.Cells), out.Cells)
	}
	c0 := out.Cells[0]
	if c0.Name != "猜你喜欢" || len(c0.Items) != 4 {
		t.Fatalf("unexpected first cell: %+v", c0)
	}
	if c0.CellID != "7571453529408159806" || c0.CellSubID != "3" {
		t.Fatalf("unexpected cell ids: %+v", c0)
	}
	p1 := c0.Items[0]
	if p1.Type != "post" || p1.ID != "p1" || p1.Title != "帖子标题" || p1.Text != "帖子正文" || p1.AuthorName != "作者" || p1.AuthorAvatar != "https://a/p.png" || p1.ReplyCount != 2 || p1.DiggCount != 3 || p1.CreateTime != 1700000000 || p1.Schema != "app://p1" {
		t.Fatalf("unexpected post item: %+v", p1)
	}
	p2 := c0.Items[1]
	if p2.Text != "纯文本" || len(p2.Images) != 1 || p2.Images[0] != "https://a/i.png" || p2.Cover != "https://a/i.png" {
		t.Fatalf("unexpected second post: %+v", p2)
	}
	topic := c0.Items[2]
	if topic.Type != "topic" || topic.ID != "g1" || topic.Title != "话题标题" || topic.Text != "话题描述" || topic.Schema != "app://g1" {
		t.Fatalf("unexpected topic: %+v", topic)
	}
	booklist := c0.Items[3]
	if booklist.Type != "booklist" || booklist.ID != "g2" || len(booklist.Books) != 1 || booklist.Books[0].ID != "b1" || booklist.Books[0].Cover != "https://a/b.png" {
		t.Fatalf("unexpected booklist: %+v", booklist)
	}
	c1 := out.Cells[1]
	if c1.Name != "活动" || len(c1.Items) != 1 || c1.Items[0].Type != "banner" || c1.Items[0].Title != "活动" || c1.Items[0].Text != "副标题" || c1.Items[0].Cover != "https://a/banner.png" || c1.Items[0].Schema != "app://act" {
		t.Fatalf("unexpected banner cell: %+v", c1)
	}
}

func TestNormalizePlazaFeedCellViewFallback(t *testing.T) {
	root := fixtureObj(t, `{
		"session_id":"sess-fb","next_offset":12,"has_more":true,
		"cell_view":{
			"show_type":384,"cell_name":"猜你喜欢","cell_id":"7571453529408159806",
			"cell_data":[{"show_type":385,"cell_data":[
				{"show_type":339,"post_data":[{"post_id":"p-fb","title":"兜底帖子"}]}
			]}]
		}
	}`)
	out := normalizePlazaFeed(root)
	if out.SessionID != "sess-fb" || out.NextOffset != 12 || !out.HasMore {
		t.Fatalf("unexpected fallback pagination: %+v", out)
	}
	if len(out.Cells) != 1 || out.Cells[0].Name != "猜你喜欢" || len(out.Cells[0].Items) != 1 || out.Cells[0].Items[0].ID != "p-fb" {
		t.Fatalf("unexpected fallback cells: %+v", out.Cells)
	}
	if out.Cells[0].CellID != "7571453529408159806" || out.Cells[0].CellSubID != "0" {
		t.Fatalf("unexpected fallback cell ids: %+v", out.Cells[0])
	}
}

func TestNormalizePlazaFeedEmptyAndNoProgressGuard(t *testing.T) {
	empty := normalizePlazaFeed(fixtureObj(t, `{"session_id":"s","next_offset":1,"has_more":true,"tab_item":{"tab_type":33,"cell_data":[]}}`))
	if empty.HasMore || len(empty.Cells) != 0 || empty.Cells == nil {
		t.Fatalf("expected empty non-nil cells with hasMore=false, got %+v", empty)
	}
	// tab_item 数组里没有 tab_type=33 时不误选其他 tab
	wrongTab := normalizePlazaFeed(fixtureObj(t, `{"tab_item":[{"tab_type":12,"cell_data":[{"show_type":339,"post_data":[{"post_id":"x"}]}]}],"has_more":true,"next_offset":2}`))
	if len(wrongTab.Cells) != 0 || wrongTab.HasMore {
		t.Fatalf("unexpected non-plaza tab item: %+v", wrongTab)
	}
}

func TestNormalizePlazaMoreProgressGuard(t *testing.T) {
	progress := fixtureObj(t, `{"session_id":"s2","next_offset":20,"has_more":true,
		"cell_view":{"show_type":339,"cell_name":"下一页","post_data":[{"post_id":"p9","title":"新帖子"}]}}`)
	out := normalizePlazaMore(progress, "s1", 10)
	if !out.HasMore || out.NextOffset != 20 || out.SessionID != "s2" || len(out.Cells) != 1 || out.Cells[0].Items[0].ID != "p9" {
		t.Fatalf("unexpected more page: %+v", out)
	}
	// 游标不前进
	stuck := normalizePlazaMore(progress, "s1", 20)
	if stuck.HasMore {
		t.Fatalf("expected hasMore=false when nextOffset does not advance: %+v", stuck)
	}
	// 有游标但无条目
	noItems := fixtureObj(t, `{"next_offset":30,"has_more":true,"cell_view":{"show_type":339,"cell_name":"空","post_data":[]}}`)
	ni := normalizePlazaMore(noItems, "s2", 20)
	if ni.HasMore || len(ni.Cells) != 0 || ni.SessionID != "s2" || ni.NextOffset != 20 {
		t.Fatalf("unexpected empty more result: %+v", ni)
	}
	// nil 数据保留入参
	nilRes := normalizePlazaMore(nil, "keep-session", 7)
	if nilRes.HasMore || nilRes.SessionID != "keep-session" || nilRes.NextOffset != 7 || nilRes.Cells == nil {
		t.Fatalf("unexpected nil data result: %+v", nilRes)
	}
}

func TestNormalizePostDetail(t *testing.T) {
	root := fixtureObj(t, `{"data":{"mix_data":[{"data_type":1,"parent":{
		"forum":{"forum_id":"f1","common":{"title":"论坛名","cover":"https://a/f.png"},
			"expand":{"schema":"app://forum/f1"},"stat":{"discussion_count":9}}
		},"post":{
			"post_id":"p1",
			"common":{"title":"详情标题","content":{"pure_text":"详情正文","text":"fallback","image_data_list":[{"web_url":"https://a/pi.png"}]},
				"create_timestamp":1700000000,"user_info":{"base_info":{"user_name":"发帖人","user_avatar":"https://a/u.png"}}},
			"expand":{"book_list":[{"book_id":"b1","book_name":"书","author":"甲"}],"schema":"app://post/p1"},
			"stat":{"reply_count":11,"digg_count":22,"collect_count":33}
		}}]}}`)
	post, ok := normalizePostDetail(root["data"].(map[string]any), "p1")
	if !ok || post == nil {
		t.Fatal("expected post parsed")
	}
	if post.ID != "p1" || post.Title != "详情标题" || post.Text != "详情正文" || post.AuthorName != "发帖人" || post.AuthorAvatar != "https://a/u.png" || post.ReplyCount != 11 || post.DiggCount != 22 || post.CollectCount != 33 || post.CreateTime != 1700000000 || post.Schema != "app://post/p1" || post.Cover != "https://a/pi.png" {
		t.Fatalf("unexpected post: %+v", post)
	}
	if len(post.Images) != 1 || post.Images[0] != "https://a/pi.png" || len(post.Books) != 1 || post.Books[0].ID != "b1" {
		t.Fatalf("unexpected post media/books: %+v", post)
	}
	if post.ForumID != "f1" || post.ForumTitle != "论坛名" || post.ForumCover != "https://a/f.png" || post.ForumSchema != "app://forum/f1" {
		t.Fatalf("unexpected forum: %+v", post)
	}
	// 未知论坛：forumTitle 为空
	noForum := fixtureObj(t, `{"mix_data":[{"post":{"post_id":"p2","common":{"title":"无论坛","content":{"text":"正文"}}}}]}`)
	p2, ok := normalizePostDetail(noForum, "p2")
	if !ok || p2.ForumTitle != "" || p2.Title != "无论坛" {
		t.Fatalf("unexpected no-forum post: %+v", p2)
	}
	if _, ok := normalizePostDetail(fixtureObj(t, `{"mix_data":[]}`), "p3"); ok {
		t.Fatal("expected not found for empty mix_data")
	}
}
