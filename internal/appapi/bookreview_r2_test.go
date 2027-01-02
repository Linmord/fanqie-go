package appapi

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestFlattenBookReviewReply(t *testing.T) {
	raw := `{
      "Common": {
        "comment_type": 21,
        "content": {"text": "有女主吗？"},
        "create_timestamp": 1794105855,
        "group_id": "7694963562489318424",
        "service_id": 2,
        "user_info": {"base_info": {"user_id": "3455111077299488", "user_name": "疯子或骗子", "user_avatar": "http://a/x.heic"}}
      },
      "reply_id": "7705597227796972313",
      "reply_to_comment_id": "7703175894006154008",
      "reply_to_reply_id": "",
      "reply_to_user_info": {"base_info": {"user_id": "999", "user_name": "被回复人"}},
      "stat": {"digg_count": 3, "reply_count": 1},
      "user_action": {"user_digg": true}
    }`
	var rawObj any
	if err := json.Unmarshal([]byte(raw), &rawObj); err != nil {
		t.Fatal(err)
	}
	item := flattenBookReviewReply(rawObj)
	if item == nil {
		t.Fatal("nil item")
	}
	if item["id"] != "7705597227796972313" || item["content"] != "有女主吗？" {
		t.Fatalf("unexpected: %v", item)
	}
	if item["liked"] != true {
		t.Errorf("liked=%v", item["liked"])
	}
	if fmt.Sprint(item["likedCount"]) != "3" {
		t.Errorf("likedCount=%v", item["likedCount"])
	}
	u := item["user"].(map[string]any)
	if u["id"] != "3455111077299488" || u["nickname"] != "疯子或骗子" || u["avatar"] != "https://a/x.heic" {
		t.Errorf("user=%v", u)
	}
	rt, ok := item["replyTo"].(map[string]any)
	if !ok || rt["nickname"] != "被回复人" || rt["userId"] != "999" {
		t.Errorf("replyTo=%v", item["replyTo"])
	}
	if item["replyToCommentId"] != "7703175894006154008" {
		t.Errorf("replyToCommentId=%v", item["replyToCommentId"])
	}
}

func TestFlattenBookReviewUserIdAndBookInfo(t *testing.T) {
	raw := `{
      "comment_id": "c1",
      "common": {
        "comment_type": 21, "content": {"text": "好书"},
        "create_timestamp": 1700000000, "group_id": "book1", "service_id": 2,
        "user_info": {"base_info": {"user_id": "u1", "user_name": "读者", "user_avatar": "http://a/u.jpg"}}
      },
      "expand": {"book_id": "book1", "score": 9, "book_info": {"book_name": "书名", "author": "作者", "thumb_url": "http://a/c.jpg"}},
      "stat": {"digg_count": 7, "reply_count": 2},
      "user_action": {"user_digg": false}
    }`
	var rawObj any
	_ = json.Unmarshal([]byte(raw), &rawObj)
	item := flattenBookReview(rawObj)
	if item["userId"] != "u1" || item["bookId"] != "book1" {
		t.Fatalf("ids: %v", item)
	}
	if item["bookTitle"] != "书名" || item["bookAuthor"] != "作者" || item["bookCover"] != "https://a/c.jpg" {
		t.Fatalf("book info: %v", item)
	}
	if fmt.Sprint(item["rating"]) != "9" {
		t.Errorf("rating=%v", item["rating"])
	}
}

func TestDiggCountFromResponse(t *testing.T) {
	if n, ok := diggCountFromResponse(map[string]any{"reply": map[string]any{"stat": map[string]any{"digg_count": json.Number("61")}}}); !ok || n != 61 {
		t.Fatalf("n=%d ok=%v", n, ok)
	}
	if _, ok := diggCountFromResponse(map[string]any{}); ok {
		t.Fatal("empty response should not yield count")
	}
}
