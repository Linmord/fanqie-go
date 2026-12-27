package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/audiodrm"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
	"fanqie-go/internal/offline"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

// 历史页与书架页共用同一形状，itemBook 必须能稳定取出 book 子对象。
func TestItemBook(t *testing.T) {
	book := map[string]any{"id": "1", "title": "十日终焉"}
	if b, ok := itemBook(map[string]any{"book": book}); !ok || b["title"] != "十日终焉" {
		t.Fatalf("itemBook = %v %v", b, ok)
	}
	if _, ok := itemBook(map[string]any{"book": "不是对象"}); ok {
		t.Fatal("book 不是对象时应返回 false")
	}
	if _, ok := itemBook([]any{}); ok {
		t.Fatal("非对象应返回 false")
	}
}

func TestMergeDramaTimePointRawAddsCurrentSeries(t *testing.T) {
	base := `{"code":0,"data":{"match_video_id":"other-series","NovelToVideoMap":{"chapter-other":[{"video_id":"other-video"}]}}}`
	extra := `{"code":0,"data":{"match_video_id":"novel-id","VideoToNovelMap":{"current-video":[{"item_id":"chapter-current","start_para":2}]}}}`
	merged := mergeDramaTimePointRaw(base, extra)
	value, err := fcutil.DecodeJSON([]byte(merged))
	if err != nil {
		t.Fatal(err)
	}
	data := dramaTimePointData(value)
	videos, _ := data["VideoToNovelMap"].(map[string]any)
	if _, ok := videos["current-video"]; !ok {
		t.Fatalf("当前剧映射没有合入：%s", merged)
	}
	novels, _ := data["NovelToVideoMap"].(map[string]any)
	if _, ok := novels["chapter-other"]; !ok {
		t.Fatalf("原著其他改编剧映射被覆盖：%s", merged)
	}
}

func TestMergeDramaTimePointRawInvalidLeavesBase(t *testing.T) {
	base := `{"data":{"VideoToNovelMap":{}}}`
	if got := mergeDramaTimePointRaw(base, "not-json"); got != base {
		t.Fatalf("无效额外响应应保留原文，got %s", got)
	}
}

func TestApplyComicDetail(t *testing.T) {
	entry := map[string]any{"id": "7012223492590406663", "comicCandidate": true}
	applyComicDetail(entry, map[string]any{"comic_book_type": "2"})
	if entry["comic"] != true || entry["comicLayout"] != "all" {
		t.Fatalf("漫画详情回填不符：%#v", entry)
	}
	plain := map[string]any{
		"id": "7352804755527191614", "comicCandidate": true,
		"comic": true, "comicLayout": "vertical",
	}
	applyComicDetail(plain, map[string]any{"comic": false, "img_number": 4})
	if _, ok := plain["comic"]; ok {
		t.Fatalf("非漫画详情必须清掉旧 comic：%#v", plain)
	}
	if _, ok := plain["comicLayout"]; ok {
		t.Fatalf("非漫画详情必须清掉旧 comicLayout：%#v", plain)
	}
}

func TestEnrichComicCandidates(t *testing.T) {
	s := &Service{detailCache: make(map[string]detailEntry)}
	s.storeDetail("comic", map[string]any{
		"comic":       true,
		"comicLayout": "all",
	})
	s.storeDetail("plain", map[string]any{"comic": false})
	comic := map[string]any{"id": "comic", "comicCandidate": true}
	plain := map[string]any{"id": "plain", "comicCandidate": true}
	s.enrichComicCandidates([]any{comic, plain})
	if comic["comic"] != true || comic["comicLayout"] != "all" {
		t.Fatalf("漫画候选未回填详情：%#v", comic)
	}
	if _, ok := comic["comicCandidate"]; ok {
		t.Fatalf("漫画候选标记未删除：%#v", comic)
	}
	if plain["comic"] != nil || plain["comicLayout"] != nil {
		t.Fatalf("非漫画候选不应回填漫画字段：%#v", plain)
	}
	if _, ok := plain["comicCandidate"]; ok {
		t.Fatalf("非漫画候选标记未删除：%#v", plain)
	}
}

func TestMergeAudioEditions(t *testing.T) {
	text := map[string]any{
		"id": "text", "title": "Re：从零开始的异世界生活", "author": "长月达平，大塚真一郎，黄敏贤",
		"wordCount": float64(3599457),
	}
	audio := map[string]any{
		"id": "audio", "title": "Re: 从零开始的异世界生活", "author": "长月达平（主播：空格键，狩生崎）",
		"wordCount": float64(0), "audio": true,
	}
	other := map[string]any{
		"id": "other", "title": "Re：从零开始的异世界生活", "author": "别的作者",
		"wordCount": float64(0), "audio": true,
	}
	out := mergeAudioEditions([]any{text, audio, other})
	if len(out) != 2 {
		t.Fatalf("同名同作者有声版应合并，作者不同的应保留：%#v", out)
	}
	if text["audio"] != true {
		t.Fatalf("正文版未补 audio 标记：%#v", text)
	}
	if text["audioBookId"] != "audio" {
		t.Fatalf("正文版未合并有声版 id：%#v", text)
	}
	if out[0].(map[string]any)["id"] != "text" || out[1].(map[string]any)["id"] != "other" {
		t.Fatalf("合并后顺序不符：%#v", out)
	}
}

