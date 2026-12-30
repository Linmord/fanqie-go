package appapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fanqie-go/internal/fcutil"
)

// 短剧发送链路的 body 组装：枚举与字段位置一旦写错，服务端只回「参数错误」，
// 前端看不出所以然。这里把四种场景钉死。
func TestDramaCommentBodySeries(t *testing.T) {
	body := dramaCommentBody("7617041189329439806", "series", "7617041189329439806", "好看", 8, 320)

	if body["group_id"] != "7617041189329439806" {
		t.Fatalf("剧评 group_id 应是 seriesId：%#v", body["group_id"])
	}
	if body["group_type"] != 1 || body["data_type"] != 2 || body["comment_type"] != 0 || body["commit_source"] != 12 {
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
	if shark == nil || shark["comment_type"] != "playlet_comment" || shark["type"] != nil {
		t.Fatalf("shark_param 不符：%#v", bp["shark_param"])
	}
}

func TestDramaRatingOnlyBodyUsesFakeBookType(t *testing.T) {
	body := dramaCommentBody("7617041189329439806", "series", "7617041189329439806", "", 8, 0)
	if body["data_type"] != 3 || body["commit_source"] != 12 {
		t.Fatalf("rating-only body mismatch: %#v", body)
	}
}

func TestNormalizeDramaCommentInput(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		text    string
		score   int
		wantErr bool
	}{
		{name: "剧评正文", kind: "series", text: " 好看 ", score: 8},
		{name: "纯星级剧评", kind: "series", score: 8},
		{name: "集评正文", kind: "ep", text: "第一集不错"},
		{name: "剧评无正文无评分", kind: "series", text: " ", wantErr: true},
		{name: "集评无正文", kind: "ep", score: 8, wantErr: true},
		{name: "评分越界", kind: "series", score: 11, wantErr: true},
		{name: "未知类型", kind: "other", text: "内容", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, text, err := NormalizeDramaCommentInput(tc.kind, tc.text, tc.score)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v，期望错误=%v", err, tc.wantErr)
			}
			if err == nil {
				if kind != tc.kind {
					t.Fatalf("kind = %q，期望 %q", kind, tc.kind)
				}
				if text != strings.TrimSpace(tc.text) {
					t.Fatalf("text = %q，期望规范化后的 %q", text, strings.TrimSpace(tc.text))
				}
			}
		})
	}
}

func TestDramaCommentDeleteBody(t *testing.T) {
	body := dramaCommentDeleteBody("7719672982832300824", 2)
	if body["data_type"] != 4 || body["service_id"] != 2 || body["comment_id"] != "7719672982832300824" {
		t.Fatalf("delete body mismatch: %#v", body)
	}
	if _, err := (&AppApi{}).DramaCommentDelete("7719672982832300824", 1, ""); err == nil {
		t.Fatal("invalid comment service type must be rejected")
	}
}

func TestDramaCommentDeleteBodyServiceTypes(t *testing.T) {
	for _, serviceID := range []int{3, 4} {
		body := dramaCommentDeleteBody("7719672982832300824", serviceID)
		if body["data_type"] != 4 || body["service_id"] != serviceID {
			t.Fatalf("service_id=%d delete body mismatch: %#v", serviceID, body)
		}
	}
}

func TestFlattenCommentCanDeleteIsOptional(t *testing.T) {
	base := map[string]any{
		"common": map[string]any{
			"service_id": json.Number("3"),
			"content":    map[string]any{"text": ""},
			"user_info":  map[string]any{"base_info": map[string]any{"user_name": "测试用户"}},
		},
	}
	without, ok := flattenComment(base, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment 返回类型不符")
	}
	if _, exists := without["canDelete"]; exists {
		t.Fatalf("上游未返回 can_user_del 时不应合成 false：%#v", without)
	}

	base["can_user_del"] = false
	denied, ok := flattenComment(base, false).(map[string]any)
	if !ok || denied["canDelete"] != false {
		t.Fatalf("上游明确禁止删除时应保留 false：%#v", denied)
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

func TestFlattenCommentServiceIDFallbackByDataType(t *testing.T) {
	cases := []struct {
		name     string
		dataType any
		want     float64
	}{
		{name: "剧评正文", dataType: json.Number("2"), want: 2},
		{name: "纯评分", dataType: json.Number("3"), want: 3},
		{name: "集评", dataType: json.Number("4"), want: 4},
		{name: "小说段评", dataType: json.Number("1"), want: 1},
		{name: "缺失字段", dataType: nil, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comment := map[string]any{
				"data_type": tc.dataType,
				"common": map[string]any{
					"content": map[string]any{"text": "测试评论"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "测试用户"},
					},
				},
			}
			flat, ok := flattenComment(comment, false).(map[string]any)
			if !ok {
				t.Fatalf("flattenComment 返回类型不符")
			}
			if got := fcutil.Num(flat["serviceId"]); got != tc.want {
				t.Fatalf("serviceId = %v，期望 %v", got, tc.want)
			}
		})
	}
}

