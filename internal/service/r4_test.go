package service

import (
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestNormalizeSearchTopicRichFields(t *testing.T) {
	topic := map[string]any{
		"recommend_group_id": "g1",
		"search_high_light": map[string]any{
			"title":   map[string]any{"rich_text": "<em>书荒</em>了救救我", "text": "书荒了救救我"},
			"content": map[string]any{"rich_text": "在<em>我书荒</em>的时候拯救了我", "text": "在我书荒的时候拯救了我"},
		},
		"topic_desc": map[string]any{
			"topic_id":           "6918970253993099776",
			"topic_title":        "书荒了救救我",
			"topic_content":      "在我书荒的时候拯救了我",
			"topic_cover":        "https://p3-reading-sign.fqnovelpic.com/real-cover.jpg",
			"comment_count":      float64(11127),
			"visit_count":        float64(114575702),
			"with_book_count":    float64(11093),
			"digg_count":         float64(0),
			"user_id":            "3034269348793710",
			"expand_topic_cover": "https://example.com/expand.heic",
		},
	}
	out := normalizeSearchTopic(topic, map[string]any{})
	if out == nil {
		t.Fatal("expected non-nil topic item")
	}
	if out["type"] != "community" || out["id"] != "6918970253993099776" || out["topicId"] != "6918970253993099776" {
		t.Fatalf("unexpected id fields: %#v", out)
	}
	if out["title"] != "书荒了救救我" || out["topicTitle"] != "书荒了救救我" {
		t.Fatalf("title should use plain topic_title: %#v", out)
	}
	if out["abstract"] != "在我书荒的时候拯救了我" || out["content"] != "在我书荒的时候拯救了我" {
		t.Fatalf("abstract/content mismatch: %#v", out)
	}
	if out["cover"] != "https://p3-reading-sign.fqnovelpic.com/real-cover.jpg" {
		t.Fatalf("cover should use topic_cover: %#v", out["cover"])
	}
	if out["highlightTitle"] != "<em>书荒</em>了救救我" {
		t.Fatalf("highlightTitle should be rich_text: %#v", out["highlightTitle"])
	}
	if out["highlightAbstract"] != "在<em>我书荒</em>的时候拯救了我" || out["highlightContent"] != out["highlightAbstract"] {
		t.Fatalf("highlightContent/Abstract mismatch: %#v", out)
	}
	if fcutil.Num(out["commentCount"]) != 11127 || fcutil.Num(out["visitCount"]) != 114575702 || fcutil.Num(out["withBookCount"]) != 11093 {
		t.Fatalf("counts mismatch: %#v", out)
	}
	if _, ok := out["likedCount"]; !ok {
		t.Fatalf("likedCount should be present even when digg_count is 0: %#v", out)
	}
	if out["userId"] != "3034269348793710" {
		t.Fatalf("userId mismatch: %#v", out["userId"])
	}
	if _, ok := out["userName"]; ok {
		t.Fatalf("userName must not be fabricated from sample comment: %#v", out["userName"])
	}
}

func TestParseCommentItemAndReplies(t *testing.T) {
	replyRaw := map[string]any{
		"reply_id":            "r-new",
		"reply_to_comment_id": "c-top",
		"reply_to_reply_id":   "r-old",
		"reply_to_user_info":  map[string]any{"base_info": map[string]any{"user_id": "4189611534323588", "user_name": "七杯水/"}},
		"Common": map[string]any{
			"content":          map[string]any{"text": "同感，码住看看"},
			"create_timestamp": float64(1767230000),
			"user_info": map[string]any{
				"base_info": map[string]any{
					"user_id":     "73751237657",
					"user_name":   "明是雨",
					"user_avatar": "https://example.com/a.jpg",
				},
			},
		},
		"stat":        map[string]any{"digg_count": float64(2), "reply_count": float64(0)},
		"user_action": map[string]any{"user_digg": true},
	}
	entry := map[string]any{"reply": replyRaw}
	c := parseCommentItem(entry)
	if c.ID != "r-new" || c.CommentID != "r-new" {
		t.Fatalf("reply id mismatch: %#v", c)
	}
	if c.UserID != "73751237657" || c.Nickname != "明是雨" || c.Content != "同感，码住看看" || c.Text != "同感，码住看看" {
		t.Fatalf("reply common fields mismatch: %#v", c)
	}
	if c.User == nil || c.User.UserID != "73751237657" || c.User.Nickname != "明是雨" || c.User.Avatar != "https://example.com/a.jpg" {
		t.Fatalf("reply user mismatch: %#v", c.User)
	}
	if c.LikedCount != 2 || !c.IsLiked || !c.Liked {
		t.Fatalf("reply like fields mismatch: %#v", c)
	}
	if c.ReplyTo == nil || c.ReplyTo.CommentID != "c-top" || c.ReplyTo.ReplyID != "r-old" ||
		c.ReplyTo.UserID != "4189611534323588" || c.ReplyTo.Nickname != "七杯水/" {
		t.Fatalf("replyTo mismatch: %#v", c.ReplyTo)
	}

	topRaw := map[string]any{
		"comment_id": "c-top",
		"common": map[string]any{
			"content":          map[string]any{"text": "漫改肯定做不到所有人满意"},
			"create_timestamp": float64(1767200000),
			"user_info":        map[string]any{"base_info": map[string]any{"user_id": "4189611534323588", "user_name": "七杯水/"}},
		},
		"stat":        map[string]any{"digg_count": float64(4), "reply_count": float64(3)},
		"user_action": map[string]any{"user_digg": false},
	}
	page := normalizeReplyPage(map[string]any{
		"common_list_info": map[string]any{"cursor": `{"offset":3}`, "has_more": true, "total": float64(3)},
		"reply_list":       []any{map[string]any{"reply": replyRaw}},
	}, "")
	if len(page.Items) != 1 || page.Items[0].ID != "r-new" || !page.HasMore || page.Cursor == "" || page.Total != 3 {
		t.Fatalf("reply page mismatch: %#v", page)
	}
	// 空页不应透传 hasMore/cursor。
	empty := normalizeReplyPage(map[string]any{
		"common_list_info": map[string]any{"cursor": "c1", "has_more": true, "total": float64(3)},
		"reply_list":       []any{},
	}, "")
	if len(empty.Items) != 0 || empty.HasMore || empty.Cursor != "" {
		t.Fatalf("empty reply page should reset hasMore/cursor: %#v", empty)
	}
	_ = topRaw
}

func TestNormalizePostDetailAuthorAndLiked(t *testing.T) {
	data := map[string]any{
		"mix_data": []any{
			map[string]any{
				"data_type": float64(3),
				"parent": map[string]any{
					"data_type": float64(5),
					"forum": map[string]any{
						"forum_id": "7459684836924576574",
						"common":   map[string]any{"title": "车越粉人越狠这榜一我当定了", "parent_id": "7448581895861849112", "parent_type": "1"},
					},
				},
				"post": map[string]any{
					"post_id": "7720279576735138366",
					"common": map[string]any{
						"title":            "关于一些漫剧的思考",
						"content":          map[string]any{"text": "正文内容"},
						"create_timestamp": float64(1767230000),
						"post_type":        float64(24),
						"user_info": map[string]any{
							"user_id":        "#c1967_encoded==",
							"encode_user_id": "#c1967_encoded==",
							"base_info":      map[string]any{"user_id": "73751237657", "user_name": "明是雨", "user_avatar": "https://example.com/a.jpg"},
						},
					},
					"expand":      map[string]any{"book_id": "7448581895861849112", "schema": "dragon1967://ugcPostDetails?postId=7720279576735138366"},
					"stat":        map[string]any{"digg_count": float64(5), "reply_count": float64(12)},
					"user_action": map[string]any{"user_digg": true},
				},
			},
		},
	}
	post, ok := normalizePostDetail(data, "7720279576735138366")
	if !ok || post == nil {
		t.Fatal("expected normalized post detail")
	}
	p := post.FeedItem
	if p.ID != "7720279576735138366" || p.Kind != "post" || p.Type != "post" {
		t.Fatalf("id/kind mismatch: %#v", p)
	}
	if p.AuthorID != "73751237657" || p.UserID != "73751237657" {
		t.Fatalf("author should prefer numeric base_info.user_id, got %q", p.AuthorID)
	}
	if p.Author == nil || p.Author.Nickname != "明是雨" {
		t.Fatalf("author info mismatch: %#v", p.Author)
	}
	if !p.IsLiked || !p.Liked || p.LikedCount != 5 || p.CommentCount != 12 {
		t.Fatalf("liked/stat mismatch: %#v", p)
	}
	if p.ForumBookID != "7448581895861849112" || p.ForumID != "7459684836924576574" {
		t.Fatalf("forum/book ids mismatch: %#v", p)
	}
	if post.ForumTitle != "车越粉人越狠这榜一我当定了" {
		t.Fatalf("forum title mismatch: %#v", post.ForumTitle)
	}
}

func TestNormalizeCircleTopicKindAndAuthor(t *testing.T) {
	tp := map[string]any{
		"topic_id":      "6918970253993099776",
		"topic_title":   "书荒了救救我",
		"topic_content": "在我书荒的时候拯救了我",
		"topic_cover":   "https://p3-reading-sign.fqnovelpic.com/c.jpg",
		"comment_count": float64(11127),
		"digg_count":    float64(9),
		"user_info":     map[string]any{"base_info": map[string]any{"user_id": "3034269348793710", "user_name": "作者甲"}},
		"has_digg":      true,
	}
	item, ok := normalizeCircleTopic(tp, "7459684836924576574")
	if !ok {
		t.Fatal("expected normalized circle topic")
	}
	if item.Type != "post" || item.Kind != "topic" || item.TopicID != "6918970253993099776" {
		t.Fatalf("topic kind/id mismatch: %#v", item)
	}
	if item.AuthorID != "3034269348793710" || item.Author == nil || item.Author.Nickname != "作者甲" {
		t.Fatalf("topic author mismatch: %#v", item)
	}
	if !item.IsLiked || item.LikedCount != 9 || item.CommentCount != 11127 {
		t.Fatalf("topic liked/count mismatch: %#v", item)
	}
}

func TestCircleInfoForumIDAlias(t *testing.T) {
	info := normalizeCircleForum(map[string]any{
		"forum_id": "7459684836924576574",
		"common":   map[string]any{"forum_name": "车越粉人越狠这榜一我当定了"},
	})
	if info.ID != "7459684836924576574" || info.ForumID != info.ID {
		t.Fatalf("forumId alias mismatch: %#v", info)
	}
}
