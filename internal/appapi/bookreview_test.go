package appapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBookReviewsPathFallbackAndRequest(t *testing.T) {
	a := &AppApi{}
	var paths []string
	var bodies []map[string]any
	old := bookReviewCommentCall
	bookReviewCommentCall = func(a *AppApi, path string, body []byte, cookie string) (any, error) {
		paths = append(paths, path)
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("请求 body 不是合法 JSON: %v", err)
		}
		bodies = append(bodies, m)
		if len(paths) == 1 {
			return nil, errors.New("HTTP 404")
		}
		return map[string]any{
			"common_list_info": map[string]any{"cursor": `{"session_id":"s1","offset":7}`, "has_more": true, "total": 16},
			"data_list":        []any{},
		}, nil
	}
	defer func() { bookReviewCommentCall = old }()

	got, err := a.BookReviews("123456", "cur-1", 3, 7, "")
	if err != nil {
		t.Fatalf("BookReviews 回退失败: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/comment/list/123456/v1/" || paths[1] != "/comment/list/123456/v1" {
		t.Fatalf("路径回退不符合预期: %v", paths)
	}
	body := bodies[0]
	if body["comment_source"] != float64(1) || body["comment_type"] != float64(2) || body["group_type"] != float64(1) {
		t.Fatalf("书评枚举不符合抓包: %#v", body)
	}
	if body["group_id"] != "123456" || body["count"] != float64(7) || body["sort"] != float64(3) || body["cursor"] != "cur-1" {
		t.Fatalf("分页/排序参数不符合预期: %#v", body)
	}
	bp, _ := body["business_param"].(map[string]any)
	if bp["book_id"] != "123456" {
		t.Fatalf("business_param.book_id 错误: %#v", bp)
	}
	m := got.(map[string]any)
	if m["hasMore"] != true || m["cursor"] != `{"session_id":"s1","offset":7}` {
		t.Fatalf("响应分页字段错误: %#v", m)
	}
}

func TestBookReviewsDefaultsAndBusinessErrorStopsFallback(t *testing.T) {
	a := &AppApi{}
	calls := 0
	old := bookReviewCommentCall
	bookReviewCommentCall = func(a *AppApi, path string, body []byte, cookie string) (any, error) {
		calls++
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if calls == 1 {
			if m["count"] != float64(20) || m["sort"] != float64(1) || m["cursor"] != "" {
				t.Fatalf("默认参数错误: %#v", m)
			}
			return nil, &commentAPIError{Code: 101015, Message: "内容不可见或未登录（101015）"}
		}
		return map[string]any{}, nil
	}
	defer func() { bookReviewCommentCall = old }()

	_, err := a.BookReviews("42", "", 9, 0, "")
	if err == nil || !strings.Contains(err.Error(), "101015") || !strings.Contains(err.Error(), "内容不可见或未登录") {
		t.Fatalf("101015 错误映射错误: %v", err)
	}
	if calls != 1 {
		t.Fatalf("业务错误不应继续回退，实际调用 %d 次", calls)
	}

	// count 上限 50
	bookReviewCommentCall = func(a *AppApi, path string, body []byte, cookie string) (any, error) {
		calls++
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if m["count"] != float64(50) {
			t.Fatalf("count 上限应为 50: %#v", m)
		}
		return map[string]any{}, nil
	}
	if _, err := a.BookReviews("42", "", 1, 999, ""); err != nil {
		t.Fatalf("BookReviews count 上限调用失败: %v", err)
	}
}

func TestParseBookReviewsData(t *testing.T) {
	raw := `{
		"common_list_info": {"cursor": "{\"session_id\":\"s\",\"offset\":2}", "has_more": true, "total": 16},
		"data_list": [
			{"comment": {
				"comment_id": "c1",
				"common": {
					"content": {"text": "很好看", "image_data_list": [{"dynamic_url": "https://x/u.jpg", "web_url": "https://x/u.jpg", "web_uri": "https://x/t.jpg", "width": 10, "height": 20}]},
					"create_timestamp": 1700000000,
					"user_info": {"user_id": "u1", "base_info": {"user_name": "测试用户A", "user_avatar": "https://x/a.jpg", "user_id": "u1"}}
				},
				"expand": {"book_id": "42", "score": "10", "score_suffix_text": "观看4小时后点评", "book_info": {"book_id": "42", "score": "8.3"}},
				"stat": {"digg_count": 3, "reply_count": 2, "read_duration": 14292, "listen_duration": 60, "read_book_count": 1},
				"user_action": {"author": 1, "is_author_stick": false, "user_digg": true}
			}},
			{"comment": {
				"comment_id": "c2",
				"common": {
					"content": {"text": "一般"},
					"create_timestamp": 1700000001,
					"user_info": {"user_id": "u2", "base_info": {"user_name": "测试用户B", "user_avatar": "http://x/b.jpg", "user_id": "u2"}}
				},
				"stat": {"digg_count": 0, "reply_count": 0},
				"user_action": {"author": 0, "is_author_stick": true, "user_digg": false}
			}}
		]
	}`
	payload, err := parseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("fixture 解析失败: %v", err)
	}
	got := parseBookReviewsData(payload)
	if got["cursor"] != `{"session_id":"s","offset":2}` || got["hasMore"] != true {
		t.Fatalf("分页字段错误: %#v", got)
	}
	if fcNum(got["total"]) != 16 {
		t.Fatalf("total 错误: %#v", got["total"])
	}
	items, _ := got["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items 数量错误: %d", len(items))
	}
	first := items[0].(map[string]any)
	if first["id"] != "c1" || first["content"] != "很好看" || first["authorLiked"] != true || first["liked"] != true {
		t.Fatalf("首条书评字段错误: %#v", first)
	}
	if fcNum(first["likedCount"]) != 3 || fcNum(first["replyCount"]) != 2 || fcNum(first["readDuration"]) != 14292 || fcNum(first["listenDuration"]) != 60 || fcNum(first["readBookCount"]) != 1 {
		t.Fatalf("首条书评统计字段错误: %#v", first)
	}
	user := first["user"].(map[string]any)
	if user["name"] != "测试用户A" || user["userId"] != "u1" || user["avatar"] != "https://x/a.jpg" {
		t.Fatalf("user 字段错误: %#v", user)
	}
	images, _ := first["images"].([]any)
	if len(images) != 1 {
		t.Fatalf("images 数量错误: %#v", first["images"])
	}
	second := items[1].(map[string]any)
	if second["authorLiked"] != true || second["liked"] != false {
		t.Fatalf("is_author_stick 应计入 authorLiked: %#v", second)
	}
	user2 := second["user"].(map[string]any)
	if user2["avatar"] != "https://x/b.jpg" {
		t.Fatalf("http 头像应升级为 https: %#v", user2)
	}

	// 空结果
	empty := parseBookReviewsData(map[string]any{
		"common_list_info": map[string]any{"has_more": false, "total": 0},
		"data_list":        []any{},
	})
	emptyItems, _ := empty["items"].([]any)
	if len(emptyItems) != 0 || empty["hasMore"] != false || empty["cursor"] != "" || fcNum(empty["total"]) != 0 {
		t.Fatalf("空结果解析错误: %#v", empty)
	}
}

