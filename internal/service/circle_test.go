package service

import (
	"testing"

	"fanqie-go/internal/appapi"
)

func TestParseCircleSquareAndNormalizeCircles(t *testing.T) {
	square := fixtureObj(t, `{
		"tab_type":1,
		"tab_info":[{"name":"全部","tab_type":1}],
		"cell_data":{"1":[
			{"cell_name":{"cell_id":1,"name":"推荐"},"has_more":true,"data":[
				{"data_type":5,"forum":{"forum_id":"f1","forum_name":"匿名圈","cover":"https://cdn.test/a.jpg","description":"匿名描述","join_count":120,"post_count":30,"topic_count":7,"DiscussionCount":9,"ShowPV":456,"last_update_time":1700000000000,"schema":"app://forum/f1"}},
				{"data_type":5,"forum":{"forum_id":"f2","forum_name":"二号圈","total_count":88,"read_uv":1000,"last_update_time":1700000123}}
			]},
			{"cell_name":{"cell_id":2,"name":"动漫衍生"},"has_more":true,"data":null}
		]}}
	`)
	categories, cells := parseCircleSquareCells(square)
	if len(categories) != 2 || categories[0].ID != "recommend" || categories[0].Title != "推荐" || categories[1].ID != "cat_2" || categories[1].Title != "动漫衍生" {
		t.Fatalf("unexpected categories: %+v", categories)
	}
	if len(cells) != 2 || cells[0].ID != 1 || cells[0].Name != "推荐" || !cells[0].HasMore || len(cells[0].Data) != 2 {
		t.Fatalf("unexpected cells: %+v", cells)
	}
	circles := normalizeCircleEntries(cells[0].Data)
	if len(circles) != 2 {
		t.Fatalf("expected 2 circles, got %+v", circles)
	}
	c1 := circles[0]
	if c1.ID != "f1" || c1.Name != "匿名圈" || c1.Avatar != "https://cdn.test/a.jpg" || c1.Description != "匿名描述" ||
		c1.MemberCount != 120 || c1.PostCount != 30 || c1.DiscussionCount != 9 || c1.ViewCount != 456 ||
		c1.UpdatedAt != 1700000000 || c1.Schema != "app://forum/f1" {
		t.Fatalf("unexpected first circle: %+v", c1)
	}
	c2 := circles[1]
	if c2.ID != "f2" || c2.PostCount != 88 || c2.DiscussionCount != 88 || c2.ViewCount != 1000 || c2.UpdatedAt != 1700000123 {
		t.Fatalf("unexpected fallback circle: %+v", c2)
	}
	page, next := normalizeCircleListPage(cells[0].Data, 0, 1)
	if len(page) != 1 || page[0].ID != "f1" || next != 1 {
		t.Fatalf("unexpected limited page: %+v next=%d", page, next)
	}
	if got := normalizeCircleEntries([]any{map[string]any{"data_type": 99}, map[string]any{"forum": map[string]any{}}}); len(got) != 0 {
		t.Fatalf("expected malformed entries skipped, got %+v", got)
	}
	if cats, cs := parseCircleSquareCells(nil); len(cats) != 0 || len(cs) != 0 || cats == nil || cs == nil {
		t.Fatalf("expected empty non-nil slices: %+v %+v", cats, cs)
	}
}

func TestNormalizeCircleMixedItems(t *testing.T) {
	info := fixtureObj(t, `{"data":[
		{"data_type":3,"post_data":{
			"common":{"post_id":"p1","title":"帖子一","content":{"pure_text":"正文一"},"create_timestamp":1700000100,"forum_id":"f9",
				"user_info":{"base_info":{"user_name":"阿甲","user_avatar":"https://cdn.test/u.jpg"}}},
			"expand":{"schema":"app://post/p1","book_list":[{"book_id":"b1","book_name":"书一","author":"作者甲","thumb_url":"https://cdn.test/b.jpg"}]},
			"stat":{"reply_count":3,"digg_count":5}
		}},
		{"data_type":6,"topic":{
			"topic_id":"t1","topic_title":"话题一","pure_content":"话题正文","create_time":"1700000200",
			"comment_count":4,"digg_count":6,"topic_cover":"https://cdn.test/t.jpg","topic_schema":"app://topic/t1",
			"user_info":{"user_name":"阿乙","avatar":"https://cdn.test/a.jpg"},
			"booklist":[{"book_id":"b2","book_name":"书二"}]
		}},
		{"data_type":99,"unknown":{"x":1}}
	]}`)
	items := normalizeCircleMixedItems(info, "f9")
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d: %+v", len(items), items)
	}
	p := items[0]
	if p.Type != "post" || p.ID != "p1" || p.Title != "帖子一" || p.Text != "正文一" || p.AuthorName != "阿甲" ||
		p.AuthorAvatar != "https://cdn.test/u.jpg" || p.ReplyCount != 3 || p.DiggCount != 5 ||
		p.CreateTime != 1700000100 || p.Schema != "app://post/p1" || p.ForumID != "f9" {
		t.Fatalf("unexpected post item: %+v", p)
	}
	if len(p.Books) != 1 || p.Books[0].ID != "b1" || p.Books[0].Cover != "https://cdn.test/b.jpg" {
		t.Fatalf("unexpected post books: %+v", p.Books)
	}
	tp := items[1]
	if tp.Type != "post" || tp.ID != "t1" || tp.Title != "话题一" || tp.Text != "话题正文" || tp.AuthorName != "阿乙" ||
		tp.AuthorAvatar != "https://cdn.test/a.jpg" || tp.Cover != "https://cdn.test/t.jpg" ||
		tp.ReplyCount != 4 || tp.DiggCount != 6 || tp.CreateTime != 1700000200 ||
		tp.Schema != "app://topic/t1" || tp.ForumID != "f9" || len(tp.Books) != 1 {
		t.Fatalf("unexpected topic item: %+v", tp)
	}
	if got := normalizeCircleMixedItems(nil, "f"); len(got) != 0 || got == nil {
		t.Fatalf("expected empty non-nil items, got %+v", got)
	}
}

