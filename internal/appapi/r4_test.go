package appapi

import "testing"

func TestBuildPostCommentAddBody(t *testing.T) {
	body := buildPostCommentAddBody("7720279576735138366", "7448581895861849112", "确实不错")
	if body["commit_source"] != 10 || body["group_id"] != "7720279576735138366" || body["group_type"] != 3 ||
		body["data_type"] != 11 || body["text"] != "确实不错" || body["aid"] != 1967 {
		t.Fatalf("unexpected add body: %#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil || bp["book_id"] != "7448581895861849112" {
		t.Fatalf("missing business_param.book_id: %#v", body["business_param"])
	}
	if _, ok := bp["shark_param"].(map[string]any); !ok {
		t.Fatalf("missing shark_param: %#v", bp)
	}
}

func TestBuildPostCommentReplyBody(t *testing.T) {
	body := buildPostCommentReplyBody("p1", "c1", "u1", "", "b1", "同感")
	if body["commit_source"] != 11 || body["reply_to_comment_id"] != "c1" || body["reply_to_userid"] != "u1" ||
		body["group_type"] != 3 || body["data_type"] != 11 || body["aid"] != 1967 {
		t.Fatalf("unexpected reply body: %#v", body)
	}
	if _, exists := body["reply_to_replyid"]; exists {
		t.Fatalf("reply_to_replyid should be omitted when empty")
	}
	body2 := buildPostCommentReplyBody("p1", "c1", "u1", "r1", "b1", "同感")
	if body2["reply_to_replyid"] != "r1" {
		t.Fatalf("missing reply_to_replyid: %#v", body2)
	}
}

func TestBuildPostCommentDeleteBody(t *testing.T) {
	c := buildPostCommentDeleteBody("c1", false, 11)
	if c["comment_id"] != "c1" || c["service_id"] != 11 || c["data_type"] != 4 || c["aid"] != 1967 {
		t.Fatalf("unexpected comment delete body: %#v", c)
	}
	r := buildPostCommentDeleteBody("r1", true, 11)
	if r["data_type"] != 9 {
		t.Fatalf("reply delete should use data_type 9: %#v", r)
	}
}

func TestBuildPostLikeBody(t *testing.T) {
	on := buildPostLikeBody("p1", true)
	if on["object_id"] != "p1" || on["object_type"] != 4 || on["action_type"] != 3 || on["aid"] != 1967 {
		t.Fatalf("unexpected like body: %#v", on)
	}
	off := buildPostLikeBody("p1", false)
	if off["action_type"] != 4 {
		t.Fatalf("unlike should use action_type 4: %#v", off)
	}
}

func TestBuildPostCommentLikeBody(t *testing.T) {
	on := buildPostCommentLikeBody("c1", true)
	if on["object_id"] != "c1" || on["object_type"] != 2 || on["action_type"] != 8 || on["comment_type"] != 11 || on["aid"] != 1967 {
		t.Fatalf("unexpected comment like body: %#v", on)
	}
	off := buildPostCommentLikeBody("c1", false)
	if off["action_type"] != 9 {
		t.Fatalf("comment unlike should use action_type 9: %#v", off)
	}
}

func TestBuildUserFollowBody(t *testing.T) {
	on := buildUserFollowBody("73751237657", true)
	if on["relative_id"] != "73751237657" || on["relative_type"] != 2 || on["action_type"] != 1 || on["is_cancelled"] != false {
		t.Fatalf("unexpected follow body: %#v", on)
	}
	off := buildUserFollowBody("73751237657", false)
	if off["action_type"] != 0 {
		t.Fatalf("unfollow should use action_type 0: %#v", off)
	}
}
