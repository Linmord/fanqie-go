package service

import "testing"

func TestCommunityCardFromBookGroupPrefersRealTopicCover(t *testing.T) {
	const placeholder = "https://lf3-reading.fqnovelstatic.com/obj/novel-common/img_unlimited_topic_v1.png"
	const real = "https://p3-reading-sign.fqnovelpic.com/tos-cn-i-1yzifmftcy/abc~tplv-snk2bdmkp8-super-reso-double-5.heic?lk3s=1&x-expires=2&x-signature=x"
	g := map[string]any{
		"booklist_type":       2,
		"id":                  "1",
		"title":               "书荒话题",
		"icon_url":            placeholder,
		"icon_name":           "话题",
		"rectangle_cover_url": real,
	}
	card := communityCardFromBookGroup(g)
	if card.Type != "topic" {
		t.Fatalf("type = %q, want topic", card.Type)
	}
	if card.Cover != real {
		t.Fatalf("cover = %q, want rectangle_cover_url %q", card.Cover, real)
	}
}

func TestCommunityCardFromBookGroupIgnoresPlaceholderCover(t *testing.T) {
	const placeholder = "https://lf3-reading.fqnovelstatic.com/obj/novel-common/img_unlimited_topic_v1.png"
	g := map[string]any{
		"booklist_type": 2,
		"id":            "2",
		"title":         "无真实封面话题",
		"icon_url":      placeholder,
		"content": map[string]any{
			"icon_url": placeholder,
		},
	}
	card := communityCardFromBookGroup(g)
	if card.Cover != "" {
		t.Fatalf("cover = %q, want empty for placeholder-only topic", card.Cover)
	}
	if len(card.Images) != 0 {
		t.Fatalf("images = %v, want no placeholder images", card.Images)
	}
}

func TestCommunityCardFromBookGroupKeepsExplicitCover(t *testing.T) {
	const real = "https://p3-reading-sign.fqnovelpic.com/real-cover.jpeg"
	g := map[string]any{
		"booklist_type": 1,
		"id":            "3",
		"title":         "书单",
		"cover":         real,
	}
	card := communityCardFromBookGroup(g)
	if card.Cover != real {
		t.Fatalf("cover = %q, want explicit cover %q", card.Cover, real)
	}
}

func TestPlazaNormalizeBookGroupSkipsPlaceholderCover(t *testing.T) {
	const placeholder = "https://lf3-reading.fqnovelstatic.com/obj/novel-common/img_unlimited_topic_v1.png"
	item := normalizeBookGroup(map[string]any{
		"booklist_type": 2,
		"id":            "4",
		"title":         "老广场话题",
		"icon_url":      placeholder,
	})
	if item.Cover != "" {
		t.Fatalf("cover = %q, want empty for placeholder-only topic", item.Cover)
	}
}
