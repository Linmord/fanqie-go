package webapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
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

func TestClassifyDramaFromInfo(t *testing.T) {
	aiInfo := map[string]any{
		"content_type":        json.Number("1004"),
		"video_platform":      json.Number("3"),
		"ai_usage_type":       json.Number("1"),
		"video_category_type": "",
	}
	if got := classifyDramaFromInfo(nil, "series-ai", aiInfo); got != "AI剧" {
		t.Fatalf("ai_usage_type 应归 AI剧，得到 %q", got)
	}
	comicInfo := map[string]any{
		"content_type":   json.Number("1004"),
		"video_platform": json.Number("3"),
	}
	if got := classifyDramaFromInfo(nil, "series-comic", comicInfo); got != "漫剧" {
		t.Fatalf("无 AI 标记的 1004 应归漫剧，得到 %q", got)
	}
	bookInfo := map[string]any{
		"content_type":   json.Number("1"),
		"video_platform": json.Number("0"),
	}
	if got := classifyDramaFromInfo(nil, "series-book", bookInfo); got != "真人讲书" {
		t.Fatalf("content_type=1+platform=0 应为真人讲书，得到 %q", got)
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

func TestUpdateCachedDramaLike(t *testing.T) {
	const seriesID = "test-like-series"
	const videoID = "test-like-video"
	storeDramaDetail(seriesID, dramaDetailEntry{
		episodes: []any{map[string]any{
			"videoId":     videoID,
			"liked":       false,
			"diggedCount": json.Number("10"),
		}},
		at: time.Now(),
	})
	t.Cleanup(func() {
		dramaDetailMu.Lock()
		delete(dramaDetails, seriesID)
		dramaDetailMu.Unlock()
	})

	UpdateCachedDramaLike(videoID, true)
	entry, ok := cachedDramaDetail(seriesID, time.Now())
	if !ok {
		t.Fatal("详情缓存丢失")
	}
	episode := entry.episodes[0].(map[string]any)
	if episode["liked"] != true || fcutil.Num(episode["diggedCount"]) != 11 {
		t.Fatalf("点赞同步不对：%#v", episode)
	}

	UpdateCachedDramaLike(videoID, true)
	entry, _ = cachedDramaDetail(seriesID, time.Now())
	episode = entry.episodes[0].(map[string]any)
	if fcutil.Num(episode["diggedCount"]) != 11 {
		t.Fatalf("重复同步不应重复加一：%#v", episode)
	}

	UpdateCachedDramaLike(videoID, false)
	entry, _ = cachedDramaDetail(seriesID, time.Now())
	episode = entry.episodes[0].(map[string]any)
	if episode["liked"] != false || fcutil.Num(episode["diggedCount"]) != 10 {
		t.Fatalf("取消点赞同步不对：%#v", episode)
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

func TestHydrateDramaResolutionMetaForDirectSource(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	videoID := "hydrate-direct-video"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "360p", width: 640, height: 360, codec: "h264"},
		{label: "480p", width: 854, height: 480, codec: "h264"},
		{label: "720p", width: 1280, height: 720, codec: "h264"},
		{label: "1080p", width: 1920, height: 1080, codec: "h264"},
	})
	play := dramaURL{direct: true, url: "https://example.test/direct.mp4"}
	hydrateDramaResolutionMeta(&play, videoID)
	if !play.direct || len(play.resolutions) != 4 {
		t.Fatalf("direct model lost source or resolutions: %+v", play)
	}
	if play.quality != "720p" || play.height != 1080 || play.width != 1920 {
		t.Fatalf("meta fallback/best mismatch: %+v", play)
	}
}

func TestGetDramaResolutionsUsesStoredMetaWithoutNetwork(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	videoID := "stored-meta-video"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "480p", width: 854, height: 480},
		{label: "720p", width: 1280, height: 720},
		{label: "1080p", width: 1920, height: 1080},
	})
	value, err := GetDramaResolutions(nil, videoID, "")
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	if result["defaultResolution"] != "1080p" {
		t.Fatalf("defaultResolution = %v", result["defaultResolution"])
	}
	list, _ := result["resolutions"].([]any)
	if len(list) != 3 {
		t.Fatalf("resolutions = %#v", result["resolutions"])
	}
	fallbackMarked := 0
	for _, raw := range list {
		item := raw.(map[string]any)
		if item["default"] == true {
			fallbackMarked++
			if item["label"] != "720p" {
				t.Fatalf("default flag should mark 720p fallback: %#v", item)
			}
		}
	}
	if fallbackMarked != 1 {
		t.Fatalf("default markers = %d", fallbackMarked)
	}
}

