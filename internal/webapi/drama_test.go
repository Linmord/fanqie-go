package webapi

import "testing"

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