func TestMergeAudioEditionsKeepsLoneAudio(t *testing.T) {
	audio := map[string]any{
		"id": "audio", "title": "只有有声版", "author": "作者",
		"wordCount": float64(0), "audio": true,
	}
	out := mergeAudioEditions([]any{audio})
	if len(out) != 1 || out[0].(map[string]any)["id"] != "audio" {
		t.Fatalf("没有正文版时必须保留有声版：%#v", out)
	}
}

func TestPickAudioEdition(t *testing.T) {
	book := map[string]any{
		"id": "text", "title": "Re：从零开始的异世界生活", "author": "长月达平，大塚真一郎，黄敏贤",
	}
	candidates := []any{
		map[string]any{"id": "other", "title": "Re：从零开始的异世界生活", "author": "别的作者", "audio": true},
		map[string]any{"id": "audio", "title": "Re: 从零开始的异世界生活", "author": "长月达平（主播：空格键，狩生崎）", "audio": true},
	}
	if got := pickAudioEdition(book, candidates); got != "audio" {
		t.Fatalf("应挑同名同第一作者的有声版，得到 %q", got)
	}
	if got := pickAudioEdition(book, candidates[:1]); got != "" {
		t.Fatalf("作者不同不应合并，得到 %q", got)
	}
}

func TestAttachAudioProxy(t *testing.T) {
	info := map[string]any{"encryptionKey": "secret"}
	attachAudioProxy(info, "123", "0")
	if info["proxyUrl"] != "/audio/123?tone=0&v="+audioProxyVersion {
		t.Fatalf("主播音轨未改写为本地代理：%#v", info)
	}
	if _, ok := info["encryptionKey"]; ok {
		t.Fatalf("返回前必须去掉解密密钥：%#v", info)
	}
	raw := map[string]any{"url": "https://cdn.example/audio"}
	attachAudioProxy(raw, "123", "0")
	if raw["url"] != "https://cdn.example/audio" {
		t.Fatalf("上游地址应保留作兜底：%#v", raw)
	}
}

type fakeNarrationProvider struct {
	calls int
	info  map[string]any
	err   error
}

func (f *fakeNarrationProvider) AudioNarration(_, _, _ string) (any, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.info, nil
}

func (f *fakeNarrationProvider) NarrationScript(_, _ string) (appapi.Chapter, error) {
	return appapi.Chapter{Paragraphs: []string{"主播口播稿"}, ParaIdx: []int64{1}}, nil
}

func (f *fakeNarrationProvider) NarrationCues(_, _ string) ([]appapi.NarrationCue, error) {
	return []appapi.NarrationCue{{Para: 0, Start: 0, End: 1000}}, nil
}

type pendingTextNarrationProvider struct {
	fakeNarrationProvider
	scriptErr error
	cuesErr   error
}

func (f *pendingTextNarrationProvider) NarrationScript(_, _ string) (appapi.Chapter, error) {
	return appapi.Chapter{}, f.scriptErr
}

func (f *pendingTextNarrationProvider) NarrationCues(_, _ string) ([]appapi.NarrationCue, error) {
	return nil, f.cuesErr
}

type fakeNarrationCatalogProvider struct {
	episodes []appapi.NarrationEpisode
}

func (f *fakeNarrationCatalogProvider) NarrationCatalog(_ string) ([]appapi.NarrationEpisode, error) {
	return f.episodes, nil
}

func writeNarrationAudio(t *testing.T, itemID string) {
	t.Helper()
	path := audiodrm.PathOf(itemID, "0")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
}

func narrationTestInfo() map[string]any {
	return map[string]any{
		"url": "", "backupUrl": "https://backup.example/first",
		"encrypted": true, "encryptionKey": "first-secret", "audioItemId": "audio-1",
		"duration": json.Number("120"), "sync": "para",
		"points": []any{map[string]any{"para": json.Number("1"), "start": json.Number("0"), "end": json.Number("60000")}},
		"segments": []any{
			map[string]any{
				"itemId": "audio-1", "title": "001", "index": json.Number("0"),
				"url": "", "backupUrl": "https://backup.example/first",
				"encrypted": true, "encryptionKey": "first-secret", "duration": json.Number("120"),
				"points": []any{
					map[string]any{"para": json.Number("1"), "start": json.Number("0"), "end": json.Number("60000")},
					map[string]any{"para": json.Number("2"), "start": json.Number("60000"), "end": json.Number("120000")},
				},
			},
			map[string]any{
				"itemId": "audio-2", "title": "002", "index": json.Number("1"),
				"url": "", "backupUrl": "https://backup.example/second",
				"encrypted": true, "encryptionKey": "second-secret", "duration": json.Number("90"),
				"points": []any{map[string]any{"para": json.Number("3"), "start": json.Number("0"), "end": json.Number("90000")}},
			},
		},
	}
}

