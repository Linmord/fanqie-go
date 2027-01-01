package service

import "testing"

func TestParseSubscribedCirclesAndPaging(t *testing.T) {
	square := map[string]any{
		"cell_data": map[string]any{
			"2": []any{
				map[string]any{
					"cell_name": map[string]any{"name": "订阅", "cell_id": 0},
					"has_more":  false,
					"data": []any{
						map[string]any{"data_type": 5, "forum": map[string]any{
							"forum_id": "7459684836924576574", "forum_name": "车越粉人越狠这榜一我当定了",
							"title": "车越粉人越狠这榜一我当定了", "cover": "https://img/a.heic",
							"join_count": 83627, "DiscussionCount": 103356, "read_uv": 1214754,
						}},
						map[string]any{"data_type": 5, "forum": map[string]any{
							"forum_id": "2", "forum_name": "第二个圈", "cover": "https://img/b.heic",
						}},
					},
				},
			},
		},
	}
	all := parseSubscribedCircles(square)
	if len(all) != 2 {
		t.Fatalf("len=%d", len(all))
	}
	if all[0].ID != "7459684836924576574" || all[0].Name != "车越粉人越狠这榜一我当定了" {
		t.Fatalf("first=%+v", all[0])
	}
	if all[0].Avatar != "https://img/a.heic" {
		t.Errorf("avatar=%q", all[0].Avatar)
	}
	p0, cur, more, total := circleSubscribedPage(square, "", 1)
	if len(p0) != 1 || !more || total != 2 || cur == "" {
		t.Fatalf("p0 len=%d more=%v total=%d cur=%q", len(p0), more, total, cur)
	}
	p1, cur1, more1, _ := circleSubscribedPage(square, cur, 1)
	if len(p1) != 1 || more1 || cur1 != "" || p1[0].ID != "2" {
		t.Fatalf("p1 len=%d more=%v cur=%q p1=%+v", len(p1), more1, cur1, p1)
	}
}