func TestFlattenBookReviewMissingFields(t *testing.T) {
	got := flattenBookReview(map[string]any{})
	if got["id"] != "" || got["content"] != "" {
		t.Fatalf("缺失字段应返回空串: %#v", got)
	}
	user := got["user"].(map[string]any)
	if user["name"] != "番茄用户" {
		t.Fatalf("缺失用户名应回退占位名: %#v", user)
	}
	if fcNum(got["likedCount"]) != 0 || got["authorLiked"] != false {
		t.Fatalf("缺失统计字段应归零: %#v", got)
	}
}

func TestCommentCodeErrorMappings(t *testing.T) {
	err := commentCodeError(103006, "", "103006")
	if err == nil || err.Error() != "番茄登录已失效，请重新登录" {
		t.Fatalf("103006 映射被改动: %v", err)
	}
	err = commentCodeError(101015, "", "101015")
	var apiErr *commentAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != 101015 || !strings.Contains(err.Error(), "内容不可见或未登录") {
		t.Fatalf("101015 映射错误: %#v", err)
	}
	err = commentCodeError(999, "上游错误", "999")
	if apiErr := new(commentAPIError); errors.As(err, &apiErr) && apiErr.Message != "上游错误" {
		t.Fatalf("普通业务错误消息错误: %v", err)
	}
	err = commentCodeError(999, "", "raw999")
	if !strings.Contains(err.Error(), "raw999") {
		t.Fatalf("无消息时应保留 raw code: %v", err)
	}
}

