package service

import (
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
)

var testOfflineMP4 = append(
	append(
		[]byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0},
		[]byte{0, 0, 0, 8, 'm', 'o', 'o', 'v'}...,
	),
	[]byte{0, 0, 0, 8, 'm', 'd', 'a', 't'}...,
)

func writeServiceTestFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineDramaPlayRebuildsOnlyCachedEpisodes(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	svc := &Service{}
	seriesID := "7700000000000000001"
	ep1 := "7700000000000000101"
	ep2 := "7700000000000000102"
	ep3 := "7700000000000000103"
	for idx, id := range []string{ep1, ep2, ep3} {
		svc.rememberDramaEpisode(id, offline.DramaMeta{
			SeriesID:     seriesID,
			Title:        "离线回放测试剧",
			Cover:        "https://cover/offline",
			EpisodeCount: 12,
			Index:        idx + 1,
		})
	}
	dramaDir := filepath.Join(fcutil.DataDir(), "drama", seriesID)
	writeServiceTestFile(t, filepath.Join(dramaDir, ep1+"_720p.mp4"), testOfflineMP4)
	writeServiceTestFile(t, filepath.Join(dramaDir, ep1+"_720p.h264.mp4"), testOfflineMP4)
	writeServiceTestFile(t, filepath.Join(dramaDir, ep2+"_360p.mp4"), testOfflineMP4)
	writeServiceTestFile(t, filepath.Join(fcutil.DataDir(), "drama", "_qualities", ep1+".json"), []byte(
		`[{"label":"1080p","width":1920,"height":1080,"bitrate":2,"codec":"bytevc1"},`+
			`{"label":"720p","width":1280,"height":720,"bitrate":1,"codec":"bytevc1"}]`,
	))

	raw, ok := svc.offlineDramaPlay(seriesID, "", "")
	if !ok {
		t.Fatal("应能从本地 manifest 与成品重建离线播放数据")
	}
	play := raw.(map[string]any)
	if play["title"] != "离线回放测试剧" || play["status"] != "离线缓存" || play["offline"] != true {
		t.Fatalf("离线剧集元信息不符：%#v", play)
	}
	if play["videoId"] != ep1 || play["index"] != 1 || play["episodeCount"] != 12 {
		t.Fatalf("默认起播集/集数不符：%#v", play)
	}
	episodes := play["episodes"].([]any)
	if len(episodes) != 2 {
		t.Fatalf("离线分集应只含已缓存的两集：%#v", episodes)
	}
	second := episodes[1].(map[string]any)
	if second["videoId"] != ep2 || second["index"] != 2 {
		t.Fatalf("第二集映射不符：%#v", second)
	}
	if d, ok := episodes[0].(map[string]any)["duration"].(float64); !ok || d <= 0 {
		t.Fatalf("离线全剧分集需带正时长占位或实测时长：%#v", episodes[0])
	}
	resolutions := play["resolutions"].([]any)
	if len(resolutions) != 1 {
		t.Fatalf("应只列出本地真实存在的 720p 档：%#v", resolutions)
	}
	res := resolutions[0].(map[string]any)
	if res["label"] != "720p" || res["default"] != true || play["defaultResolution"] != "720p" {
		t.Fatalf("默认清晰度不符：%#v", play)
	}

	secondRaw, ok := svc.offlineDramaPlay(seriesID, ep2, "")
	if !ok {
		t.Fatal("已缓存的第二集应可直接打开")
	}
	secondPlay := secondRaw.(map[string]any)
	if secondPlay["videoId"] != ep2 || secondPlay["index"] != 2 {
		t.Fatalf("指定集号打开不正确：%#v", secondPlay)
	}
	secondRes := secondPlay["resolutions"].([]any)
	if len(secondRes) != 1 || secondRes[0].(map[string]any)["label"] != "360p" {
		t.Fatalf("缺侧车时应按实际文件识别 360p：%#v", secondRes)
	}
	if _, ok := svc.offlineDramaPlay(seriesID, ep3, ""); ok {
		t.Fatal("未缓存的指定集不应被离线回放静默替换成别的集")
	}
	if _, err := svc.OfflineDramaPlay(seriesID, "", ""); err != nil {
		t.Fatalf("导出离线全剧入口应返回可播放数据：%v", err)
	}
	if _, err := svc.OfflineDramaPlay("7700000000000000999", "", ""); err == nil {
		t.Fatal("没有任何已缓存分集的季应返回明确错误")
	}
}
