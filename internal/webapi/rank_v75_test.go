package webapi

import "testing"

func TestV75RankBoardParams(t *testing.T) {
	b, ok := findRankBoard("drama_hot")
	if !ok || !b.v75 || b.genre != 4 || b.algo != 504 {
		t.Fatalf("drama_hot board = %#v ok=%v", b, ok)
	}
	params := map[string]string{}
	for _, p := range v75FullRankParams(b) {
		params[p[0]] = p[1]
	}
	if params["cell_id"] != "7098235271900037133" || params["algo_type"] != "504" ||
		params["genre_tab"] != "4" || params["rank_sub_info_id"] != "4" ||
		params["web_page_key"] != "common-rank-list-v1" || params["rank_list_style_type"] != "1" {
		t.Fatalf("v75FullRankParams = %#v", params)
	}
	home, ok := findRankBoard("home_drama")
	if !ok || !home.v75Home {
		t.Fatalf("home_drama board = %#v", home)
	}
	hp := map[string]string{}
	for _, p := range v75HomeRankParams(home) {
		hp[p[0]] = p[1]
	}
	if hp["algo_type"] != "502" || hp["show_type"] != "511" || hp["limit"] != "16" {
		t.Fatalf("v75HomeRankParams = %#v", hp)
	}
}

func TestV75RankVideoAndAuthorNormalize(t *testing.T) {
	b, _ := findRankBoard("drama_recommend")
	v, ok := normalizeRankVideo(map[string]any{
		"series_id": "s1", "vid": "v1", "title": "短剧", "cover": "https://c", "episode_cnt": float64(10), "play_cnt": float64(100),
	}, b)
	if !ok || v["type"] != "drama" || v["drama"] != true || v["playCount"] == nil {
		t.Fatalf("normalizeRankVideo = %#v", v)
	}
	m, _ := findRankBoard("manju_recommend")
	mv, ok := normalizeRankVideo(map[string]any{"series_id": "m1", "title": "漫剧", "content_type": 1004}, m)
	if !ok || mv["manju"] != true || mv["type"] != "manju" {
		t.Fatalf("normalizeRankVideo manju = %#v", mv)
	}
	a, ok := normalizeRankAuthor(map[string]any{
		"book_name": "我不是戏神", "avatar_url": "https://a", "recommend_tags": []any{"殿堂作家"},
		"original_author_infos": []any{map[string]any{"AuthorIdStr": "6981651790227838222", "AuthorName": "三九音域"}},
	})
	if !ok || a["type"] != "author" || a["id"] != "6981651790227838222" || a["title"] != "三九音域" || a["bookTitle"] != "我不是戏神" {
		t.Fatalf("normalizeRankAuthor = %#v", a)
	}
}