func TestDramaURLForQualityDoesNotReuseDirectForExplicitQuality(t *testing.T) {
	direct := dramaURL{direct: true, url: "https://example.test/360.mp4"}
	if _, ok := dramaURLForQuality(direct, "480p"); ok {
		t.Fatal("explicit quality must not reuse a direct single source")
	}
	if got, ok := dramaURLForQuality(direct, ""); !ok || got.url != direct.url {
		t.Fatalf("auto mode should still reuse direct source: %+v ok=%v", got, ok)
	}

	multi := dramaURL{resolutions: []dramaResolution{
		{label: "480p", width: 854, height: 480, url: "https://example.test/480.mp4"},
		{label: "1080p", width: 1920, height: 1080, url: "https://example.test/1080.mp4"},
	}}
	got, ok := dramaURLForQuality(multi, "1080p")
	if !ok || got.url != "https://example.test/1080.mp4" || got.quality != "1080p" {
		t.Fatalf("multi quality pick failed: %+v ok=%v", got, ok)
	}
}

func TestSelectDramaResolutionDoesNotSilentlyDowngrade(t *testing.T) {
	list := []dramaResolution{
		{label: "480p", height: 480},
		{label: "720p", height: 720},
	}
	if got := selectDramaResolution(list, "1080p"); got != -1 {
		t.Fatalf("明确请求不存在的 1080p 应返回 -1，实际 %d", got)
	}
	if got := selectDramaResolution(list, "720P"); got != 1 {
		t.Fatalf("指定档位大小写不敏感匹配失败，实际 %d", got)
	}
	if got := selectDramaResolution(list, ""); got != 1 {
		t.Fatalf("自动档应落在默认 720p，实际 %d", got)
	}
}

func TestDramaPlayableVariantKeepsVVC(t *testing.T) {
	mixed := dramaURL{resolutions: []dramaResolution{
		{label: "360p", width: 640, height: 360, codec: "bytevc2", url: "https://example.test/360.mp4"},
		{label: "720p", width: 1280, height: 720, codec: "bytevc2", url: "https://example.test/720.mp4"},
		{label: "1080p", width: 1920, height: 1080, codec: "bytevc1", url: "https://example.test/1080.mp4"},
	}}
	got, err := dramaPlayableVariant(mixed, "360p")
	if err != nil {
		t.Fatal(err)
	}
	if got.quality != "360p" || got.codec != "bytevc2" || got.url != "https://example.test/360.mp4" {
		t.Fatalf("显式选 VVC 档应原样保留: %+v", got)
	}
	got, err = dramaPlayableVariant(mixed, "")
	if err != nil || got.quality != "1080p" || got.codec != "bytevc1" {
		t.Fatalf("自动档应取最高 1080p: %+v err=%v", got, err)
	}
	allVVC := dramaURL{resolutions: []dramaResolution{
		{label: "360p", height: 360, codec: "bytevc2", url: "https://example.test/360.mp4"},
		{label: "720p", height: 720, codec: "bytevc2", url: "https://example.test/720.mp4"},
	}}
	got, err = dramaPlayableVariant(allVVC, "")
	if err != nil || got.quality != "720p" || got.codec != "bytevc2" {
		t.Fatalf("全是 VVC 时自动档应取最高 720p: %+v err=%v", got, err)
	}

	unknown := dramaURL{resolutions: []dramaResolution{
		{label: "360p", height: 360, codec: "unknown", url: "https://example.test/bad.mp4"},
		{label: "480p", height: 480, codec: "bytevc1", url: "https://example.test/480.mp4"},
		{label: "1080p", height: 1080, codec: "bytevc1", url: "https://example.test/1080.mp4"},
	}}
	if _, err := dramaPlayableVariant(unknown, "360p"); err == nil {
		t.Fatalf("显式 360p 只有未知编码时必须报错，不能回退到 480p: %+v", err)
	}
	got, err = dramaPlayableVariant(unknown, "480p")
	if err != nil || got.quality != "480p" {
		t.Fatalf("显式 480p 应选中标签一致的 480p: %+v err=%v", got, err)
	}
	if _, err := dramaPlayableVariant(dramaURL{resolutions: []dramaResolution{
		{label: "360p", height: 360, codec: "unknown"},
	}}, "360p"); err == nil {
		t.Fatal("没有可识别编码时应明确报错")
	}
}

func TestDramaCachedVariantKeysKeepsVVCQuality(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	videoID := "7696102177311312958"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "360p", height: 360, codec: "bytevc2"},
		{label: "720p", height: 720, codec: "bytevc2"},
		{label: "1080p", height: 1080, codec: "bytevc1"},
	})
	if got, want := dramaCachedVariantKeys(videoID, "360p"), []string{videoID + "_360p"}; !equalStrings(got, want) {
		t.Fatalf("VVC 360p 缓存候选 = %v, want %v", got, want)
	}
	if got, want := dramaCachedVariantKeys(videoID, ""), []string{videoID + "_1080p", videoID + "_720p", videoID + "_360p", videoID}; !equalStrings(got, want) {
		t.Fatalf("自动档缓存候选 = %v, want %v", got, want)
	}
}

