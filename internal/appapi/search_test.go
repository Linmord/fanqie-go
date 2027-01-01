package appapi

import (
	"fmt"
	"strings"
	"testing"
)

func TestSearchBooksPathAndPagination(t *testing.T) {
	if searchBooksPath != "/bookapi/search/page/v" {
		t.Fatalf("search path = %q, want /bookapi/search/page/v", searchBooksPath)
	}
	if strings.HasSuffix(searchBooksPath, "/") {
		t.Fatalf("search path must not end with slash: %q", searchBooksPath)
	}
	extra := searchBooksExtra("剑来", 2)
	got := map[string]string{}
	for _, kv := range extra {
		got[kv[0]] = kv[1]
	}
	if got["query"] != "剑来" || got["offset"] != "20" || got["count"] != "10" || got["passback"] != "20" {
		t.Fatalf("unexpected page 2 params: %#v", got)
	}
	// 第一页不能带 passback，否则会从第二页开始。
	first := map[string]string{}
	for _, kv := range searchBooksExtra("剑来", 0) {
		first[kv[0]] = kv[1]
	}
	if _, ok := first["passback"]; ok || first["offset"] != "0" {
		t.Fatalf("unexpected page 0 params: %#v", first)
	}
	// page < 0 归零
	neg := map[string]string{}
	for _, kv := range searchBooksExtra("x", -5) {
		neg[kv[0]] = kv[1]
	}
	if neg["offset"] != "0" || neg["count"] != "10" {
		t.Fatalf("negative page must clamp to 0: %#v", neg)
	}
	if _, ok := neg["passback"]; ok {
		t.Fatalf("negative page must not send passback: %#v", neg)
	}
}

func searchTestPayload(n int, hasMoreField string) string {
	cells := make([]string, 0, n)
	for i := 0; i < n; i++ {
		cells = append(cells, fmt.Sprintf(`{"book_data":[{"book_id":"700%d","book_name":"测试书%d","author":"作者","creation_status":"0"}]}`, i, i))
	}
	field := ""
	if hasMoreField != "" {
		field = `,"has_more":` + hasMoreField
	}
	return fmt.Sprintf(`{"code":0%s,"data":[%s]}`, field, strings.Join(cells, ","))
}

func TestParseSearchBooksPayloadHasMoreAndPage(t *testing.T) {
	cases := []struct {
		name    string
		n       int
		hasMore string
		wantHM  bool
		page    int64
	}{
		{"full page without field infers more", 10, "", true, 0},
		{"explicit false wins over full page", 10, "false", false, 1},
		{"short page without field stops", 9, "", false, 2},
		{"explicit true wins over short page", 3, "true", true, 3},
		{"empty page", 0, "", false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := parseSearchBooksPayload(searchTestPayload(tc.n, tc.hasMore), tc.page)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("result type = %T", v)
			}
			books, _ := m["books"].([]any)
			if len(books) != tc.n {
				t.Fatalf("books=%d want %d", len(books), tc.n)
			}
			if total, _ := m["total"].(int); total != tc.n {
				t.Fatalf("total=%v want %d", m["total"], tc.n)
			}
			if hm, _ := m["hasMore"].(bool); hm != tc.wantHM {
				t.Fatalf("hasMore=%v want %v", m["hasMore"], tc.wantHM)
			}
			if p, _ := m["page"].(int64); p != tc.page {
				t.Fatalf("page=%v want %d", m["page"], tc.page)
			}
		})
	}
}
