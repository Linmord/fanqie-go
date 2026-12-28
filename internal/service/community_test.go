package service

import (
	"errors"
	"strings"
	"testing"
)

func TestCommunityFeedHotTopics642(t *testing.T) {
	// 真实响应：顶层 next_offset/has_more 是误导值，分页元数据位于嵌套 384/643 cell。
	data := fixtureObj(t, `{
		"tab_item":[{"tab_type":40,"session_id":"sess-A","next_offset":2,"has_more":false,"version_tag":"vt-1","bookstore_id":"9001",
			"cell_data":[{"show_type":642,"cell_id":"999","cell_sub_id":"0","topic_data":[
				{"topic_id":"7300000000000000001","title":"匿名热议题一","heat_text":"1.2万热度","comment_count":"34","label":"热议","url":"https://example.test/topic/1",
				 "book_rank_list":[{"book_id":"7000000000000000002","book_name":"匿名书卡","author":"作者甲","thumb_url":"https://example.test/c.jpg","score":"9.2","category":"悬疑","creation_status":"完结","read_cnt_short_sub_text":"10万人在读"}]},
				{"topic_desc":{"topic_id":"7300000000000000001","topic_title":"匿名热议题一"},"heat_text":"重复项应去重"},
				{"topic_id":"7300000000000000003","title":"匿名热议题二","heat_text":"886","comment_count":12}
			]},
			{"show_type":384,"cell_id":"111","cell_sub_id":"0","has_more":true,"next_offset":10,"algo":3,"cell_data":[]}]},
			{"tab_type":41,"cell_data":[{"show_type":644,"post_data":[{"post_id":"1","title":"其他tab不应混入"}]}]}
		]}`)
	out := normalizeCommunityTabFeed(data, "common", communityTabCommon)
	if out.Tab != "common" || out.TabType != 40 || len(out.Tabs) != 4 || out.Tabs[0].Tab != "common" || out.Tabs[1].TabType != 41 {
		t.Fatalf("unexpected tab meta: %+v", out)
	}
	if len(out.HotTopics) != 2 {
		t.Fatalf("hotTopics want 2 (dedup), got %d: %+v", len(out.HotTopics), out.HotTopics)
	}
	ht := out.HotTopics[0]
	if ht.TopicID != "7300000000000000001" || ht.Title != "匿名热议题一" || ht.HeatText != "1.2万热度" || ht.CommentCount != 34 || ht.Label != "热议" || !strings.Contains(ht.URL, "/topic/1") {
		t.Fatalf("unexpected hot topic: %+v", ht)
	}
	if len(ht.Books) != 1 || ht.Books[0].ID != "7000000000000000002" || ht.Books[0].Title != "匿名书卡" || ht.Books[0].Score != 9.2 || ht.Books[0].Status != "完结" || ht.Books[0].ReadCountText != "10万人在读" {
		t.Fatalf("unexpected hot topic books: %+v", ht.Books)
	}
	if out.HotTopics[1].TopicID != "7300000000000000003" || out.HotTopics[1].CommentCount != 12 || len(out.HotTopics[1].Books) != 0 {
		t.Fatalf("unexpected second hot topic: %+v", out.HotTopics[1])
	}
	if len(out.Items) != 0 {
		t.Fatalf("642 should not yield cards, got %d", len(out.Items))
	}
	if out.Cursor.SessionID != "sess-A" || out.Cursor.Offset != 10 || out.Cursor.CellID != "111" || out.Cursor.CellSubID != "0" || out.Cursor.VersionTag != "vt-1" || out.Cursor.AlgoType != 3 || out.Cursor.BookstoreID != "9001" {
		t.Fatalf("unexpected cursor: %+v", out.Cursor)
	}
	// 没有 items 时 hasMore 必须为 false
	if out.HasMore {
		t.Fatal("hasMore must be false when items empty")
	}
}

