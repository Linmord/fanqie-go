package main

import (
	"strings"
	"testing"
)

func TestR2MethodRegistration(t *testing.T) {
	g := newGateway()
	names := []string{
		"search", "bookReviews", "bookReviewReplies", "bookReviewLike",
		"userProfile", "userBookshelf", "userReviews", "circleSync", "circleList",
		"communityHotSearch", "communitySearch",
	}
	for _, name := range names {
		if _, ok := g.methods[name]; !ok {
			t.Errorf("网关缺少方法 %q", name)
		}
	}
	if _, ok := coalesceReadMethods["search"]; !ok {
		t.Error("search 应在 coalesceReadMethods")
	}
	for _, m := range []string{"userProfile", "userBookshelf", "userReviews", "bookReviewReplies", "circleSync"} {
		if _, ok := coalesceReadMethods[m]; !ok {
			t.Errorf("%s 应在 coalesceReadMethods", m)
		}
	}
	if _, ok := coalesceReadMethods["bookReviewLike"]; ok {
		t.Error("bookReviewLike 写接口不应被合并缓存")
	}
}

func TestR2ParamGuards(t *testing.T) {
	g := newGateway()
	cases := []struct {
		method string
		params map[string]any
		want   string
	}{
		{"bookReviewReplies", map[string]any{}, "reviewId 不能为空"},
		{"bookReviewLike", map[string]any{}, "liked 或 action"},
		{"bookReviewLike", map[string]any{"liked": true}, "bookId 与 reviewId 都不能为空"},
		{"bookReviewLike", map[string]any{"bookId": "b", "reviewId": "r"}, "liked 或 action"},
		{"bookReviewLike", map[string]any{"bookId": "b", "reviewId": "r", "action": "invalid"}, "action 只能是"},
		{"userReviews", map[string]any{"userId": ""}, ""},
	}
	for _, c := range cases {
		_, err := g.methods[c.method](c.params)
		if c.want == "" {
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s(%v) err=%v want contains %q", c.method, c.params, err, c.want)
		}
	}
}
