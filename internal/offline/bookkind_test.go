package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

func writeOfflineChapter(t *testing.T, bookID, id, content string, images int) {
	t.Helper()
	dir := filepath.Join(fcutil.ChapterCacheDir(), bookID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := struct {
		Content string              `json:"content"`
		ParaIdx []int64             `json:"paraIdx"`
		Images  []appapi.ComicImage `json:"images,omitempty"`
	}{Content: content, ParaIdx: []int64{0}}
	for i := 0; i < images; i++ {
		data.Images = append(data.Images, appapi.ComicImage{MD5: id + "-" + string(rune('a'+i))})
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReclassifyComicFromCachedContent(t *testing.T) {
	fcutil.InitRoot(t.TempDir())

	novelIDs := []string{"n1", "n2", "n3"}
	for _, id := range novelIDs {
		writeOfflineChapter(t, "novel", id, strings.Repeat("正文", 500), 1)
	}
	if reclassifyComic("novel", novelIDs) {
		t.Fatal("每章只有一张插图的小说不能被判成漫画")
	}

	comicIDs := []string{"c1", "c2", "c3"}
	for _, id := range comicIDs {
		writeOfflineChapter(t, "comic", id, "", 20)
	}
	if !reclassifyComic("comic", comicIDs) {
		t.Fatal("多数章节无正文且多图的离线书应判为漫画")
	}
}

func writeMetaComic(t *testing.T, bookID string) {
	t.Helper()
	snap := catalogSnapshot{Book: map[string]any{
		"id":              bookID,
		"comic_book_type": "2",
		"genre":           "6",
		"comic":           true,
		"comicLayout":     "vertical",
	}}
	writeSnapshot(bookID, snap)
}

func TestReclassifyComicStrictContentOverridesMisjudgedMeta(t *testing.T) {
	resetOffline(t)

	// 3 章、文字为主、每章仅 1 张插图，但旧快照 metaComic 误判为漫画。
	writeMetaComic(t, "stale-meta")
	novelIDs := []string{"m1", "m2", "m3"}
	for _, id := range novelIDs {
		writeOfflineChapter(t, "stale-meta", id, strings.Repeat("正文", 500), 1)
	}
	if known := reclassifyComicKnown("stale-meta", novelIDs); known != comicFalse {
		t.Fatalf("文字为主的真实内容应覆盖陈旧/误判 metaComic，得到 %d", known)
	}

	// 图文漫画：有文字但每章平均图片达到漫画量级，不能因有正文被误杀。
	writeMetaComic(t, "picture-comic")
	pictureIDs := []string{"p1", "p2", "p3"}
	for _, id := range pictureIDs {
		writeOfflineChapter(t, "picture-comic", id, strings.Repeat("旁白", 50), 12)
	}
	if known := reclassifyComicKnown("picture-comic", pictureIDs); known != comicTrue {
		t.Fatalf("每章多图的图文漫画应保持漫画，得到 %d", known)
	}

	// 只有简短旁白、但每章有多张图的条漫/页漫，不能因「有文字」被误判为小说。
	captionComicIDs := []string{"q1", "q2", "q3"}
	for _, id := range captionComicIDs {
		writeOfflineChapter(t, "caption-comic", id, strings.Repeat("对白", 10), 4)
	}
	if known := reclassifyComicKnown("caption-comic", captionComicIDs); known != comicTrue {
		t.Fatalf("简短对白加多图的漫画应保持漫画，得到 %d", known)
	}

	// 证据不足（章节全没落盘）时保留 unknown，让上层沿用旧记录，不乱纠正。
	writeMetaComic(t, "empty-cache")
	if known := reclassifyComicKnown("empty-cache", []string{"x1", "x2"}); known != comicUnknown {
		t.Fatalf("没有真实缓存证据时应返回 unknown，得到 %d", known)
	}
}