func TestCircleFeedProgressAndCursor(t *testing.T) {
	req := appapi.CircleOffset{}
	forward := appapi.CircleOffset{PostNextOffset: 10, TopicNextOffset: 10}
	if !circleFeedHasMore(req, forward, true, 5) {
		t.Fatal("expected progressed page to have more")
	}
	if circleFeedHasMore(req, req, true, 5) {
		t.Fatal("expected same offset to stop pagination")
	}
	if circleFeedHasMore(req, forward, true, 0) {
		t.Fatal("expected empty items to stop pagination")
	}
	if circleFeedHasMore(req, forward, false, 5) {
		t.Fatal("expected has_more=false to stop pagination")
	}
	cur := circleFeedCursor{Offset: forward, SessionID: "sess-a"}
	encoded := encodeCircleCursor(cur)
	var decoded circleFeedCursor
	if encoded == "" || !decodeCircleCursor(encoded, &decoded) || decoded != cur {
		t.Fatalf("cursor roundtrip failed: %q decoded=%+v", encoded, decoded)
	}
	if decodeCircleCursor("not-base64!!", &decoded) {
		t.Fatal("expected invalid cursor to fail decode")
	}
	var empty circleFeedCursor
	if !decodeCircleCursor("", &empty) || empty != (circleFeedCursor{}) {
		t.Fatalf("empty cursor should decode to zero: %+v", empty)
	}
	listCur := circleListCursor{Offset: 20, SessionID: "s2"}
	encodedList := encodeCircleCursor(listCur)
	var decodedList circleListCursor
	if encodedList == "" || !decodeCircleCursor(encodedList, &decodedList) || decodedList != listCur {
		t.Fatalf("list cursor roundtrip failed: %q decoded=%+v", encodedList, decodedList)
	}
	if got := circleOffsetFromMap(map[string]any{"self_offset": 1, "post_next_offset": 2, "topic_next_offset": 3, "book_next_offset": 4, "comment_next_offset": 5}); got != (appapi.CircleOffset{SelfOffset: 1, PostNextOffset: 2, TopicNextOffset: 3, BookNextOffset: 4, CommentNextOffset: 5}) {
		t.Fatalf("unexpected offset: %+v", got)
	}
	sorts := map[string]string{"": "recommend", "recommend": "recommend", "hot": "hot", "new": "new", "unknown": "recommend"}
	for in, want := range sorts {
		if got := normalizeCircleSort(in); got != want {
			t.Fatalf("normalizeCircleSort(%q)=%q want %q", in, got, want)
		}
	}
	if circleSortTabType("recommend") != 8 || circleSortTabType("hot") != 1 || circleSortTabType("new") != 2 {
		t.Fatal("unexpected sort tab mapping")
	}
}

func TestNormalizePostDetailForumStats(t *testing.T) {
	root := fixtureObj(t, `{"data":{"mix_data":[{"data_type":3,
		"post":{"post_id":"p9","common":{"title":"帖子","user_info":{"base_info":{"user_name":"作者"}}}},
		"parent":{"forum":{"forum_id":"f9",
			"common":{"title":"匿名圈","cover":"https://cdn.test/c.jpg","create_timestamp":1700000300},
			"expand":{"schema":"app://forum/f9"},
			"stat":{"like_count":83,"reply_count":39,"collect_count":2,"view_count":1200,"discussion_count":12,"last_update_time":1700000400}}}
	}]}}`)
	post, ok := normalizePostDetail(root["data"].(map[string]any), "p9")
	if !ok || post == nil {
		t.Fatal("expected post parsed")
	}
	if post.ForumID != "f9" || post.ForumTitle != "匿名圈" || post.ForumCover != "https://cdn.test/c.jpg" || post.ForumSchema != "app://forum/f9" {
		t.Fatalf("existing forum fields broken: %+v", post)
	}
	if post.ForumLikeCount != 83 || post.ForumReplyCount != 39 || post.ForumCollectCount != 2 ||
		post.ForumViewCount != 1200 || post.ForumDiscussionCount != 12 || post.ForumUpdatedAt != 1700000400 {
		t.Fatalf("unexpected forum stats: %+v", post)
	}
	noStat := fixtureObj(t, `{"mix_data":[{"post":{"post_id":"p10","common":{"title":"帖"}},"parent":{"forum":{"forum_id":"f10","common":{"title":"圈"}}}}]}`)
	p2, ok := normalizePostDetail(noStat, "p10")
	if !ok || p2.ForumLikeCount != 0 || p2.ForumReplyCount != 0 || p2.ForumCollectCount != 0 ||
		p2.ForumViewCount != 0 || p2.ForumDiscussionCount != 0 || p2.ForumUpdatedAt != 0 {
		t.Fatalf("expected zero forum stats: %+v", p2)
	}
}
