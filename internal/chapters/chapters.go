// Package chapters 正文缓存：内存 + 磁盘。App 接口两次请求之间要隔 6 秒，
// 所以没缓存的章节顺带把后面几章一起取回来。逐函数移植自 fanqie-desktop 的 chapters.rs。
package chapters

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

	// chapterCacheVersion 磁盘缓存格式版本。
	// 0（缺字段的老缓存）表示正文由旧解析器生成，可能残留未解码的数字/命名实体；
	// 1 表示正文已经单遍解码过，读缓存时不再二次解码（避免 &amp;#34; 被再次展开）。
	chapterCacheVersion = 1
)

// ChapterData 单章正文（字段名与 Rust serde 一致：paraIdx）
type ChapterData struct {
	Content string  `json:"content"`
	ParaIdx []int64 `json:"paraIdx"`
	// Images 漫画章的图片清单；小说章为空。老缓存文件没有这个键，
	// readCached 的必填键检查只认 content / paraIdx，所以照样能读。
	Images []appapi.ComicImage `json:"images,omitempty"`
}

// chapterDiskFile 磁盘上的缓存形态；在 ChapterData 之外多带一个格式版本，
// 不污染对外返回的 ChapterData 结构。
type chapterDiskFile struct {
	ChapterData
	CacheVersion int `json:"cacheVersion,omitempty"`
}

// normalizeImages 就地修正一批图的地址（解 HTML 转义 + 重算原图域）。
// 老缓存和老侧车都可能有 &amp; 形式的签名地址，不修正就取不回图。
func normalizeImages(images []appapi.ComicImage) {
	for i := range images {
		images[i] = appapi.NormalizeComicImage(images[i])
	}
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
	// memVersion 记录内存条目已经过的正文解码版本；未登记视为 0（老缓存）
	memVersion map[string]int
	inflight   map[string]*inflight
}

func newCacheState() *cacheState {
	return &cacheState{
		books:      map[string]bookEntry{},
		mem:        map[string]ChapterData{},
		memVersion: map[string]int{},
		inflight:   map[string]*inflight{},
	}
}

var (
	cacheMu sync.Mutex
	cache   *cacheState

	pathMu        sync.Mutex
	pathIndexRoot string
	pathIndex     map[string][]string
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

func validCacheID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 160 {
		return false
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, '\x00') {
		return false
	}
	return filepath.Base(id) == id
}

// chapterFile 保留为旧版平铺路径。新写入走 preferredChapterFile，
// 读取时仍会检查这里，避免升级后找不到已有正文。
func chapterFile(id string) string {
	if !validCacheID(id) {
		return ""
	}
	return filepath.Join(fcutil.ChapterCacheDir(), id+".json")
}

func preferredChapterFile(id, bookID string) string {
	if !validCacheID(id) {
		return ""
	}
	if validCacheID(bookID) {
		return filepath.Join(fcutil.ChapterCacheDir(), bookID, id+".json")
	}
	return filepath.Join(fcutil.ChapterCacheDir(), "_items", id, id+".json")
}

func registeredBookID(id string) string {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cache == nil {
		return ""
	}
	return cache.books[id].bookID
}

func ensurePathIndexLocked(root string) {
	if pathIndexReady(root) {
		return
	}
	pathIndexRoot = root
	pathIndex = map[string][]string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			return nil
		}
		id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		pathIndex[id] = append(pathIndex[id], path)
		return nil
	})
}

func pathIndexReady(root string) bool {
	return pathIndex != nil && pathIndexRoot == root
}

func rememberChapterPath(id, path string) {
	if id == "" || path == "" {
		return
	}
	root := fcutil.ChapterCacheDir()
	pathMu.Lock()
	defer pathMu.Unlock()
	ensurePathIndexLocked(root)
	for _, existing := range pathIndex[id] {
		if existing == path {
			return
		}
	}
	pathIndex[id] = append(pathIndex[id], path)
}

func forgetChapterPath(id, path string) {
	if id == "" || path == "" {
		return
	}
	pathMu.Lock()
	defer pathMu.Unlock()
	paths := pathIndex[id]
	for i, existing := range paths {
		if existing == path {
			pathIndex[id] = append(paths[:i], paths[i+1:]...)
			break
		}
	}
}