func TestCommunityFeedPosts644AndNormal100(t *testing.T) {
	data := fixtureObj(t, `{
		"tab_item":{"tab_type":42,"session_id":"sess-B",
			"cell_data":[
				{"show_type":384,"cell_id":"222","cell_sub_id":"5","has_more":true,"next_offset":20,"algo":4,"cell_data":[
				{"show_type":644,"post_data":[
					{"post_id":"7300000000000000101","post_type":2,"title":"匿名帖子标题","content":"{\"title\":\"内嵌标题\",\"pure_content\":\"内嵌正文\"}","pure_content":"纯文本正文","create_time":1700000000,
					 "user_info":{"base_info":{"user_name":"匿名用户甲","user_avatar":"https://example.test/a.png"}},
					 "digg_cnt":"15","reply_cnt":7,"favorite_cnt":3,"tags":[{"tag_name":"悬疑"},{"tag_name":"书评"},{"tag_name":"悬疑"}],
					 "forum":{"forum_id":"8001","forum_name":"匿名圈子"},
					 "book_card":[{"book_id":"7001","book_name":"卡片书","author":"作者乙","score":8.5,"cover_url":"https://example.test/b.jpg","category":"都市","creation_status":"连载","read_cnt_short_sub_text":"2万在读","abstract":"摘要"}],
					 "images":["https://example.test/i1.jpg","https://example.test/i2.jpg"]},
					{"post_id":"7300000000000000101","title":"重复帖子应去重"}
				]},
				{"show_type":100,"cell_data":[{"show_type":100,"post_data":[
					{"post_id":"7300000000000000102","title":"多图流帖子","content":"普通正文","user_info":{"user_name":"匿名用户乙"},"cover_url":"https://example.test/c1.jpg"}
				]}],"picture_data":[{"title":"活动banner应忽略"}]}
			]}]}}`)
	out := normalizeCommunityTabFeed(data, "talk", communityTabTalk)
	if len(out.Items) != 2 {
		t.Fatalf("want 2 cards, got %d: %+v", len(out.Items), out.Items)
	}
	card := out.Items[0]
	if card.Type != "post" || card.ID != "7300000000000000101" || card.PostType != 2 || card.Title != "匿名帖子标题" {
		t.Fatalf("unexpected post card head: %+v", card)
	}
	if card.Text != "纯文本正文" || card.AuthorName != "匿名用户甲" || card.AuthorAvatar != "https://example.test/a.png" {
		t.Fatalf("unexpected post card text/author: %+v", card)
	}
	if card.ReplyCount != 7 || card.DiggCount != 15 || card.CollectCount != 3 || card.Time != 1700000000 {
		t.Fatalf("unexpected post counts: %+v", card)
	}
	if len(card.Tags) != 2 || card.Tags[0] != "悬疑" || card.Tags[1] != "书评" {
		t.Fatalf("unexpected tags: %+v", card.Tags)
	}
	if card.ForumID != "8001" || card.ForumTitle != "匿名圈子" {
		t.Fatalf("unexpected forum: %+v", card)
	}
	if len(card.Books) != 1 || card.Books[0].ID != "7001" || card.Books[0].Title != "卡片书" || card.Books[0].Cover != "https://example.test/b.jpg" {
		t.Fatalf("unexpected card books: %+v", card.Books)
	}
	if len(card.Images) != 2 || card.Cover != "https://example.test/c1.jpg" && card.Cover == "" {
		t.Fatalf("unexpected images/cover: cover=%q images=%+v", card.Cover, card.Images)
	}
	second := out.Items[1]
	if second.ID != "7300000000000000102" || second.Title != "多图流帖子" || second.Text != "普通正文" {
		t.Fatalf("unexpected normal flow card: %+v", second)
	}
	for _, it := range out.Items {
		if strings.Contains(it.Title, "banner") || strings.Contains(it.Title, "重复") {
			t.Fatalf("banner/duplicate leaked: %+v", it)
		}
	}
	if !out.HasMore || out.Cursor.Offset != 20 || out.Cursor.CellID != "222" || out.Cursor.CellSubID != "5" || out.Cursor.AlgoType != 4 {
		t.Fatalf("unexpected cursor/hasMore: %+v hasMore=%v", out.Cursor, out.HasMore)
	}
}

func TestCommunityFeedContainer643Booklist(t *testing.T) {
	data := fixtureObj(t, `{
		"tab_item":[{"tab_type":43,"cell_data":[
			{"show_type":643,"cell_id":"333","cell_sub_id":"2","has_more":true,"next_offset":10,"book_group_list":[
				{"id":"9101","booklist_type":1,"title":"匿名书单","desc":"书单简介","cover":"https://example.test/bl.jpg",
				 "user_info":{"nickname":"书单主"},"reply_count":4,"digg_count":9,"favorite_count":6,"create_time":1700000100,
				 "category_tags":["都市"],"book_list":[{"book_id":"7002","book_name":"书单一","author":"作者丙"}]},
				{"id":"9102","booklist_type":2,"title":"匿名话题单","desc":"话题简介"},
				{"post_id":"5151"},
				{"id":"5151","post_id":"5151","title":"","desc":""},
				{"id":"9101","title":"重复书单"}
			],
			 "cell_data":[{"show_type":644,"post_data":[{"post_id":"5151","title":"容器内嵌帖子","content":"内嵌"}]}]}
		]}]}`)
	out := normalizeCommunityTabFeed(data, "creation", communityTabCreation)
	// 643 内嵌 644 通过 link_type 遍历；本实现会在容器 cell_data 中找到帖子
	if len(out.Items) != 3 {
		t.Fatalf("want 3 cards (2 booklists + nested post), got %d: %+v", len(out.Items), out.Items)
	}
	bl := out.Items[0]
	if bl.Type != "booklist" || bl.ID != "9101" || bl.Title != "匿名书单" || bl.Text != "书单简介" || bl.AuthorName != "书单主" {
		t.Fatalf("unexpected booklist card: %+v", bl)
	}
	if bl.ReplyCount != 4 || bl.DiggCount != 9 || bl.CollectCount != 6 || bl.Time != 1700000100 {
		t.Fatalf("unexpected booklist counts: %+v", bl)
	}
	if len(bl.Books) != 1 || bl.Books[0].ID != "7002" || bl.Books[0].Title != "书单一" {
		t.Fatalf("unexpected booklist books: %+v", bl.Books)
	}
	if len(bl.Tags) != 1 || bl.Tags[0] != "都市" {
		t.Fatalf("unexpected booklist tags: %+v", bl.Tags)
	}
	if out.Items[1].Type != "topic" || out.Items[1].ID != "9102" {
		t.Fatalf("unexpected topic-type booklist: %+v", out.Items[1])
	}
	if out.Items[2].Type != "post" || out.Items[2].ID != "5151" {
		t.Fatalf("unexpected nested post: %+v", out.Items[2])
	}
	if !out.HasMore || out.Cursor.CellID != "333" || out.Cursor.CellSubID != "2" || out.Cursor.Offset != 10 {
		t.Fatalf("unexpected cursor/hasMore: %+v hasMore=%v", out.Cursor, out.HasMore)
	}
}

