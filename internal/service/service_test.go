package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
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