func TestAudioNarrationNormalizesAndRemembersCompleteSegments(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	provider := &fakeNarrationProvider{info: narrationTestInfo()}
	svc := &Service{narrationAPI: provider}
	value, err := svc.AudioNarration("book-1", "chapter-1", "abook-1")
	if err != nil {
		t.Fatal(err)
	}
	info := value.(map[string]any)
	segments := info["segments"].([]any)
	if len(segments) != 2 {
		t.Fatalf("segments 应保留两集：%#v", info["segments"])
	}
	allPoints := info["allPoints"].([]any)
	if len(allPoints) != 3 {
		t.Fatalf("allPoints 应有 3 个点：%#v", info["allPoints"])
	}
	for i, raw := range segments {
		seg := raw.(map[string]any)
		itemID := seg["itemId"].(string)
		wantProxy := "/audio/" + itemID + "?tone=0&v=" + audioProxyVersion
		if seg["proxyUrl"] != wantProxy {
			t.Fatalf("第 %d 集 proxyUrl 不符：%#v", i, seg)
		}
		if seg["title"] == "" || seg["index"] == nil || seg["duration"] == nil {
			t.Fatalf("第 %d 集元数据不完整：%#v", i, seg)
		}
		if _, ok := seg["encryptionKey"]; ok {
			t.Fatalf("第 %d 集泄漏密钥：%#v", i, seg)
		}
	}
	firstPoint := allPoints[0].(map[string]any)
	if firstPoint["segment"] != 0 || firstPoint["audioItemId"] != "audio-1" {
		t.Fatalf("首个 allPoint 归属不符：%#v", firstPoint)
	}
	lastPoint := allPoints[2].(map[string]any)
	if lastPoint["segment"] != 1 || lastPoint["audioItemId"] != "audio-2" {
		t.Fatalf("末个 allPoint 归属不符：%#v", lastPoint)
	}
	entry, ok := audiodrm.NarrationMapping("book-1", "chapter-1", "abook-1")
	if !ok || entry.AudioItemID != "audio-1" || len(entry.Points) != 1 {
		t.Fatalf("完整快照未写入映射：ok=%v entry=%+v", ok, entry)
	}
	snapshot := entry.Points[0].(map[string]any)
	if snapshot["schema"] != narrationCacheSchema || len(snapshot["segments"].([]any)) != 2 {
		t.Fatalf("缓存快照不完整：%#v", snapshot)
	}
}

func TestAudioNarrationPartsSnapshotRestoresOffline(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	provider := &fakeNarrationProvider{info: map[string]any{
		"sync": "title",
		"segments": []any{
			map[string]any{
				"itemId": "re0-018", "title": "018 终结与开始（一）", "index": json.Number("18"),
				"url": "", "backupUrl": "", "encrypted": false, "duration": json.Number("0"), "points": []any{},
			},
			map[string]any{
				"itemId": "re0-019", "title": "019 终结与开始（二）", "index": json.Number("19"),
				"url": "", "backupUrl": "", "encrypted": false, "duration": json.Number("0"), "points": []any{},
			},
		},
	}}
	svc := &Service{narrationAPI: provider}
	value, err := svc.AudioNarration("re0-book", "re0-chapter", "re0-abook")
	if err != nil {
		t.Fatal(err)
	}
	info := value.(map[string]any)
	if info["audioItemId"] != "re0-018" || len(info["segments"].([]any)) != 2 {
		t.Fatalf("分集结果未保留首集与全部段落：%#v", info)
	}
	entry, ok := audiodrm.NarrationMapping("re0-book", "re0-chapter", "re0-abook")
	if !ok || entry.AudioItemID != "re0-018" || len(entry.Points) != 1 {
		t.Fatalf("完整分集快照未写入映射：ok=%v entry=%+v", ok, entry)
	}
	snapshot := entry.Points[0].(map[string]any)
	if snapshot["schema"] != narrationCacheSchema || len(snapshot["segments"].([]any)) != 2 {
		t.Fatalf("缓存快照没有覆盖所有分集：%#v", snapshot)
	}

	writeNarrationAudio(t, "re0-018")
	writeNarrationAudio(t, "re0-019")
	provider.err = errors.New("离线缓存不应请求上游")
	calls := provider.calls
	netstate.MarkOffline()
	defer netstate.MarkOnline()
	value, err = svc.AudioNarration("re0-book", "re0-chapter", "re0-abook")
	if err != nil {
		t.Fatal(err)
	}
	info = value.(map[string]any)
	segments := info["segments"].([]any)
	if info["cached"] != true || len(segments) != 2 || provider.calls != calls {
		t.Fatalf("离线未完整恢复所有分集：info=%#v calls=%d/%d", info, provider.calls, calls)
	}
	for i, want := range []string{"re0-018", "re0-019"} {
		seg := segments[i].(map[string]any)
		proxy := "/audio/" + want + "?tone=0&v=" + audioProxyVersion
		if seg["itemId"] != want || seg["proxyUrl"] != proxy || seg["title"] == "" || seg["points"] == nil {
			t.Fatalf("离线第 %d 集恢复不完整：%#v", i, seg)
		}
	}
}

