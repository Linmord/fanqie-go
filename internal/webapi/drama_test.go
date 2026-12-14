package webapi

import (
	"encoding/json"
	"testing"
)

func TestParseDramaTab(t *testing.T) {
	raw := `{"code":0,"data":{"tab_index":1,"tab_item":[{"tab_type":2,"cell_data":[]},{"tab_type":8,"cell_data":[{"cell_abstract":"热剧推荐","cell_data":[{"show_type":339,"video_data":[{"series_id":"7710255673652562969","vid":"7710255683681127449","title":"乱改功法：无灵根也能修仙第一季","video_desc":"剧情简介","cover":"https://cover/1","episode_cnt":533,"play_cnt":1128110,"score":"8.2","copyright":"郑州千浪文化传媒","vertical":false},{"series_id":"7710255673652562970","vid":"7710255683681127450","title":"第二部","episode_cnt":12}]}]}]}]}}`
	shows, desc, err := parseDramaTab(raw, 1)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if desc != "热剧推荐" {
		t.Errorf("desc = %q，想要 热剧推荐", desc)
	}
	if len(shows) != 2 {
		t.Fatalf("短剧数 = %d，想要 2", len(shows))
	}
	first := shows[0].(map[string]any)
	if first["id"] != "7710255673652562969" {
		t.Errorf("id = %v", first["id"])
	}
	if first["drama"] != true {
		t.Errorf("drama 标记丢了")
	}
	if first["episodeCount"] != 533 {
		t.Errorf("episodeCount = %v，想要 533", first["episodeCount"])
	}
	if first["author"] != "郑州千浪文化传媒" {
		t.Errorf("author = %v", first["author"])
	}
	if first["readCount"] == nil {
		t.Errorf("播放量没带上")
	}
	if second := shows[1].(map[string]any); second["cover"] != "" {
		t.Errorf("缺字段时不该乱填: %v", second["cover"])
	}
}

func TestParseDramaTabFallback(t *testing.T) {
	raw := `{"code":0,"data":{"tab_index":1,"tab_item":[{"tab_type":2,"cell_data":[]},{"tab_type":8,"cell_data":[{"cell_abstract":"热剧推荐","cell_data":[{"show_type":339,"video_data":[{"series_id":"7710255673652562969","vid":"7710255683681127449","title":"乱改功法：无灵根也能修仙第一季","video_desc":"剧情简介","cover":"https://cover/1","episode_cnt":533,"play_cnt":1128110,"score":"8.2","copyright":"郑州千浪文化传媒","vertical":false},{"series_id":"7710255673652562970","vid":"7710255683681127450","title":"第二部","episode_cnt":12}]}]}]}]}}`
	// 服务端回退到第 0 页（推荐）时必须报错，不能把推荐当短剧返回
	if _, _, err := parseDramaTab(raw, 0); err == nil {
		t.Fatal("tab_index 回退应当报错")
	}
}

func TestParseDramaTabPageReturnsFeedCursor(t *testing.T) {
	raw := `{"code":0,"data":{"tab_index":0,"tab_item":[{"tab_type":8,"cell_data":[{"next_offset":6,"cell_data":[{"video_data":[{"series_id":"s1","title":"show"}]}]}]}]}}`
	shows, _, cursor, err := parseDramaTabPage(raw, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cursor != 6 {
		t.Fatalf("cursor = %d, want 6", cursor)
	}
	if len(shows) != 1 {
		t.Fatalf("shows = %d, want 1", len(shows))
	}
}

func TestBuildDramaEpisodes(t *testing.T) {
	info := map[string]any{"video_list": []any{
		map[string]any{"vid": "a", "vid_index": float64(1), "duration": float64(159), "title": "第一集"},
		map[string]any{"vid": "b", "vid_index": float64(2), "duration": float64(140)},
	}}
	dir := map[string]any{"item_list": []any{
		map[string]any{"video_id": "a", "need_unlock": false},
		map[string]any{"video_id": "b", "need_unlock": true},
	}}
	eps := buildDramaEpisodes(info, dir)
	if len(eps) != 2 {
		t.Fatalf("分集数 = %d，想要 2", len(eps))
	}
	first := eps[0].(map[string]any)
	if first["index"] != 1 || first["videoId"] != "a" || first["needUnlock"] != false {
		t.Errorf("第 1 集解析不对: %v", first)
	}
	second := eps[1].(map[string]any)
	if second["needUnlock"] != true {
		t.Errorf("第 2 集应当标成要解锁: %v", second)
	}
}

func TestBuildDramaEpisodesUsesDirectNeedUnlock(t *testing.T) {
	info := map[string]any{"video_list": []any{
		map[string]any{"vid": "a", "vid_index": json.Number("1"), "need_unlock": true},
		map[string]any{"vid": "b", "vid_index": json.Number("2")},
	}}
	eps := buildDramaEpisodes(info, nil)
	if len(eps) != 2 {
		t.Fatalf("分集数 = %d，想要 2", len(eps))
	}
	if eps[0].(map[string]any)["needUnlock"] != true {
		t.Fatalf("新版详情的 need_unlock 丢了：%#v", eps[0])
	}
	if eps[1].(map[string]any)["needUnlock"] != false {
		t.Fatalf("缺省 need_unlock 应为 false：%#v", eps[1])
	}
}

func TestClassifyDrama(t *testing.T) {
	cases := []struct {
		contentType int
		category    string
		want        string
	}{
		{1, "", "真人剧"},
		{1004, "", "漫剧"},
		{1004, "ai_video", "AI剧"},
		{1002, "", "AI短剧"},
		{1007, "", "AI漫剧"},
		{1003, "", ""},
	}
	for _, c := range cases {
		if got := classifyDrama(c.contentType, c.category); got != c.want {
			t.Errorf("classifyDrama(%d,%q)=%q，想要 %q", c.contentType, c.category, got, c.want)
		}
	}
}

func TestNormalizeDramaBook(t *testing.T) {
	book := normalizeDramaBook(map[string]any{
		"book_id":         "7591086248853244990",
		"book_name":       "大唐：李二你别慌，朕真不想复位",
		"thumb_url":       "https://cover/book",
		"creation_status": "1",
		"read_count":      json.Number("29157"),
		"tags":            "历史脑洞,穿越",
		"secondary_info": []any{
			map[string]any{"data_type": json.Number("1"), "content": "历史脑洞"},
			map[string]any{"data_type": json.Number("0"), "content": "连载中"},
		},
	}, "7591086248853244990").(map[string]any)
	if book["id"] != "7591086248853244990" || book["title"] != "大唐：李二你别慌，朕真不想复位" {
		t.Fatalf("原著基础字段不对：%#v", book)
	}
	if book["status"] != "连载中" || book["category"] != "历史脑洞" {
		t.Fatalf("原著状态/分类不对：%#v", book)
	}
	if book["readCount"] != json.Number("29157") {
		t.Fatalf("原著阅读量不对：%#v", book)
	}
	if got := normalizeDramaBook(nil, "0"); got != nil {
		t.Fatalf("没有原著时不应造数据：%#v", got)
	}
}

func TestPickDramaResolution(t *testing.T) {
	list := []dramaResolution{
		{label: "1080p", height: 1080},
		{label: "360p", height: 360},
		{label: "540p", height: 540},
	}
	if got := pickDramaResolution(list); got != 2 {
		t.Fatalf("默认应选不高于 720p 的最高档 540p，实际 %d", got)
	}
	list = append(list, dramaResolution{label: "720p", height: 720})
	if got := pickDramaResolution(list); got != 3 {
		t.Fatalf("有 720p 时应优先 720p，实际 %d", got)
	}
}
