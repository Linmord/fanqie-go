package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
)

func writeCachedComicBook(t *testing.T, bookID, title string, totalChapters int, chapterImages map[string][]appapi.ComicImage) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(catalogPath(bookID)), 0o755); err != nil {
		t.Fatal(err)
	}
	chaptersList := make([]any, 0, totalChapters)
	for i := 0; i < totalChapters; i++ {
		chaptersList = append(chaptersList, map[string]any{"id": bookID + "-ch-" + itoa(i+1)})
	}
	snap := catalogSnapshot{
		Book: map[string]any{
			"id":          bookID,
			"title":       title,
			"comic":       true,
			"comicLayout": "vertical",
			"author":      "测试作者",
		},
		Chapters: chaptersList,
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalogPath(bookID), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(fcutil.ChapterCacheDir(), bookID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for chapterID, images := range chapterImages {
		body, err := json.Marshal(cachedComicChapter{Content: "", ParaIdx: []int64{}, Images: images})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, chapterID+".json"), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeLocalComicImage(t *testing.T, img appapi.ComicImage, quality string) {
	t.Helper()
	id := chapters.ImageCacheID(img, quality)
	if err := chapters.SaveImage(id, []byte("\x89PNG\r\n\x1a\nfake-image")); err != nil {
		t.Fatalf("写入本地图片失败: %v", err)
	}
}

func TestListIncludesCachedComicWithoutOfflineTask(t *testing.T) {
	resetOffline(t)
	bookID := "comic-cached"
	imgA := appapi.ComicImage{MD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", URL: "https://img/a"}
	imgB := appapi.ComicImage{MD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", URL: "https://img/b", LowURL: "https://img/b-low"}
	imgC := appapi.ComicImage{MD5: "cccccccccccccccccccccccccccccccc", URL: "https://img/c"}
	writeCachedComicBook(t, bookID, "缓存漫画", 10, map[string][]appapi.ComicImage{
		bookID + "-ch-1": {imgA, imgB},
		bookID + "-ch-2": {imgA, imgC},
	})
	writeLocalComicImage(t, imgA, "high")
	writeLocalComicImage(t, imgB, "low")

	items := List()
	if len(items) != 1 {
		t.Fatalf("应列出 1 本缓存漫画，实际 %d: %#v", len(items), items)
	}
	it := items[0]
	if it.BookID != bookID || it.Title != "缓存漫画" || !it.Comic || !it.CachedOnly {
		t.Fatalf("缓存漫画的元数据不对: %#v", it)
	}
	if it.Cached != 2 || it.Chapters != 10 || it.Total != 10 {
		t.Fatalf("章节进度不对: cached=%d chapters=%d total=%d", it.Cached, it.Chapters, it.Total)
	}
	if it.Images != 3 || it.ImagesDone != 2 {
		t.Fatalf("图片进度应按去重后的 3 张/本地 2 张统计，实际 %d/%d", it.ImagesDone, it.Images)
	}
	if it.ComicLayout != "vertical" || it.State != StateDone {
		t.Fatalf("排版或状态不对: %#v", it)
	}
	if _, protected := ProtectedIDs()[bookID+"-ch-1"]; !protected {
		t.Fatal("缓存漫画的章节应纳入离线保护，避免被章节缓存清理淘汰")
	}
}

func TestListPrefersExplicitTaskOverCachedComic(t *testing.T) {
	resetOffline(t)
	bookID := "comic-both"
	img := appapi.ComicImage{MD5: "dddddddddddddddddddddddddddddddd", URL: "https://img/d"}
	writeCachedComicBook(t, bookID, "缓存漫画", 5, map[string][]appapi.ComicImage{
		bookID + "-ch-1": {img},
	})
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{
		Item: Item{
			BookID: bookID, Title: "显式离线任务", Total: 5, Chapters: 5, Cached: 1,
			State: StateDone, Comic: true, ComicLayout: "vertical",
		},
		ChapterIDs: []string{bookID + "-ch-1"},
	}
	mu.Lock()
	ensureLoaded()
	tasks[bookID] = tk
	mu.Unlock()

	items := List()
	if len(items) != 1 {
		t.Fatalf("显式任务和缓存不应重复，实际 %d 条", len(items))
	}
	if items[0].CachedOnly || items[0].Title != "显式离线任务" {
		t.Fatalf("应优先返回显式离线任务: %#v", items[0])
	}
}

func TestRemoveCachedComicWithoutTaskCleansLocalFiles(t *testing.T) {
	resetOffline(t)
	bookID := "comic-remove"
	img := appapi.ComicImage{MD5: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", URL: "https://img/e"}
	writeCachedComicBook(t, bookID, "要删的缓存漫画", 3, map[string][]appapi.ComicImage{
		bookID + "-ch-1": {img},
	})
	writeLocalComicImage(t, img, "high")
	if len(List()) != 1 {
		t.Fatal("删除前应列出缓存漫画")
	}
	if err := Remove(bookID); err != nil {
		t.Fatalf("删除缓存漫画失败: %v", err)
	}
	if items := List(); len(items) != 0 {
		t.Fatalf("删除后缓存漫画应消失，实际 %#v", items)
	}
	if _, err := os.Stat(filepath.Join(fcutil.ChapterCacheDir(), bookID, bookID+"-ch-1.json")); !os.IsNotExist(err) {
		t.Fatalf("删除后章节缓存文件应被清掉: %v", err)
	}
	if chapters.ImageLocal(chapters.ImageCacheID(img, "high")) {
		t.Fatal("删除后本地漫画图片应被清掉")
	}
}