func TestAudioNarrationContentRangeSnapshotRestoresOffline(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	provider := &fakeNarrationProvider{info: map[string]any{
		"sync": "content",
		"segments": []any{
			map[string]any{
				"itemId": "re0-001", "title": "001 开端的终结（一）", "index": json.Number("1"),
				"url": "", "backupUrl": "", "encrypted": false, "duration": json.Number("0"),
				"points": []any{}, "startMs": json.Number("6100"), "endMs": json.Number("192620"),
			},
		},
	}}
	svc := &Service{narrationAPI: provider}
	value, err := svc.AudioNarration("re0-book", "re0-prologue", "re0-abook")
	if err != nil {
		t.Fatal(err)
	}
	info := value.(map[string]any)
	segments := info["segments"].([]any)
	first := segments[0].(map[string]any)
	if fcutil.Num(first["startMs"]) != 6100 || fcutil.Num(first["endMs"]) != 192620 {
		t.Fatalf("在线结果丢失播放切点：%#v", first)
	}
	entry, ok := audiodrm.NarrationMapping("re0-book", "re0-prologue", "re0-abook")
	if !ok {
		t.Fatal("内容对齐映射未写入磁盘")
	}
	snapshot := entry.Points[0].(map[string]any)
	cachedSegment := snapshot["segments"].([]any)[0].(map[string]any)
	if fcutil.Num(cachedSegment["startMs"]) != 6100 || fcutil.Num(cachedSegment["endMs"]) != 192620 {
		t.Fatalf("快照未保存切点：%#v", cachedSegment)
	}

	writeNarrationAudio(t, "re0-001")
	provider.err = errors.New("断网后不应请求上游")
	calls := provider.calls
	netstate.MarkOffline()
	defer netstate.MarkOnline()
	value, err = svc.AudioNarration("re0-book", "re0-prologue", "re0-abook")
	if err != nil {
		t.Fatal(err)
	}
	info = value.(map[string]any)
	first = info["segments"].([]any)[0].(map[string]any)
	if info["cached"] != true || provider.calls != calls {
		t.Fatalf("离线应直接恢复完整快照：info=%#v calls=%d/%d", info, provider.calls, calls)
	}
	if first["proxyUrl"] != "/audio/re0-001?tone=0&v="+audioProxyVersion ||
		fcutil.Num(first["startMs"]) != 6100 || fcutil.Num(first["endMs"]) != 192620 {
		t.Fatalf("离线恢复丢失代理或切点：%#v", first)
	}
}

func TestAudioNarrationCacheHitRestoresEverySegmentProxy(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	writeNarrationAudio(t, "audio-1")
	writeNarrationAudio(t, "audio-2")
	provider := &fakeNarrationProvider{err: errors.New("缓存命中时不应请求上游")}
	svc := &Service{narrationAPI: provider}
	if err := audiodrm.RememberNarration("book-cache", "chapter-cache", "abook-cache", "audio-1", []any{map[string]any{
		"schema": narrationCacheSchema,
		"sync":   "para",
		"segments": []any{
			map[string]any{
				"itemId": "audio-1", "title": "001", "index": 0, "duration": 120,
				"points": []any{map[string]any{"para": 1, "start": 0, "end": 60000}},
			},
			map[string]any{
				"itemId": "audio-2", "title": "002", "index": 1, "duration": 90,
				"points": []any{map[string]any{"para": 2, "start": 0, "end": 90000}},
			},
		},
	}}); err != nil {
		t.Fatal(err)
	}
	value, err := svc.AudioNarration("book-cache", "chapter-cache", "abook-cache")
	if err != nil {
		t.Fatal(err)
	}
	info := value.(map[string]any)
	if info["cached"] != true || info["proxyUrl"] != "/audio/audio-1?tone=0&v="+audioProxyVersion {
		t.Fatalf("顶层缓存/代理字段不符：%#v", info)
	}
	segments := info["segments"].([]any)
	if len(segments) != 2 || len(info["allPoints"].([]any)) != 2 {
		t.Fatalf("缓存未恢复完整多段契约：%#v", info)
	}
	for i, raw := range segments {
		seg := raw.(map[string]any)
		itemID := seg["itemId"].(string)
		want := "/audio/" + itemID + "?tone=0&v=" + audioProxyVersion
		if seg["proxyUrl"] != want || seg["url"] != want {
			t.Fatalf("缓存第 %d 集必须返回代理：%#v", i, seg)
		}
		if seg["title"] == "" || seg["index"] == nil || seg["duration"] == nil || seg["points"] == nil {
			t.Fatalf("缓存第 %d 集字段缺失：%#v", i, seg)
		}
	}
	if provider.calls != 0 {
		t.Fatalf("完整缓存命中不应重建，实际调用 %d 次", provider.calls)
	}
}

func TestAudioNarrationCacheRejectsMissingSegmentFile(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	writeNarrationAudio(t, "audio-1")
	if err := audiodrm.RememberNarration("book-partial", "chapter-partial", "abook-partial", "audio-1", []any{map[string]any{
		"schema": narrationCacheSchema,
		"sync":   "para",
		"segments": []any{
			map[string]any{"itemId": "audio-1", "title": "001", "index": 0, "points": []any{}},
			map[string]any{"itemId": "audio-2", "title": "002", "index": 1, "points": []any{}},
		},
	}}); err != nil {
		t.Fatal(err)
	}
	entry, ok := audiodrm.NarrationMapping("book-partial", "chapter-partial", "abook-partial")
	if !ok {
		t.Fatal("测试映射未写入")
	}
	if info, complete := cachedNarrationInfo(entry); complete {
		t.Fatalf("第二集文件缺失时不能返回完整的离线缓存：%#v", info)
	}
}