// chapterPathCandidates 按当前书目录、未分组目录、旧平铺、其他书目录的顺序
// 列出可能的副本。章节 id 全局唯一，换书登记或重启后尚未登记时也能找回。
func chapterPathCandidates(id, bookID string) []string {
	if !validCacheID(id) {
		return nil
	}
	root := fcutil.ChapterCacheDir()
	paths := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		paths = append(paths, path)
	}
	add(preferredChapterFile(id, bookID))
	if bookID != "" {
		add(preferredChapterFile(id, ""))
	}
	if validCacheID(id) {
		add(filepath.Join(fcutil.ChapterCacheDir(), "_items", id+".json"))
	}
	add(chapterFile(id))
	pathMu.Lock()
	ensurePathIndexLocked(root)
	indexed := append([]string(nil), pathIndex[id]...)
	pathMu.Unlock()
	for _, path := range indexed {
		add(path)
	}
	// 测试或外部工具可能直接放入新文件；只检查当前 ID 的固定位置，不全目录扫描。
	for _, group := range []string{bookID, "_items"} {
		if validCacheID(group) {
			add(filepath.Join(root, group, id+".json"))
		}
	}
	return paths
}

func findChapterFile(id, bookID string) (string, bool) {
	for _, path := range chapterPathCandidates(id, bookID) {
		st, err := os.Stat(path)
		if err == nil && !st.IsDir() {
			return path, true
		}
	}
	return "", false
}

func chapterFileExists(id, bookID string) bool {
	_, ok := findChapterFile(id, bookID)
	return ok
}

// remember 内存 LRU：刷新使用顺序，超 MEM_SIZE 淘汰最旧（对应 chapters.rs remember）
func remember(c *cacheState, id string, data ChapterData, version int) {
	for i, k := range c.memOrder {
		if k == id {
			c.memOrder = append(c.memOrder[:i], c.memOrder[i+1:]...)
			break
		}
	}
	c.memOrder = append(c.memOrder, id)
	c.mem[id] = data
	c.memVersion[id] = version
	for len(c.memOrder) > MEM_SIZE {
		old := c.memOrder[0]
		c.memOrder = c.memOrder[1:]
		delete(c.mem, old)
		delete(c.memVersion, old)
	}
}

// decodeLegacyContent 对旧版缓存正文做一次单遍实体解码。
// 返回 decoded 与是否真的发生了变化（没变化时无需回写磁盘）。
func decodeLegacyContent(data ChapterData) (ChapterData, bool) {
	decoded := appapi.DecodeHTMLEntities(data.Content)
	if decoded == data.Content {
		return data, false
	}
	data.Content = decoded
	return data, true
}

// readCached 先内存后磁盘；命中都会刷新内存 LRU（对应 chapters.rs read_cached）。
// 老缓存里的正文可能仍带着旧版 cleanFragment 没解的数字/命名实体（如 &#34;），
// 读到时按单遍解码就地修正并回写磁盘，覆盖内存/磁盘/CachedData 所有命中路径。
func readCached(id string) (ChapterData, bool) {
	var hit ChapterData
	var hitVersion int
	ok := false
	withCache(func(c *cacheState) {
		hit, ok = c.mem[id]
		hitVersion = c.memVersion[id]
	})
	if ok {
		needWrite := false
		withCache(func(c *cacheState) {
			if hitVersion < chapterCacheVersion {
				var changed bool
				hit, changed = decodeLegacyContent(hit)
				needWrite = changed
				hitVersion = chapterCacheVersion
			}
			remember(c, id, hit, hitVersion)
		})
		if needWrite {
			writeCached(id, &hit)
		}
		return hit, true
	}
	var data ChapterData
	for _, path := range chapterPathCandidates(id, registeredBookID(id)) {
		text, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		// 与 Rust serde 必填字段语义对齐：content / paraIdx 缺一不可。
		// 某个副本损坏时继续尝试旧副本，不让一份坏文件遮住另一份好缓存。
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(text, &raw); err != nil {
			continue
		}
		if _, has := raw["content"]; !has {
			continue
		}
		if _, has := raw["paraIdx"]; !has {
			continue
		}
		if err := json.Unmarshal(text, &data); err != nil {
			continue
		}
		version := 0
		if v, has := raw["cacheVersion"]; has {
			_ = json.Unmarshal(v, &version)
		}
		needWrite := false
		if version < chapterCacheVersion {
			var changed bool
			data, changed = decodeLegacyContent(data)
			needWrite = changed
			version = chapterCacheVersion
		}
		// 老缓存里的图片地址是 HTML 原文（&amp; 未解），直接拿去请求 CDN 一定 403。
		// 读的时候就地修正，不用逼用户重下一遍章节。
		normalizeImages(data.Images)
		withCache(func(c *cacheState) { remember(c, id, data, version) })
		if needWrite {
			writeCached(id, &data)
		}
		return data, true
	}
	return ChapterData{}, false
}

