package offline

// 断网时详情页要靠本地快照撑住。
//
// 详情与目录原本只有在线一条路（App 签名通道），一断网 svc.BookDetail /
// svc.Chapters 全报错，详情页就变成「书籍不存在」——明明整本书都已经下到本地了，
// 用户看到的却是这本书不存在。这里在每次在线成功时留一份快照，失败时退回来读。
//
// 封面同理：离线时 <img> 还指着一个远程地址，只会得到一张白框，所以下载离线时
// 顺手把封面也落盘，断网时改指 /offline-cover/<bookId>。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

// catalogSnapshot 一份详情 + 目录快照。两者各自成功时合并写，
// 谁先到都不会把另一个覆盖掉（详情页先取详情再取目录，目录抽屉只取目录）。
type catalogSnapshot struct {
	Book     map[string]any `json:"book,omitempty"`
	Chapters []any          `json:"chapters,omitempty"`
	At       int64          `json:"at"`
}

var catalogMu sync.Mutex

func catalogDir() string {
	return filepath.Join(fcutil.OfflineDir(), "catalog")
}

func catalogPath(bookID string) string {
	return filepath.Join(fcutil.OfflineDir(), bookID, "catalog.json")
}

func legacyCatalogPath(bookID string) string {
	return filepath.Join(catalogDir(), bookID+".json")
}

func coverDir() string {
	return filepath.Join(fcutil.OfflineDir(), "covers")
}

// CoverFile 封面落盘路径。bookId 就是书名目录，一张书一张。
func CoverFile(bookID string) string {
	newPath := filepath.Join(fcutil.OfflineDir(), bookID, "cover.img")
	oldPath := filepath.Join(coverDir(), bookID+".img")
	if _, err := os.Stat(newPath); err == nil {
		return newPath
	}
	if _, err := os.Stat(oldPath); err == nil {
		return oldPath
	}
	return newPath
}

func legacyCoverPath(bookID string) string {
	return filepath.Join(coverDir(), bookID+".img")
}

// CoverLocal 封面是不是已经在本机
func CoverLocal(bookID string) bool {
	if bookID == "" {
		return false
	}
	st, err := os.Stat(CoverFile(bookID))
	return err == nil && st.Size() > 0
}

// CoverURL 断网时给前端用的本地封面地址；没下过就返回空串。
func CoverURL(bookID string) string {
	if !CoverLocal(bookID) {
		return ""
	}
	return "/offline-cover/" + bookID
}

// SaveCover 把封面下载到本地。失败不影响下载主流程，只是离线时少张图。
func SaveCover(bookID, url string) error {
	if bookID == "" || url == "" {
		return nil
	}
	if CoverLocal(bookID) {
		return nil
	}
	res, err := fcutil.Get(url).Timeout(20).Send()
	if err != nil {
		return err
	}
	if res.Status != 200 || len(res.Body) == 0 {
		return errCoverEmpty
	}
	if err := os.MkdirAll(filepath.Dir(CoverFile(bookID)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(CoverFile(bookID), res.Body, 0o644)
}

type coverErrError struct{}

func (coverErrError) Error() string { return "封面下载为空" }

var errCoverEmpty = coverErrError{}

func readSnapshot(bookID string) catalogSnapshot {
	var snap catalogSnapshot
	if bookID == "" {
		return snap
	}
	text, err := os.ReadFile(catalogPath(bookID))
	if err != nil {
		text, err = os.ReadFile(legacyCatalogPath(bookID))
	}
	if err != nil {
		return snap
	}
	if err := json.Unmarshal(text, &snap); err != nil {
		return catalogSnapshot{}
	}
	return snap
}

func writeSnapshot(bookID string, snap catalogSnapshot) {
	if bookID == "" {
		return
	}
	snap.At = time.Now().UnixMilli()
	text, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(catalogPath(bookID)), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(catalogPath(bookID), text, 0o644)
}

// CatalogFile 是一份目录快照及其书名 ID。
type CatalogFile struct {
	BookID string
	Path   string
}

// CatalogFiles 同时枚举旧 catalog/<book>.json 和新 <book>/catalog.json。
func CatalogFiles() []CatalogFile {
	out := []CatalogFile{}
	seen := map[string]bool{}
	add := func(bookID, path string) {
		if bookID == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, CatalogFile{BookID: bookID, Path: path})
	}
	if entries, err := os.ReadDir(catalogDir()); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				add(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())), filepath.Join(catalogDir(), entry.Name()))
			}
		}
	}
	if entries, err := os.ReadDir(fcutil.OfflineDir()); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				add(entry.Name(), filepath.Join(fcutil.OfflineDir(), entry.Name(), "catalog.json"))
			}
		}
	}
	return out
}

// SaveCatalogBook 记下一次成功的详情（在线时调用）
func SaveCatalogBook(bookID string, book map[string]any) {
	if bookID == "" || len(book) == 0 {
		return
	}
	catalogMu.Lock()
	snap := readSnapshot(bookID)
	snap.Book = book
	writeSnapshot(bookID, snap)
	catalogMu.Unlock()

	// 顺手把封面也存一份。已经下完离线的老书不会重新走 Start，
	// 只有这里能把它们的封面补上，否则断网时书架和详情页还是一排白框。
	// 下载走 goroutine，不能挡住详情接口（详情本身有 6 秒全局限速）。
	if cover := fcutil.StrOf(book["cover"]); cover != "" && !strings.HasPrefix(cover, "/") && !CoverLocal(bookID) {
		go func() { _ = SaveCover(bookID, cover) }()
	}
}

