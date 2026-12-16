package fcutil

import (
	"os"
	"path/filepath"
	"testing"
)

func writeLayoutTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertLayoutFile(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	if want && err != nil {
		t.Fatalf("目标文件不存在 %s: %v", path, err)
	}
	if !want && !os.IsNotExist(err) {
		t.Fatalf("旧文件仍存在 %s: %v", path, err)
	}
}

func TestMigrateLayoutMovesLegacyFilesOnce(t *testing.T) {
	root := t.TempDir()
	SetRoot(root)

	writeLayoutTestFile(t, filepath.Join(OfflineDir(), "book-a.json"),
		`{"bookId":"book-a","chapterIds":["chapter-a"]}`)
	writeLayoutTestFile(t, filepath.Join(OfflineDir(), "catalog", "book-b.json"),
		`{"chapters":[{"id":"chapter-b"}]}`)
	writeLayoutTestFile(t, filepath.Join(OfflineDir(), "covers", "book-a.img"), "cover")
	writeLayoutTestFile(t, filepath.Join(ChapterCacheDir(), "chapter-a.json"), "a")
	writeLayoutTestFile(t, filepath.Join(ChapterCacheDir(), "chapter-b.json"), "b")
	writeLayoutTestFile(t, filepath.Join(ChapterCacheDir(), "unknown.json"), "u")
	writeLayoutTestFile(t, filepath.Join(ChapterCacheDir(), "_items", "old.json"), "old")

	audioRoot := filepath.Join(DataDir(), "audio")
	writeLayoutTestFile(t, filepath.Join(audioRoot, "item-97.v2.ogg"), "audio")
	writeLayoutTestFile(t, filepath.Join(audioRoot, "narration-map-v2.json"), "{}")
	writeLayoutTestFile(t, filepath.Join(audioRoot, "audio.log"), "log")

	dramaRoot := filepath.Join(DataDir(), "drama")
	writeLayoutTestFile(t, filepath.Join(dramaRoot, "_drama-index.json"),
		`{"video-a":{"seriesId":"series-a"},"../evil":{"seriesId":"series-a"}}`)
	writeLayoutTestFile(t, filepath.Join(dramaRoot, "video-a.mp4"), "video")
	writeLayoutTestFile(t, filepath.Join(dramaRoot, "video-x.part.mp4"), "tmp")
	writeLayoutTestFile(t, filepath.Join(dramaRoot, "_items", "video-y.mp4"), "old-video")

	imageRoot := filepath.Join(OfflineDir(), "images")
	writeLayoutTestFile(t, filepath.Join(imageRoot, "abcdef.img"), "image")
	writeLayoutTestFile(t, filepath.Join(imageRoot, "abcdef.meta"), "meta")

	if err := MigrateLayout(); err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "book-a", "chapter-a.json"), true)
	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "book-b", "chapter-b.json"), true)
	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "_items", "unknown", "unknown.json"), true)
	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "_items", "old", "old.json"), true)
	assertLayoutFile(t, filepath.Join(OfflineDir(), "book-a", "index.json"), true)
	assertLayoutFile(t, filepath.Join(OfflineDir(), "book-b", "catalog.json"), true)
	assertLayoutFile(t, filepath.Join(OfflineDir(), "book-a", "cover.img"), true)
	assertLayoutFile(t, filepath.Join(audioRoot, "item", "item-97.v2.ogg"), true)
	assertLayoutFile(t, filepath.Join(dramaRoot, "series-a", "video-a.mp4"), true)
	assertLayoutFile(t, filepath.Join(dramaRoot, "video-x.part.mp4"), true)
	assertLayoutFile(t, filepath.Join(dramaRoot, "_items", "video-x", "video-x.part.mp4"), false)
	assertLayoutFile(t, filepath.Join(dramaRoot, "_items", "video-y", "video-y.mp4"), true)
	assertLayoutFile(t, filepath.Join(imageRoot, "ab", "abcdef.img"), true)
	assertLayoutFile(t, filepath.Join(imageRoot, "ab", "abcdef.meta"), true)
	assertLayoutFile(t, filepath.Join(audioRoot, "narration-map-v2.json"), true)
	assertLayoutFile(t, filepath.Join(audioRoot, "audio.log"), true)
	assertLayoutFile(t, filepath.Join(dramaRoot, "_drama-index.json"), true)

	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "chapter-a.json"), false)
	assertLayoutFile(t, filepath.Join(OfflineDir(), "book-a.json"), false)
	assertLayoutFile(t, filepath.Join(OfflineDir(), "catalog", "book-b.json"), false)
	assertLayoutFile(t, filepath.Join(audioRoot, "item-97.v2.ogg"), false)
	assertLayoutFile(t, filepath.Join(dramaRoot, "video-a.mp4"), false)
	assertLayoutFile(t, filepath.Join(imageRoot, "abcdef.img"), false)

	if err := MigrateLayout(); err != nil {
		t.Fatalf("重复迁移应幂等: %v", err)
	}
	assertLayoutFile(t, filepath.Join(ChapterCacheDir(), "book-a", "chapter-a.json"), true)
	assertLayoutFile(t, filepath.Join(audioRoot, "item", "item-97.v2.ogg"), true)
}

func TestMigrateLayoutConflictAndInvalidID(t *testing.T) {
	root := t.TempDir()
	SetRoot(root)
	if validLayoutID("../escape") || validLayoutID("a/b") || validLayoutID(`a\b`) {
		t.Fatal("非法路径 ID 通过校验")
	}

	audioRoot := filepath.Join(DataDir(), "audio")
	source := filepath.Join(audioRoot, "item-97.m4a")
	destination := filepath.Join(audioRoot, "item", "item-97.m4a")
	writeLayoutTestFile(t, source, "source-longer")
	writeLayoutTestFile(t, destination, "different")

	if err := MigrateLayout(); err == nil {
		t.Fatal("不同内容的目标冲突应返回错误")
	}
	assertLayoutFile(t, source, true)
	assertLayoutFile(t, destination, true)
	raw, err := os.ReadFile(destination)
	if err != nil || string(raw) != "different" {
		t.Fatalf("冲突目标被覆盖: %q %v", raw, err)
	}
}

func TestMigrateLayoutSameSizeDuplicateRemovesSource(t *testing.T) {
	root := t.TempDir()
	SetRoot(root)
	audioRoot := filepath.Join(DataDir(), "audio")
	source := filepath.Join(audioRoot, "item-97.m4a")
	destination := filepath.Join(audioRoot, "item", "item-97.m4a")
	writeLayoutTestFile(t, source, "same")
	writeLayoutTestFile(t, destination, "same")

	if err := MigrateLayout(); err != nil {
		t.Fatal(err)
	}
	assertLayoutFile(t, source, false)
	assertLayoutFile(t, destination, true)
}
