// Package offline 离线下载：把整本书的正文批量取回、落进章节缓存盘，之后断网也能读。
//
// 索引落在 <root>/offline/<bookId>.json，正文仍走 chapters 的磁盘缓存
// （<root>/cache/chapters/<itemId>.json），所以在线阅读与离线阅读共用同一份文件，
// 读的时候不必判断来源。索引只记「这本书有哪些章、下到哪了」。
package offline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
)

// 四种状态：下载中 / 下完 / 取消 / 出错
const (
	StateDownloading = "downloading"
	StateDone        = "done"
	StateCanceled    = "canceled"
	StateError       = "error"
)

// batchSize 一批多少章：接口单次上限 30，取满能少等几轮 6 秒节流
const batchSize = 30

// Item 一本书的离线状态，前端直接照着渲染
type Item struct {
	BookID    string `json:"bookId"`
	Title     string `json:"title"`
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	Failed    int    `json:"failed"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
	StartedAt int64  `json:"startedAt"`
	UpdatedAt int64  `json:"updatedAt"`
	// Missing 取不到正文的章节 id（多半是未购买 / 已下架），下完之后可以单独重试
	Missing []string `json:"missing,omitempty"`
}

// record 落盘的索引结构
type record struct {
	Item
	ChapterIDs []string `json:"chapterIds"`
}

type task struct {
	mu     sync.Mutex
	rec    record
	cancel chan struct{}
	once   sync.Once
}

func (t *task) stopped() bool {
	select {
	case <-t.cancel:
		return true
	default:
		return false
	}
}

var (
	mu     sync.Mutex
	tasks  map[string]*task
	loaded bool
	// worker 一次只跑一本书：App 接口本身有 6 秒节流，并发只会互相拖慢
	worker = make(chan struct{}, 1)
)

func indexPath(bookID string) string {
	return filepath.Join(fcutil.OfflineDir(), bookID+".json")
}

// ensureLoaded 首次用到时把磁盘上的索引读进内存（调用方持 mu）
func ensureLoaded() {
	if loaded {
		return
	}
	loaded = true
	if tasks == nil {
		tasks = map[string]*task{}
	}
	entries, err := os.ReadDir(fcutil.OfflineDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		text, err := os.ReadFile(filepath.Join(fcutil.OfflineDir(), e.Name()))
		if err != nil {
			continue
		}
		var rec record
		if err := json.Unmarshal(text, &rec); err != nil || rec.BookID == "" {
			continue
		}
		// 上次没下完就被关掉了：标成已中断，用户可以再点一次继续
		if rec.State == StateDownloading {
			rec.State = StateCanceled
			rec.Error = "上次下载被中断"
		}
		tasks[rec.BookID] = &task{rec: rec, cancel: make(chan struct{})}
	}
}

func save(t *task) {
	t.mu.Lock()
	snapshot := t.rec
	snapshot.UpdatedAt = time.Now().UnixMilli()
	t.rec = snapshot
	t.mu.Unlock()

	dir := fcutil.OfflineDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	if text, err := json.MarshalIndent(snapshot, "", "  "); err == nil {
		_ = os.WriteFile(indexPath(snapshot.BookID), text, 0o644)
	}
}

// Start 开始（或继续）下载一本书。chapterIDs 是全书章节顺序，前端从 chapters() 拿到。
// 已经落盘的章会跳过，所以重复调用等于续传。
func Start(api *appapi.AppApi, bookID, title string, chapterIDs []string) (Item, error) {
	if bookID == "" {
		return Item{}, errors.New("bookId 不能为空")
	}
	if api == nil {
		return Item{}, errors.New("接口未初始化")
	}
	if len(chapterIDs) == 0 {
		return Item{}, errors.New("这本书没有可下载的章节")
	}

	mu.Lock()
	ensureLoaded()
	t, exists := tasks[bookID]
	if !exists {
		t = &task{cancel: make(chan struct{})}
		tasks[bookID] = t
	}
	mu.Unlock()

	t.mu.Lock()
	if t.rec.State == StateDownloading {
		snap := t.rec.Item
		t.mu.Unlock()
		return snap, nil
	}
	if exists {
		// 重新开始：换一条取消通道（旧 goroutine 已退出）
		t.cancel = make(chan struct{})
		t.once = sync.Once{}
	}
	if title != "" {
		t.rec.Title = title
	}
	if t.rec.Title == "" {
		t.rec.Title = bookID
	}
	// 已落盘的章节先算进进度，续传时进度条不会从 0 开始
	done := 0
	for _, id := range chapterIDs {
		if chapters.HasChapter(id) {
			done++
		}
	}
	t.rec = record{
		Item: Item{
			BookID:    bookID,
			Title:     t.rec.Title,
			Total:     len(chapterIDs),
			Done:      done,
			State:     StateDownloading,
			StartedAt: time.Now().UnixMilli(),
		},
		ChapterIDs: chapterIDs,
	}
	snap := t.rec.Item
	t.mu.Unlock()
	save(t)

	chapters.RegisterBook(bookID, chapterIDs)
	go download(api, t, chapterIDs)
	return snap, nil
}

// download 后台循环：逐批取、逐批落盘、逐批更新索引
func download(api *appapi.AppApi, t *task, chapterIDs []string) {
	worker <- struct{}{}
	defer func() { <-worker }()

	bookID := t.book()
	pending := make([]string, 0, len(chapterIDs))
	for _, id := range chapterIDs {
		if id == "" || chapters.HasChapter(id) {
			continue
		}
		pending = append(pending, id)
	}

	missing := []string{}
	for len(pending) > 0 {
		if t.stopped() {
			t.finish(StateCanceled, "", missing)
			return
		}
		batch := pending
		if len(batch) > batchSize {
			batch = batch[:batchSize]
		}
		pending = pending[len(batch):]

		got, err := api.FetchChapters(batch, bookID, 2)
		if err != nil {
			t.finish(StateError, err.Error(), append(missing, batch...))
			return
		}
		fresh := 0
		for _, id := range batch {
			if xhtml, ok := got[id]; ok && chapters.StoreChapter(id, xhtml) {
				fresh++
				continue
			}
			missing = append(missing, id)
		}
		if fresh > 0 || len(missing) > 0 {
			t.bump(fresh, len(batch)-fresh)
			save(t)
		}
	}

	t.finish(StateDone, "", missing)
}

func (t *task) book() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rec.BookID
}

func (t *task) bump(fresh, failed int) {
	t.mu.Lock()
	t.rec.Done += fresh
	t.rec.Failed += failed
	t.mu.Unlock()
}

func (t *task) finish(state, errText string, missing []string) {
	t.mu.Lock()
	t.rec.State = state
	t.rec.Error = errText
	t.rec.Missing = missing
	t.mu.Unlock()
	save(t)
}

// Cancel 停止下载，已下的章节保留
func Cancel(bookID string) (Item, error) {
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	mu.Unlock()
	if !ok {
		return Item{}, errors.New("这本书没有离线记录")
	}
	t.once.Do(func() { close(t.cancel) })
	t.mu.Lock()
	if t.rec.State == StateDownloading {
		t.rec.State = StateCanceled
	}
	snap := t.rec.Item
	t.mu.Unlock()
	save(t)
	return snap, nil
}

// Status 单本状态
func Status(bookID string) (Item, bool) {
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	mu.Unlock()
	if !ok {
		return Item{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rec.Item, true
}

// List 全部离线记录，正在下载的排前面
func List() []Item {
	mu.Lock()
	ensureLoaded()
	all := make([]*task, 0, len(tasks))
	for _, t := range tasks {
		all = append(all, t)
	}
	mu.Unlock()

	out := make([]Item, 0, len(all))
	for _, t := range all {
		t.mu.Lock()
		out = append(out, t.rec.Item)
		t.mu.Unlock()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].State == StateDownloading) != (out[j].State == StateDownloading) {
			return out[i].State == StateDownloading
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}

// Remove 删掉离线记录。章节文件留在公共缓存里，之后由 Prune 按容量淘汰。
func Remove(bookID string) error {
	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	if ok {
		delete(tasks, bookID)
	}
	mu.Unlock()
	if ok {
		t.once.Do(func() { close(t.cancel) })
	}
	if err := os.Remove(indexPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ProtectedIDs 所有离线书的章节 id，Prune 清理缓存时跳过这些文件
func ProtectedIDs() map[string]struct{} {
	mu.Lock()
	ensureLoaded()
	all := make([]*task, 0, len(tasks))
	for _, t := range tasks {
		all = append(all, t)
	}
	mu.Unlock()

	out := map[string]struct{}{}
	for _, t := range all {
		t.mu.Lock()
		for _, id := range t.rec.ChapterIDs {
			out[id] = struct{}{}
		}
		t.mu.Unlock()
	}
	return out
}
