package main

import (
	"encoding/json"
	"testing"
)

func TestSearchPageParamParsing(t *testing.T) {
	cases := []struct {
		name string
		in   map[string]any
		want int64
	}{
		{"missing", map[string]any{}, 0},
		{"float64", map[string]any{"page": float64(2)}, 2},
		{"json number", map[string]any{"page": json.Number("3")}, 3},
		{"string", map[string]any{"page": "4"}, 4},
		{"negative clamps to zero", map[string]any{"page": -5}, 0},
		{"bad string", map[string]any{"page": "abc"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := searchPageParam(tc.in); got != tc.want {
				t.Fatalf("searchPageParam(%v)=%d want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeSearchRPCResult(t *testing.T) {
	// App 结果：保留 books/total/hasMore/page
	app := normalizeSearchRPCResult(map[string]any{
		"source": "app", "books": []any{map[string]any{"id": "1"}},
		"total": 1, "hasMore": true, "page": int64(2),
	}, 2)
	if rpcInt64(app["page"]) != 2 || app["hasMore"] != true || rpcInt64(app["total"]) != 1 {
		t.Fatalf("unexpected app result: %#v", app)
	}
	if books, _ := app["books"].([]any); len(books) != 1 {
		t.Fatalf("app books=%v", app["books"])
	}

	// 网页兜底：顶层优先于 result 内层，hasMore=false 不因内层 true 而放宽
	web := normalizeSearchRPCResult(map[string]any{
		"source": "web", "books": []any{map[string]any{"id": "w1"}}, "total": 1, "hasMore": false,
		"result": map[string]any{"books": []any{map[string]any{"id": "w1"}, map[string]any{"id": "w2"}}, "total": 2, "hasMore": true},
	}, 0)
	if books, _ := web["books"].([]any); len(books) != 1 {
		t.Fatalf("web should prefer top-level books: %#v", web)
	}
	if rpcInt64(web["total"]) != 1 || web["hasMore"] != false || rpcInt64(web["page"]) != 0 {
		t.Fatalf("unexpected web result: %#v", web)
	}

	// nil 安全返回空页
	empty := normalizeSearchRPCResult(nil, 3)
	if rpcInt64(empty["page"]) != 3 || empty["hasMore"] != false || rpcInt64(empty["total"]) != 0 {
		t.Fatalf("unexpected empty result: %#v", empty)
	}
	if books, _ := empty["books"].([]any); len(books) != 0 {
		t.Fatalf("empty books=%v", empty["books"])
	}

	// App 结果缺少 hasMore 时，满 10 条推断可继续
	ten := make([]any, 0, 10)
	for i := 0; i < 10; i++ {
		ten = append(ten, map[string]any{"id": i})
	}
	inferred := normalizeSearchRPCResult(map[string]any{"source": "app", "books": ten, "page": int64(1)}, 1)
	if inferred["hasMore"] != true {
		t.Fatalf("expected inferred hasMore=true: %#v", inferred)
	}

	// 缺 query 在网关层直接报错，不发网络请求
	g := newGateway()
	if _, err := g.methods["search"](map[string]any{"query": "", "page": "2"}); err == nil {
		t.Fatal("empty query should fail before network")
	}
}