func TestCommunityFeedEmptyAndUnknownShowType(t *testing.T) {
	data := fixtureObj(t, `{"tab_item":[{"tab_type":40,"has_more":true,"next_offset":10,"cell_data":[{"show_type":999,"cell_id":"1"}]}]}`)
	out := normalizeCommunityTabFeed(data, "common", communityTabCommon)
	if len(out.Items) != 0 || len(out.HotTopics) != 0 {
		t.Fatalf("expected empty items/hotTopics, got %+v", out)
	}
	if out.HasMore {
		t.Fatal("empty feed must report hasMore=false")
	}
	if out.Tabs == nil || out.Items == nil || out.HotTopics == nil {
		t.Fatal("nil slices leak to JSON")
	}
	empty := normalizeCommunityTabFeed(nil, "common", 40)
	if len(empty.Items) != 0 || empty.HasMore || empty.Tab != "common" {
		t.Fatalf("nil data should produce empty result: %+v", empty)
	}
	// tab 未命中时也要返回 tab 定义
	other := normalizeCommunityTabFeed(fixtureObj(t, `{"tab_item":[{"tab_type":41,"cell_data":[]}]}`), "common", 40)
	if len(other.Items) != 0 || other.HasMore {
		t.Fatalf("mismatched tab should be empty: %+v", other)
	}
}

func TestCommunityCellChangePaginationGuards(t *testing.T) {
	cursor := CommunityFeedCursor{Offset: 10, SessionID: "sess", CellID: "100", CellSubID: "0", VersionTag: "v", AlgoType: 1, BookstoreID: "9"}
	post := func(id string) map[string]any {
		return map[string]any{"post_id": id, "title": "翻页帖子", "content": "正文"}
	}
	cases := []struct {
		name        string
		data        map[string]any
		wantItems   int
		wantHasMore bool
		wantOffset  int64
		wantSession string
	}{
		{"normal next", map[string]any{"has_more": true, "next_offset": 20, "session_id": "sess", "cell_view": map[string]any{"show_type": 644, "cell_id": "200", "post_data": []any{post("p1"), post("p2")}}}, 2, true, 20, "sess"},
		{"no more", map[string]any{"has_more": false, "next_offset": 20, "cell_view": map[string]any{"show_type": 644, "post_data": []any{post("p1")}}}, 1, false, 20, "sess"},
		{"next offset zero", map[string]any{"has_more": true, "next_offset": 0, "cell_view": map[string]any{"show_type": 644, "post_data": []any{post("p1")}}}, 1, false, 0, "sess"},
		{"next offset same", map[string]any{"has_more": true, "next_offset": 10, "cell_view": map[string]any{"show_type": 644, "post_data": []any{post("p1")}}}, 1, false, 10, "sess"},
		{"empty items", map[string]any{"has_more": true, "next_offset": 20, "cell_view": map[string]any{"show_type": 644, "post_data": []any{}}}, 0, false, 20, "sess"},
		{"nil cell view", map[string]any{"has_more": true, "next_offset": 20}, 0, false, 20, "sess"},
	}
	for _, tc := range cases {
		out := normalizeCommunityCellPage(tc.data, cursor)
		if len(out.Items) != tc.wantItems {
			t.Fatalf("%s: items got %d want %d", tc.name, len(out.Items), tc.wantItems)
		}
		if out.HasMore != tc.wantHasMore {
			t.Fatalf("%s: hasMore got %v want %v (cursor=%+v)", tc.name, out.HasMore, tc.wantHasMore, out.Cursor)
		}
		if out.Cursor.Offset != tc.wantOffset {
			t.Fatalf("%s: offset got %d want %d", tc.name, out.Cursor.Offset, tc.wantOffset)
		}
		if out.Cursor.SessionID != tc.wantSession {
			t.Fatalf("%s: session got %q want %q", tc.name, out.Cursor.SessionID, tc.wantSession)
		}
	}
	normal := normalizeCommunityCellPage(cases[0].data, cursor)
	// 客户端 LoadMore 保留入参 cell_id（不被响应内 cell_view 覆盖）。
	if normal.Cursor.CellID != "100" || normal.Cursor.CellSubID != "0" || normal.Cursor.VersionTag != "v" || normal.Cursor.BookstoreID != "9" || normal.Cursor.AlgoType != 1 {
		t.Fatalf("cursor fields not carried over: %+v", normal.Cursor)
	}
}

