package service

import "testing"

func TestParseCommunityTopicDetailRealCover(t *testing.T) {
	placeholder := "https://p3-reading-sign.fqnovelpic.com/tos-cn-i-1yzifmftcy/img_unlimited_topic_v1.png"

	preferRect := fixtureObj(t, `{
		"topic_id":"7300000000000000401","title":"年度书单",
		"topic_cover":"`+placeholder+`",
		"rectangle_cover_url":"https://example.test/rect.jpg"
	}`)
	topic, _ := parseCommunityTopicDetail(preferRect, nil)
	if topic == nil || topic.Cover != "https://example.test/rect.jpg" {
		t.Fatalf("expected rectangle_cover_url to win, got %+v", topic)
	}

	placeholderOnly := fixtureObj(t, `{
		"topic_id":"7300000000000000402","title":"占位话题",
		"topic_cover":"`+placeholder+`"
	}`)
	topic, _ = parseCommunityTopicDetail(placeholderOnly, nil)
	if topic == nil || topic.Cover != "" {
		t.Fatalf("placeholder cover must become empty, got %+v", topic)
	}

	placeholderRect := fixtureObj(t, `{
		"topic_id":"7300000000000000403","title":"真实封面兜底",
		"rectangle_cover_url":"`+placeholder+`",
		"topic_cover":"https://example.test/topic-real.jpg"
	}`)
	topic, _ = parseCommunityTopicDetail(placeholderRect, nil)
	if topic == nil || topic.Cover != "https://example.test/topic-real.jpg" {
		t.Fatalf("placeholder rectangle should fall back to real topic_cover, got %+v", topic)
	}
}

func TestNormalizeCommunityTopicTagPageKeepsPlaceholderCoverPost(t *testing.T) {
	placeholder := "https://p3-reading-sign.fqnovelpic.com/tos-cn-i-1yzifmftcy/img_unlimited_topic_v1.png"
	data := fixtureObj(t, `{
		"has_more":true,
		"session_id":"sess-tag",
		"offset":{"comment_next_offset":0,"offset":20,"post_next_offset":20,"topic_next_offset":0},
		"data":[
			{"data_type":3,"post_data":{
				"post_id":"7723078669249511961","post_type":24,
				"title":"只有占位封面的帖子",
				"pure_content":"帖子正文仍在，不能因占位封面整条丢弃",
				"cover":null,
				"post_cover":{"expand_web_url":"`+placeholder+`"},
				"content":"{\"materials\":[],\"skeleton\":{\"data\":\"\"}}",
				"create_time":1798184917,"reply_cnt":12,"digg_cnt":34,"favorite_cnt":5,
				"tags":["书单"],
				"user_info":{"user_name":"番茄小说团队","user_avatar":"https://example.test/avatar.png"},
				"schema":"dragon1967://ugcPostDetails?postId=7723078669249511961"
			}},
			{"data_type":3,"post_data":{
				"post_id":"7723744705988559422","post_type":1,
				"title":"第二篇帖子","pure_content":"第二篇正文",
				"cover":{"expand_web_url":"https://example.test/post-cover.jpg"},
				"create_time":1798184999,"reply_cnt":1,"digg_cnt":2
			}}
		]
	}`)
	out := normalizeCommunityTopicTagPage(data, "1", 0, "")
	if len(out.Items) != 2 {
		t.Fatalf("want 2 posts (placeholder cover must not drop item), got %d: %+v", len(out.Items), out.Items)
	}
	if !out.HasMore || out.Cursor.Offset != 20 || out.Cursor.NextOffset != 20 || out.Cursor.SessionID != "sess-tag" {
		t.Fatalf("unexpected pagination meta: %+v cursor=%+v", out, out.Cursor)
	}
	first := out.Items[0]
	if first.Type != "post" || first.ID != "7723078669249511961" || first.Title != "只有占位封面的帖子" {
		t.Fatalf("first post identity lost: %+v", first)
	}
	if first.Text == "" || first.AuthorName != "番茄小说团队" || first.ReplyCount != 12 || first.DiggCount != 34 || first.CollectCount != 5 {
		t.Fatalf("first post fields mismatch: %+v", first)
	}
	if first.Time != 1798184917 || first.Schema == "" || len(first.Tags) != 1 || first.Tags[0] != "书单" {
		t.Fatalf("first post meta mismatch: %+v", first)
	}
	if first.Cover != "" || len(first.Images) != 0 {
		t.Fatalf("placeholder cover must be filtered out, got cover=%q images=%v", first.Cover, first.Images)
	}
	second := out.Items[1]
	if second.ID != "7723744705988559422" || second.Cover != "https://example.test/post-cover.jpg" {
		t.Fatalf("second post real cover mismatch: %+v", second)
	}
}