// writeCached 写内存与磁盘（对应 chapters.rs write_cached）
func writeCached(id string, data *ChapterData, explicitBookID ...string) {
	withCache(func(c *cacheState) { remember(c, id, *data, chapterCacheVersion) })
	bookID := ""
	if len(explicitBookID) > 0 {
		bookID = explicitBookID[0]
	}
	if bookID == "" {
		bookID = registeredBookID(id)
	}
	path := preferredChapterFile(id, bookID)
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err == nil {
		if text, err := json.Marshal(chapterDiskFile{ChapterData: *data, CacheVersion: chapterCacheVersion}); err == nil {
			if err := os.WriteFile(path, text, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "正文缓存写盘失败: %v\n", err)
				return
			}
			rememberChapterPath(id, path)
			// 新副本写成功后顺手清掉旧平铺或其他书目录里的重复正文。
			for _, oldPath := range chapterPathCandidates(id, bookID) {
				if oldPath == path {
					continue
				}
				if err := os.Remove(oldPath); err == nil {
					forgetChapterPath(id, oldPath)
					parent := filepath.Dir(oldPath)
					if parent != fcutil.ChapterCacheDir() {
						_ = os.Remove(parent)
					}
				}
			}
		}
	}
}

// toData xhtml → ChapterData；既没有段落也没有图片才算失败。
//
// 漫画章（尤其是 JSON picInfos 形态）段落数为 0、只有图片，
// 以前在这里被判定为「解析失败」，一路报「正文解析为空」。
func toData(xhtml string) (ChapterData, bool) {
	ch := appapi.ParseChapterXhtml(xhtml)
	if len(ch.Paragraphs) == 0 && len(ch.Images) == 0 {
		return ChapterData{}, false
	}
	return ChapterData{
		Content: strings.Join(ch.Paragraphs, "\n"),
		ParaIdx: ch.ParaIdx,
		Images:  ch.Images,
	}, true
}

// HasChapter 该章正文是否已经落在磁盘上（离线下载用来跳过已下过的章）
func HasChapter(itemID string) bool {
	if itemID == "" {
		return false
	}
	return chapterFileExists(itemID, registeredBookID(itemID))
}

// Reset 丢掉一章的磁盘与内存缓存。离线「删除已缓存数据」要靠它真正把坏内容清掉，
// 否则下次进阅读页读到的还是上次那份解析失败的正文。
func Reset(itemID string) {
	if itemID == "" {
		return
	}
	withCache(func(c *cacheState) {
		delete(c.mem, itemID)
		for i, k := range c.memOrder {
			if k == itemID {
				c.memOrder = append(c.memOrder[:i], c.memOrder[i+1:]...)
				break
			}
		}
	})
	for _, path := range chapterPathCandidates(itemID, registeredBookID(itemID)) {
		if err := os.Remove(path); err == nil {
			forgetChapterPath(itemID, path)
			// 书目录清空后一并收掉；根目录和仍有其他章节的目录会保留。
			parent := filepath.Dir(path)
			if parent != fcutil.ChapterCacheDir() {
				_ = os.Remove(parent)
			}
		} else if os.IsNotExist(err) {
			forgetChapterPath(itemID, path)
		}
	}
	// 兜底清掉其他书目录里由外部工具放入的同章副本；只匹配当前 ID，不做全量扫描。
	if matches, err := filepath.Glob(filepath.Join(fcutil.ChapterCacheDir(), "*", itemID+".json")); err == nil {
		for _, path := range matches {
			if err := os.Remove(path); err == nil || os.IsNotExist(err) {
				forgetChapterPath(itemID, path)
			}
			_ = os.Remove(filepath.Dir(path))
		}
	}
}

// CachedCount 数一下这批章节里有多少章正文已经在本地。
//
// 传入 bookID 时优先按归档目录逐文件统计，绕开按章节 id 的旧路径索引：
// 目录迁移、外部拷入或重启后索引尚未建立时，文件仍在磁盘上，不能算未缓存。
func CachedCount(ids []string, bookID ...string) int {
	owner := ""
	if len(bookID) > 0 {
		owner = bookID[0]
	}
	n := 0
	for _, id := range ids {
		hit := false
		if owner != "" {
			for _, path := range chapterPathCandidates(id, owner) {
				if st, err := os.Stat(path); err == nil && !st.IsDir() {
					hit = true
					break
				}
			}
		}
		if hit || HasChapter(id) {
			n++
		}
	}
	return n
}

// CachedData 只读本地缓存，不联网。离线删除时要先拿到这一章有哪些图。
func CachedData(itemID string) (ChapterData, bool) {
	return readCached(itemID)
}

// DropImage 删掉一张图的明文与取图侧车。
func DropImage(md5 string) {
	for _, p := range ImageFiles(md5) {
		_ = os.Remove(p)
		if p != "" {
			_ = os.Remove(filepath.Dir(p))
		}
	}
	for _, p := range SourceFiles(md5) {
		_ = os.Remove(p)
		if p != "" {
			_ = os.Remove(filepath.Dir(p))
		}
	}
}