func TestCommunityPostDetailBooksAndForum(t *testing.T) {
	data := fixtureObj(t, `{
		"post_id":"7300000000000000201","post_type":1,"title":"详情标题","content":"{\"pure_content\":\"富文本正文\",\"images\":[\"https://example.test/p1.jpg\"]}",
		"pure_content":"纯文本","create_time":1700000200,"user_info":{"base_info":{"user_name":"详情作者","user_avatar":"https://example.test/pa.png"}},
		"digg_cnt":"21","reply_cnt":8,"favorite_cnt":5,"forwarded_count":2,
		"tags":["悬疑","长评"],"images":["https://example.test/p2.jpg"],
		"book_card":[{"book_id":"7101","book_name":"详情书卡","author":"作者A","thumb_url":"https://example.test/bk.jpg","score":"9.5","category":"悬疑","creation_status":"完结","read_cnt_short_sub_text":"30万在读","abstract":"书卡摘要"}],
		"relate_info_list":[{"book_info":{"book_id":"7199","book_name":"不应覆盖book_card"}}],
		"forum":{"forum_id":"8201","forum_name":"详情圈子","title_suffix":"圈子","cover_url":"https://example.test/fc.jpg","stat":{"join_count":12,"DiscussionCount":33,"ShowPV":456,"last_update_time":1700000300}},
		"topic":{"topic_id":"7300000000000000202","title":"关联话题","comment_count":9,"forum_id":"8201"},
		"topic_id":"7300000000000000202"
	}`)
	post, ok := normalizeCommunityPostDetail(data, "fallback-id")
	if !ok {
		t.Fatal("expected post detail")
	}
	if post.ID != "7300000000000000201" || post.Title != "详情标题" || post.PureContent != "纯文本" || post.PostType != 1 {
		t.Fatalf("unexpected post head: %+v", post)
	}
	if post.AuthorName != "详情作者" || post.AuthorAvatar != "https://example.test/pa.png" || post.Time != 1700000200 {
		t.Fatalf("unexpected author/time: %+v", post)
	}
	if post.DiggCount != 21 || post.ReplyCount != 8 || post.CollectCount != 5 || post.ForwardCount != 2 {
		t.Fatalf("unexpected counts: %+v", post)
	}
	if len(post.Tags) != 2 || post.Tags[0] != "悬疑" || post.Tags[1] != "长评" {
		t.Fatalf("unexpected tags: %+v", post.Tags)
	}
	if len(post.Books) != 1 || post.Books[0].ID != "7101" || post.Books[0].Title != "详情书卡" || post.Books[0].Abstract != "书卡摘要" {
		t.Fatalf("book_card should take priority over relate_info_list: %+v", post.Books)
	}
	if post.Forum == nil || post.Forum.ID != "8201" || post.Forum.Title != "详情圈子" || post.Forum.ViewCount != 456 || post.Forum.JoinCount != 12 || post.Forum.DiscussionCount != 33 || post.Forum.UpdatedAt != 1700000300 {
		t.Fatalf("unexpected forum: %+v", post.Forum)
	}
	if post.Topic == nil || post.Topic.ID != "7300000000000000202" || post.Topic.Title != "关联话题" || post.Topic.CommentCount != 9 || post.Topic.ForumID != "8201" {
		t.Fatalf("unexpected topic: %+v", post.Topic)
	}
	if len(post.Images) != 2 || post.Images[0] != "https://example.test/p1.jpg" || post.Images[1] != "https://example.test/p2.jpg" {
		t.Fatalf("unexpected images: %+v", post.Images)
	}
}

func TestCommunityPostDetailRelateBooksFallbackAndInvalid(t *testing.T) {
	data := fixtureObj(t, `{
		"post_id":"301","content":"纯文本内容","pure_content":"纯文本内容",
		"relate_info_list":[{"book_info":{"book_id":"7201","book_name":"关联书","author":"作者B","read_cnt_short_sub_text":"5万在读"}},{"book_info":{"book_id":"7202","book_name":"关联书二"}}],
		"book_info":{"book_id":"7201","book_name":"关联书"},
		"user_info":{"user_name":"匿名作者"}
	}`)
	post, ok := normalizeCommunityPostDetail(data, "")
	if !ok {
		t.Fatal("expected relate_info_list fallback detail")
	}
	if post.ID != "301" || len(post.Books) != 2 || post.Books[0].ID != "7201" || post.Books[1].ID != "7202" {
		t.Fatalf("unexpected relate books: books=%+v id=%q", post.Books, post.ID)
	}
	// 无任何有效字段 → 视为不存在
	if _, ok := normalizeCommunityPostDetail(map[string]any{"status": 1}, "999"); ok {
		t.Fatal("empty detail should not be accepted")
	}
	if _, ok := normalizeCommunityPostDetail(nil, "999"); ok {
		t.Fatal("nil detail should not be accepted")
	}
}

func TestCommunityTopicDetailAndRankBooks(t *testing.T) {
	content := fixtureObj(t, `{
		"topic_id":"7300000000000000301","title":"话题标题","content":"{\"text\":\"话题富文本正文\"}","topic_cover":"https://example.test/tc.jpg",
		"comment_count":"101","digg_count":77,"post_count":55,
		"forum":{"forum_id":"8301","forum_name":"话题圈子","avatar":"https://example.test/fa.png","stat":{"join_count":8,"DiscussionCount":20}}
	}`)
	desc := fixtureObj(t, `{
		"topic_id":"7300000000000000301","title":"","comment_count":"202","post_count":66,
		"highlight_tags":[{"tag_id":"1","tag_name":"最热","total_count":100},{"tag_id":"2","tag_name":"最新","total_count":50}]
	}`)
	topic, forumID := parseCommunityTopicDetail(content, desc)
	if topic == nil {
		t.Fatal("expected topic")
	}
	if topic.ID != "7300000000000000301" || topic.Title != "话题标题" || topic.Content != "话题富文本正文" || topic.Cover != "https://example.test/tc.jpg" {
		t.Fatalf("unexpected topic head/content: %+v", topic)
	}
	if topic.CommentCount != 101 || topic.DiggCount != 77 || topic.PostCount != 55 {
		t.Fatalf("primary counts should win: %+v", topic)
	}
	if topic.Forum == nil || topic.Forum.ID != "8301" || topic.Forum.Title != "话题圈子" || topic.Forum.ViewCount != 0 {
		t.Fatalf("unexpected forum: %+v", topic.Forum)
	}
	if forumID != "8301" && topic.Forum != nil {
		t.Fatalf("forumID fallback mismatch: %q", forumID)
	}
	// desc 兜底合并：content 缺失时从 desc 取
	onlyDesc, _ := parseCommunityTopicDetail(nil, fixtureObj(t, `{"topic_id":"42","title":"仅desc","comment_count":9,"post_count":3,"forum_id":"77","tags":["标签A"]}`))
	if onlyDesc == nil || onlyDesc.ID != "42" || onlyDesc.Title != "仅desc" || onlyDesc.CommentCount != 9 || onlyDesc.PostCount != 3 || len(onlyDesc.Tags) != 1 {
		t.Fatalf("unexpected desc fallback topic: %+v", onlyDesc)
	}
	if bad, _ := parseCommunityTopicDetail(nil, fixtureObj(t, `{"unrelated":true}`)); bad != nil {
		t.Fatal("unexpected topic for invalid payload")
	}

	rankData := fixtureObj(t, `{"show_rank_book":true,"book_rank_list":[
		{"book_id":"7301","book_name":"榜单书一","author":"作者榜","thumb_url":"https://example.test/r1.jpg","score":9.1,"category":"科幻","creation_status":"完结","read_cnt_short_sub_text":"12万在读"},
		{"book_id":"7302","book_name":"榜单书二","author":"作者二"}
	],"booklist_recommend_info":{"id":"x"}}`)
	books := parseCommunityBooks(rankData["book_rank_list"])
	if len(books) != 2 || books[0].Title != "榜单书一" || books[0].Score != 9.1 || books[1].Title != "榜单书二" {
		t.Fatalf("unexpected rank books: %+v", books)
	}
	if got := communityHighlightTags(desc["highlight_tags"]); len(got) != 2 || got[0].TagID != "1" || got[0].TagName != "最热" || got[0].TotalCount != 100 {
		t.Fatalf("unexpected highlight tags: %+v", got)
	}
}

