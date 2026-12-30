package service

import "testing"

func TestCommunityItem134CommentHolderMarksCommentKindAndIDs(t *testing.T) {
	holder := map[string]any{
		"comment": map[string]any{
			"comment_id": "7706472220546532158",
			"group_id":   "7705101091821830681",
			"service_id": float64(6),
			"book_id":    "11111",
			"text":       "",
			"text_exts":  []any{map[string]any{"text": "这本不错", "tp": float64(0)}},
			"user_info":  map[string]any{"user_name": "用户名3680200"},
			"digg_count": float64(1),
		},
	}
	card, ok := communityCardFromTopicTagItem(holder)
	if !ok {
		t.Fatal("expected comment holder to produce a card")
	}
	// 保留 Type=post 兼容旧前端逻辑，但必须标 Kind=comment 并携带评论详情参数
	if card.Type != "post" || card.Kind != "comment" {
		t.Fatalf("unexpected type/kind: %q/%q", card.Type, card.Kind)
	}
	if card.ID != "7706472220546532158" {
		t.Fatalf("comment id = %q", card.ID)
	}
	if card.GroupID != "7705101091821830681" || card.BookID != "11111" || card.ServiceID != 6 {
		t.Fatalf("comment context = group %q book %q service %d", card.GroupID, card.BookID, card.ServiceID)
	}
	if card.Text != "这本不错" {
		t.Fatalf("comment text fallback = %q", card.Text)
	}
}

func TestCommunityItem134PostDataAndForumHolderIDs(t *testing.T) {
	postCard, ok := communityCardFromTopicTagItem(map[string]any{
		"post_data": map[string]any{
			"post_id":      "7721437281609204262",
			"title":        "张铁真是不想混了",
			"pure_content": "帖子正文",
			"user_info":    map[string]any{"user_name": "作者甲"},
		},
	})
	if !ok || postCard.Kind != "post" || postCard.ID != "7721437281609204262" {
		t.Fatalf("post_data card = %+v ok=%v", postCard, ok)
	}

	forumCard, ok := communityCardFromTopicTagItem(map[string]any{
		"forum": map[string]any{
			"forum_id":   "7001",
			"forum_name": "书荒圈",
			"desc":       "圈子简介",
		},
	})
	if !ok || forumCard.Kind != "forum" || forumCard.ID != "7001" || forumCard.ForumID != "7001" {
		t.Fatalf("forum card = %+v ok=%v", forumCard, ok)
	}
}

func TestCommunityItem134TagTopicCardAndDetailKind(t *testing.T) {
	tagCard := communityCardFromTopicSearch(map[string]any{
		"topic_id":      "7229843471819883063",
		"topic_title":   "这有一些题都没说，比如男主的女装和孩子们幼儿园",
		"tag_topic_id":  "7229843471819883063",
		"tag_topic_tag": "这有一些题都没说，比如男主的女装和孩子们幼儿园",
		"topic_type":    float64(16),
		"comment_count": float64(0),
	}, "")
	if tagCard.Kind != "tag" || tagCard.TagName != "这有一些题都没说，比如男主的女装和孩子们幼儿园" || tagCard.TopicType != 16 {
		t.Fatalf("tag card = %+v", tagCard)
	}

	oldTopic := communityCardFromTopicSearch(map[string]any{
		"topic_id":      "7705101091821830681",
		"topic_title":   "书荒有什么好看的互推一下，我先来",
		"topic_type":    float64(9),
		"comment_count": float64(276),
	}, "")
	if oldTopic.Kind != "topic" || oldTopic.TagName != "" {
		t.Fatalf("old topic card = %+v", oldTopic)
	}

	detail, _ := parseCommunityTopicDetail(map[string]any{
		"topic_id":      "7229843471819883063",
		"title":         "标签话题",
		"topic_type":    float64(16),
		"tag_topic_tag": "标签话题",
		"content":       `{"materials":[],"skeleton":{"data":"","type":"html"}}`,
	}, map[string]any{"comment_count": float64(0), "card_tips": "0个帖子"})
	if detail == nil || detail.Kind != "tag" || detail.TagName != "标签话题" || detail.TopicType != 16 {
		t.Fatalf("tag detail = %+v", detail)
	}
	if detail.CommentCount != 0 {
		t.Fatalf("empty tag must not fake discussion count, got %d", detail.CommentCount)
	}
	if detail.RichContent.HTML != "" {
		t.Fatalf("empty skeleton rich content should be empty, got %q", detail.RichContent.HTML)
	}
}

func TestCommunityItem134CommentDetailConversion(t *testing.T) {
	s := &Service{}
	s.rememberCommunityTopicMeta("7705101091821830681", communityTopicMeta{
		Title:        "书荒有什么好看的互推一下，我先来",
		TopicType:    9,
		CommentCount: 276,
	})
	post := s.communityPostDetailFromComment("", map[string]any{
		"comment_id":     "7706472220546532158",
		"group_id":       "7705101091821830681",
		"book_id":        "11111",
		"service_id":     float64(6),
		"text":           "",
		"text_exts":      []any{map[string]any{"text": "这本不错", "tp": float64(0)}},
		"digg_count":     float64(1),
		"reply_count":    float64(1),
		"user_info":      map[string]any{"user_name": "用户名3680200", "avatar_thumb": "https://img.example.test/a.jpg"},
		"book_info_list": []any{map[string]any{"book_id": "7444482186822044734", "book_name": "游戏入侵：我称帝了玩家才穿越"}},
	}, "7705101091821830681")

	if post.ID != "7706472220546532158" {
		t.Fatalf("post id = %q", post.ID)
	}
	if post.Title != "书荒有什么好看的互推一下，我先来" {
		t.Fatalf("post title = %q", post.Title)
	}
	if post.Text != "这本不错" || post.PureContent != "这本不错" {
		t.Fatalf("post text = %q / %q", post.Text, post.PureContent)
	}
	if post.AuthorName != "用户名3680200" {
		t.Fatalf("author = %q", post.AuthorName)
	}
	if len(post.Books) != 1 || post.Books[0].ID != "7444482186822044734" {
		t.Fatalf("books = %+v", post.Books)
	}
	if post.Topic == nil || post.Topic.ID != "7705101091821830681" || post.Topic.CommentCount != 276 {
		t.Fatalf("topic = %+v", post.Topic)
	}
}

func TestCommunityItem134ReplyPageMapping(t *testing.T) {
	page := normalizeCommunityReplyPage(map[string]any{
		"comment":  map[string]any{"comment_id": "c1"},
		"count":    float64(1),
		"has_more": false,
		"reply_list": []any{
			map[string]any{
				"reply_id":            "7722423975816626969",
				"reply_to_comment_id": "7706472220546532158",
				"text":                "这叫一本吗",
				"reply_cnt":           float64(2),
				"digg_count":          float64(1),
				"user_info":           map[string]any{"user_name": "麻麻鱼OvO"},
			},
		},
	})
	if len(page.Items) != 1 {
		t.Fatalf("replies = %d", len(page.Items))
	}
	reply := page.Items[0]
	if reply.ID != "7722423975816626969" || reply.Text != "这叫一本吗" || reply.AuthorName != "麻麻鱼OvO" || reply.ReplyCount != 2 {
		t.Fatalf("reply = %+v", reply)
	}
	if page.HasMore {
		t.Fatal("comment-detail replies must not reuse post comment cursor paging")
	}
	if page.Total != 1 {
		t.Fatalf("reply total = %d", page.Total)
	}
}
