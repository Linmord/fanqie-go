package webapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"fanqie-go/internal/appapi"
)

type fakeSeasonsFetcher struct {
	pack      map[string]appapi.BookPackAlbumInfo
	packErr   error
	raw       map[string]string
	rawErr    map[string]error
	batchSeen []string
	calls     int32
}

func (f *fakeSeasonsFetcher) BookPackFieldsSeries(seriesID string, fields []string, cookie string) (map[string]appapi.BookPackAlbumInfo, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.packErr != nil {
		return nil, f.packErr
	}
	return f.pack, nil
}

func (f *fakeSeasonsFetcher) VideoSeriesV2Batch(seriesIDs []string, cookie string, concurrency int) map[string]appapi.VideoSeriesV2BatchResult {
	f.batchSeen = append([]string(nil), seriesIDs...)
	out := make(map[string]appapi.VideoSeriesV2BatchResult, len(seriesIDs))
	for _, id := range seriesIDs {
		if err := f.rawErr[id]; err != nil {
			out[id] = appapi.VideoSeriesV2BatchResult{Err: err}
			continue
		}
		raw, ok := f.raw[id]
		if !ok {
			out[id] = appapi.VideoSeriesV2BatchResult{Err: errors.New("not found")}
			continue
		}
		out[id] = appapi.VideoSeriesV2BatchResult{Raw: raw}
	}
	return out
}

func dramaDetailRaw(title string, episodes int, contentID string) string {
	videos := make([]map[string]any, 0, episodes)
	for i := 1; i <= episodes; i++ {
		videos = append(videos, map[string]any{"vid": fmt.Sprintf("%s-%d", contentID, i), "vid_index": i, "title": fmt.Sprintf("第%d集", i)})
	}
	payload := map[string]any{
		"code": 0,
		"data": map[string]any{
			"video_data": map[string]any{
				"series_title":          title,
				"series_cover":          "https://cover/" + contentID,
				"episode_cnt":           episodes,
				"content_type":          1004,
				"video_platform":        1,
				"video_category_type":   "1",
				"related_album_id":      "7664482223499775000",
				"related_novel_book_id": 0,
				"video_list":            videos,
			},
			"dir_data": map[string]any{"item_list": []any{}},
		},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func TestBuildDramaSeasonsOrderDedupAndLabels(t *testing.T) {
	ids := []string{
		"7662740074785672216", "7672298640458681406", "7672728459017210904",
		"7675686298060852248", "7677909743175748670", "7680507328730254398",
		"7683080195288337470", "7686341083533413401", "7690531260254391358",
		"7696032614020303934", "7710193298454875160",
	}
	// 故意塞重复项和空项，验证保序去重。
	albumIDs := []string{ids[0], ids[1], "", ids[2], ids[1], ids[3], ids[4], ids[5], ids[6], ids[7], ids[8], ids[9], ids[10]}
	raw := make(map[string]string, len(ids))
	for i, id := range ids {
		raw[id] = dramaDetailRaw(fmt.Sprintf("算死仙第%s季", intToChinese(i+1)), 100+i, id)
	}
	// 第 5 季请求失败（下架），应被跳过且不影响其余季。
	delete(raw, ids[4])
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			ids[0]: {
				SeriesID:           ids[0],
				AlbumID:            "7664482223499775000",
				AlbumSerialCount:   12,
				AlbumSeriesIDs:     albumIDs,
				SeriesInAlbumOrder: 1,
				IsMultiSeason:      1,
			},
		},
		raw: raw,
	}
	out, err := buildDramaSeasons(fetcher, ids[0], "")
	if err != nil {
		t.Fatalf("组装失败: %v", err)
	}
	if out["albumId"] != "7664482223499775000" {
		t.Errorf("albumId = %v", out["albumId"])
	}
	if out["albumSerialCount"] != 12 {
		t.Errorf("albumSerialCount = %v", out["albumSerialCount"])
	}
	if out["currentOrder"] != 1 {
		t.Errorf("currentOrder = %v", out["currentOrder"])
	}
	// 批量查询的输入应已保序去重。
	wantBatch := []string{ids[0], ids[1], ids[2], ids[3], ids[4], ids[5], ids[6], ids[7], ids[8], ids[9], ids[10]}
	if len(fetcher.batchSeen) != len(wantBatch) {
		t.Fatalf("批量输入 = %v，想要 %v", fetcher.batchSeen, wantBatch)
	}
	for i := range wantBatch {
		if fetcher.batchSeen[i] != wantBatch[i] {
			t.Fatalf("批量输入[%d] = %q，想要 %q", i, fetcher.batchSeen[i], wantBatch[i])
		}
	}
	seasons, _ := out["seasons"].([]any)
	seriesIDs, _ := out["seriesIds"].([]string)
	if len(seasons) != 10 || len(seriesIDs) != 10 {
		t.Fatalf("有效季 = %d/%d，想要 10（跳过第 5 季）", len(seasons), len(seriesIDs))
	}
	wantLabels := []string{"第一季", "第二季", "第三季", "第四季", "第六季", "第七季", "第八季", "第九季", "第十季", "第十一季"}
	for i, rawSeason := range seasons {
		s := rawSeason.(map[string]any)
		id := ids[i]
		if i >= 4 {
			id = ids[i+1] // 第 5 个索引被跳过
		}
		if s["seriesId"] != id {
			t.Errorf("seasons[%d].seriesId = %v，想要 %s", i, s["seriesId"], id)
		}
		if seriesIDs[i] != id {
			t.Errorf("seriesIds[%d] = %q，想要 %s", i, seriesIDs[i], id)
		}
		if s["label"] != wantLabels[i] {
			t.Errorf("seasons[%d].label = %v，想要 %s", i, s["label"], wantLabels[i])
		}
		if s["playable"] != true {
			t.Errorf("seasons[%d].playable = %v，想要 true", i, s["playable"])
		}
		if s["episodeCount"].(int) == 0 {
			t.Errorf("seasons[%d].episodeCount 为 0", i)
		}
		if s["cover"] == "" {
			t.Errorf("seasons[%d].cover 为空", i)
		}
		if s["relatedAlbumId"] != "7664482223499775000" {
			t.Errorf("seasons[%d].relatedAlbumId = %v", i, s["relatedAlbumId"])
		}
		// 中间季失败后成功季仍按连续顺序编号，不跳号。
		wantOrder := i
		wantSeasonOrder := i + 1
		if s["order"] != wantOrder || s["seasonOrder"] != wantSeasonOrder {
			t.Errorf("seasons[%d] order/seasonOrder = %v/%v，想要 %d/%d", i, s["order"], s["seasonOrder"], wantOrder, wantSeasonOrder)
		}
	}
	if partial, _ := out["partial"].(bool); !partial {
		t.Errorf("缺第 5 季时 partial 应为 true，得到 %v", out["partial"])
	}
	failed, _ := out["failedSeasonIds"].([]string)
	if len(failed) != 1 || failed[0] != ids[4] {
		t.Errorf("failedSeasonIds = %v，想要 [%s]", failed, ids[4])
	}
}