func TestCommunityTopicCommentPage(t *testing.T) {
	data := fixtureObj(t, `{
		"comment_cnt":"35","has_more":true,"next_offset":20,"session_id":"sess-t",
		"comment":[
			{"comment_id":"9000000000000000001","text":"{\"title\":\"话题帖一\",\"pure_content\":\"帖子正文\"}","create_timestamp":1700000500,
			 "user_info":{"user_name":"话题用户甲","user_avatar":"https://example.test/u.png"},"digg_count":6,"reply_count":2,
			 "book_info":{"book_id":"7401","book_name":"评论书一","author":"作者评"},
			 "book_info_list":[{"book_id":"7402","book_name":"评论书二"}],
			 "topic_tags":["标签1"],"topic_info":{"forum_id":"8501"}},
			{"comment_id":"9000000000000000002","text":"纯文本帖子","user_info":{"user_name":"话题用户乙"},"image_data":["https://example.test/pi.jpg"]}
		]}`)
	out := normalizeCommunityTopicCommentPage(data, "1", 0, "")
	if len(out.Items) != 2 || !out.HasMore || out.Total != 35 || out.ActiveTagID != "1" {
		t.Fatalf("unexpected topic page meta: %+v", out)
	}
	if out.Cursor.Offset != 20 || out.Cursor.NextOffset != 20 || out.Cursor.SessionID != "sess-t" {
		t.Fatalf("unexpected topic cursor: %+v", out.Cursor)
	}
	first := out.Items[0]
	if first.Type != "post" || first.ID != "9000000000000000001" || first.Title != "话题帖一" || first.Text != "帖子正文" {
		t.Fatalf("unexpected first topic card: %+v", first)
	}
	if first.AuthorName != "话题用户甲" || first.DiggCount != 6 || first.ReplyCount != 2 || first.Time != 1700000500 {
		t.Fatalf("unexpected first card meta: %+v", first)
	}
	if len(first.Books) != 2 || first.Books[0].ID != "7401" || first.Books[1].ID != "7402" {
		t.Fatalf("unexpected topic comment books: %+v", first.Books)
	}
	if len(first.Tags) != 1 || first.Tags[0] != "标签1" || first.ForumID != "8501" {
		t.Fatalf("unexpected tags/forum: %+v", first)
	}
	second := out.Items[1]
	if second.Title != "" || second.Text != "纯文本帖子" || second.Cover != "https://example.test/pi.jpg" || len(second.Images) != 1 {
		t.Fatalf("unexpected plain text card: %+v", second)
	}
	// 空结果与分页 guard
	empty := normalizeCommunityTopicCommentPage(fixtureObj(t, `{"has_more":true,"next_offset":20,"comment":[]}`), "2", 20, "sess-x")
	if len(empty.Items) != 0 || empty.HasMore || empty.Cursor.Offset != 20 || empty.Cursor.SessionID != "sess-x" {
		t.Fatalf("empty topic page guard failed: %+v", empty)
	}
	same := normalizeCommunityTopicCommentPage(fixtureObj(t, `{"has_more":true,"next_offset":20,"comment":[{"comment_id":"1","text":"x"}]}`), "2", 20, "sess-x")
	if same.HasMore {
		t.Fatalf("same offset must stop pagination: %+v", same)
	}
	noMore := normalizeCommunityTopicCommentPage(fixtureObj(t, `{"has_more":false,"next_offset":40,"comment":[{"comment_id":"1","text":"x"}]}`), "1", 20, "")
	if noMore.HasMore {
		t.Fatalf("has_more=false must stop: %+v", noMore)
	}
}

