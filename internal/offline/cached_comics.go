package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
)

type cachedComicEntry struct {
	item       Item
	chapterIDs []string
}

type cachedComicChapter struct {
	Content string              `json:"content"`
	ParaIdx []int64             `json:"paraIdx"`
	Images  []appapi.ComicImage `json:"images,omitempty"`
}

// cachedComicEntries 找出「没有显式离线任务、但阅读时已经把漫画章节与图片落到本地」的书。
// 离线页按缓存展示这些书，避免读过/缓存过的漫画在「漫画」分类里消失。
func cachedComicEntries() []cachedComicEntry {
	root := fcutil.ChapterCacheDir()
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]cachedComicEntry, 0, 8)
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		bookID := dir.Name()
		if !validCachedComicBookID(bookID) {
			continue
		}
		bookDir := filepath.Join(root, bookID)
		files, err := os.ReadDir(bookDir)
		if err != nil || len(files) == 0 {
			continue
		}
		catalogMu.Lock()
		snap := readSnapshot(bookID)
		catalogMu.Unlock()
		if len(snap.Book) == 0 || !snapshotIsComic(snap.Book) {
			continue
		}
		title := fcutil.StrOf(snap.Book["title"])
		if title == "" {
			title = bookID
		}
		seenImages := map[string]struct{}{}
		imageTotal := 0
		imageDone := 0
		chapterIDs := make([]string, 0, len(files))
		latest := snap.At
		for _, file := range files {
			if file.IsDir() || !strings.EqualFold(filepath.Ext(file.Name()), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(bookDir, file.Name()))
			if err != nil {
				continue
			}
			var chapter cachedComicChapter
			if err := json.Unmarshal(raw, &chapter); err != nil || len(chapter.Images) == 0 {
				continue
			}
			chapterID := strings.TrimSuffix(file.Name(), filepath.Ext(file.Name()))
			if chapterID == "" {
				continue
			}
			chapterIDs = append(chapterIDs, chapterID)
			if info, err := file.Info(); err == nil {
				if ts := info.ModTime().UnixMilli(); ts > latest {
					latest = ts
				}
			}
			for _, img := range chapter.Images {
				highID := chapters.ImageCacheID(img, "high")
				lowID := chapters.ImageCacheID(img, "low")
				key := highID
				if key == "" {
					key = lowID
				}
				if key == "" {
					continue
				}
				if _, dup := seenImages[key]; dup {
					continue
				}
				seenImages[key] = struct{}{}
				imageTotal++
				if chapters.ImageLocal(highID) || (lowID != "" && lowID != highID && chapters.ImageLocal(lowID)) {
					imageDone++
				}
			}
		}
		if len(chapterIDs) == 0 {
			continue
		}
		total := len(snap.Chapters)
		if total < len(chapterIDs) {
			total = len(chapterIDs)
		}
		cover := CoverURL(bookID)
		if cover == "" {
			cover = fcutil.StrOf(snap.Book["cover"])
		}
		layout := fcutil.StrOf(snap.Book["comicLayout"])
		if layout == "" {
			layout = fcutil.StrOf(snap.Book["comic_layout"])
		}
		item := Item{
			BookID:      bookID,
			Title:       title,
			Total:       total,
			Done:        len(chapterIDs),
			State:       StateDone,
			StartedAt:   latest,
			UpdatedAt:   latest,
			Comic:       true,
			ComicLayout: layout,
			Images:      imageTotal,
			ImagesDone:  imageDone,
			Chapters:    total,
			Cached:      len(chapterIDs),
			Author:      fcutil.StrOf(snap.Book["author"]),
			Category:    fcutil.StrOf(snap.Book["category"]),
			Cover:       cover,
			CachedOnly:  true,
		}
		out = append(out, cachedComicEntry{item: item, chapterIDs: chapterIDs})
	}
	return out
}

func snapshotIsComic(book map[string]any) bool {
	if metaComic(book) {
		return true
	}
	switch v := book["comic"].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
	default:
		return false
	}
}

func validCachedComicBookID(bookID string) bool {
	if bookID == "" || bookID == "." || bookID == ".." || bookID == "_items" {
		return false
	}
	return filepath.Base(bookID) == bookID && !strings.ContainsAny(bookID, `/\`)
}

func cachedComicChapterIDs(bookID string) []string {
	if !validCachedComicBookID(bookID) {
		return nil
	}
	files, err := os.ReadDir(filepath.Join(fcutil.ChapterCacheDir(), bookID))
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(files))
	for _, file := range files {
		if file.IsDir() || !strings.EqualFold(filepath.Ext(file.Name()), ".json") {
			continue
		}
		if id := strings.TrimSuffix(file.Name(), filepath.Ext(file.Name())); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
