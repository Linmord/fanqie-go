package appapi

import (
	"errors"
	"testing"
)

func TestCommunityHotSearchFallsBackToHotSearch(t *testing.T) {
	old := communityGetVersionedFn
	defer func() { communityGetVersionedFn = old }()
	var calls []string
	communityGetVersionedFn = func(a *AppApi, template string, extra [][2]string, cookie string, ok func(map[string]any) bool) (map[string]any, string, error) {
		calls = append(calls, template)
		switch template {
		case communityHotSearchRankPath:
			return nil, "", errors.New("rank_list 404")
		case communityHotSearchFallbackPath:
			got := map[string]string{}
			for _, kv := range extra {
				got[kv[0]] = kv[1]
			}
			if got["search_source"] != "59" || got["from"] != "community_square" || got["limit"] != "20" {
				t.Fatalf("unexpected fallback params: %#v", got)
			}
			return map[string]any{"code": 0, "data": []any{
				map[string]any{"tag_title": "热搜甲", "tag_id": "7300000000000000001", "is_hot": "1", "data": "dragon1967://search?q=a"},
				map[string]any{"title": "热搜乙", "is_hot": true, "url": "dragon1967://search?q=b"},
			}}, "", nil
		default:
			return nil, "", errors.New("unexpected template")
		}
	}
	a := newV5TestAPI(t)
	payload, err := a.CommunityHotSearch("")
	if err != nil {
		t.Fatalf("fallback should succeed: %v", err)
	}
	if len(calls) != 2 || calls[0] != communityHotSearchRankPath || calls[1] != communityHotSearchFallbackPath {
		t.Fatalf("calls=%v", calls)
	}
	boardList, _ := payload["data"].([]any)
	if len(boardList) != 1 {
		t.Fatalf("normalized board data=%v", payload["data"])
	}
	board := asMap(boardList[0])
	extra := asMap(board["extra"])
	if numI64(board["show_type"]) != 164 || strOf(extra["type"]) != "community_hot_query_board" {
		t.Fatalf("unexpected board marker: %#v", board)
	}
	topics, _ := board["topic_data"].([]any)
	if len(topics) != 2 {
		t.Fatalf("topic_data len=%d", len(topics))
	}
	first := asMap(topics[0])
	desc := asMap(first["topic_desc"])
	if strOf(first["title"]) != "热搜甲" || strOf(first["url"]) != "dragon1967://search?q=a" || strOf(desc["topic_id"]) != "7300000000000000001" {
		t.Fatalf("unexpected first topic: %#v", first)
	}
	if !hotSearchBool(first["is_hot"]) || strOf(first["heat_text"]) != "" {
		t.Fatalf("unexpected first flags: %#v", first)
	}
	second := asMap(topics[1])
	if strOf(second["title"]) != "热搜乙" || strOf(second["url"]) != "dragon1967://search?q=b" {
		t.Fatalf("unexpected second topic: %#v", second)
	}
}

func TestCommunityHotSearchKeepsRankBoardWhenPresent(t *testing.T) {
	old := communityGetVersionedFn
	defer func() { communityGetVersionedFn = old }()
	var calls []string
	want := map[string]any{"code": 0, "data": []any{map[string]any{
		"show_type":  164,
		"topic_data": []any{map[string]any{"title": "榜单话题"}},
	}}}
	communityGetVersionedFn = func(a *AppApi, template string, extra [][2]string, cookie string, ok func(map[string]any) bool) (map[string]any, string, error) {
		calls = append(calls, template)
		return want, template, nil
	}
	a := newV5TestAPI(t)
	got, err := a.CommunityHotSearch("")
	if err != nil {
		t.Fatalf("rank board should succeed: %v", err)
	}
	if len(calls) != 1 || calls[0] != communityHotSearchRankPath {
		t.Fatalf("should not fallback when rank board present, calls=%v", calls)
	}
	if data, _ := got["data"].([]any); len(data) != 1 {
		t.Fatalf("payload changed: %#v", got)
	}
}

func TestBookmallTabPathMatchesCapture(t *testing.T) {
	if BookmallTabPath != "/bookapi/bookmall/tab/v" {
		t.Fatalf("BookmallTabPath = %q, want /bookapi/bookmall/tab/v", BookmallTabPath)
	}
}

func TestNormalizeHotSearchBoardPayloadEmpty(t *testing.T) {
	if got := normalizeHotSearchBoardPayload(nil); got != nil {
		t.Fatalf("nil payload must normalize to nil: %#v", got)
	}
	if got := normalizeHotSearchBoardPayload(map[string]any{"code": 0, "data": []any{}}); got != nil {
		t.Fatalf("empty payload must normalize to nil: %#v", got)
	}
	if got := normalizeHotSearchBoardPayload(map[string]any{"code": 0, "data": []any{map[string]any{"tag_id": "1"}}}); got != nil {
		t.Fatalf("untitled items must normalize to nil: %#v", got)
	}
}