func TestCommunityHotSearchFallbackAndParse(t *testing.T) {
	fallback := communityUnavailableHotSearch()
	if fallback.Available || len(fallback.Items) != 0 || fallback.Message != "社区热搜榜接口待确认" {
		t.Fatalf("unexpected fallback: %+v", fallback)
	}
	payload := fixtureObj(t, `{"update_date":"2026-12-28","data":{"list":[
		{"tag_title":"匿名热搜一","heat_value":12345,"discuss_count":8,"rank":1,"schema":"https://example.test/s1"},
		{"title":"匿名热搜二","hot_score":"9999","is_official":true,"rank":2},
		{"tag_title":"匿名热搜一","heat_value":1,"rank":3}
	]}}`)
	list := communityHotSearchList(payload)
	if len(list) != 3 {
		t.Fatalf("hot search list want 3, got %d", len(list))
	}
	if got := mFirst(mStr(mMap(list[0])["tag_title"]), mStr(mMap(list[0])["title"])); got != "匿名热搜一" {
		t.Fatalf("unexpected first hot search title: %q", got)
	}
	// 空数据
	if got := communityHotSearchList(nil); len(got) != 0 {
		t.Fatalf("nil payload must yield empty list: %+v", got)
	}
	cues := communityCueList(fixtureObj(t, `{"data_v1":[{"text":"轮播词一"},{"display_text":"轮播词二"}]}`))
	if len(cues) != 2 {
		t.Fatalf("unexpected cue list: %+v", cues)
	}
	if got := communityCueList(fixtureObj(t, `{"data":{"words":["a","b"]}}`)); len(got) != 2 {
		t.Fatalf("unexpected data.words cues: %+v", got)
	}
}

func TestSafeErrTextRedactsURLAndSecrets(t *testing.T) {
	err := errors.New("请求 https://secret.example.test/api?token=abc123&cookie=xyz 失败 session_id=sess-secret need fix")
	got := safeErrText(err)
	if strings.Contains(got, "secret.example.test") || strings.Contains(got, "abc123") || strings.Contains(got, "sess-secret") || strings.Contains(got, "xyz") {
		t.Fatalf("sensitive content leaked: %q", got)
	}
	if !strings.Contains(got, "失败") || !strings.Contains(got, "need fix") {
		t.Fatalf("message lost too much: %q", got)
	}
	if safeErrText(nil) != "" {
		t.Fatal("nil error should yield empty text")
	}
	long := errors.New(strings.Repeat("错", 400))
	if len([]rune(safeErrText(long))) > 190 {
		t.Fatalf("long error not truncated: %d", len(safeErrText(long)))
	}
}

func TestCommunityBigIntIDPreserved(t *testing.T) {
	data := fixtureObj(t, `{"tab_item":{"tab_type":40,"has_more":true,"next_offset":10,"cell_data":[{"show_type":644,"post_data":[
		{"post_id":7300000000000000999,"title":"大整数帖子","content":"x"}
	]}]}}`)
	out := normalizeCommunityTabFeed(data, "common", 40)
	if len(out.Items) != 1 || out.Items[0].ID != "7300000000000000999" {
		t.Fatalf("big post id lost precision: %+v", out.Items)
	}
	books := parseCommunityBooks(map[string]any{"book_list": []any{map[string]any{"book_id": "7300000000000000888", "book_name": "大整数书"}}})
	if len(books) != 1 || books[0].ID != "7300000000000000888" {
		t.Fatalf("big book id lost precision: %+v", books)
	}
}

func TestCommunityFeedShellFilterAndCrossTypeDedupe(t *testing.T) {
	data := fixtureObj(t, `{"tab_item":{"tab_type":40,"has_more":true,"next_offset":12,"cell_data":[
		{"show_type":643,"book_group_list":[
			{"post_id":"8101"},
			{"id":"8101","title":"","desc":"","cover":""},
			{"id":"8102","booklist_type":1,"title":"匿名书单","desc":"书单简介","book_list":[{"book_id":"7003","book_name":"书三"}]},
			{"id":"8104","title":"仅剩标题的旧书单"},
			{"id":"8105","title":"重复真实书单","desc":"保留更丰富版本","cover":"https://example.test/c.jpg"}
		]},
		{"show_type":644,"post_data":[
			{"post_id":"8101","title":"匿名帖子","content":"正文","user_info":{"nickname":"甲"}},
			{"post_id":"8104","title":"更丰富帖子","content":"帖子正文","cover":"https://example.test/p.jpg","reply_count":5,"digg_count":2,"create_time":1700000000}
		]},
		{"show_type":643,"book_group_list":[{"id":"8105","title":"重复真实书单"}]}
	]}}`)
	out := normalizeCommunityTabFeed(data, "common", 40)
	byID := map[string]CommunityCard{}
	for _, item := range out.Items {
		if communityCardIsShell(item) {
			t.Fatalf("empty shell leaked: %+v", item)
		}
		if _, exists := byID[item.ID]; exists {
			t.Fatalf("duplicate card id leaked: %s", item.ID)
		}
		byID[item.ID] = item
	}
	if len(out.Items) != 4 {
		t.Fatalf("want 4 valid deduped items, got %d: %+v", len(out.Items), out.Items)
	}
	if byID["8101"].Type != "post" {
		t.Fatalf("same-id post must survive over booklist stub: %+v", byID["8101"])
	}
	if byID["8102"].Type != "booklist" || len(byID["8102"].Books) != 1 {
		t.Fatalf("real booklist must survive: %+v", byID["8102"])
	}
	if byID["8104"].Type != "post" || byID["8104"].Text == "" {
		t.Fatalf("richer same-id card must win: %+v", byID["8104"])
	}
	if byID["8105"].Type != "booklist" || len(byID["8105"].Books) != 0 || byID["8105"].Cover == "" {
		t.Fatalf("richer duplicate booklist must be retained: %+v", byID["8105"])
	}
}

