package appapi

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestFlattenDramaDanmaku(t *testing.T) {
	data := map[string]any{
		"data_list": []any{
			map[string]any{
				"comment": map[string]any{
					"comment_id": "c1",
					"common": map[string]any{
						"content": map[string]any{"text": "前方高能", "color": "16777215"},
					},
					"expand": map[string]any{"offset_time": json.Number("12500")},
				},
			},
			map[string]any{
				"comment": map[string]any{
					"comment_id": "c2",
					"common":     map[string]any{"content": map[string]any{"text": "   "}},
					"expand":     map[string]any{"offset_time": json.Number("0")},
				},
			},
			map[string]any{
				"comment": map[string]any{
					"comment_id": "c3",
					"common": map[string]any{
						"content": map[string]any{"text": "默认颜色", "color": "0"},
					},
					"expand": map[string]any{"offset_time": "2500"},
				},
			},
		},
		"common_list_info": map[string]any{
			"cursor":   "next",
			"has_more": true,
		},
	}

	got, ok := flattenDramaDanmaku(data).(map[string]any)
	if !ok {
		t.Fatal("弹幕结果不是对象")
	}
	items, ok := got["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("弹幕条数不对：%#v", got["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != "c1" || first["time"] != 12.5 || first["text"] != "前方高能" || first["color"] != "16777215" {
		t.Fatalf("第一条弹幕字段不对：%#v", first)
	}
	second, _ := items[1].(map[string]any)
	if second["time"] != 2.5 {
		t.Fatalf("字符串毫秒没有换算成秒：%#v", second)
	}
	if _, exists := second["color"]; exists {
		t.Fatalf("默认颜色 0 不应下发：%#v", second)
	}
	if got["cursor"] != "next" || got["hasMore"] != true {
		t.Fatalf("分页字段不对：%#v", got)
	}
}

func TestFlattenDramaDanmakuDropsNearDuplicates(t *testing.T) {
	row := func(id, text string, ms int) map[string]any {
		return map[string]any{"comment": map[string]any{
			"comment_id": id,
			"common":     map[string]any{"content": map[string]any{"text": text}},
			"expand":     map[string]any{"offset_time": json.Number(fmt.Sprint(ms))},
		}}
	}
	data := map[string]any{"data_list": []any{
		row("c1", "same line", 1000),
		row("c1", "same line", 1000),
		row("c2", "same line", 1500),
		row("c3", "other line", 1500),
		row("c4", "same line", 3000),
	}}
	got := flattenDramaDanmaku(data).(map[string]any)
	items := got["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3: %#v", len(items), items)
	}
	if items[1].(map[string]any)["text"] != "other line" {
		t.Fatalf("different dialogue was removed: %#v", items)
	}
	if items[2].(map[string]any)["time"] != 3.0 {
		t.Fatalf("later repeated line should remain: %#v", items)
	}
}

func TestFlattenDramaComments(t *testing.T) {
	data := map[string]any{
		"data_list": []any{
			map[string]any{"comment": map[string]any{
				"comment_id": "c1",
				"common": map[string]any{
					"content":          map[string]any{"text": "人物形象不错"},
					"create_timestamp": json.Number("1796530792"),
					"service_id":       json.Number("2"),
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "观众甲", "user_avatar": "http://img/a.png"},
						"user_tag":  map[string]any{"is_author": false},
					},
				},
				"stat":   map[string]any{"digg_count": json.Number("7"), "reply_count": json.Number("1")},
				"expand": map[string]any{"score": json.Number("10"), "score_suffix_text": "观看15小时后点评"},
			}},
			map[string]any{"comment": map[string]any{
				"comment_id": "empty",
				"common":     map[string]any{"content": map[string]any{"text": "   "}},
			}},
		},
		"common_list_info": map[string]any{
			"cursor":   `{"session_id":"s","offset":400}`,
			"has_more": false,
			"total":    json.Number("1"),
		},
	}
	got, ok := flattenDramaComments(data).(map[string]any)
	if !ok || got["total"] != json.Number("1") || got["hasMore"] != false {
		t.Fatalf("评论分页字段不对：%#v", got)
	}
	items, _ := got["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("评论条数 = %d，想要 1", len(items))
	}
	first := items[0].(map[string]any)
	if first["id"] != "c1" || first["text"] != "人物形象不错" || first["userName"] != "观众甲" {
		t.Fatalf("评论字段不对：%#v", first)
	}
	if first["avatar"] != "https://img/a.png" || first["diggCount"] != json.Number("7") {
		t.Fatalf("头像/点赞不对：%#v", first)
	}
	if first["score"] != json.Number("10") || first["scoreSuffix"] != "观看15小时后点评" {
		t.Fatalf("评分字段不对：%#v", first)
	}
}
