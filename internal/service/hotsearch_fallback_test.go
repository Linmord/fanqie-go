package service

import "testing"

func TestCommunityHotSearchBoardFromHotSearchFallbackShape(t *testing.T) {
	payload := fixtureObj(t, `{"code":0,"data":[{"show_type":164,"extra":{"type":"community_hot_query_board"},"topic_data":[
		{"title":"热搜甲","heat_text":"","is_hot":true,"url":"dragon1967://search?q=a","topic_desc":{"topic_id":"123","comment_count":0,"is_operation_insert":false,"topic_title":"热搜甲"}},
		{"title":"热搜乙","heat_text":"9999","is_hot":false,"url":"dragon1967://search?q=b","topic_desc":{"topic_id":"456","comment_count":12,"is_operation_insert":false}}
	]}]}`)
	res := normalizeCommunityHotSearch(payload)
	if !res.Available || res.Kind != "community" || len(res.Items) != 2 {
		t.Fatalf("fallback-shaped board should be available: %+v", res)
	}
	first, second := res.Items[0], res.Items[1]
	if first.Rank != 1 || first.Title != "热搜甲" || first.HeatValue != "" || first.DiscussCount != 0 ||
		first.Schema != "dragon1967://search?q=a" || first.URL != first.Schema || first.TopicID != "123" || !first.IsHot {
		t.Fatalf("unexpected first item: %+v", first)
	}
	if second.Rank != 2 || second.Title != "热搜乙" || second.HeatValue != "9999" || second.DiscussCount != 12 || second.TopicID != "456" {
		t.Fatalf("unexpected second item: %+v", second)
	}
}
