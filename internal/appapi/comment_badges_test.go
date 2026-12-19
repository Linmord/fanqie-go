package appapi

import (
	"encoding/json"
	"testing"
)

func TestFlattenCommentRichBadges(t *testing.T) {
	raw := map[string]any{
		"comment_id":        "badge-1",
		"author_reply_time": json.Number("1797334024000"),
		"stick_position":    json.Number("1"),
		"common": map[string]any{
			"service_id": 1,
			"content":    map[string]any{"text": "测试"},
			"user_info": map[string]any{
				"user_id": "1",
				"base_info": map[string]any{
					"user_id":   "1",
					"user_name": "读者甲",
				},
				"user_tag": map[string]any{
					"owner_type":         json.Number("2"),
					"fan_rank_num":       json.Number("42"),
					"fan_ranklist_title": "资深书友",
					"user_title_info": []any{
						map[string]any{
							"zh_title": "灵感探索者",
							"label":    `{"title_text":"灵感探索者","bg_default_color":"#E1DDFF","title_default_color":"#5B3DB5"}`,
							"icon":     `{"icon_default_url":"http://p3.example.com/icon.png","icon_width":26,"icon_height":16}`,
						},
					},
					"sticker": map[string]any{
						"expire_time": json.Number("-1"),
						"is_worn":     true,
						"sticker": map[string]any{
							"id":        json.Number("3"),
							"name":      "烂尾督察员",
							"bg_color":  "#E4F5CD",
							"url":       "http://p6.example.com/sticker.png",
							"small_url": "https://p6.example.com/sticker-small.png",
						},
					},
				},
			},
		},
	}
	got, ok := flattenComment(raw, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if got["isOwner"] != true || got["pinned"] != true || got["authorReplied"] != true {
		t.Fatalf("身份/置顶/作者回复字段不对: %#v", got)
	}
	if got["fanRankNum"] != json.Number("42") {
		t.Fatalf("fanRankNum = %#v", got["fanRankNum"])
	}
	if got["fanRankTitle"] != "资深书友" {
		t.Fatalf("fanRankTitle = %#v", got["fanRankTitle"])
	}
	badges, _ := got["titleBadges"].([]any)
	if len(badges) != 1 {
		t.Fatalf("titleBadges = %#v", got["titleBadges"])
	}
	badge, _ := badges[0].(map[string]any)
	if badge["text"] != "灵感探索者" || badge["bgColor"] != "#E1DDFF" || badge["color"] != "#5B3DB5" {
		t.Fatalf("title badge = %#v", badge)
	}
	if badge["icon"] != "https://p3.example.com/icon.png" {
		t.Fatalf("title icon = %#v", badge["icon"])
	}
	sticker, _ := got["sticker"].(map[string]any)
	if sticker["name"] != "烂尾督察员" || sticker["smallUrl"] != "https://p6.example.com/sticker-small.png" {
		t.Fatalf("sticker = %#v", got["sticker"])
	}
}

func TestFlattenCommentHidesExpiredSticker(t *testing.T) {
	raw := map[string]any{
		"comment_id": "badge-2",
		"common": map[string]any{
			"content": map[string]any{"text": "测试"},
			"user_info": map[string]any{
				"base_info": map[string]any{"user_name": "读者乙"},
				"user_tag": map[string]any{
					"sticker": map[string]any{
						"expire_time": 1701930256,
						"is_worn":     true,
						"sticker": map[string]any{
							"name":      "元气满满",
							"small_url": "https://p3.example.com/sticker.png",
						},
					},
				},
			},
		},
	}
	got, ok := flattenComment(raw, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if got["sticker"] != nil {
		t.Fatalf("过期贴纸不应显示: %#v", got["sticker"])
	}
}
