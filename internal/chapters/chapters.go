// Package chapters 正文缓存：内存 + 磁盘。App 接口两次请求之间要隔 6 秒，
// 所以没缓存的章节顺带把后面几章一起取回来。逐函数移植自 fanqie-desktop 的 chapters.rs。
package chapters

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	// PREFETCH 一次请求顺带取后面几章（接口单次最多 30 章）
	PREFETCH = 4
	MEM_SIZE = 50
	// DISK_SIZE 磁盘上最多留多少章，超出删最旧的
	DISK_SIZE = 2000
)

// ChapterData 单章正文（字段名与 Rust serde 一致：paraIdx）
type ChapterData struct {
	Content string  `json:"content"`
	ParaIdx []int64 `json:"paraIdx"`
}

// inflight 对应 Rust 的 watch::Receiver<Outcome>：结果只写一次，done 关闭后可读
type inflight struct {
	done chan struct{}
	data ChapterData
	err  error
}

func (e *inflight) wait() (ChapterData, error) {
	<-e.done
	return e.data, e.err
}

type bookEntry struct {
	bookID string
	ids    []string
}

type cacheState struct {
	// books 章节 id → 所属书和全书章节 id 列表，打开目录时登记，预取靠它找后面的章
	books    map[string]bookEntry
	mem      map[string]ChapterData
	memOrder []string
	inflight map[string]*inflight
}

func newCacheState() *cacheState {
	return &cacheState{
		books:    map[string]bookEntry{},
		mem:      map[string]ChapterData{},
		inflight: map[string]*inflight{},
	}
}

var (
	cacheMu sync.Mutex
	cache   *cacheState
)

// withCache 在全局缓存锁内操作（对应 chapters.rs with）
func withCache(f func(*cacheState)) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cache == nil {
		cache = newCacheState()
	}
	f(cache)
}

func chapterFile(id string) string {
	return filepath.Join(fcutil.ChapterCacheDir(), id+".json")
}

// remember 内存 LRU：刷新使用顺序，超 MEM_SIZE 淘汰最旧（对应 chapters.rs remember）
func remember(c *cacheState, id string, data ChapterData) {
	for i, k := range c.memOrder {
		if k == id {
			c.memOrder = append(c.memOrder[:i], c.memOrder[i+1:]...)
			break
		}
	}
	c.memOrder = append(c.memOrder, id)
	c.mem[id] = data
	for len(c.memOrder) > MEM_SIZE {
		old := c.memOrder[0]
		c.memOrder = c.memOrder[1:]
		delete(c.mem, old)
	}
}

// readCached 先内存后磁盘；命中都会刷新内存 LRU（对应 chapters.rs read_cached）
func readCached(id string) (ChapterData, bool) {
	var hit ChapterData
	ok := false
	withCache(func(c *cacheState) {
		hit, ok = c.mem[id]
	})
	if ok {
		withCache(func(c *cacheState) { remember(c, id, hit) })
		return hit, true
	}
	text, err := os.ReadFile(chapterFile(id))
	if err != nil {
		return ChapterData{}, false
	}
	// 与 Rust serde 必填字段语义对齐：content / paraIdx 缺一不可
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(text, &raw); err != nil {
		return ChapterData{}, false
	}
	if _, has := raw["content"]; !has {
		return ChapterData{}, false
	}
	if _, has := raw["paraIdx"]; !has {
		return ChapterData{}, false
	}
	var data ChapterData
	if err := json.Unmarshal(text, &data); err != nil {
		return ChapterData{}, false
	}
	withCache(func(c *cacheState) { remember(c, id, data) })
	return data, true
}

// writeCached 写内存与磁盘（对应 chapters.rs write_cached）
func writeCached(id string, data *ChapterData) {
	withCache(func(c *cacheState) { remember(c, id, *data) })
	dir := fcutil.ChapterCacheDir()
	if err := os.MkdirAll(dir, 0o755); err == nil {
		if text, err := json.Marshal(data); err == nil {
			if err := os.WriteFile(chapterFile(id), text, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "正文缓存写盘失败: %v\n", err)
			}
		}
	}
}

// toData xhtml → ChapterData；解析不出段落视为失败（对应 chapters.rs to_data）
func toData(xhtml string) (ChapterData, bool) {
	ch := appapi.ParseChapterXhtml(xhtml)
	if len(ch.Paragraphs) == 0 {
		return ChapterData{}, false
	}
	return ChapterData{Content: strings.Join(ch.Paragraphs, "\n"), ParaIdx: ch.ParaIdx}, true
}

// HasChapter 该章正文是否已经落在磁盘上（离线下载用来跳过已下过的章）
func HasChapter(itemID string) bool {
	if itemID == "" {
		return false
	}
	if _, err := os.Stat(chapterFile(itemID)); err == nil {
		return true
	}
	return false
}

// StoreChapter 把一整章的 xhtml 解析后写进缓存；解析不出段落返回 false。
// 离线下载直接用它落盘，与在线阅读共用同一份缓存，读的时候不必区分来源。
func StoreChapter(itemID, xhtml string) bool {
	if itemID == "" || xhtml == "" {
		return false
	}
	data, ok := toData(xhtml)
	if !ok {
		return false
	}
	writeCached(itemID, &data)
	return true
}

// protectFn 受保护章节的判断函数，由离线模块注入
var protectFn func() map[string]struct{}

