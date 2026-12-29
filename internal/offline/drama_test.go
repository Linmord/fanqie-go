package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeDramaTestFile(t *testing.T, name string, size int) string {
	t.Helper()
	path := filepath.Join(dramaDir(), name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDramaManifestAggregatesRealFiles(t *testing.T) {
	resetOffline(t)

	first := writeDramaTestFile(t, "drama-video-1.mp4", 100)
	second := writeDramaTestFile(t, "drama-video-2.mp4", 200)
	writeDramaTestFile(t, "drama-video-zero.mp4", 0)
	writeDramaTestFile(t, "drama-video-part.part.mp4", 300)
	old := time.Unix(1_700_000_000, 0)
	newer := time.Unix(1_700_000_100, 0)
	if err := os.Chtimes(first, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(second, newer, newer); err != nil {
		t.Fatal(err)
	}

	meta := DramaMeta{
		SeriesID:     "drama-series-1",
		Title:        "测试短剧",
		Cover:        "https://cover/1",
		EpisodeCount: 12,
	}
	for _, videoID := range []string{"drama-video-1", "drama-video-2", "drama-video-zero", "drama-video-part"} {
		if err := RecordDramaEpisode(videoID, meta); err != nil {
			t.Fatalf("记录 manifest 失败：%v", err)
		}
	}

	got := DramaList()
	if len(got) != 1 {
		t.Fatalf("应聚合成 1 部短剧，实际 %#v", got)
	}
	item := got[0]
	if item.SeriesID != meta.SeriesID || item.Title != meta.Title || item.Cover != meta.Cover {
		t.Fatalf("短剧元数据不符：%#v", item)
	}
	if item.EpisodeCount != 12 || item.Cached != 2 || item.Bytes != 300 {
		t.Fatalf("集数 / 已下载 / 字节数不符：%#v", item)
	}
	if item.UpdatedAt != newer.UnixMilli() {
		t.Fatalf("更新时间应取最新文件 mtime，得到 %d，想要 %d", item.UpdatedAt, newer.UnixMilli())
	}

	list := List()
	if len(list) != 1 {
		t.Fatalf("离线列表应带上短剧聚合，实际 %#v", list)
	}
	offline := list[0]
	if offline.BookID != meta.SeriesID || !offline.Drama || offline.SeriesID != meta.SeriesID {
		t.Fatalf("短剧离线条目映射不符：%#v", offline)
	}
	if offline.Total != 12 || offline.Done != 2 || offline.Chapters != 12 || offline.Cached != 2 {
		t.Fatalf("短剧进度字段不符：%#v", offline)
	}
	if offline.Episodes != 12 || offline.Bytes != 300 || offline.State != StateDone {
		t.Fatalf("短剧文件统计不符：%#v", offline)
	}
}

func TestDramaSeriesEpisodesRebuildsSortedEpisodes(t *testing.T) {
	resetOffline(t)
	seriesID := "series-rebuild"
	for id, idx := range map[string]int{"ep-3": 3, "ep-1": 1, "ep-2": 2} {
		if err := RecordDramaEpisode(id, DramaMeta{
			SeriesID: seriesID, Title: "离线重建", Cover: "https://cover/rebuild", EpisodeCount: 10, Index: idx,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordDramaEpisode("ep-placeholder", DramaMeta{
		SeriesID: seriesID, Title: "离线重建", Cover: "https://cover/rebuild", EpisodeCount: 10,
	}); err != nil {
		t.Fatal(err)
	}
	got, ok := DramaSeriesEpisodes(seriesID)
	if !ok {
		t.Fatal("应从 manifest 重建出分集表")
	}
	if got.Title != "离线重建" || got.Cover != "https://cover/rebuild" || got.EpisodeCount != 10 {
		t.Fatalf("剧集元信息不符：%#v", got)
	}
	if len(got.Episodes) != 4 {
		t.Fatalf("应返回 4 集，实际 %#v", got.Episodes)
	}
	wantIDs := []string{"ep-1", "ep-2", "ep-3", "ep-placeholder"}
	for i, want := range wantIDs {
		if got.Episodes[i].VideoID != want || got.Episodes[i].Index != i+1 {
			t.Fatalf("第 %d 项排序/集号不符：%#v", i, got.Episodes)
		}
	}
	if _, ok := DramaSeriesEpisodes("unknown-series"); ok {
		t.Fatal("不存在的剧不应返回空壳")
	}
}

func TestDramaListIgnoresSeriesWithoutFiles(t *testing.T) {
	resetOffline(t)
	if err := RecordDramaEpisode("missing-video", DramaMeta{
		SeriesID: "missing-series", Title: "没有文件", EpisodeCount: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if got := DramaList(); len(got) != 0 {
		t.Fatalf("没有真实 mp4 时不应出现在离线列表：%#v", got)
	}
	if got := List(); len(got) != 0 {
		t.Fatalf("没有真实 mp4 时 List 也不应追加：%#v", got)
	}
}

func TestDramaListAggregatesQualityAndH264Variants(t *testing.T) {
	resetOffline(t)

	seriesID := "variant-series"
	video1 := "variant-video-1"
	video2 := "variant-video-2"
	meta := DramaMeta{SeriesID: seriesID, Title: "变体短剧", Cover: "https://cover/v", EpisodeCount: 5}
	for _, id := range []string{video1, video2} {
		if err := RecordDramaEpisode(id, meta); err != nil {
			t.Fatal(err)
		}
	}
	// 同一集可能有不同清晰度的原片与 H.264 衍生缓存；只算 1 集，字节数按实际文件累计。
	writeDramaTestFile(t, filepath.Join(seriesID, video1+"_720p.mp4"), 100)
	writeDramaTestFile(t, filepath.Join(seriesID, video1+"_720p.h264.mp4"), 50)
	writeDramaTestFile(t, filepath.Join(seriesID, video2+"_1080p.mp4"), 200)
	writeDramaTestFile(t, filepath.Join(seriesID, video2+".h264.mp4"), 80)
	writeDramaTestFile(t, filepath.Join(seriesID, "unmapped-video_720p.mp4"), 999)

	got := DramaList()
	if len(got) != 1 {
		t.Fatalf("清晰度与 h264 后缀都应归属同一部短剧，实际 %#v", got)
	}
	item := got[0]
	if item.SeriesID != seriesID || item.Cached != 2 || item.Bytes != 430 {
		t.Fatalf("应去重为 2 集 / 430 字节，实际 %#v", item)
	}
	if item.EpisodeCount != 5 || item.Title != meta.Title || item.Cover != meta.Cover {
		t.Fatalf("元数据不符：%#v", item)
	}

	flat := "variant-flat-video"
	if err := RecordDramaEpisode(flat, DramaMeta{SeriesID: "variant-flat-series", EpisodeCount: 1}); err != nil {
		t.Fatal(err)
	}
	flatPath := writeDramaTestFile(t, flat+"_540p.mp4", 40)
	got = DramaList()
	if len(got) != 2 {
		t.Fatalf("平铺的清晰度成品也应聚合，实际 %#v", got)
	}
	if err := Remove("variant-flat-series"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(flatPath); !os.IsNotExist(err) {
		t.Fatalf("删除短剧后平铺清晰度成品也应删除：%v", err)
	}
}

func TestDramaListIgnoresUnmappedItemsDirectory(t *testing.T) {
	resetOffline(t)

	orphanID := "orphan-video-1"
	orphanPath := filepath.Join(dramaDir(), "_items", orphanID, orphanID+".mp4")
	if err := os.MkdirAll(filepath.Dir(orphanPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanPath, make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}

	writeDramaTestFile(t, "known-video-1.mp4", 20)
	if err := RecordDramaEpisode("known-video-1", DramaMeta{
		SeriesID: "known-series", Title: "Known", EpisodeCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	got := DramaList()
	if len(got) != 1 || got[0].SeriesID != "known-series" {
		t.Fatalf("unmapped _items episode should not become a series: %#v", got)
	}
}

func TestDramaListIgnoresFlatItemsDirectory(t *testing.T) {
	resetOffline(t)

	if err := os.MkdirAll(filepath.Join(dramaDir(), "_items"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dramaDir(), "_items", "flat-video-1.mp4"), make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}

	writeDramaTestFile(t, "known-video-2.mp4", 20)
	if err := RecordDramaEpisode("known-video-2", DramaMeta{
		SeriesID: "known-series-2", Title: "Known", EpisodeCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	got := DramaList()
	if len(got) != 1 || got[0].SeriesID != "known-series-2" {
		t.Fatalf("_items must not become a series: %#v", got)
	}
}

func TestDramaListIgnoresUnmappedNumericParent(t *testing.T) {
	resetOffline(t)

	orphanID := "1234567890123456789"
	orphanPath := filepath.Join(dramaDir(), orphanID, orphanID+".mp4")
	if err := os.MkdirAll(filepath.Dir(orphanPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanPath, make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}

	writeDramaTestFile(t, "known-video-3.mp4", 20)
	if err := RecordDramaEpisode("known-video-3", DramaMeta{
		SeriesID: "known-series-3", Title: "Known", EpisodeCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	got := DramaList()
	if len(got) != 1 || got[0].SeriesID != "known-series-3" {
		t.Fatalf("unmapped numeric parent must not become a series: %#v", got)
	}
}

func TestRecordDramaEpisodesPersistsAllMappings(t *testing.T) {
	resetOffline(t)
	err := RecordDramaEpisodes(map[string]DramaMeta{
		"batch-video-1": {SeriesID: "batch-series", Title: "批量短剧", EpisodeCount: 8, Index: 1},
		"batch-video-2": {SeriesID: "batch-series", Title: "批量短剧", EpisodeCount: 8, Index: 2},
	})
	if err != nil {
		t.Fatalf("批量写入 manifest 失败：%v", err)
	}
	text, err := os.ReadFile(dramaManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]DramaMeta
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 2 || manifest["batch-video-2"].Index != 2 {
		t.Fatalf("批量写入结果不符：%#v", manifest)
	}
}

func TestDramaCatalogDerivedMappings(t *testing.T) {
	resetOffline(t)
	if err := os.MkdirAll(catalogDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	writeCatalog := func(name string, value map[string]any) {
		t.Helper()
		text, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(catalogDir(), name+".json"), text, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeCatalog("episode-series", map[string]any{
		"book": map[string]any{
			"id": "episode-series", "title": "按章节推断的短剧",
			"cover": "https://cover/episode", "wordCount": 0, "latestChapter": "第2集",
		},
		"chapters": []any{
			map[string]any{"id": "episode-video-1", "title": "第1集", "index": 0},
			map[string]any{"id": "episode-video-2", "title": "第2集", "index": 1},
		},
	})
	writeCatalog("explicit-series", map[string]any{
		"book": map[string]any{
			"id": "explicit-series", "seriesId": "explicit-series", "drama": true,
			"title": "显式短剧", "cover": "https://cover/explicit", "episodeCount": 5,
		},
		"chapters": []any{
			map[string]any{"id": "explicit-video-1", "title": "第一集", "index": 0},
		},
	})
	writeCatalog("normal-novel", map[string]any{
		"book": map[string]any{
			"id": "normal-novel", "title": "普通小说", "wordCount": 5000, "latestChapter": "第2章",
		},
		"chapters": []any{
			map[string]any{"id": "novel-chapter-1", "title": "第1章", "index": 0},
			map[string]any{"id": "novel-chapter-2", "title": "第2章", "index": 1},
		},
	})

	writeDramaTestFile(t, "episode-video-1.mp4", 10)
	writeDramaTestFile(t, "episode-video-2.mp4", 20)
	writeDramaTestFile(t, "explicit-video-1.mp4", 30)
	writeDramaTestFile(t, "novel-chapter-1.mp4", 40)

	got := DramaList()
	if len(got) != 2 {
		t.Fatalf("应从 catalog 推出 2 部短剧，实际 %#v", got)
	}
	byID := map[string]DramaItem{}
	for _, item := range got {
		byID[item.SeriesID] = item
	}
	inferred, ok := byID["episode-series"]
	if !ok {
		t.Fatalf("未识别 wordCount=0 + 集标题的短剧：%#v", got)
	}
	if inferred.Title != "按章节推断的短剧" || inferred.EpisodeCount != 2 || inferred.Cached != 2 || inferred.Bytes != 30 {
		t.Fatalf("catalog 推断结果不符：%#v", inferred)
	}
	explicit, ok := byID["explicit-series"]
	if !ok || explicit.Title != "显式短剧" || explicit.EpisodeCount != 5 || explicit.Bytes != 30 {
		t.Fatalf("显式 drama 快照识别不符：%#v", explicit)
	}
	if _, ok := byID["normal-novel"]; ok {
		t.Fatalf("普通小说不应被识别成短剧：%#v", got)
	}
}

func TestRemoveDramaSeriesDeletesFilesAndManifest(t *testing.T) {
	resetOffline(t)
	removeVideo := writeDramaTestFile(t, "remove-video-1.mp4", 11)
	keepVideo := writeDramaTestFile(t, "keep-video-1.mp4", 22)
	unmappedVideo := writeDramaTestFile(t, "unmapped-video-1.mp4", 33)

	if err := RecordDramaEpisode("remove-video-1", DramaMeta{
		SeriesID: "remove-series", Title: "要删除的短剧", EpisodeCount: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := RecordDramaEpisode("keep-video-1", DramaMeta{
		SeriesID: "keep-series", Title: "要保留的短剧", EpisodeCount: 2,
	}); err != nil {
		t.Fatal(err)
	}

	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{Item: Item{BookID: "unrelated-book", Title: "小说", State: StateDone}}
	mu.Lock()
	tasks["unrelated-book"] = tk
	mu.Unlock()
	save(tk)

	protected := ProtectedIDs()
	if _, ok := protected["remove-video-1"]; !ok {
		t.Fatal("短剧分集 id 应在 ProtectedIDs 中")
	}

	if err := Remove("remove-series"); err != nil {
		t.Fatalf("删除短剧失败：%v", err)
	}
	if _, err := os.Stat(removeVideo); !os.IsNotExist(err) {
		t.Fatal("删除短剧后 mp4 应消失")
	}
	if _, err := os.Stat(keepVideo); err != nil {
		t.Fatalf("不能删除其他短剧的文件：%v", err)
	}
	if _, err := os.Stat(unmappedVideo); err != nil {
		t.Fatalf("不能删除未映射的文件：%v", err)
	}
	if _, err := os.Stat(indexPath("unrelated-book")); err != nil {
		t.Fatalf("不能删除无关小说记录：%v", err)
	}
	if _, ok := Status("unrelated-book"); !ok {
		t.Fatal("无关小说的内存记录也应保留")
	}

	text, err := os.ReadFile(dramaManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]DramaMeta
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	if _, ok := manifest["remove-video-1"]; ok {
		t.Fatalf("manifest 仍留着已删除分集：%#v", manifest)
	}
	if _, ok := manifest["keep-video-1"]; !ok {
		t.Fatalf("manifest 误删其他分集：%#v", manifest)
	}
}

func TestValidDramaIDRejectsTraversalAndSeparators(t *testing.T) {
	for _, bad := range []string{"", " ", ".", "..", "../foo", "a/b", `a\b`, "a.b", "series id", "a:b", "a?b"} {
		if ValidDramaID(bad) {
			t.Fatalf("ValidDramaID(%q) 应为 false", bad)
		}
	}
	for _, good := range []string{"123", "series-1", "series_2", "AbC-9_x"} {
		if !ValidDramaID(good) {
			t.Fatalf("ValidDramaID(%q) 应为 true", good)
		}
	}
	if _, err := DeleteDramaSeriesFiles("../escape", nil); err == nil {
		t.Fatal("删除接口必须拒绝路径穿越 seriesId")
	}
	if _, err := DramaSeriesDir("../escape"); err == nil {
		t.Fatal("目录解析必须拒绝路径穿越 seriesId")
	}
}

func TestDeleteDramaSeriesFilesCleansVariantsTempAndManifest(t *testing.T) {
	resetOffline(t)
	const seriesID = "series-del"
	if err := RecordDramaEpisode("vid-1", DramaMeta{
		SeriesID: seriesID, Title: "要删除的短剧", EpisodeCount: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := RecordDramaEpisode("vid-keep", DramaMeta{
		SeriesID: "series-keep", Title: "要保留的短剧", EpisodeCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	keepFiles := []string{
		"series-keep/vid-keep.mp4",
		"vid-keep_1080p.mp4",
		"_items/vid-keep/vid-keep.mp4",
	}
	for _, rel := range keepFiles {
		writeDramaTestFile(t, rel, 40)
	}
	// 前缀陷阱：vid=vid-2 不得误删 vid-20 / vid-2x 等文件与目录。
	trapFiles := []string{
		"vid-20.mp4",
		"vid-21_1080p.mp4",
		"vid-2x.mp4",
		"_items/vid-20/vid-20.mp4",
		"_qualities/vid-20.json",
	}
	for _, rel := range trapFiles {
		writeDramaTestFile(t, rel, 30)
	}

	targetFiles := []string{
		"series-del/vid-1.mp4",
		"series-del/vid-1_1080p.mp4",
		"series-del/vid-1_1080p.h264.mp4",
		"series-del/vid-1.h264.mp4",
		"series-del/vid-1.part.mp4",
		"series-del/vid-1.12.enc.part",
		"vid-2_1080p.mp4",
		"vid-2.h264.mp4",
		"vid-2.part.mp4",
		"vid-2.7.enc.part",
		"_items/vid-2/vid-2.mp4",
		"_items/vid-2_720p/vid-2_720p.mp4",
		"_qualities/vid-2.json",
	}
	for _, rel := range targetFiles {
		writeDramaTestFile(t, rel, 10)
	}

	res, err := DeleteDramaSeriesFiles(seriesID, []string{"vid-2"})
	if err != nil {
		t.Fatalf("删除短剧文件失败：%v", err)
	}
	if res.FailedCount != 0 {
		t.Fatalf("不应有删除失败：%+v", res)
	}
	if res.RemovedFiles != len(targetFiles) {
		t.Fatalf("removedFiles = %d，想要 %d（%+v）", res.RemovedFiles, len(targetFiles), res)
	}
	if res.FreedBytes != int64(len(targetFiles)*10) {
		t.Fatalf("freedBytes = %d，想要 %d", res.FreedBytes, len(targetFiles)*10)
	}
	for _, rel := range targetFiles {
		if _, err := os.Stat(filepath.Join(dramaDir(), rel)); !os.IsNotExist(err) {
			t.Fatalf("目标文件应被删除：%s (err=%v)", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dramaDir(), seriesID)); !os.IsNotExist(err) {
		t.Fatalf("系列子目录应被整体删除：%v", err)
	}
	for _, rel := range append(append([]string{}, keepFiles...), trapFiles...) {
		if _, err := os.Stat(filepath.Join(dramaDir(), rel)); err != nil {
			t.Fatalf("不应误删文件 %s：%v", rel, err)
		}
	}

	text, err := os.ReadFile(dramaManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]DramaMeta
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	if _, ok := manifest["vid-1"]; ok {
		t.Fatalf("manifest 仍留着已删除短剧的分集：%#v", manifest)
	}
	if _, ok := manifest["vid-keep"]; !ok {
		t.Fatalf("manifest 误删其他短剧的分集：%#v", manifest)
	}
}
