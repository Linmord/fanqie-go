package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/audiodrm"
	"fanqie-go/internal/service"
)

func TestParseAudioCacheTone(t *testing.T) {
	tests := []struct {
		name       string
		tone       string
		narrator   bool
		abookID    string
		cacheTone  string
		shouldFail bool
	}{
		{name: "AI", tone: "97", cacheTone: "97"},
		{name: "主播", tone: "abook:9001", narrator: true, abookID: "9001", cacheTone: "0"},
		{name: "空音色", tone: "", shouldFail: true},
		{name: "主播路径穿越", tone: "abook:../9001", shouldFail: true},
		{name: "未知前缀", tone: "tts:97", shouldFail: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			narrator, abookID, cacheTone, err := parseAudioCacheTone(tc.tone)
			if tc.shouldFail {
				if err == nil {
					t.Fatalf("parseAudioCacheTone(%q) 应失败", tc.tone)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if narrator != tc.narrator || abookID != tc.abookID || cacheTone != tc.cacheTone {
				t.Fatalf("got narrator=%v abook=%q tone=%q", narrator, abookID, cacheTone)
			}
		})
	}
}

func TestReadAudioCacheQueryAllowsNarratorTone(t *testing.T) {
	q, err := readAudioCacheQuery(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"chapter-1", "chapter-2"},
		"toneId":     "abook:9001",
		"keepItemId": "chapter-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if q.ToneID != "abook:9001" || len(q.ChapterIDs) != 2 || q.KeepItemID != "chapter-2" {
		t.Fatalf("主播缓存参数解析不对：%+v", q)
	}
}

func TestAudioCacheStatsKeepsChapterIDsForTTSTone(t *testing.T) {
	isolateSettingsDirs(t)
	// 成品按 <章节>/<章节>-<音色>.v2.ogg 落盘，测试要连这一层一起建
	if err := os.MkdirAll(filepath.Dir(audiodrm.PathOf("chapter-1", "97")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		audiodrm.PathOf("chapter-1", "97"),
		bytes.Repeat([]byte{1}, 1<<20),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	value, err := audioCacheStats(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"chapter-1", "chapter-2"},
		"toneId":     "97",
	})
	if err != nil {
		t.Fatal(err)
	}
	stats := value.(map[string]any)
	if stats["cached"] != 1 || stats["total"] != 2 {
		t.Fatalf("TTS 缓存统计不对：%#v", stats)
	}
	items := stats["items"].([]map[string]any)
	if items[0]["chapterId"] != "chapter-1" || items[0]["exists"] != true || items[1]["exists"] != false {
		t.Fatalf("TTS 统计项不对：%#v", items)
	}
}

func TestAudioCacheNarratorUsesPersistentMapping(t *testing.T) {
	isolateSettingsDirs(t)
	if err := os.MkdirAll(filepath.Dir(audiodrm.PathOf("audio-1", "0")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		audiodrm.PathOf("audio-1", "0"),
		bytes.Repeat([]byte{1}, 1<<20),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := audiodrm.RememberNarration("book-1", "chapter-1", "9001", "audio-1", nil); err != nil {
		t.Fatal(err)
	}

	value, err := audioCacheStats(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"chapter-1"},
		"toneId":     "abook:9001",
	})
	if err != nil {
		t.Fatal(err)
	}
	stats := value.(map[string]any)
	items := stats["items"].([]map[string]any)
	if stats["cached"] != 1 || items[0]["chapterId"] != "chapter-1" || items[0]["exists"] != true {
		t.Fatalf("主播缓存统计没有映射回正文章：%#v", stats)
	}

	cleared, err := audioCacheClear(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"chapter-1"},
		"toneId":     "abook:9001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.(map[string]any)["removed"] != 1 {
		t.Fatalf("主播音频未清理：%#v", cleared)
	}
}

func TestAudioCacheStatsDirectEpisodeIDsBypassChapterMapping(t *testing.T) {
	isolateSettingsDirs(t)
	if err := os.MkdirAll(filepath.Dir(audiodrm.PathOf("episode-1", "0")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		audiodrm.PathOf("episode-1", "0"), bytes.Repeat([]byte{1}, 1<<20), 0o644,
	); err != nil {
		t.Fatal(err)
	}

	value, err := audioCacheStats(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"episode-1", "episode-2"},
		"toneId":     "abook:9001",
		"scope":      "episodes",
	})
	if err != nil {
		t.Fatal(err)
	}
	stats := value.(map[string]any)
	if stats["cached"] != 1 || stats["total"] != 2 {
		t.Fatalf("分集直查统计不对：%#v", stats)
	}
	items := stats["items"].([]map[string]any)
	if items[0]["chapterId"] != "episode-1" || items[0]["exists"] != true ||
		items[1]["chapterId"] != "episode-2" || items[1]["exists"] != false {
		t.Fatalf("分集直查结果不对：%#v", items)
	}
}

// TestAudioCacheStatsEpisodesExceedChapterMappings 锁住离线书架依赖的口径：
// 主播分集是按有声目录全集直查的，已落盘集数可以远大于正文章→有声章的映射条数
// （一章常跨多集，映射表只留主集）。若这里退化成按映射统计，卡片就会把
// 「已缓存 100 集」少报成映射里的 8 集。
func TestAudioCacheStatsEpisodesExceedChapterMappings(t *testing.T) {
	isolateSettingsDirs(t)

	// 只有 1 章落过映射，但磁盘上有 3 集成品
	if err := audiodrm.RememberNarration("book-1", "chapter-1", "9001", "episode-1", nil); err != nil {
		t.Fatal(err)
	}
	for _, episodeID := range []string{"episode-1", "episode-2", "episode-3"} {
		if err := os.MkdirAll(filepath.Dir(audiodrm.PathOf(episodeID, "0")), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(
			audiodrm.PathOf(episodeID, "0"), bytes.Repeat([]byte{1}, 1<<20), 0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	value, err := audioCacheStats(service.New(), map[string]any{
		"bookId":     "book-1",
		"chapterIds": []any{"episode-1", "episode-2", "episode-3", "episode-4"},
		"toneId":     "abook:9001",
		"scope":      "episodes",
	})
	if err != nil {
		t.Fatal(err)
	}
	stats := value.(map[string]any)
	if stats["cached"] != 3 || stats["total"] != 4 {
		t.Fatalf("已缓存集数应按真实文件统计：%#v", stats)
	}
}