func TestBuildDramaSeasonsSingleSeason(t *testing.T) {
	id := "7662740074785672216"
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			id: {SeriesID: id, AlbumID: "1", AlbumSerialCount: 1, AlbumSeriesIDs: []string{id}, SeriesInAlbumOrder: 1},
		},
		raw: map[string]string{id: dramaDetailRaw("单季剧", 10, id)},
	}
	out, err := buildDramaSeasons(fetcher, id, "")
	if err != nil {
		t.Fatalf("组装失败: %v", err)
	}
	seasons := out["seasons"].([]any)
	ids := out["seriesIds"].([]string)
	if len(seasons) != 1 || len(ids) != 1 || ids[0] != id {
		t.Fatalf("单季应原样返回当前季，得到 seasons=%v seriesIds=%v", seasons, ids)
	}
	s := seasons[0].(map[string]any)
	if s["label"] != "第一季" {
		t.Errorf("单季标题无季号时 label = %v，想要 第一季", s["label"])
	}
}

func TestBuildDramaSeasonsEmptyAlbumFallsBackToCurrent(t *testing.T) {
	id := "7662740074785672216"
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			id: {SeriesID: id, AlbumID: "", AlbumSerialCount: 0, AlbumSeriesIDs: nil},
		},
		raw: map[string]string{id: dramaDetailRaw("算死仙第一季", 5, id)},
	}
	out, err := buildDramaSeasons(fetcher, id, "")
	if err != nil {
		t.Fatalf("组装失败: %v", err)
	}
	if len(out["seasons"].([]any)) != 1 || len(out["seriesIds"].([]string)) != 1 {
		t.Fatalf("空 album_series_ids 应回退到当前季: %v", out)
	}
	if out["currentOrder"] != 1 {
		t.Errorf("currentOrder = %v，想要 1", out["currentOrder"])
	}
	if out["albumId"] != "7664482223499775000" {
		t.Errorf("albumId 应从详情 related_album_id 兜底，得到 %v", out["albumId"])
	}
}

