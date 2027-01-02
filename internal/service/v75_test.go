package service

import (
	"fmt"
	"testing"
)

func TestSearchTabType(t *testing.T) {
	cases := []struct {
		in  string
		key string
		typ int
	}{
		{"", "all", 1},
		{"综合", "all", 1},
		{"短剧", "drama", 11},
		{"11", "drama", 11},
		{"drama", "drama", 11},
		{"漫剧", "manju", 19},
		{"漫画", "comic", 8},
		{"听书", "audio", 2},
		{"2", "audio", 2},
		{"书籍", "book", 3},
		{"buybook", "buybook", 13},
		{"全文", "fulltext", 5},
		{"社区", "community", 4},
		{"用户", "user", 6},
	}
	for _, c := range cases {
		key, typ, _ := SearchTabType(c.in)
		if key != c.key || typ != c.typ {
			t.Fatalf("SearchTabType(%q) = (%q,%d), want (%q,%d)", c.in, key, typ, c.key, c.typ)
		}
	}
}

func TestUserProfileTabType(t *testing.T) {
	for in, want := range map[string]int{"reviews": 18, "点评": 18, "creation": 17, "创作": 17, "discussion": 19, "讨论": 19, "author": 2, "作者有话说": 2} {
		_, typ := UserProfileTabType(in)
		if typ != want {
			t.Fatalf("UserProfileTabType(%q) = %d, want %d", in, typ, want)
		}
	}
}

func TestNormalizeSearchItems(t *testing.T) {
	item := map[string]any{
		"search_high_light": map[string]any{
			"title": map[string]any{"text": "序列：吃神者", "rich_text": "<em>序列</em>：吃神者"},
		},
	}
	v := normalizeSearchVideo(map[string]any{
		"series_id": "s1", "vid": "v1", "title": "短剧标题", "cover": "https://cover/1",
		"episode_cnt": 268, "play_cnt": 358256, "score": "8.1", "copyright": "路路漫剧",
		"video_detail": map[string]any{"series_intro": "简介"},
	}, item, "drama")
	if v == nil || v["type"] != "drama" || v["id"] != "s1" || v["cover"] != "https://cover/1" {
		t.Fatalf("normalizeSearchVideo unexpected: %#v", v)
	}
	if fmt.Sprint(v["episodeCount"]) != "268" {
		t.Fatalf("episodeCount = %#v", v["episodeCount"])
	}
	b := normalizeSearchBook(map[string]any{
		"book_id": "b1", "book_name": "序列：吃神者", "author": "不要大脑要小脑（主播：声匠传音）",
		"thumb_url": "https://cover/b1", "score": "8.1", "book_type": "1",
		"last_chapter_title": "第3001章", "related_novel_bookid": "n1",
	}, item, "audio", 2)
	if b == nil || b["type"] != "audio" || b["audio"] != true || b["relatedNovelId"] != "n1" {
		t.Fatalf("normalizeSearchBook unexpected: %#v", b)
	}
	u := normalizeSearchUser(map[string]any{
		"user_id": "u1", "user_name": "序列", "user_avatar": "https://a", "description": "简介",
	}, item)
	if u == nil || u["type"] != "user" || u["id"] != "u1" || u["avatar"] != "https://a" {
		t.Fatalf("normalizeSearchUser unexpected: %#v", u)
	}
	tp := normalizeSearchTopic(map[string]any{
		"title": "话题标题", "recommend_group_id": "g1",
		"topic_desc": map[string]any{"topic_id": "t1", "topic_content": "内容", "comment_count": 12},
	}, item)
	if tp == nil || tp["type"] != "community" || tp["id"] != "t1" || tp["commentCount"] == nil {
		t.Fatalf("normalizeSearchTopic unexpected: %#v", tp)
	}
}

func TestNormalizeAuthorBookAndAudioFeedBook(t *testing.T) {
	b := normalizeAuthorBook(map[string]any{
		"book_id": "7600293284967107609", "book_name": "棋魂，用AI降维打击", "author": "天人境界",
		"creation_status": "1", "score": "5.9", "word_number": 1324000, "last_chapter_title": "最新章",
	})
	if b == nil || b["id"] != "7600293284967107609" || b["status"] != "连载中" || b["score"] == nil {
		t.Fatalf("normalizeAuthorBook unexpected: %#v", b)
	}
	a := normalizeAudioBook(map[string]any{
		"book_id": "a1", "book_name": "有声书", "author": "主播", "book_type": "1",
		"listen_count": 150212, "read_cnt_text": "15.1万人在听",
	})
	if a == nil || a["audio"] != true || a["listenCount"] == nil || a["readCntText"] != "15.1万人在听" {
		t.Fatalf("normalizeAudioBook unexpected: %#v", a)
	}
}

func TestNormalizeSearchTabDropsRelatedSearchHints(t *testing.T) {
	data := []any{
		map[string]any{
			"cell_name": "相关搜索",
			"search_high_light": map[string]any{
				"title": map[string]any{"text": "相关搜索"},
			},
		},
		map[string]any{"cell_name": "相关搜索"},
		// 聚合提示 cell：没有 book_id/series_id，也无结构化数据
		map[string]any{"cell_name": "大家都在搜", "cell_abstract": "序列 吃神者"},
		map[string]any{
			"book_id": "b1",
			"book_data": []any{map[string]any{
				"book_id": "b1", "book_name": "序列：吃神者", "author": "不要大脑要小脑",
			}},
		},
	}
	out := []any{}
	seen := map[string]bool{}
	normalizeSearchTabData(data, 11, 0, &out, seen, 30)
	if len(out) != 1 {
		t.Fatalf("want 1 real item after filtering hints, got %d: %#v", len(out), out)
	}
	it := out[0].(map[string]any)
	if it["id"] != "b1" || it["title"] != "序列：吃神者" {
		t.Fatalf("unexpected real item: %#v", it)
	}
	for _, raw := range out {
		if m := raw.(map[string]any); mStr(m["title"]) == "相关搜索" {
			t.Fatalf("相关搜索 hint leaked into items: %#v", m)
		}
	}
}