// SetProtectFn 注册受保护章节（离线下载的书），Prune 清理缓存时跳过它们
func SetProtectFn(fn func() map[string]struct{}) {
	cacheMu.Lock()
	protectFn = fn
	cacheMu.Unlock()
}

// RegisterBook 登记一本书的章节顺序（对应 chapters.rs register_book）
func RegisterBook(bookID string, chapterIDs []string) {
	withCache(func(c *cacheState) {
		for _, id := range chapterIDs {
			c.books[id] = bookEntry{bookID: bookID, ids: chapterIDs}
		}
	})
}

// GetChapter 取一章正文；没缓存时连同后面几章一次取回（对应 chapters.rs get_chapter）
func GetChapter(api *appapi.AppApi, itemID string) (ChapterData, error) {
	id := itemID
	if hit, ok := readCached(id); ok {
		return hit, nil
	}

	type sender struct {
		id string
		e  *inflight
	}
	var (
		myEntry *inflight
		senders []sender
		batch   []string
		bookID  string
	)
	// 登记 inflight 与决定批次放在同一把锁里，避免两个请求同时发出同一章
	proceed := func() bool {
		cacheMu.Lock()
		defer cacheMu.Unlock()
		if cache == nil {
			cache = newCacheState()
		}
		if e, exists := cache.inflight[id]; exists {
			myEntry = e
			return false
		}
		batch = []string{id}
		if be, found := cache.books[id]; found {
			bookID = be.bookID
			if pos := slices.Index(be.ids, id); pos >= 0 {
				end := pos + 1 + PREFETCH
				if end > len(be.ids) {
					end = len(be.ids)
				}
				for _, next := range be.ids[pos+1 : end] {
					if _, inMem := cache.mem[next]; inMem {
						continue
					}
					if _, busy := cache.inflight[next]; busy {
						continue
					}
					if _, err := os.Stat(chapterFile(next)); err == nil {
						continue
					}
					batch = append(batch, next)
				}
			}
		}
		for _, k := range batch {
			e := &inflight{done: make(chan struct{})}
			cache.inflight[k] = e
			senders = append(senders, sender{id: k, e: e})
			if k == id {
				myEntry = e
			}
		}
		return true
	}()
	if !proceed {
		return myEntry.wait()
	}

	go func(id, bookID string, senders []sender) {
		// 当前章单独先取、取到就返回：一次连后面几章一起请求，服务端耗时随章数明显增长，
		// 用户会白等预取的那几章
		pos := slices.IndexFunc(senders, func(s sender) bool { return s.id == id })
		current := senders[pos]
		senders = append(senders[:pos], senders[pos+1:]...)

		var curData ChapterData
		var curErr error
		got, err := api.FetchChapters([]string{id}, bookID, 3)
		if err != nil {
			curErr = err
		} else if xhtml, ok := got[id]; ok {
			if data, ok := toData(xhtml); ok {
				writeCached(id, &data)
				curData, curErr = data, nil
			} else {
				curErr = errors.New("该章节未能获取正文")
			}
		} else {
			curErr = errors.New("该章节未能获取正文")
		}
		cacheMu.Lock()
		delete(cache.inflight, id)
		cacheMu.Unlock()
		current.e.data, current.e.err = curData, curErr
		close(current.e.done)

		// 后面几章在后台取，只试一轮，拿不到（如未购买）不影响当前章
		out := map[string]ChapterData{}
		if curErr == nil && len(senders) > 0 {
			rest := make([]string, 0, len(senders))
			for _, s := range senders {
				rest = append(rest, s.id)
			}
			if got2, err2 := api.FetchChapters(rest, bookID, 1); err2 == nil {
				for k, xhtml := range got2 {
					if data, ok := toData(xhtml); ok {
						writeCached(k, &data)
						out[k] = data
					}
				}
			}
		}
		for _, s := range senders {
			if d, ok := out[s.id]; ok {
				s.e.data, s.e.err = d, nil
			} else if curErr != nil {
				s.e.data, s.e.err = ChapterData{}, curErr
			} else {
				s.e.err = errors.New("预取未拿到")
			}
			cacheMu.Lock()
			delete(cache.inflight, s.id)
			cacheMu.Unlock()
			close(s.e.done)
		}
	}(id, bookID, senders)

	return myEntry.wait()
}

// Prune 启动时清理：超出上限就删最旧的（对应 chapters.rs prune）
func Prune() {
	dir := fcutil.ChapterCacheDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileTime struct {
		t time.Time
		p string
	}
	files := []fileTime{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fileTime{info.ModTime(), filepath.Join(dir, e.Name())})
	}
	if len(files) <= DISK_SIZE {
		return
	}
	// 离线下载的章节不参与淘汰：删了用户就白下了
	protected := map[string]struct{}{}
	cacheMu.Lock()
	fn := protectFn
	cacheMu.Unlock()
	if fn != nil {
		protected = fn()
	}
	kept := files
	if len(protected) > 0 {
		kept = make([]fileTime, 0, len(files))
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f.p), ".json")
			if _, ok := protected[id]; ok {
				continue
			}
			kept = append(kept, f)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].t.Before(kept[j].t) })
	excess := len(kept) - DISK_SIZE
	for i := 0; i < excess && i < len(kept); i++ {
		_ = os.Remove(kept[i].p)
	}
}