func TestBuildDramaSeasonsCurrentNotInListPreserved(t *testing.T) {
	cur := "7662740074785672216"
	other := "7672298640458681406"
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			cur: {SeriesID: cur, AlbumID: "9", AlbumSerialCount: 2, AlbumSeriesIDs: []string{other}},
		},
		raw: map[string]string{
			cur:   dramaDetailRaw("当前季", 5, cur),
			other: dramaDetailRaw("另一季", 6, other),
		},
	}
	out, err := buildDramaSeasons(fetcher, cur, "")
	if err != nil {
		t.Fatalf("组装失败: %v", err)
	}
	ids := out["seriesIds"].([]string)
	if len(ids) != 2 || ids[0] != other || ids[1] != cur {
		t.Fatalf("当前季应保留在末尾，得到 %v", ids)
	}
	if out["currentOrder"] != 2 {
		t.Errorf("currentOrder = %v，想要 2", out["currentOrder"])
	}
}

func TestGetDramaSeasonsCacheAndInjection(t *testing.T) {
	clearDramaSeasonsCache()
	t.Cleanup(clearDramaSeasonsCache)
	id := "7662740074785672216"
	fake := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			id: {SeriesID: id, AlbumID: "1", AlbumSerialCount: 2, AlbumSeriesIDs: []string{id, "7672298640458681406"}, SeriesInAlbumOrder: 1},
		},
		raw: map[string]string{
			id:                    dramaDetailRaw("算死仙第一季", 5, id),
			"7672298640458681406": dramaDetailRaw("算死仙第二季", 6, "7672298640458681406"),
		},
	}
	old := newDramaSeasonsFetcher
	newDramaSeasonsFetcher = func(*appapi.AppApi) dramaSeasonsFetcher { return fake }
	t.Cleanup(func() { newDramaSeasonsFetcher = old })

	out1, err := GetDramaSeasons(&appapi.AppApi{}, id, "")
	if err != nil {
		t.Fatalf("第一次调用失败: %v", err)
	}
	out2, err := GetDramaSeasons(&appapi.AppApi{}, id, "")
	if err != nil {
		t.Fatalf("第二次调用失败: %v", err)
	}
	if atomic.LoadInt32(&fake.calls) != 1 {
		t.Errorf("5 分钟缓存未生效，fetch 调用 %d 次", fake.calls)
	}
	if len(out1["seasons"].([]any)) != 2 || len(out2["seasons"].([]any)) != 2 {
		t.Fatalf("季数不对: %v", out1)
	}
	if _, err := GetDramaSeasons(&appapi.AppApi{}, "", ""); err == nil {
		t.Error("空 seriesID 应当报错")
	}
	if _, err := GetDramaSeasons(nil, id, ""); err == nil {
		t.Error("nil api 应当报错")
	}
}

func TestBuildDramaSeasonsPartialSecondSeasonContinuous(t *testing.T) {
	s1, s2, s3 := "7662740074785672216", "7672298640458681406", "7672728459017210904"
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			s1: {
				SeriesID: s1, AlbumID: "al", AlbumSerialCount: 3,
				AlbumSeriesIDs: []string{s1, s2, s3}, SeriesInAlbumOrder: 1,
			},
		},
		raw: map[string]string{
			s1: dramaDetailRaw("某剧第一季", 5, s1),
			s3: dramaDetailRaw("某剧", 7, s3), // 标题自身无季号，标签应回退为连续编号
		},
		rawErr: map[string]error{s2: errors.New("season 2 upstream failed")},
	}
	out, err := buildDramaSeasons(fetcher, s1, "")
	if err != nil {
		t.Fatalf("组装失败: %v", err)
	}
	seasons := out["seasons"].([]any)
	ids := out["seriesIds"].([]string)
	if len(seasons) != 2 || len(ids) != 2 || ids[0] != s1 || ids[1] != s3 {
		t.Fatalf("第 2 季失败后应严格保留 [s1,s3]，不能跳号或随机顶替: ids=%v", ids)
	}
	first := seasons[0].(map[string]any)
	third := seasons[1].(map[string]any)
	if first["seasonOrder"] != 1 || first["order"] != 0 || first["label"] != "第一季" {
		t.Errorf("s1 order/seasonOrder/label 错误: %v", first)
	}
	if third["seasonOrder"] != 2 || third["order"] != 1 || third["label"] != "第二季" {
		t.Errorf("s3 应按成功顺序连续编号为第 2 季，得到 %v", third)
	}
	if partial, _ := out["partial"].(bool); !partial {
		t.Errorf("partial 应为 true，得到 %v", out["partial"])
	}
	failed, _ := out["failedSeasonIds"].([]string)
	if len(failed) != 1 || failed[0] != s2 {
		t.Errorf("failedSeasonIds = %v，想要 [%s]", failed, s2)
	}
	for _, rawSeason := range seasons {
		s := rawSeason.(map[string]any)
		if s["seriesId"] == s2 {
			t.Errorf("失败的 s2 不应出现在季列表里（更不能被随机季顶替）: %v", s)
		}
	}
}

