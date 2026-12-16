package appapi

import "testing"

func rawNovelComment(userID, userName, creatorID string, isAuthor bool, titles []any) map[string]any {
	return map[string]any{
		"comment_id": "7454200162056192792",
		"common": map[string]any{
			"service_id": 1,
			"content":    map[string]any{"text": "新年快乐！"},
			"user_info": map[string]any{
				"user_id": userID,
				"base_info": map[string]any{
					"user_id":   userID,
					"user_name": userName,
				},
				"user_tag": map[string]any{
					"is_author":       isAuthor,
					"is_vip":          false,
					"user_title_info": titles,
				},
			},
		},
		"expand": map[string]any{
			"book_id":    "7346057588347259929",
			"creator_id": creatorID,
		},
	}
}

func TestFlattenNovelCommentDistinguishesBookAuthorFromPlatformWriter(t *testing.T) {
	rootAuthor := rawNovelComment(
		"2140100841977241", "不要大脑要小脑", "2140100841977241", true,
		[]any{map[string]any{"zh_title": "svip", "en_title": "svip", "is_vip_title": true}},
	)
	got, ok := flattenComment(rootAuthor, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if got["isBookAuthor"] != true {
		t.Fatalf("root author isBookAuthor = %v, want true", got["isBookAuthor"])
	}
	if got["isPlatformWriter"] != false {
		t.Fatalf("root author isPlatformWriter = %v, want false", got["isPlatformWriter"])
	}
	if got["bookId"] != "7346057588347259929" || got["creatorId"] != "2140100841977241" {
		t.Fatalf("structured book metadata lost: %#v", got)
	}

	platformWriter := rawNovelComment(
		"109071526330", "可爱之神 末影界小末", "2140100841977241", true,
		[]any{map[string]any{
			"zh_title": "作家", "en_title": "author", "is_author_title": true,
			"intro": `{"title_name":"作家","title_id":"author"}`,
		}},
	)
	got, ok = flattenComment(platformWriter, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if got["isBookAuthor"] != false {
		t.Fatalf("platform writer isBookAuthor = %v, want false", got["isBookAuthor"])
	}
	if got["isPlatformWriter"] != true {
		t.Fatalf("platform writer isPlatformWriter = %v, want true", got["isPlatformWriter"])
	}

	ordinary := rawNovelComment("87813088224", "普通读者", "2140100841977241", false, []any{})
	got, ok = flattenComment(ordinary, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if got["isBookAuthor"] != false || got["isPlatformWriter"] != false {
		t.Fatalf("ordinary comment identity = (%v, %v)", got["isBookAuthor"], got["isPlatformWriter"])
	}
}

func TestFlattenReplyLeavesUnknownBookAuthorUnset(t *testing.T) {
	reply := map[string]any{
		"reply_id": "7454606280694317886",
		"Common": map[string]any{
			"service_id": 1,
			"content":    map[string]any{"text": "元旦快乐"},
			"user_info": map[string]any{
				"user_id": "109071526330",
				"base_info": map[string]any{
					"user_id":   "109071526330",
					"user_name": "可爱之神 末影界小末",
				},
				"user_tag": map[string]any{
					"is_author": true,
					"user_title_info": []any{map[string]any{
						"zh_title": "作家", "en_title": "author", "is_author_title": true,
					}},
				},
			},
		},
		"expand": map[string]any{
			"book_id":    "7346057588347259929",
			"creator_id": "0",
		},
	}
	got, ok := flattenComment(reply, true).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if _, exists := got["isBookAuthor"]; exists {
		t.Fatalf("reply without structured creator must stay unknown, got isBookAuthor=%v", got["isBookAuthor"])
	}
	if got["isPlatformWriter"] != true {
		t.Fatalf("reply isPlatformWriter = %v, want true", got["isPlatformWriter"])
	}
	if got["bookId"] != "7346057588347259929" {
		t.Fatalf("reply bookId = %v", got["bookId"])
	}
}

func TestCommentHasWriterTitleLevels(t *testing.T) {
	for _, title := range []string{"作家", "作者", "作家Lv.1", "作者Ｌｖ．2"} {
		tag := map[string]any{"user_title_info": []any{map[string]any{"zh_title": title}}}
		if !commentHasWriterTitle(tag) {
			t.Fatalf("title %q should be recognized as platform writer badge", title)
		}
	}
	for _, title := range []string{"svip", "2号地球", "祈愿星"} {
		tag := map[string]any{"user_title_info": []any{map[string]any{"zh_title": title}}}
		if commentHasWriterTitle(tag) {
			t.Fatalf("title %q must not be treated as platform writer title", title)
		}
	}
}