func TestFlattenCommentServiceIDKeepsCommon(t *testing.T) {
	comment := map[string]any{
		"data_type": json.Number("3"),
		"common": map[string]any{
			"service_id": json.Number("4"),
			"content":    map[string]any{"text": "集评"},
			"user_info": map[string]any{
				"base_info": map[string]any{"user_name": "测试用户"},
			},
		},
	}
	flat, ok := flattenComment(comment, false).(map[string]any)
	if !ok {
		t.Fatalf("flattenComment 返回类型不符")
	}
	if got := fcutil.Num(flat["serviceId"]); got != 4 {
		t.Fatalf("common.service_id 有值时不应被 data_type 覆盖：%v", got)
	}
}

func TestFlattenReplyServiceIDFallbackByDataType(t *testing.T) {
	comment := map[string]any{
		"data_type": json.Number("4"),
		"reply_id":  "reply-1",
		"common": map[string]any{
			"content": map[string]any{"text": "回复集评"},
			"user_info": map[string]any{
				"base_info": map[string]any{"user_name": "测试用户"},
			},
		},
	}
	flat, ok := flattenComment(comment, true).(map[string]any)
	if !ok {
		t.Fatalf("flattenComment 返回类型不符")
	}
	if got := fcutil.Num(flat["serviceId"]); got != 4 {
		t.Fatalf("回复缺 service_id 时应按 data_type 兜底为 4，得到 %v", got)
	}
	if got := fcutil.StrOf(flat["id"]); got != "reply-1" {
		t.Fatalf("回复 id 应取 reply_id，得到 %q", got)
	}
}

func TestDramaCommentDiggBody(t *testing.T) {
	like := dramaCommentDiggBody("7719672982832300824", 2, true)
	if like["action_type"] != 8 || like["object_type"] != 2 {
		t.Fatalf("点赞枚举不符：%#v", like)
	}
	if like["object_id"] != "7719672982832300824" || like["comment_type"] != 2 {
		t.Fatalf("点赞目标字段不符：%#v", like)
	}
	bp, _ := like["business_param"].(map[string]any)
	shark, _ := bp["shark_param"].(map[string]any)
	if shark == nil || shark["comment_type"] != "playlet_comment" {
		t.Fatalf("短剧评论 shark_param 缺 comment_type：%#v", like)
	}

	unlike := dramaCommentDiggBody("7719672982832300824", 4, false)
	if unlike["action_type"] != 9 || unlike["comment_type"] != 4 {
		t.Fatalf("取消点赞枚举不符：%#v", unlike)
	}
}

func TestDramaCommentDiggValidation(t *testing.T) {
	if err := (&AppApi{}).DramaCommentDigg(" ", 2, true, ""); err == nil {
		t.Fatal("空评论 ID 必须被拒绝")
	}
	if err := (&AppApi{}).DramaCommentDigg("7719672982832300824", 1, true, ""); err == nil {
		t.Fatal("非法评论类型必须被拒绝")
	}
}

func TestIsCommentDuplicateDiggError(t *testing.T) {
	if !isCommentDuplicateDiggError(&commentAPIError{Code: 103010, Message: "已点赞"}) {
		t.Fatal("103010 应识别为重复点赞")
	}
	if isCommentDuplicateDiggError(&commentAPIError{Code: 103011, Message: "其他错误"}) {
		t.Fatal("其他错误码不应识别为重复点赞")
	}
	if !isCommentDuplicateDiggError(errors.New("重复点赞")) {
		t.Fatal("重复点赞文案应识别为幂等成功")
	}
	if isCommentDuplicateDiggError(nil) {
		t.Fatal("nil 不应判为重复点赞")
	}
}