func TestDramaCachedVariantKeys(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	videoID := "7600000000000000123"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "360p", height: 360},
		{label: "540p", height: 540},
		{label: "720p", height: 720},
		{label: "1080p", height: 1080},
	})

	if got, want := dramaCachedVariantKeys(videoID, "1080p"), []string{videoID + "_1080p"}; !equalStrings(got, want) {
		t.Fatalf("1080p candidates = %v, want %v", got, want)
	}
	if got, want := dramaCachedVariantKeys(videoID, "720p"), []string{videoID + "_720p", videoID}; !equalStrings(got, want) {
		t.Fatalf("720p candidates = %v, want %v", got, want)
	}
	wantAuto := []string{
		videoID + "_1080p",
		videoID + "_720p",
		videoID + "_540p",
		videoID + "_360p",
		videoID,
	}
	if got := dramaCachedVariantKeys(videoID, ""); !equalStrings(got, wantAuto) {
		t.Fatalf("auto candidates = %v, want %v", got, wantAuto)
	}

	fcutil.SetRoot(t.TempDir())
	legacyVideo := "7600000000000000456"
	if got, want := dramaCachedVariantKeys(legacyVideo, "720p"), []string{legacyVideo + "_720p", legacyVideo}; !equalStrings(got, want) {
		t.Fatalf("legacy 720p candidates = %v, want %v", got, want)
	}
	if got, want := dramaCachedVariantKeys(legacyVideo, "1080p"), []string{legacyVideo + "_1080p"}; !equalStrings(got, want) {
		t.Fatalf("legacy 1080p candidates = %v, want %v", got, want)
	}
}

func TestCachedDramaVariantPathsBatch(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	origPath, origVariant := dramaLocalPath, dramaLocalPathVariant
	t.Cleanup(func() {
		dramaLocalPath = origPath
		dramaLocalPathVariant = origVariant
	})

	dir := filepath.Join(fcutil.DataDir(), "drama")
	first := "7600000000000001001"
	second := "7600000000000001002"
	missing := "7600000000000001003"
	explicit := "7600000000000001004"
	variantOnly := "7600000000000001005"
	writeDramaQualityMeta(first, []dramaResolution{
		{label: "1080p", height: 1080},
		{label: "720p", height: 720},
	})

	seriesDir := filepath.Join(dir, "series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	available := map[string]string{
		first + "_720p":       filepath.Join(seriesDir, first+"_720p.mp4"),
		second:                filepath.Join(seriesDir, second+".mp4"),
		explicit:              filepath.Join(seriesDir, explicit+".mp4"),
		variantOnly + "_540p": filepath.Join(seriesDir, variantOnly+"_540p.mp4"),
	}
	validData := map[string][]byte{
		first + "_720p":       qualityTestMP4("hvc1", 1280, 720),
		second:                qualityTestMP4("avc1", 1280, 720),
		explicit:              qualityTestMP4("avc1", 1280, 720),
		variantOnly + "_540p": qualityTestMP4("vvc1", 960, 540),
	}
	for key, path := range available {
		if err := os.WriteFile(path, validData[key], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dramaLocalPath = func(_ string, key string) (string, bool) {
		if key == variantOnly+"_540p" {
			return "", false
		}
		path, ok := available[key]
		return path, ok
	}
	dramaLocalPathVariant = func(_ string, videoID string) (string, bool) {
		if videoID == variantOnly {
			return available[variantOnly+"_540p"], true
		}
		return "", false
	}

	got := CachedDramaVariantPaths(
		dir,
		[]string{first, second, missing, explicit, variantOnly},
		"",
	)
	if got[first] != available[first+"_720p"] {
		t.Fatalf("first = %q", got[first])
	}
	if got[second] != available[second] {
		t.Fatalf("second = %q", got[second])
	}
	if _, ok := got[missing]; ok {
		t.Fatal("missing 不应返回")
	}
	if got[explicit] != available[explicit] {
		t.Fatalf("explicit = %q", got[explicit])
	}
	if got[variantOnly] != available[variantOnly+"_540p"] {
		t.Fatalf("variantOnly = %q", got[variantOnly])
	}

	got720 := CachedDramaVariantPaths(dir, []string{first, explicit, variantOnly}, "720p")
	if got720[first] != available[first+"_720p"] {
		t.Fatalf("720p first = %q", got720[first])
	}
	if got720[explicit] != available[explicit] {
		t.Fatalf("720p explicit legacy = %q", got720[explicit])
	}
	if _, ok := got720[variantOnly]; ok {
		t.Fatal("显式档位不应走缺元数据的模糊兜底")
	}
}

func TestCachedDramaH264PathFallsBackToVariant(t *testing.T) {
	dir := t.TempDir()
	videoID := "7600000000000002001"
	seriesDir := filepath.Join(dir, "series-h264")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(seriesDir, videoID+"_540p.h264.mp4")
	data := qualityTestMP4("avc1", 960, 540)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)

	got, ok := CachedDramaH264Path(dir, videoID, "")
	if !ok || got != path {
		t.Fatalf("CachedDramaH264Path = %q, %v; want %q", got, ok, path)
	}
	if _, ok := CachedDramaH264Path(dir, videoID, "720p"); ok {
		t.Fatal("显式档位在缺元数据时不应模糊命中其他清晰度")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