// CachedIDs 给定章节顺序，返回其中正文已经落在本地的那些 id。
// 目录抽屉用它给每章标「已缓存」，离线页用它算「已缓存章 / 总章」。
func CachedIDs(ids []string, bookID ...string) map[string]bool {
	owner := ""
	if len(bookID) > 0 {
		owner = bookID[0]
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		hit := false
		if owner != "" {
			for _, path := range chapterPathCandidates(id, owner) {
				if st, err := os.Stat(path); err == nil && !st.IsDir() {
					hit = true
					break
				}
			}
		}
		if hit || HasChapter(id) {
			out[id] = true
		}
	}
	return out
}

// StoreChapter 把一整章的 xhtml 解析后写进缓存；解析不出段落返回 false。
// 离线下载直接用它落盘，与在线阅读共用同一份缓存，读的时候不必区分来源。
func StoreChapter(itemID, xhtml string) bool {
	_, ok := StoreChapterDetail(itemID, xhtml)
	return ok
}

// StoreChapterDetail 同 StoreChapter，但把解析结果返回给调用方——
// 离线下载要靠它拿到本章的图片清单，再逐张落盘。
func StoreChapterDetail(itemID, xhtml string) (ChapterData, bool) {
	if itemID == "" || xhtml == "" {
		return ChapterData{}, false
	}
	data, ok := toData(xhtml)
	if !ok {
		return ChapterData{}, false
	}
	// 图片能不能取回来由正文决定，这里只负责把章节级密钥带到每张图上。
	// 老版本缓存缺 encrypt_key（字段是后加的），重拉一次就能补上。
	writeCached(itemID, &data)
	return data, true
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
	return getChapter(api, itemID, false)
}

// RefreshChapter 强制从上游重取一章，拿到新的图片签名地址和章级密钥。
// 旧缓存不先删除：刷新失败时仍可保留原有正文，等用户再次重试。
func RefreshChapter(api *appapi.AppApi, itemID string) (ChapterData, error) {
	return getChapter(api, itemID, true)
}

func getChapter(api *appapi.AppApi, itemID string, force bool) (ChapterData, error) {
	id := itemID
	if !force {
		if hit, ok := readCached(id); ok {
			// 空壳缓存要当未命中处理：既没有正文也没有图的那种（老版本解析失败时也落了盘）。
			// 以前在这里直接 return，于是那章永远显示「本章没有图片 / 空白页」，只能手动清缓存。
			//
			// 有图但「取不回来」的缓存同样算坏缓存：加密章缺 encrypt_key 时，
			// 每张图走到 /comic-img 都会 502（用户报的「好多图片 502」就是这个），
			// 必须重拉正文把密钥补回来，而不是把这份缓存原样交出去。
			if (hit.Content != "" || len(hit.Images) > 0) && ImagesResolvable(hit.Images) {
				return hit, nil
			}
			if hit.Content == "" && len(hit.Images) == 0 {
				Reset(id)
			}
			// 重拉时顺带看一眼：密钥到底是「正文没给」还是「解析时丢了」。
			// 老缓存里 encrypted 标记也是后加的，可能是 false，不能只依赖它。
		}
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
					if chapterFileExists(next, be.bookID) {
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
				writeCached(id, &data, bookID)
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
						writeCached(k, &data, bookID)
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
	type fileTime struct {
		t  time.Time
		p  string
		id string
	}
	grouped := map[string][]fileTime{}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || entry.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		grouped[id] = append(grouped[id], fileTime{
			t:  info.ModTime(),
			p:  path,
			id: id,
		})
		return nil
	})
	// 同一章可能同时存在书目录、_items 和旧平铺副本。按章节 id 归组，
	// 只算一个缓存条目；淘汰时整组删除，避免删了新文件却留下旧副本。
	files := make([]fileTime, 0, len(grouped))
	for id, copies := range grouped {
		newest := copies[0]
		for _, copy := range copies[1:] {
			if copy.t.After(newest.t) {
				newest = copy
			}
		}
		newest.id = id
		files = append(files, newest)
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
			if _, ok := protected[f.id]; ok {
				continue
			}
			kept = append(kept, f)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].t.Equal(kept[j].t) {
			return kept[i].p < kept[j].p
		}
		return kept[i].t.Before(kept[j].t)
	})
	// 上限按磁盘上的总文件数算：受保护章节占的名额由未保护的最旧章节让出，
	// 否则一边保护一边超限，缓存会无限增长。
	excess := len(files) - DISK_SIZE
	removed := 0
	for _, f := range kept {
		if removed >= excess {
			break
		}
		deleted := false
		for _, copy := range grouped[f.id] {
			if err := os.Remove(copy.p); err == nil {
				forgetChapterPath(f.id, copy.p)
				deleted = true
				parent := filepath.Dir(copy.p)
				if parent != dir {
					_ = os.Remove(parent)
				}
			}
		}
		if deleted {
			removed++
		}
	}
}