func TestAudioNarrationOfflineRestoresLegacySingleEpisodeCache(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	writeNarrationAudio(t, "legacy-audio-offline")
	if err := audiodrm.RememberNarration("book-legacy", "chapter-legacy", "abook-legacy", "legacy-audio-offline", []any{
		map[string]any{"para": json.Number("1"), "start": json.Number("0"), "end": json.Number("1000")},
	}); err != nil {
		t.Fatal(err)
	}
	netstate.MarkOffline()
	defer netstate.MarkOnline()
	provider := &fakeNarrationProvider{err: errors.New("断网时不应请求上游")}
	svc := &Service{narrationAPI: provider}
	value, err := svc.AudioNarration("book-legacy", "chapter-legacy", "abook-legacy")
	if err != nil {
		t.Fatal(err)
	}
	info := value.(map[string]any)
	if info["cached"] != true || info["proxyUrl"] != "/audio/legacy-audio-offline?tone=0&v="+audioProxyVersion {
		t.Fatalf("旧缓存未恢复代理：%#v", info)
	}
	if provider.calls != 0 {
		t.Fatalf("断网旧缓存不应回源，实际调用 %d 次", provider.calls)
	}
}

func TestAudioOfflineUsesCachedFileAndDoesNotWaitForUpstream(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	writeNarrationAudio(t, "cached-tts")
	netstate.MarkOffline()
	defer netstate.MarkOnline()

	svc := &Service{}
	value, err := svc.AudioPlay("cached-tts", "0")
	if err != nil {
		t.Fatal(err)
	}
	if value.(map[string]any)["cached"] != true {
		t.Fatalf("离线缓存字段不符：%#v", value)
	}
	if _, err := svc.AudioPlay("missing-tts", "0"); err == nil {
		t.Fatal("离线且未缓存时应立即报本地无缓存")
	}
	if timeline, err := svc.AudioTimeline("book", "missing-tts", "0"); err != nil || len(timeline.([]any)) != 0 {
		t.Fatalf("离线时间轴应快速返回空：value=%#v err=%v", timeline, err)
	}
	if _, err := svc.AudioTones("book"); err == nil {
		t.Fatal("离线音色列表应失败，让前端转入本地缓存探测")
	}
}

func TestAudioNarrationLegacyCacheFallsBackToRebuild(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	writeNarrationAudio(t, "legacy-audio")
	if err := audiodrm.RememberNarration("book-old", "chapter-old", "abook-old", "legacy-audio", []any{
		map[string]any{"para": 1, "start": 0, "end": 1000},
	}); err != nil {
		t.Fatal(err)
	}
	provider := &fakeNarrationProvider{info: map[string]any{
		"audioItemId": "fresh-audio",
		"url":         "",
		"duration":    60,
		"points":      []any{map[string]any{"para": 4, "start": 0, "end": 60000}},
	}}
	svc := &Service{narrationAPI: provider}
	value, err := svc.AudioNarration("book-old", "chapter-old", "abook-old")
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 {
		t.Fatalf("旧单集缓存必须重建，实际调用 %d 次", provider.calls)
	}
	info := value.(map[string]any)
	if info["audioItemId"] != "fresh-audio" || len(info["segments"].([]any)) != 1 {
		t.Fatalf("重建结果未统一为 segments：%#v", info)
	}
	entry, _ := audiodrm.NarrationMapping("book-old", "chapter-old", "abook-old")
	if len(entry.Points) != 1 || entry.Points[0].(map[string]any)["schema"] != narrationCacheSchema {
		t.Fatalf("重建后应升级缓存快照：%+v", entry)
	}
}

func TestCacheNarrationTextPersistsForOffline(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	cacheProvider := &directTextNarrationProvider{
		script: appapi.Chapter{Paragraphs: []string{"主播口播稿"}, ParaIdx: []int64{1}},
		cues:   []appapi.NarrationCue{{Para: 0, Start: 0, End: 1000}},
	}
	_, _ = cacheProvider.NarrationScript("1234567890", "9876543210")
	_, _ = cacheProvider.NarrationCues("1234567890", "9876543210")
	svc := &Service{narrationAPI: cacheProvider}
	state, err := svc.CacheNarrationText("1234567890", "9876543210")
	if err != nil {
		t.Fatal(err)
	}
	got := state.(map[string]any)
	if got["script"] != true || got["cues"] != true {
		t.Fatalf("字幕与口播稿应落盘：%#v", got)
	}
	script, err := svc.NarrationScript("1234567890", "9876543210")
	if err != nil {
		t.Fatal(err)
	}
	if script.(map[string]any)["cached"] != true {
		t.Fatalf("回读应标记本地缓存：%#v", script)
	}
	offline := &Service{narrationAPI: &fakeTextNarrationProvider{}}
	if _, err := offline.NarrationScript("1234567890", "9876543210"); err != nil {
		t.Fatalf("断网回读口播稿失败：%v", err)
	}
	if _, err := offline.NarrationCues("1234567890", "9876543210"); err != nil {
		t.Fatalf("断网回读字幕失败：%v", err)
	}
}