func TestCommunityHotSearchRealFieldMapping(t *testing.T) {
	result := normalizeCommunityHotSearch(fixtureObj(t, `{"data":[{"show_type":164,"extra":{"type":"community_hot_query_board","update_text":"榜单更新于 2026年12月29日"},"topic_data":[
		{"title":"匿名话题甲","heat_text":"12345","url":"dragon1967://topic?id=1","label":"爆","topic_desc":{"topic_id":"7300000000000000001","comment_count":123,"is_operation_insert":false,"card_tips":"123讨论","topic_cover":"https://example.test/c.jpg"}},
		{"title":"匿名活动","heat_text":"官方活动","topic_desc":{"topic_id":"2","comment_count":0,"is_operation_insert":true,"card_tips":"官方活动描述","topic_schema":"https://example.test/a"}}
	]}]}`))
	if !result.Available || result.Kind != "community" || len(result.Items) != 2 || result.UpdateDate != "2026年12月29日" {
		t.Fatalf("hot search parse failed: %+v", result)
	}
	first := result.Items[0]
	if first.Rank != 1 || first.Title != "匿名话题甲" || first.HeatValue != "12345" || first.DiscussCount != 123 ||
		first.IsOfficial || first.Label != "爆" || first.Schema != "dragon1967://topic?id=1" || first.URL != first.Schema ||
		first.TopicID != "7300000000000000001" || first.Cover == "" || first.Description != "" {
		t.Fatalf("unexpected first hot-search mapping: %+v", first)
	}
	second := result.Items[1]
	if second.Rank != 2 || !second.IsOfficial || second.Description != "官方活动描述" || second.HeatValue != "" ||
		second.Schema != "https://example.test/a" || second.URL != second.Schema {
		t.Fatalf("unexpected official hot-search mapping: %+v", second)
	}
	fb := normalizeCommunityHotSearch(nil)
	if fb.Items == nil || fb.Available || fb.Message != "社区热搜榜接口待确认" || len(fb.Items) != 0 {
		t.Fatalf("nil payload must fallback: %+v", fb)
	}
	// 泛书热搜（无社区榜单 cell）不得冒充社区热搜榜
	generic := normalizeCommunityHotSearch(fixtureObj(t, `{"data":[{"tag_title":"泛书热词","is_hot":1,"data":"dragon1967://search?q=x"}]}`))
	if generic.Available || len(generic.Items) != 0 {
		t.Fatalf("generic book hot search must not be treated as community board: %+v", generic)
	}
}

func TestCommunityCardFieldsBookGroupAndTopicSearch(t *testing.T) {
	g := fixtureObj(t, `{"id":"7300000000000000010","booklist_id":"7300000000000000010","booklist_type":2,"title":"匿名书荒卡","desc":"匿名副标题","icon_url":"https://example.test/i.jpg","category_tags":["书荒"],"user_suffix_text":["1.2万条推书帖"],"user_info":{"nickname":"甲","avatar":"https://example.test/a.jpg"},"book_list":[{"book_id":"7001","book_name":"书一"}]}`)
	card := communityCardFromBookGroup(g)
	if card.Type != "topic" || card.ID != "7300000000000000010" || card.Title != "匿名书荒卡" || card.Text != "匿名副标题" ||
		card.PostCount != 12000 || card.Cover == "" || card.AuthorName != "甲" || len(card.Books) != 1 || len(card.Tags) == 0 {
		t.Fatalf("unexpected book-group card fields: %+v", card)
	}
	tp := fixtureObj(t, `{"topic_id":"7300000000000000020","topic_title":"匿名搜索话题","topic_content":"匿名简介","topic_cover":"https://example.test/t.jpg","topic_schema":"dragon1967://topic?id=20","comment_count":88,"post_count":12,"tag_topic_tag":"书荒","highlight_tags":[{"tag_name":"热议"}]}`)
	sc := communityCardFromTopicSearch(tp, "匿名搜索话题")
	if sc.Type != "topic" || sc.ID != "7300000000000000020" || sc.PostCount != 12 || sc.DiscussCount != 88 ||
		sc.Schema == "" || sc.URL != sc.Schema || sc.Text != "匿名简介" || len(sc.Tags) < 2 || sc.Tags[0] != "书荒" {
		t.Fatalf("unexpected topic search card fields: %+v", sc)
	}
	// 帖子 tags/rec_tags 第一项进入卡片 tags
	post := communityCardFromPost(fixtureObj(t, `{"post_id":"7300000000000000030","title":"匿名帖","content":"x","rec_tags":[{"tag_name":"话题标签"}]}`))
	if len(post.Tags) == 0 || post.Tags[0] != "话题标签" {
		t.Fatalf("post rec_tags not mapped: %+v", post.Tags)
	}
}

