// Package offline 离线下载：把整本书的正文批量取回、落进章节缓存盘，之后断网也能读。
//
// 索引落在 <root>/offline/<bookId>/index.json，旧版平铺索引继续兼容；正文走 chapters 的磁盘缓存
// （<root>/cache/chapters/<itemId>.json），所以在线阅读与离线阅读共用同一份文件，
// 读的时候不必判断来源。索引只记「这本书有哪些章、下到哪了」。
package offline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

// batchSize 每批汇总的章节数；正文进度已在逐章回调里实时落盘。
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
	// 漫画书：Comic 决定书架 / 离线卡片显示「漫」角标，
	// Images / ImagesDone 是图片下载进度（一张图算一个单位）。
	Comic        bool   `json:"comic,omitempty"`
	ComicLayout  string `json:"comicLayout,omitempty"`
	ComicQuality string `json:"comicQuality,omitempty"`
	Images       int    `json:"images"`
	ImagesDone   int    `json:"imagesDone"`
	// Chapters / Cached 是整本书的章节数与「本地已有正文」的章数。
	// Done 只统计这次下载范围内下完的，两个一起才能画出「已缓存 12 / 540 章」。
	Chapters int `json:"chapters"`
	Cached   int `json:"cached"`
	// Author / Category 只在下载时记一次，断网时详情页靠它撑着脸面
	Author   string `json:"author,omitempty"`
	Category string `json:"category,omitempty"`
	// Cover 只在离线页显示用
	Cover string `json:"cover,omitempty"`
	// 短剧离线聚合：bookId / seriesId 都是剧集 id，Episodes 是全剧集数，
	// Done / Cached 才是已落盘的集数。
	Drama    bool   `json:"drama,omitempty"`
	SeriesID string `json:"seriesId,omitempty"`
	Episodes int    `json:"episodes,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	// CachedOnly 表示这是从本地阅读缓存整理出来的条目，不是显式下载任务。
	CachedOnly bool `json:"cachedOnly,omitempty"`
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
	// removed 表示这条离线记录已经被用户删掉。下载 goroutine 每轮都看一眼，
	// 删掉后必须立刻退出，否则它后面每次 save 又会把索引文件写回来——
	// 以前「下载中删除没反应」就是这么来的。
	removed bool
}

func (t *task) isRemoved() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.removed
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
	return filepath.Join(fcutil.OfflineDir(), bookID, "index.json")
}

func legacyIndexPath(bookID string) string {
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
	load := func(path string) {
		text, err := os.ReadFile(path)
		if err != nil {
			return
		}
		var rec record
		if err := json.Unmarshal(text, &rec); err != nil || rec.BookID == "" {
			return
		}
		if rec.State == StateDownloading {
			rec.State = StateCanceled
			rec.Error = "上次下载被中断"
		}
		tasks[rec.BookID] = &task{rec: rec, cancel: make(chan struct{})}
	}
	if entries, err := os.ReadDir(fcutil.OfflineDir()); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
				load(filepath.Join(fcutil.OfflineDir(), entry.Name()))
			}
		}
		for _, entry := range entries {
			if entry.IsDir() {
				load(filepath.Join(fcutil.OfflineDir(), entry.Name(), "index.json"))
			}
		}
	}
}

// loadRecord 单独读一本书的索引，用于进程重启后、仅剩文件的场景
func loadRecord(bookID string) (record, error) {
	var rec record
	text, err := os.ReadFile(indexPath(bookID))
	if err != nil {
		text, err = os.ReadFile(legacyIndexPath(bookID))
	}
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(text, &rec); err != nil {
		return rec, err
	}
	return rec, nil
}

func save(t *task) {
	bookID := t.book()
	mu.Lock()
	current := tasks[bookID]
	mu.Unlock()
	if current != t {
		return
	}
	t.mu.Lock()
	if t.removed {
		t.mu.Unlock()
		return
	}
	snapshot := t.rec
	snapshot.UpdatedAt = time.Now().UnixMilli()
	t.rec = snapshot
	t.mu.Unlock()

	dir := filepath.Dir(indexPath(snapshot.BookID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	if text, err := json.MarshalIndent(snapshot, "", "  "); err == nil {
		_ = os.WriteFile(indexPath(snapshot.BookID), text, 0o644)
	}
}

// Options 下载范围。From / To 是章节 id（都含端点），空串表示从第一张 / 到最后一张。
// 用户在正文页自选「从哪章下到哪章」就靠这两个；不传等于整本。
type Options struct {
	From string
	To   string
	// Cover 是封面地址，纯展示用：离线页要显示真封面而不是首字。
	// 前端手上一般就有，不必为此多发一次详情请求。
	Cover string
	// ComicLayout 是漫画排版能力（all / vertical），离线书架要靠它恢复横/竖标识。
	ComicLayout string
	// ComicQuality 是漫画下载画质：high=原画，low=流畅(480p)。
	ComicQuality string
}

// pickRange 按 From / To 在全书章节里切出要下的那一段。
func pickRange(ids []string, opts Options) []string {
	if opts.From == "" && opts.To == "" {
		return ids
	}
	from, to := 0, len(ids)-1
	for i, id := range ids {
		if opts.From != "" && id == opts.From {
			from = i
		}
		if opts.To != "" && id == opts.To {
			to = i
		}
	}
	if from > to {
		from, to = to, from
	}
	if from < 0 || to >= len(ids) || from > to {
		return ids
	}
	return ids[from : to+1]
}

// Start 开始（或继续）下载一本书。chapterIDs 是全书章节顺序，前端从 chapters() 拿到。
// 已经落盘的章会跳过，所以重复调用等于续传。
func Start(api *appapi.AppApi, bookID, title string, chapterIDs []string, opts Options) (Item, error) {
	if bookID == "" {
		return Item{}, errors.New("bookId 不能为空")
	}
	if api == nil {
		return Item{}, errors.New("接口未初始化")
	}
	if len(chapterIDs) == 0 {
		return Item{}, errors.New("这本书没有可下载的章节")
	}
	// 实际要下的是用户圈定的那一段；进度仍按全书算，离线页显示「已缓存 / 总章」
	scope := pickRange(chapterIDs, opts)
	comicQuality := appapi.NormalizeComicQuality(opts.ComicQuality)

	// 断网时详情页只剩这份本地快照可看，作者 / 分类 / 封面都在这里捞一次
	var snapBook map[string]any
	if b, ok := CatalogBook(bookID); ok {
		snapBook = b
	}

	mu.Lock()
	ensureLoaded()
	old := tasks[bookID]
	var prevTitle, prevCover, prevLayout string
	var prevComic bool
	if old != nil {
		old.mu.Lock()
		downloading := old.rec.State == StateDownloading
		snap := old.rec.Item
		prevTitle, prevCover = old.rec.Title, old.rec.Cover
		prevComic, prevLayout = old.rec.Comic, old.rec.ComicLayout
		old.mu.Unlock()
		if downloading {
			mu.Unlock()
			return snap, nil
		}
		old.once.Do(func() { close(old.cancel) })
	}
	// 每次重新开始都换一个 task 对象：上一轮尚未退出的 goroutine 写盘时
	// 会被 save 里的 current==t 检查拦下，不能覆盖这次的新进度。
	t := &task{cancel: make(chan struct{})}
	tasks[bookID] = t
	mu.Unlock()

	t.mu.Lock()
	comic := prevComic
	if snapBook != nil {
		comic = metaComic(snapBook)
	}
	if title != "" {
		prevTitle = title
	}
	if prevTitle == "" {
		prevTitle = bookID
	}
	if opts.Cover != "" {
		prevCover = opts.Cover
	}
	// 已落盘的章节先算进进度，续传时进度条不会从 0 开始
	done := chapters.CachedCount(chapterIDs, bookID)
	t.removed = false
	t.rec = record{
		Item: Item{
			BookID:    bookID,
			Title:     prevTitle,
			Total:     len(chapterIDs),
			Done:      done,
			State:     StateDownloading,
			StartedAt: time.Now().UnixMilli(),
			// 离线页要显示「已缓存章 / 总章」，所以全书章节都记下来
			Chapters:     len(chapterIDs),
			Cached:       done,
			Cover:        prevCover,
			Comic:        comic,
			ComicLayout:  opts.ComicLayout,
			ComicQuality: comicQuality,
			Author:       fcutil.StrOf(snapBook["author"]),
			Category:     fcutil.StrOf(snapBook["category"]),
		},
		ChapterIDs: chapterIDs,
	}
	if t.rec.ComicLayout == "" {
		t.rec.ComicLayout = prevLayout
	}
	snap := t.rec.Item
	t.mu.Unlock()
	save(t)

	chapters.RegisterBook(bookID, chapterIDs)
	// 封面也顺手存一份：断网时详情页 / 书架还指着一个远程地址，只会是白框。
	// 调用方没给封面就翻本地快照里那次详情记下的那张。
	coverURL := snap.Cover
	if coverURL == "" {
		coverURL = fcutil.StrOf(snapBook["cover"])
	}
	// CatalogBook 命中时可能已经把 cover 换成了 /offline-cover/…，
	// 那个地址只能本地用，不能拿去下载
	if strings.HasPrefix(coverURL, "/offline-cover/") {
		coverURL = ""
	}
	if coverURL != "" {
		go func() { _ = SaveCover(bookID, coverURL) }()
	}
	go download(api, t, scope, comicQuality)
	return snap, nil
}

// download 后台循环：逐批取、逐批落盘、逐批更新索引
func download(api *appapi.AppApi, t *task, chapterIDs []string, comicQuality string) {
	worker <- struct{}{}
	defer func() { <-worker }()
	if t.isRemoved() {
		return
	}

	bookID := t.book()
	pending := make([]string, 0, len(chapterIDs))
	// 已经读过的章正文在本地，但图未必在：在线看图走的是网关解密，不算离线文件。
	// 所以「先看后下」的漫画必须在这里把老章节的图也排进队列，否则下载完是 0 张图，
	// 一断网整本书全是空白。
	cachedImgs := make([]appapi.ComicImage, 0, 64)
	noImgCached := make([]string, 0, 16)
	for _, id := range chapterIDs {
		if id == "" {
			continue
		}
		if !chapters.HasChapter(id) {
			pending = append(pending, id)
			continue
		}
		d, err := chapters.GetChapter(api, id)
		if err != nil {
			continue
		}
		if len(d.Images) > 0 {
			cachedImgs = append(cachedImgs, d.Images...)
		} else {
			noImgCached = append(noImgCached, id)
		}
	}
	// 出现过图片就说明是漫画书：那些「缓存着却解析不出图」的章多半是老版本落的
	// 正文（没有取图信息），重新拉一次才拿得到图。小说一本都没有图，不会走到这里。
	if len(cachedImgs) > 0 && len(noImgCached) > 0 {
		pending = append(noImgCached, pending...)
	}
	if len(cachedImgs) > 0 {
		t.downloadImages(cachedImgs, comicQuality)
		save(t)
	}

	missing := []string{}
	for len(pending) > 0 {
		// 删掉优先级最高：用户点了删除，这轮就退场，什么也别再写盘
		if t.isRemoved() {
			return
		}
		if t.stopped() {
			t.finish(StateCanceled, "", missing)
			return
		}
		batch := pending
		if len(batch) > batchSize {
			batch = batch[:batchSize]
		}
		pending = pending[len(batch):]

		stored := make(map[string]bool, len(batch))
		var pendingImages []appapi.ComicImage
		_, err := api.FetchChaptersProgress(batch, bookID, 4, func(id, xhtml string) {
			data, ok := chapters.StoreChapterDetail(id, xhtml)
			if !ok {
				return
			}
			stored[id] = true
			t.addBytes(int64(len(xhtml)))
			t.bump(1, 0)
			if len(data.Images) > 0 {
				pendingImages = append(pendingImages, data.Images...)
			}
			save(t)
		})
		if err != nil {
			t.finish(StateError, err.Error(), append(missing, batch...))
			return
		}
		failedThisBatch := 0
		for _, id := range batch {
			if stored[id] {
				continue
			}
			missing = append(missing, id)
			failedThisBatch++
		}
		if failedThisBatch > 0 {
			t.bump(0, failedThisBatch)
		}
		// 图片下载不阻塞章节进度：下完这一批的图再进下一批，
		// 这样 ImagesDone 单调增长，前端进度条不会来回跳。
		if len(pendingImages) > 0 {
			t.downloadImages(pendingImages, comicQuality)
		}
		if failedThisBatch > 0 || len(pendingImages) > 0 {
			save(t)
		}
	}

	if t.isRemoved() {
		return
	}
	t.finish(StateDone, "", missing)
}

func (t *task) book() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rec.BookID
}

// downloadImages 逐图落盘（6 并发）。图片失败不算章节失败——
// 章节正文已经在本地了，只是少几张图，重试一次下载就会补上。
func (t *task) downloadImages(images []appapi.ComicImage, quality string) {
	seen := map[string]struct{}{}
	queue := make([]appapi.ComicImage, 0, len(images))
	for _, im := range images {
		cacheID := chapters.ImageCacheID(im, quality)
		if cacheID == "" {
			continue
		}
		if _, dup := seen[cacheID]; dup {
			continue
		}
		seen[cacheID] = struct{}{}
		if chapters.ImageLocal(cacheID) {
			continue
		}
		queue = append(queue, im)
	}
	if len(queue) == 0 {
		return
	}

	t.mu.Lock()
	t.rec.Images += len(queue)
	t.mu.Unlock()

	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	var okBytes int64
	for _, im := range queue {
		wg.Add(1)
		go func(img appapi.ComicImage) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if t.isRemoved() {
				return
			}
			cacheID := chapters.ImageCacheID(img, quality)
			if cacheID == "" {
				return
			}
			// 先记下取图信息：万一这次没下成（断网/地址过期），下次打开章节
			// 还能靠它重新回源，不必把整本书重下一遍。
			_ = chapters.SaveImageSourceQuality(img, quality)
			body, err := chapters.FetchImageVariant(img, quality)
			if err != nil {
				return
			}
			if err := chapters.SaveImage(cacheID, body); err != nil {
				return
			}
			mu.Lock()
			okCount++
			okBytes += int64(len(body))
			mu.Unlock()
		}(im)
	}
	wg.Wait()

	if okBytes > 0 {
		t.addBytes(okBytes)
	}
	if okCount > 0 {
		t.mu.Lock()
		t.rec.ImagesDone += okCount
		t.mu.Unlock()
	}
}

func (t *task) addBytes(n int64) {
	if n <= 0 {
		return
	}
	t.mu.Lock()
	t.rec.Bytes += n
	t.mu.Unlock()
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
	// 状态交给下载循环去收尾（它会 finish(StateCanceled)），
	// 这里只把「还没跑起来」的情况兜住，避免停在一个假的 downloading 上。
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
	it := t.rec.Item
	ids := t.rec.ChapterIDs
	t.mu.Unlock()
	// 实时数一遍本地已有多少章，用户点下载后在离线页能看见「已缓存」往上走
	if len(ids) > 0 {
		it.Cached = chapters.CachedCount(ids, it.BookID)
	}
	// 1.3.0 之前落的记录没有 chapters 字段，用登记的章节数补上
	if it.Chapters == 0 {
		it.Chapters = len(ids)
	}
	if known := reclassifyComicKnown(it.BookID, ids); known == comicFalse || known == comicTrue {
		it.Comic = known == comicTrue
	}
	fillComicLayout(t, &it, ids)
	return it, true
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
		it := t.rec.Item
		ids := append([]string(nil), t.rec.ChapterIDs...)
		t.mu.Unlock()
		if len(ids) > 0 {
			it.Cached = chapters.CachedCount(ids, it.BookID)
		}
		if it.Chapters == 0 {
			it.Chapters = len(ids)
		}
		fillComicLayout(t, &it, ids)
		if known := reclassifyComicKnown(it.BookID, ids); known == comicFalse || known == comicTrue {
			comic := known == comicTrue
			if comic != it.Comic {
				it.Comic = comic
				t.mu.Lock()
				t.rec.Comic = comic
				t.mu.Unlock()
				save(t)
			}
		}
		// 封面已经落盘就换成同源地址，断网时书架上的离线卡片才不会是一堆白框
		if u := CoverURL(it.BookID); u != "" {
			it.Cover = u
		}
		out = append(out, it)
	}
	for _, drama := range DramaList() {
		out = append(out, drama.Item())
	}
	present := make(map[string]bool, len(out))
	for _, it := range out {
		present[it.BookID] = true
	}
	for _, entry := range cachedComicEntries() {
		if present[entry.item.BookID] {
			continue
		}
		present[entry.item.BookID] = true
		out = append(out, entry.item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].State == StateDownloading) != (out[j].State == StateDownloading) {
			return out[i].State == StateDownloading
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}

// fillComicLayout 旧版离线记录只记了 comic，没有 comicLayout。
// 用已落盘章节里的图片比例补一次排版能力：多数图高大于宽两倍算条漫，
// 否则按可左右翻处理。没有图片缓存时先留空，等后续有图再推断；只在内存里补，
// 避免因为打开书架就刷新下载时间。
func fillComicLayout(t *task, it *Item, chapterIDs []string) {
	if !it.Comic || it.ComicLayout != "" {
		return
	}
	layout := inferComicLayout(chapterIDs)
	if layout == "" {
		return
	}
	it.ComicLayout = layout
	t.mu.Lock()
	if t.rec.ComicLayout == "" {
		t.rec.ComicLayout = layout
	}
	t.mu.Unlock()
}

func inferComicLayout(chapterIDs []string) string {
	for _, id := range chapterIDs {
		d, ok := chapters.CachedData(id)
		if !ok || len(d.Images) == 0 {
			continue
		}
		tall := 0
		for _, im := range d.Images {
			if im.Width > 0 && im.Height > im.Width*2 {
				tall++
			}
		}
		if tall*2 >= len(d.Images) {
			return appapi.ComicLayoutVertical
		}
		// 仅凭图片比例无法可靠区分「支持横竖」与「普通漫画」，
		// 不再猜成 all，交给前端只显示「漫」角标，等详情接口补真实排版。
		return ""
	}
	return ""
}

// Remove 删掉离线记录，连同这本书已经下到本地的章节正文与图片一起清掉。
//
// 以前只删索引文件，章节和图片留在公共缓存里，于是「历史里删除已缓存数据」
// 看起来完全没生效——再进阅读页还是那份旧内容（要是那份内容是坏的就更明显）。
func Remove(bookID string) error {
	_, dramaErr := removeDramaSeries(bookID)

	mu.Lock()
	ensureLoaded()
	t, ok := tasks[bookID]
	if ok {
		delete(tasks, bookID)
	}
	mu.Unlock()

	ids := []string{}
	if ok {
		// 先立牌子：下载 goroutine 每轮都会看这个标记，看到就退场，
		// 否则它后面还会把刚删掉的文件重新写回去。
		t.mu.Lock()
		t.removed = true
		ids = append(ids, t.rec.ChapterIDs...)
		t.mu.Unlock()
		t.once.Do(func() { close(t.cancel) })
		// 等它真的退出（worker 是容量 1 的信号量，拿得到说明它跑完了）。
		// 最多等 3 秒，超时也继续删，剩下的残件下次删/Prune 会收拾。
		select {
		case worker <- struct{}{}:
			<-worker
		case <-time.After(3 * time.Second):
		}
	} else {
		// 索引文件还在、内存里没有（重启后第一次删），章节顺序只能从索引里读
		if rec, err := loadRecord(bookID); err == nil {
			ids = append(ids, rec.ChapterIDs...)
		}
		if len(ids) == 0 {
			// 没有下载任务、只有阅读缓存的漫画：删掉它本地已缓存的章节
			ids = append(ids, cachedComicChapterIDs(bookID)...)
		}
	}

	for _, id := range ids {
		if data, hit := chapters.CachedData(id); hit {
			for _, img := range data.Images {
				for _, quality := range []string{"high", "low"} {
					if cacheID := chapters.ImageCacheID(img, quality); cacheID != "" {
						chapters.DropImage(cacheID)
					}
				}
			}
		}
		chapters.Reset(id)
	}

	if err := os.Remove(indexPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(legacyIndexPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(filepath.Dir(indexPath(bookID)))
	if err := os.Remove(catalogPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(legacyCatalogPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(CoverFile(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(legacyCoverPath(bookID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(catalogDir())
	_ = os.Remove(coverDir())
	return dramaErr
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
	for videoID := range mappedDramaEpisodes() {
		out[videoID] = struct{}{}
	}
	for _, entry := range cachedComicEntries() {
		for _, id := range entry.chapterIDs {
			out[id] = struct{}{}
		}
	}
	return out
}