type directTextNarrationProvider struct {
	fakeNarrationProvider
	script appapi.Chapter
	cues   []appapi.NarrationCue
}

func (f *directTextNarrationProvider) NarrationScript(_, _ string) (appapi.Chapter, error) {
	return f.script, nil
}

func (f *directTextNarrationProvider) NarrationCues(_, _ string) ([]appapi.NarrationCue, error) {
	return f.cues, nil
}

func TestCacheNarrationTextPendingKeepsExistingCache(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	svc := &Service{narrationAPI: &directTextNarrationProvider{
		script: appapi.Chapter{Paragraphs: []string{"已缓存口播稿"}, ParaIdx: []int64{1}},
		cues:   []appapi.NarrationCue{{Para: 0, Start: 0, End: 1000}},
	}}
	if _, err := svc.CacheNarrationText("7699833705317125144", "7702119667120407102"); err != nil {
		t.Fatal(err)
	}
	svc.narrationAPI = &pendingTextNarrationProvider{
		scriptErr: appapi.NarrationScriptPendingError{},
		cuesErr:   errors.New("timepoint 101041"),
	}
	stateValue, err := svc.CacheNarrationText("7699833705317125144", "7702119667120407102")
	if err != nil {
		t.Fatalf("pending 缓存不应让下载失败: %v", err)
	}
	if stateValue.(map[string]any)["pending"] != true {
		t.Fatalf("上游 pending 应反馈给下载任务：%#v", stateValue)
	}
	offlineAPI := &appapi.AppApi{}
	scriptValue, err := offlineAPI.NarrationScript("7699833705317125144", "7702119667120407102")
	if err != nil {
		t.Fatalf("pending 不应覆盖已缓存口播稿: %v", err)
	}
	if len(scriptValue.Paragraphs) == 0 {
		t.Fatalf("pending 后口播稿为空: %+v", scriptValue)
	}
	cuesValue, err := offlineAPI.NarrationCues("7699833705317125144", "7702119667120407102")
	if err != nil || len(cuesValue) == 0 {
		t.Fatalf("pending 不应覆盖已缓存字幕: cues=%+v err=%v", cuesValue, err)
	}
}

func TestPreheatNarrationNextDeduplicatesQueue(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	svc := &Service{narrationCatalogAPI: &fakeNarrationCatalogProvider{episodes: []appapi.NarrationEpisode{
		{ID: "7702119667120407100"},
		{ID: "7702119667120407101"},
		{ID: "7702119667120407102"},
	}}}
	svc.preheating = true
	for range 4 {
		if _, err := svc.PreheatNarrationNext("7699833705317125144", "7702119667120407100"); err != nil {
			t.Fatal(err)
		}
	}
	svc.preheatMu.Lock()
	if len(svc.preheatQueue) != 1 || svc.preheatQueue[0] != "7702119667120407101/0" {
		svc.preheatMu.Unlock()
		t.Fatalf("重复预热应只入队一次：%#v", svc.preheatQueue)
	}
	svc.preheatQueue = nil
	svc.preheatMu.Unlock()
	if _, err := svc.PreheatNarrationNext("7699833705317125144", "7702119667120407100"); err != nil {
		t.Fatal(err)
	}
	svc.preheatMu.Lock()
	defer svc.preheatMu.Unlock()
	if len(svc.preheatQueue) != 0 {
		t.Fatalf("已在处理中的下一集不应重复入队：%#v", svc.preheatQueue)
	}
}

