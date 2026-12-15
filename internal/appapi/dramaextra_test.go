package appapi

import "testing"

// 短剧发送链路的 body 组装：枚举与字段位置一旦写错，服务端只回「参数错误」，
// 前端看不出所以然。这里把四种场景钉死。
func TestDramaCommentBodySeries(t *testing.T) {
	body := dramaCommentBody("7617041189329439806", "series", "7617041189329439806", "好看", 8, 320)

	if body["group_id"] != "7617041189329439806" {
		t.Fatalf("剧评 group_id 应是 seriesId：%#v", body["group_id"])
	}
	if body["group_type"] != 1 || body["data_type"] != 3 || body["comment_type"] != 0 || body["commit_source"] != 12 {
		t.Fatalf("剧评枚举不符：%#v", body)
	}
	if _, ok := body["score"]; ok {
		t.Fatalf("score 不能放顶层：%#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil {
		t.Fatalf("缺 business_param：%#v", body)
	}
	if bp["book_id"] != "7617041189329439806" || bp["score"] != 8 {
		t.Fatalf("business_param 的 book_id/score 不符：%#v", bp)
	}
	trans, _ := bp["trans_param"].(map[string]any)
	if trans == nil || trans["watch_duration"] != "320" {
		t.Fatalf("watch_duration 应是字符串秒数：%#v", bp["trans_param"])
	}
	shark, _ := bp["shark_param"].(map[string]any)
	if shark == nil || shark["type"] != "short_play" || shark["aid"] != AID {
		t.Fatalf("shark_param 不符：%#v", bp["shark_param"])
	}
}

func TestDramaCommentBodyEpisode(t *testing.T) {
	body := dramaCommentBody("7711343230100458521", "ep", "7711343220805864510", "第一集好看", 0, 60)

	if body["group_id"] != "7711343230100458521" {
		t.Fatalf("集评 group_id 应是 videoId：%#v", body["group_id"])
	}
	if body["group_type"] != 1 || body["data_type"] != 4 || body["commit_source"] != 3 {
		t.Fatalf("集评枚举不符（group_type=1/data_type=4/commit_source=3）：%#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil {
		t.Fatalf("缺 business_param：%#v", body)
	}
	if bp["book_id"] != "7711343220805864510" {
		t.Fatalf("集评 business_param.book_id 应是 seriesId：%#v", bp["book_id"])
	}
	if _, ok := bp["score"]; ok {
		t.Fatalf("集评不该带 score：%#v", bp)
	}
	trans, _ := bp["trans_param"].(map[string]any)
	if trans == nil || trans["watch_duration"] != "60" {
		t.Fatalf("集评也要带 watch_duration：%#v", bp["trans_param"])
	}
}

func TestDramaCommentBodyFallsBackToTargetID(t *testing.T) {
	body := dramaCommentBody("123", "ep", "", "内容", 0, 0)
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil || bp["book_id"] != "123" {
		t.Fatalf("seriesId 为空时应退回 targetId：%#v", body)
	}
}

func TestDramaDanmakuBody(t *testing.T) {
	body := dramaDanmakuBody("7711343230100458521", "7711343220805864510", "笑死", 19500)

	if body["group_id"] != "7711343230100458521" {
		t.Fatalf("弹幕 group_id 应是 videoId：%#v", body["group_id"])
	}
	if body["group_type"] != 30 || body["data_type"] != 20 || body["commit_source"] != 1500 {
		t.Fatalf("弹幕枚举不符：%#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil || bp["book_id"] != "7711343220805864510" {
		t.Fatalf("弹幕 business_param.book_id 应是 seriesId：%#v", bp)
	}
	if bp["offset"] != int64(19500) {
		t.Fatalf("弹幕 offset 应在 business_param 里且为毫秒：%#v", bp["offset"])
	}
	shark, _ := bp["shark_param"].(map[string]any)
	if shark == nil || shark["type"] != "short_play" {
		t.Fatalf("弹幕 shark_param 不符：%#v", bp["shark_param"])
	}
}

func TestDramaReplyBody(t *testing.T) {
	body := dramaReplyBody("7711343220805864510", "root-1", "user-9", "", "同意")

	if body["group_type"] != 1 || body["data_type"] != 2 || body["commit_source"] != 13 {
		t.Fatalf("回复枚举不符：%#v", body)
	}
	if body["reply_to_comment_id"] != "root-1" || body["reply_to_userid"] != "user-9" {
		t.Fatalf("回复目标字段不符：%#v", body)
	}
	if _, ok := body["reply_to_replyid"]; ok {
		t.Fatalf("回复一级评论时不该带 reply_to_replyid：%#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp == nil || bp["book_id"] != "7711343220805864510" {
		t.Fatalf("回复 business_param.book_id 不符：%#v", bp)
	}

	level2 := dramaReplyBody("7711343220805864510", "root-1", "user-9", "reply-2", "同意")
	if level2["reply_to_replyid"] != "reply-2" {
		t.Fatalf("回复楼中楼应带 reply_to_replyid：%#v", level2)
	}
}