// SaveCatalogChapters 记下一次成功的目录（在线时调用）
func SaveCatalogChapters(bookID string, chapters []any) {
	if bookID == "" || len(chapters) == 0 {
		return
	}
	catalogMu.Lock()
	defer catalogMu.Unlock()
	snap := readSnapshot(bookID)
	snap.Chapters = chapters
	writeSnapshot(bookID, snap)
}

// CatalogBook 取本地快照里的详情。封面已落盘时改成 /offline-cover 地址，
// 否则断网时详情页还是白框。
func CatalogBook(bookID string) (map[string]any, bool) {
	catalogMu.Lock()
	snap := readSnapshot(bookID)
	catalogMu.Unlock()
	if len(snap.Book) == 0 {
		return nil, false
	}
	out := make(map[string]any, len(snap.Book)+1)
	for k, v := range snap.Book {
		out[k] = v
	}
	if u := CoverURL(bookID); u != "" {
		out["cover"] = u
	}
	// 老快照可能没记漫画标记：用离线记录兜底，断网时角标和排版才不丢
	mu.Lock()
	task, hasTask := tasks[bookID]
	mu.Unlock()
	if rec, ok := Status(bookID); ok {
		chapterIDs := []string(nil)
		if hasTask {
			task.mu.Lock()
			chapterIDs = append([]string(nil), task.rec.ChapterIDs...)
			task.mu.Unlock()
		}
		comic := rec.Comic || metaComic(snap.Book)
		if known := reclassifyComicKnown(bookID, chapterIDs); known == comicFalse || known == comicTrue {
			comic = known == comicTrue
		}
		if comic {
			out["comic"] = true
			if rec.ComicLayout != "" {
				out["comicLayout"] = rec.ComicLayout
			}
		} else {
			delete(out, "comic")
			delete(out, "comicLayout")
		}
	}
	return out, true
}

// CatalogDramaSeries 判断一份目录快照是否属于短剧，并返回 seriesID。
func CatalogDramaSeries(bookID string) (string, bool) {
	snap := readSnapshot(bookID)
	return catalogDramaSeries(snap.Book, snap.Chapters, bookID)
}

// CatalogChapters 取本地快照里的目录
func CatalogChapters(bookID string) []any {
	catalogMu.Lock()
	snap := readSnapshot(bookID)
	catalogMu.Unlock()
	return snap.Chapters
}

// SyntheticChapters 连快照都没有（改版前下的书）时，用离线记录里的章节顺序
// 拼一份目录：id 是对的，标题只能给「第N话 / 第N章」，但至少能点进去读。
func SyntheticChapters(bookID string) []any {
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	mu.Unlock()
	if !ok {
		return nil
	}
	t.mu.Lock()
	ids := append([]string(nil), t.rec.ChapterIDs...)
	comic := t.rec.Comic
	title := t.rec.Title
	t.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	unit := "章"
	if comic {
		unit = "话"
	}
	out := make([]any, 0, len(ids))
	for i, id := range ids {
		out = append(out, map[string]any{
			"id":         id,
			"title":      "第" + itoa(i+1) + unit,
			"bookId":     bookID,
			"index":      i,
			"isVip":      false,
			"volumeName": "",
			"wordCount":  0,
		})
	}
	_ = title
	return out
}

// SyntheticBook 同样地从离线记录拼一份详情，只有书名、封面和是否漫画。
func SyntheticBook(bookID string) (map[string]any, bool) {
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	mu.Unlock()
	if !ok {
		return nil, false
	}
	t.mu.Lock()
	rec := t.rec.Item
	t.mu.Unlock()
	book := map[string]any{
		"id":            bookID,
		"title":         rec.Title,
		"author":        rec.Author,
		"cover":         rec.Cover,
		"description":   "",
		"category":      rec.Category,
		"wordCount":     0,
		"status":        "连载中",
		"latestChapter": "",
	}
	if u := CoverURL(bookID); u != "" {
		book["cover"] = u
	}
	comic := rec.Comic
	if known := reclassifyComicKnown(bookID, append([]string(nil), t.rec.ChapterIDs...)); known == comicFalse || known == comicTrue {
		comic = known == comicTrue
	}
	if comic {
		book["comic"] = true
		if rec.ComicLayout != "" {
			book["comicLayout"] = rec.ComicLayout
		}
	}
	return book, true
}

const (
	comicFalse = iota
	comicTrue
	comicUnknown
)

// NoteShelf 记下书名外的两个字段：断网时详情页至少还有作者和分类可看。
func NoteMeta(bookID, author, category string) {
	if bookID == "" || (author == "" && category == "") {
		return
	}
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	mu.Unlock()
	if !ok {
		return
	}
	t.mu.Lock()
	changed := false
	if author != "" && t.rec.Author == "" {
		t.rec.Author = author
		changed = true
	}
	if category != "" && t.rec.Category == "" {
		t.rec.Category = category
		changed = true
	}
	t.mu.Unlock()
	if changed {
		save(t)
	}
}

// itoa 避免为了一个整数把 strconv 拖进这个文件
func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