func TestBookReviewSummaryScoreSources(t *testing.T) {
	a := &AppApi{}
	oldCall := bookReviewCommentCall
	oldInfo := bookReviewBookInfo
	defer func() {
		bookReviewCommentCall = oldCall
		bookReviewBookInfo = oldInfo
	}()
	bookReviewCommentCall = func(a *AppApi, path string, body []byte, cookie string) (any, error) {
		return map[string]any{
			"common_list_info": map[string]any{"total": float64(1764), "has_more": false},
			"data_list": []any{map[string]any{"comment": map[string]any{
				"comment_id": "c1", "expand": map[string]any{"score": "10", "book_info": map[string]any{"score": "7.9"}},
			}}},
		}, nil
	}

	// 详情可用时优先详情 score
	bookReviewBookInfo = func(a *AppApi, id string) (any, error) {
		return map[string]any{"score": "6.7"}, nil
	}
	got, err := a.BookReviewSummary("42", "")
	if err != nil {
		t.Fatalf("BookReviewSummary 失败: %v", err)
	}
	m := got.(map[string]any)
	if m["score"] != "6.7" || fcNum(m["total"]) != 1764 || fcNum(m["scoreCount"]) != 1764 || m["distAvailable"] != false {
		t.Fatalf("摘要字段错误: %#v", m)
	}
	if dist, ok := m["dist"].([]any); !ok || len(dist) != 0 {
		t.Fatalf("dist 应为空数组: %#v", m["dist"])
	}

	// 详情失败时回退首条书评的 book_info.score，不能用用户打分 expand.score
	bookReviewBookInfo = func(a *AppApi, id string) (any, error) {
		return nil, errors.New("detail down")
	}
	got, err = a.BookReviewSummary("42", "")
	if err != nil {
		t.Fatalf("BookReviewSummary 回退失败: %v", err)
	}
	m = got.(map[string]any)
	if m["score"] != "7.9" {
		t.Fatalf("应回退首条书评书分 7.9，而不是用户打分 10: %#v", m["score"])
	}
}

func TestNormalizeBookIncludesDetailScoreAndReadText(t *testing.T) {
	out := NormalizeBook(map[string]any{
		"book_id": "42", "book_name": "测试书", "author": "作者", "score": "8.3",
		"read_cnt_text": "18.3万人在读", "word_number": float64(327052), "creation_status": "0",
		"read_count": float64(182938), "score_count": float64(1764),
	})
	if out["score"] != "8.3" || out["readCntText"] != "18.3万人在读" {
		t.Fatalf("详情评分/在读文案未保留: %#v", out)
	}
	if fcNum(out["wordCount"]) != 327052 || out["status"] != "已完结" || fcNum(out["scoreCount"]) != 1764 {
		t.Fatalf("详情既有统计字段错误: %#v", out)
	}
	without := NormalizeBook(map[string]any{"book_id": "43", "book_name": "无分书"})
	if _, ok := without["score"]; ok {
		t.Fatalf("无 score 时不应伪造字段: %#v", without)
	}
	if _, ok := without["readCntText"]; ok {
		t.Fatalf("无 read_cnt_text 时不应伪造字段: %#v", without)
	}
}

// fcNum 读取 json.Number/float64 等数值字段，避免依赖未导出的测试工具。
func fcNum(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case string:
		var f float64
		_ = json.Unmarshal([]byte(n), &f)
		return f
	}
	return 0
}
