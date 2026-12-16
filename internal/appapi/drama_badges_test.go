package appapi

import "testing"

func TestFlattenDramaCommentBadges(t *testing.T) {
	tests := []struct {
		name       string
		isReply    bool
		comment    map[string]any
		wantWriter bool
		wantVip    string
	}{
		{
			name: "writer with svip",
			comment: map[string]any{
				"comment_id": "writer-svip",
				"common": map[string]any{
					"content": map[string]any{"text": "测试"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "脑洞漏风大师"},
						"user_tag": map[string]any{
							"is_author": true,
							"is_vip":    true,
							"user_title_info": []any{
								map[string]any{"zh_title": "svip", "en_title": "svip", "is_vip_title": true},
							},
						},
					},
				},
			},
			wantWriter: true,
			wantVip:    "svip",
		},
		{
			name:    "writer title on reply",
			isReply: true,
			comment: map[string]any{
				"reply_id": "writer-reply",
				"Common": map[string]any{
					"content": map[string]any{"text": "测试"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "作家回复"},
						"user_tag": map[string]any{
							"is_author": false,
							"is_vip":    false,
							"user_title_info": []any{
								map[string]any{"zh_title": "作家", "en_title": "author", "is_author_title": true},
							},
						},
					},
				},
			},
			wantWriter: true,
		},
		{
			name: "vip is not svip",
			comment: map[string]any{
				"comment_id": "vip",
				"common": map[string]any{
					"content": map[string]any{"text": "测试"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "普通会员"},
						"user_tag": map[string]any{
							"is_author": false,
							"is_vip":    false,
							"user_title_info": []any{
								map[string]any{"zh_title": "vip", "en_title": "vip", "is_vip_title": true},
							},
						},
					},
				},
			},
			wantVip: "vip",
		},
		{
			name: "ordinary user is not writer",
			comment: map[string]any{
				"comment_id": "ordinary",
				"common": map[string]any{
					"content": map[string]any{"text": "测试"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "作者", "description": "平台作家"},
						"user_tag": map[string]any{
							"is_author":       false,
							"is_vip":          false,
							"user_title_info": []any{},
						},
					},
				},
			},
		},
		{
			name: "legacy is_vip without title",
			comment: map[string]any{
				"comment_id": "legacy-svip",
				"common": map[string]any{
					"content": map[string]any{"text": "测试"},
					"user_info": map[string]any{
						"base_info": map[string]any{"user_name": "老数据"},
						"user_tag": map[string]any{
							"is_author":       false,
							"is_vip":          true,
							"user_title_info": []any{},
						},
					},
				},
			},
			wantVip: "svip",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := flattenDramaComment(tc.comment, tc.isReply).(map[string]any)
			if !ok {
				t.Fatal("flattenDramaComment returned non-object")
			}
			if got["isWriter"] != tc.wantWriter || got["isAuthor"] != tc.wantWriter {
				t.Fatalf("writer = (%v, %v), want %v", got["isWriter"], got["isAuthor"], tc.wantWriter)
			}
			if got["vipLevel"] != tc.wantVip {
				t.Fatalf("vipLevel = %v, want %q", got["vipLevel"], tc.wantVip)
			}
			if got["isVip"] != (tc.wantVip != "") {
				t.Fatalf("isVip = %v, want %v", got["isVip"], tc.wantVip != "")
			}
		})
	}
}

func TestFlattenCommentDoesNotAddDramaBadgeFields(t *testing.T) {
	comment := map[string]any{
		"comment_id": "novel",
		"common": map[string]any{
			"content": map[string]any{"text": "小说段评"},
			"user_info": map[string]any{
				"base_info": map[string]any{"user_name": "读者"},
				"user_tag":  map[string]any{"is_author": true, "is_vip": true},
			},
		},
	}
	got, ok := flattenComment(comment, false).(map[string]any)
	if !ok {
		t.Fatal("flattenComment returned non-object")
	}
	if _, exists := got["isWriter"]; exists {
		t.Fatalf("shared flattenComment changed: %#v", got)
	}
	if _, exists := got["vipLevel"]; exists {
		t.Fatalf("shared flattenComment changed: %#v", got)
	}
	if got["isAuthor"] != true || got["isVip"] != true {
		t.Fatalf("existing novel fields changed: %#v", got)
	}
}

func TestFlattenDramaCommentsCarriesBadgeFields(t *testing.T) {
	data := map[string]any{
		"data_list": []any{map[string]any{"comment": map[string]any{
			"comment_id": "list-writer",
			"common": map[string]any{
				"content": map[string]any{"text": "集评"},
				"user_info": map[string]any{
					"base_info": map[string]any{"user_name": "脑洞漏风大师"},
					"user_tag": map[string]any{
						"is_author": true,
						"is_vip":    true,
						"user_title_info": []any{
							map[string]any{"zh_title": "svip", "en_title": "svip", "is_vip_title": true},
						},
					},
				},
			},
		}}},
	}
	got := flattenDramaComments(data).(map[string]any)
	items := got["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	item := items[0].(map[string]any)
	if item["isWriter"] != true || item["vipLevel"] != "svip" || item["isVip"] != true {
		t.Fatalf("badge fields missing from list: %#v", item)
	}
}