func TestPreheatAudioQueuesByToneAndSkipsCachedOrOffline(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	t.Cleanup(netstate.MarkOnline)
	svc := &Service{}
	svc.preheating = true // 只测入队，不让后台协程真的回源
	queuedOf := func(v any) int {
		m, _ := v.(map[string]any)
		n, _ := m["queued"].(int)
		return n
	}
	first, err := svc.PreheatAudio("audio-next", "97")
	if err != nil || queuedOf(first) != 1 {
		t.Fatalf("首次预热应入队: %#v err=%v", first, err)
	}
	if again, err := svc.PreheatAudio("audio-next", "97"); err != nil || queuedOf(again) != 0 {
		t.Fatalf("重复预热不应重复入队: %#v err=%v", again, err)
	}
	if otherTone, err := svc.PreheatAudio("audio-next", "1"); err != nil || queuedOf(otherTone) != 1 {
		t.Fatalf("不同音色应独立入队: %#v err=%v", otherTone, err)
	}
	svc.preheatMu.Lock()
	queue := append([]string(nil), svc.preheatQueue...)
	svc.preheatMu.Unlock()
	if !reflect.DeepEqual(queue, []string{"audio-next/97", "audio-next/1"}) {
		t.Fatalf("预热队列不符合预期: %#v", queue)
	}
	if !svc.audioPreheatPending("audio-next", "97") {
		t.Fatal("已在预热队列中的章节应被识别")
	}
	svc.audioPrepMu.Lock()
	svc.audioPreps = map[string]*audioPrepCall{"audio-next/97": {}}
	svc.audioPrepMu.Unlock()
	if !svc.audioPreparePending("audio-next", "97") {
		t.Fatal("正在准备的章节应被识别")
	}

	cachedPath := audiodrm.PathOf("audio-cached", "97")
	if err := os.MkdirAll(filepath.Dir(cachedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachedPath, bytes.Repeat([]byte{1}, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if cached, err := svc.PreheatAudio("audio-cached", "97"); err != nil || queuedOf(cached) != 0 {
		t.Fatalf("已缓存的章节不应再入队: %#v err=%v", cached, err)
	}
	netstate.MarkOffline()
	if offline, err := svc.PreheatAudio("audio-offline", "97"); err != nil || queuedOf(offline) != 0 {
		t.Fatalf("离线时不应入队: %#v err=%v", offline, err)
	}
}

func TestRunAudioPreheatUsesPrepareAudioAndIsolatesFailure(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	prepared := make(chan string, 4)
	var mu sync.Mutex
	calls := []string{}
	svc := &Service{
		audioInfoAPI: &fakeAudioInfoProvider{infos: []map[string]any{
			{"url": "https://cdn.example/a", "encryptionKey": "key-a"},
			{"url": "https://cdn.example/b", "encryptionKey": "key-b"},
		}},
		prepareAudio: func(id, _, _, _ string, _ func(string, ...any)) (string, error) {
			mu.Lock()
			calls = append(calls, id)
			mu.Unlock()
			prepared <- id
			return id + ".m4a", nil
		},
	}
	svc.preheating = true
	svc.preheatQueue = []string{"audio-a/0", "audio-b/0"}
	svc.preheatDoing = map[string]bool{"audio-a/0": true, "audio-b/0": true}
	done := make(chan struct{})
	go func() {
		svc.runAudioPreheat()
		close(done)
	}()
	for range 2 {
		select {
		case id := <-prepared:
			if id != "audio-a" && id != "audio-b" {
				t.Fatalf("预热调用了意外的音频项: %s", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("等待预热完成超时")
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("预热队列没有结束")
	}
	svc.preheatMu.Lock()
	defer svc.preheatMu.Unlock()
	if len(svc.preheatQueue) != 0 || len(svc.preheatDoing) != 0 || svc.preheating {
		t.Fatalf("预热结束后状态未清理：queue=%#v doing=%#v preheating=%v", svc.preheatQueue, svc.preheatDoing, svc.preheating)
	}
	if len(calls) != 2 || calls[0] != "audio-a" || calls[1] != "audio-b" {
		t.Fatalf("预热应按顺序调用 PrepareAudio: %#v", calls)
	}
}

type fakeTextNarrationProvider struct{ fakeNarrationProvider }

func (f *fakeTextNarrationProvider) NarrationScript(_, _ string) (appapi.Chapter, error) {
	return appapi.Chapter{Paragraphs: []string{"主播口播稿"}, ParaIdx: []int64{1}}, nil
}

func (f *fakeTextNarrationProvider) NarrationCues(_, _ string) ([]appapi.NarrationCue, error) {
	return []appapi.NarrationCue{{Para: 0, Start: 0, End: 1000}}, nil
}

type fakeAudioInfoProvider struct {
	infos []map[string]any
	calls int
}

func (f *fakeAudioInfoProvider) AudioPlayInfo(_, _ string) (any, error) {
	index := f.calls
	f.calls++
	if index >= len(f.infos) {
		index = len(f.infos) - 1
	}
	return f.infos[index], nil
}

func TestPrepareAudioRefetchesAndRotatesCDN(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	provider := &fakeAudioInfoProvider{infos: []map[string]any{
		{"url": "https://cdn.example/main-0", "backupUrl": "https://cdn.example/backup-0", "encryptionKey": "key-0"},
		{"url": "https://cdn.example/main-1", "backupUrl": "https://cdn.example/backup-1", "encryptionKey": "key-1"},
	}}
	var sources, keys []string
	attempts := 0
	svc := &Service{
		audioInfoAPI: provider,
		prepareAudio: func(_, _, srcURL, key string, _ func(string, ...any)) (string, error) {
			sources = append(sources, srcURL)
			keys = append(keys, key)
			attempts++
			if attempts < 2 {
				return "", errors.New("temporary CDN failure")
			}
			return "prepared.m4a", nil
		},
	}
	path, err := svc.PrepareAudio("audio-1", "0")
	if err != nil {
		t.Fatal(err)
	}
	if path != "prepared.m4a" || provider.calls != 2 || attempts != 2 {
		t.Fatalf("path=%q infoCalls=%d prepareCalls=%d", path, provider.calls, attempts)
	}
	wantSources := []string{
		"https://cdn.example/main-0",
		"https://cdn.example/backup-1",
	}
	if !reflect.DeepEqual(sources, wantSources) {
		t.Fatalf("CDN 轮换顺序 = %#v, want %#v", sources, wantSources)
	}
	if !reflect.DeepEqual(keys, []string{"key-0", "key-1"}) {
		t.Fatalf("每轮应使用最新密钥，得到 %#v", keys)
	}
}

func TestMergeShelfItemsDropsDramaPollution(t *testing.T) {
	novel := map[string]any{"id": "n1", "title": "小说"}
	dramaPollution := map[string]any{"id": "d1", "title": "旧短剧", "drama": true}
	seriesPollution := map[string]any{"id": "d2", "title": "旧短剧2", "seriesId": "d2"}
	video := map[string]any{"id": "d1", "title": "短剧", "drama": true}
	items := []any{
		map[string]any{"book": novel},
		map[string]any{"book": dramaPollution},
		map[string]any{"book": seriesPollution},
	}
	videos := []any{map[string]any{"book": video}}
	out := mergeShelfItems(items, videos)
	if len(out) != 2 {
		t.Fatalf("应只保留小说与视频书架条目：%#v", out)
	}
	if b, _ := itemBook(out[0]); b["id"] != "n1" {
		t.Fatalf("小说条目顺序不符：%#v", out)
	}
	if b, _ := itemBook(out[1]); b["id"] != "d1" || b["title"] != "短剧" {
		t.Fatalf("视频书架条目未正确追加：%#v", out)
	}
}

func TestApplyVideoWatchProgress(t *testing.T) {
	shelf := []any{
		map[string]any{
			"book": map[string]any{
				"id": "d1", "seriesId": "d1", "title": "短剧",
				"vid": "v1", "episodeCount": json.Number("80"),
			},
			"lastReadChapterId":    "",
			"lastReadChapterTitle": "",
			"progress":             0,
			"updatedAt":            "2026-01-01T00:00:00.000Z",
		},
	}
	watch := []any{
		map[string]any{
			"book": map[string]any{
				"id": "d1", "seriesId": "d1", "vid": "v7", "episodeCount": json.Number("80"),
			},
			"lastReadChapterId":    "v7",
			"lastReadChapterTitle": "第7集",
			"progress":             7.0 / 80.0,
			"videoIndex":           json.Number("7"),
			"videoPositionMs":      json.Number("123456"),
			"videoDurationMs":      json.Number("7200000"),
			"videoCumulativeMs":    json.Number("9999999"),
			"updatedAt":            "2026-12-16T10:00:00.000Z",
		},
	}
	applyVideoWatchProgress(shelf, watch)
	item, _ := shelf[0].(map[string]any)
	if item["lastReadChapterId"] != "v7" || item["lastReadChapterTitle"] != "第7集" {
		t.Fatalf("观看进度未覆盖：%#v", item)
	}
	if item["videoPositionMs"] != json.Number("123456") {
		t.Fatalf("视频位置未覆盖：%#v", item)
	}
	if item["updatedAt"] != "2026-12-16T10:00:00.000Z" {
		t.Fatalf("updatedAt 未取较新值：%#v", item)
	}
	book, _ := itemBook(item)
	if book["vid"] != "v7" || book["title"] != "短剧" {
		t.Fatalf("book 合并不符：%#v", book)
	}
}

func TestRememberDramaEpisodePersistsManifest(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	svc := &Service{}
	meta := offline.DramaMeta{
		SeriesID:     "service-series-1",
		Title:        "服务层短剧",
		Cover:        "https://cover/service",
		EpisodeCount: 9,
		Index:        3,
	}
	svc.rememberDramaEpisode("service-video-1", meta)
	path := filepath.Join(fcutil.DataDir(), "drama", "_drama-index.json")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("服务层应把分集映射写入 manifest：%v", err)
	}
	var manifest map[string]offline.DramaMeta
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	got, ok := manifest["service-video-1"]
	if !ok || got != meta {
		t.Fatalf("服务层写入的 manifest 不符：%#v", manifest)
	}
}

func TestDramaPlayEpisodesMapsEveryEpisode(t *testing.T) {
	play := map[string]any{
		"title":        "播放详情短剧",
		"cover":        "",
		"episodeCount": 3,
		"episodes": []any{
			map[string]any{"videoId": "video-1", "index": 1},
			map[string]any{"videoId": "video-2", "index": 2},
			map[string]any{"videoId": "", "index": 3},
			map[string]any{"videoId": "video-4"},
		},
	}
	got := dramaPlayEpisodes("series-1", play, "备用标题", "https://cover/fallback")
	if len(got) != 3 {
		t.Fatalf("应映射 3 个有效分集，实际 %#v", got)
	}
	second, ok := got["video-2"]
	if !ok {
		t.Fatalf("缺少第二集映射：%#v", got)
	}
	if second.SeriesID != "series-1" || second.Title != "播放详情短剧" ||
		second.Cover != "https://cover/fallback" || second.EpisodeCount != 4 || second.Index != 2 {
		t.Fatalf("分集元数据不符：%#v", second)
	}
	fourth, ok := got["video-4"]
	if !ok || fourth.Index != 4 || fourth.EpisodeCount != 4 {
		t.Fatalf("缺失序号应按位置补齐：%#v", got)
	}
}

func TestDramaNextVideoIDUsesIntIndexes(t *testing.T) {
	play := map[string]any{
		"index": 2,
		"episodes": []any{
			map[string]any{"index": 1, "videoId": "ep-1", "needUnlock": false},
			map[string]any{"index": 2, "videoId": "ep-2", "needUnlock": false},
			map[string]any{"index": 3, "videoId": "ep-3", "needUnlock": false},
		},
	}
	if got := dramaNextVideoID(play); got != "ep-3" {
		t.Fatalf("dramaNextVideoID = %q, want ep-3", got)
	}
}