func TestNormalizeCommunityTopicTagPagePaginationGuards(t *testing.T) {
	empty := normalizeCommunityTopicTagPage(fixtureObj(t, `{
		"has_more":true,"session_id":"sess-x","offset":{"offset":40},"data":[]
	}`), "2", 20, "sess-old")
	if len(empty.Items) != 0 || empty.HasMore || empty.Cursor.Offset != 20 || empty.Cursor.SessionID != "sess-x" {
		t.Fatalf("empty page must stop pagination: %+v %+v", empty, empty.Cursor)
	}

	noAdvance := normalizeCommunityTopicTagPage(fixtureObj(t, `{
		"has_more":true,"offset":{"offset":20},
		"data":[{"post_data":{"post_id":"1","title":"x"}}]
	}`), "2", 20, "sess-x")
	if noAdvance.HasMore || noAdvance.Cursor.Offset != 20 {
		t.Fatalf("same offset must stop pagination: %+v %+v", noAdvance, noAdvance.Cursor)
	}

	noMore := normalizeCommunityTopicTagPage(fixtureObj(t, `{
		"has_more":false,"offset":{"offset":40},
		"data":[{"post_data":{"post_id":"1","title":"x"}}]
	}`), "1", 20, "")
	if noMore.HasMore || noMore.Cursor.Offset != 40 {
		t.Fatalf("has_more=false must stop: %+v %+v", noMore, noMore.Cursor)
	}

	mixed := normalizeCommunityTopicTagPage(fixtureObj(t, `{
		"has_more":true,"session_id":"s","offset":{"offset":40},
		"data":[
			{"comment":{"comment_id":"9001","text":"评论帖"}},
			{"topic":{"topic_id":"7301","title":"关联话题"}}
		]
	}`), "1", 20, "")
	if len(mixed.Items) != 2 || mixed.Items[0].ID != "9001" || mixed.Items[0].Type != "post" ||
		mixed.Items[1].ID != "7301" || mixed.Items[1].Type != "topic" {
		t.Fatalf("mixed holders mismatch: %+v", mixed.Items)
	}
}

func TestCommunityTopicMetaResolution(t *testing.T) {
	meta := communityTopicMetaFromData(fixtureObj(t, `{
		"topic_id":"7719440360980038195","title":"我的年度故事有点东西",
		"topic_type":16,"comment_count":40062
	}`), nil)
	if meta.Title != "我的年度故事有点东西" || meta.TopicType != communityTopicTypeTagTopic || meta.CommentCount != 40062 {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	var svc Service
	svc.rememberCommunityTopicMeta("7719440360980038195", meta)
	got, ok := svc.lookupCommunityTopicMeta(" 7719440360980038195 ")
	if !ok || got.TopicType != communityTopicTypeTagTopic || got.Title != meta.Title {
		t.Fatalf("meta cache lookup failed: %+v ok=%v", got, ok)
	}
	if _, ok := svc.lookupCommunityTopicMeta("missing"); ok {
		t.Fatal("unexpected cache hit for missing topic")
	}
}