func TestBuildDramaSeasonsMissingPackDoesNotPickRandom(t *testing.T) {
	requested := "7662740074785672216"
	other := "7672298640458681406"
	fetcher := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			other: {SeriesID: other, AlbumID: "1", AlbumSerialCount: 1, AlbumSeriesIDs: []string{other}},
		},
		raw: map[string]string{other: dramaDetailRaw("其他季", 1, other)},
	}
	if _, err := buildDramaSeasons(fetcher, requested, ""); err == nil {
		t.Fatal("pack 未返回请求的 series_id 时应报错，不能从 map 随机挑一个兜底")
	}
}

func TestGetDramaSeasonsPartialDoesNotCache(t *testing.T) {
	clearDramaSeasonsCache()
	t.Cleanup(clearDramaSeasonsCache)
	s1, s2, s3 := "7662740074785672216", "7672298640458681406", "7672728459017210904"
	fake := &fakeSeasonsFetcher{
		pack: map[string]appapi.BookPackAlbumInfo{
			s1: {SeriesID: s1, AlbumID: "al", AlbumSerialCount: 3, AlbumSeriesIDs: []string{s1, s2, s3}, SeriesInAlbumOrder: 1},
		},
		raw: map[string]string{
			s1: dramaDetailRaw("某剧第一季", 5, s1),
			s2: dramaDetailRaw("某剧第二季", 6, s2),
			s3: dramaDetailRaw("某剧第三季", 7, s3),
		},
		rawErr: map[string]error{s2: errors.New("season 2 upstream failed")},
	}
	old := newDramaSeasonsFetcher
	newDramaSeasonsFetcher = func(*appapi.AppApi) dramaSeasonsFetcher { return fake }
	t.Cleanup(func() { newDramaSeasonsFetcher = old })

	for i := 0; i < 2; i++ {
		out, err := GetDramaSeasons(&appapi.AppApi{}, s1, "")
		if err != nil {
			t.Fatalf("第 %d 次 GetDramaSeasons: %v", i+1, err)
		}
		if partial, _ := out["partial"].(bool); !partial {
			t.Fatalf("第 %d 次结果应 partial=true: %v", i+1, out)
		}
		if len(out["seasons"].([]any)) != 2 {
			t.Fatalf("第 %d 次结果应有 2 季: %v", i+1, out["seriesIds"])
		}
	}
	if got := atomic.LoadInt32(&fake.calls); got != 2 {
		t.Fatalf("部分失败结果不应写入 5 分钟缓存，两次请求应分别拉取，实际 pack 调用 %d 次", got)
	}

	// 上游恢复后应能立即拉到完整 3 季并正常缓存。
	fake.rawErr = nil
	out, err := GetDramaSeasons(&appapi.AppApi{}, s1, "")
	if err != nil {
		t.Fatalf("恢复后 GetDramaSeasons: %v", err)
	}
	if partial, _ := out["partial"].(bool); partial || len(out["seasons"].([]any)) != 3 {
		t.Fatalf("上游恢复后应返回完整 3 季且 partial=false: partial=%v ids=%v", out["partial"], out["seriesIds"])
	}
	if _, err := GetDramaSeasons(&appapi.AppApi{}, s1, ""); err != nil {
		t.Fatalf("完整结果二次读取: %v", err)
	}
	if got := atomic.LoadInt32(&fake.calls); got != 3 {
		t.Fatalf("完整结果应命中 5 分钟缓存（pack 调用应停在 3 次），实际 %d 次", got)
	}
}

func TestSeasonLabelHelpers(t *testing.T) {
	cases := map[string]string{
		"算死仙第一季":   "第一季",
		"算死仙第二季":   "第二季",
		"算死仙第十季":   "第十季",
		"算死仙第十一季":  "第十一季",
		"某剧第12季":   "第十二季",
		"某剧第二部":    "第二季",
		"某剧 第 3 季": "第三季",
		"没有季号的标题":  "",
		"某剧第二十一季":  "第二十一季",
	}
	for title, want := range cases {
		if got := seasonLabelFromTitle(title); got != want {
			t.Errorf("seasonLabelFromTitle(%q) = %q，想要 %q", title, got, want)
		}
	}
	for n := 1; n <= 11; n++ {
		if got := chineseSeasonLabel(n); got == "" {
			t.Errorf("chineseSeasonLabel(%d) 为空", n)
		}
	}
	if got := chineseSeasonLabel(10); got != "第十季" {
		t.Errorf("chineseSeasonLabel(10) = %q", got)
	}
	if got := chineseSeasonLabel(11); got != "第十一季" {
		t.Errorf("chineseSeasonLabel(11) = %q", got)
	}
}