func TestCommunitySearchNormalizeAndDegrade(t *testing.T) {
	data := fixtureObj(t, `{"has_more":true,"next_offset":20,"data_list":[
		{"data_type":5,"search_high_light":{"text":"匿名圈子","rich_text":"<em>匿名</em>"},"forum":{"forum_id":"7300000000000000123","forum_name":"匿名圈子","title":"匿名圈子","cover":"https://example.test/f.jpg","author_name":"圈主","schema":"dragon1967://forum?id=7300000000000000123","post_count":12,"total_count":20}},
		{"data_type":6,"search_high_light":{"text":"匿名话题"},"topic":{"topic_id":"7300000000000000456","title":"匿名话题","desc":"话题简介","comment_count":7,"post_count":12,"topic_cover":"https://example.test/t.jpg","topic_schema":"dragon1967://topic?id=456","tag_topic_tag":"书荒","highlight_tags":[{"tag_name":"热议"}]}},
		{"data_type":5,"forum":{"forum_id":"","forum_name":""}}
	]}`)
	out := normalizeCommunitySearch(data, "我的年度故事有点东西", 0)
	if len(out.Items) != 2 || !out.HasMore || out.NextOffset != 20 {
		t.Fatalf("unexpected search result: %+v", out)
	}
	forumCard := out.Items[0]
	if forumCard.Type != "forum" || forumCard.ID != "7300000000000000123" || forumCard.Title != "匿名圈子" ||
		forumCard.AuthorName != "圈主" || forumCard.Cover == "" || forumCard.ForumID != forumCard.ID ||
		forumCard.ReplyCount != 12 || forumCard.URL == "" {
		t.Fatalf("unexpected forum search card: %+v", forumCard)
	}
	topicCard := out.Items[1]
	if topicCard.Type != "topic" || topicCard.ID != "7300000000000000456" || topicCard.Title != "匿名话题" ||
		topicCard.Text != "话题简介" || topicCard.ReplyCount != 7 || topicCard.PostCount != 12 || topicCard.DiscussCount != 7 ||
		topicCard.Schema != "dragon1967://topic?id=456" || topicCard.URL != topicCard.Schema ||
		len(topicCard.Tags) < 2 || topicCard.Tags[0] != "书荒" || topicCard.Books == nil {
		t.Fatalf("unexpected topic search card: %+v", topicCard)
	}
	guarded := normalizeCommunitySearch(data, "q", 20)
	if guarded.HasMore {
		t.Fatalf("next_offset <= offset must stop pagination: %+v", guarded)
	}
	degraded := normalizeCommunitySearch(nil, "q", 0)
	if degraded.Items == nil || len(degraded.Items) != 0 || degraded.HasMore || degraded.Message != "社区搜索暂不可用" {
		t.Fatalf("unexpected degraded result: %+v", degraded)
	}
	var svc Service
	empty := svc.CommunitySearch("   ", 0, 0)
	if empty.Items == nil || len(empty.Items) != 0 || empty.Message != "搜索关键词不能为空" {
		t.Fatalf("empty query must degrade: %+v", empty)
	}
}

func TestCommunityTopicRichContent(t *testing.T) {
	raw := map[string]any{
		"topic_id": "7684462139951546905",
		"title":    "匿名富文本话题",
		"content":  `{"materials":[{"type":"img","data":{"web_url":"https://example.test/a.jpg"}},{"type":"img","data":{"web_url":"https://example.test/a.jpg"}},{"type":"text","data":{"text":"x"}}],"skeleton":{"type":"html","data":"<div>富文本</div>"}}`,
	}
	topic, _ := parseCommunityTopicDetail(raw, nil)
	if topic == nil {
		t.Fatal("topic parse returned nil")
	}
	if topic.RichContent.HTML != "<div>富文本</div>" || len(topic.RichContent.Images) != 1 || topic.RichContent.Images[0] != "https://example.test/a.jpg" {
		t.Fatalf("unexpected richContent: %+v", topic.RichContent)
	}
	if topic.Content == "" {
		t.Fatal("legacy content must be retained")
	}
	empty, _ := parseCommunityTopicDetail(map[string]any{"topic_id": "1", "title": "空话题"}, nil)
	if empty == nil || empty.RichContent.HTML != "" || empty.RichContent.Images == nil || len(empty.RichContent.Images) != 0 {
		t.Fatalf("empty richContent must be empty object with [] images: %+v", empty)
	}
}

func TestCommunityTopicSearchFiltersEmptySkeletonJSON(t *testing.T) {
	emptyJSON := `{"materials":[],"skeleton":{"data":"","type":"html"}}`
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty skeleton materials", emptyJSON, ""},
		{"empty skeleton only", `{"skeleton":{"data":"   ","type":"html"}}`, ""},
		{"leading space prefix", `   {"materials":[],"skeleton":{"data":"","type":"html"}}   `, ""},
		{"other keys empty skeleton", `{"foo":"bar","materials":[],"skeleton":{"data":""}}`, ""},
		{"plain text preserved", "真实话题简介", "真实话题简介"},
		{"plain text with braces preserved", "{不是 JSON 的话题简介", "{不是 JSON 的话题简介"},
	}
	for _, tc := range cases {
		if got := communityTopicPlainText(tc.raw); got != tc.want {
			t.Fatalf("%s: communityTopicPlainText(%q)=%q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}
	card := communityCardFromTopicSearch(fixtureObj(t, `{"topic_id":"7300000000000000999","topic_title":"匿名话题","topic_content":"{\"materials\":[],\"skeleton\":{\"data\":\"\",\"type\":\"html\"}}","topic_cover":"https://example.test/t.jpg"}`), "")
	if card.Type != "topic" || card.ID != "7300000000000000999" || card.Text != "" {
		t.Fatalf("empty skeleton topic_content must not leak into text: %+v", card)
	}
	plain := communityCardFromTopicSearch(fixtureObj(t, `{"topic_id":"7300000000000001000","topic_title":"匿名话题2","topic_content":"真实纯文本简介"}`), "")
	if plain.Text != "真实纯文本简介" {
		t.Fatalf("plain topic_content must be preserved: %+v", plain)
	}
	// desc 优先于 topic_content；topic_content 为脏数据时仍保留真实 desc
	desc := communityCardFromTopicSearch(fixtureObj(t, `{"topic_id":"7300000000000001001","topic_title":"匿名话题3","desc":"真实副标题","topic_content":"{\"materials\":[],\"skeleton\":{\"data\":\"\",\"type\":\"html\"}}"}`), "")
	if desc.Text != "真实副标题" {
		t.Fatalf("real desc must survive dirty topic_content: %+v", desc)
	}
}
