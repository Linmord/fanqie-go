package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

type cachedChapterKind struct {
	Images int
	Text   int
	Runes  int
}

// cachedChapterKinds 按真实落盘内容统计一本离线书的章节形态。
// 只扫归档目录与旧版平铺目录；路径索引没建立好的书也能得到正确结果。
func cachedChapterKinds(bookID string, chapterIDs []string) map[string]cachedChapterKind {
	out := make(map[string]cachedChapterKind, len(chapterIDs))
	for _, id := range chapterIDs {
		if id == "" {
			continue
		}
		paths := []string{
			filepath.Join(fcutil.ChapterCacheDir(), bookID, id+".json"),
			filepath.Join(fcutil.ChapterCacheDir(), "_items", id, id+".json"),
			filepath.Join(fcutil.ChapterCacheDir(), id+".json"),
		}
		for _, path := range paths {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var data struct {
				Content string              `json:"content"`
				Images  []appapi.ComicImage `json:"images"`
			}
			if json.Unmarshal(raw, &data) != nil {
				continue
			}
			text := 0
			if strings.TrimSpace(data.Content) != "" {
				text = 1
			}
			out[id] = cachedChapterKind{Images: len(data.Images), Text: text, Runes: utf8.RuneCountInString(data.Content)}
			break
		}
	}
	return out
}

// textHeavyChapterRatio 返回「以文字为主」的缓存章节占比。
// 要求同时有 ≥3 章正文、平均正文达到小说章节体量、且每章平均图片数很低，
// 用来严格纠正陈旧或误判的漫画标记，同时不把每章多图的真漫画（含图文漫画）错杀。
func textHeavyChapterRatio(kinds map[string]cachedChapterKind) (textChapters, imageChapters, total int, avgRunes, avgImages float64) {
	for _, kind := range kinds {
		total++
		avgRunes += float64(kind.Runes)
		avgImages += float64(kind.Images)
		if kind.Text > 0 {
			textChapters++
		}
		if kind.Images > 0 {
			imageChapters++
		}
	}
	if total > 0 {
		avgRunes /= float64(total)
		avgImages /= float64(total)
	}
	return
}

// reclassifyComic 用真实落盘内容严格重判旧离线记录。
// 文字为主且图很少的记录（≥3 章、正文达到小说体量）覆盖陈旧 / 误判的 metaComic；
// 章均多图的记录才认定真漫画，避免少量插图的小说被误分到漫画。
func reclassifyComic(bookID string, chapterIDs []string) bool {
	return reclassifyComicKnown(bookID, chapterIDs) == comicTrue
}

// reclassifyComicKnown 返回明确的小说/漫画判定，证据不足时返回 comicUnknown。
// 证据不足时绝不能当成小说：旧记录和详情快照里的漫画标记要原样保留。
func reclassifyComicKnown(bookID string, chapterIDs []string) int {
	if len(chapterIDs) == 0 {
		return comicUnknown
	}
	kinds := cachedChapterKinds(bookID, chapterIDs)
	textChapters, imageChapters, total, avgRunes, avgImages := textHeavyChapterRatio(kinds)
	if total == 0 {
		return comicUnknown
	}
	// 真实内容证据充分且明确文字为主：不认 metaComic 的漫画标记，强制纠正为小说。
	if textChapters >= 3 && avgRunes >= 500 && avgImages <= 2 {
		return comicFalse
	}
	// 多数章节都有正文，但每章平均图片达到漫画量级，仍是图文漫画。
	if imageChapters >= 3 && avgImages >= 10 {
		return comicTrue
	}
	longTextChapters := 0
	for _, kind := range kinds {
		if kind.Runes >= 120 {
			longTextChapters++
		}
	}
	if longTextChapters*2 > total {
		return comicFalse
	}
	imageHeavy := 0
	for _, kind := range kinds {
		if kind.Images > 0 && kind.Runes < 120 {
			imageHeavy++
		}
	}
	if imageHeavy*2 <= total {
		return comicUnknown
	}
	// 一章一张插图是图文小说的常见形态；真漫画的每章图片数远高于此。
	if imageChapters*2 >= len(kinds) && avgImages >= 3 && avgImages*2 >= float64(imageChapters) {
		return comicTrue
	}
	return comicUnknown
}

func metaComic(book map[string]any) bool {
	if book == nil {
		return false
	}
	if appapi.IsComicInfo(book) || appapi.IsPictureBookInfo(book) {
		return true
	}
	return false
}
