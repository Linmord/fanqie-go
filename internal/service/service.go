// Package service 汇集番茄的业务动作，供 MCP 与 WebSocket 两条适配层共用。
// 这里只做参数归一与结果整形，不感知传输格式；凭据一律不出现在返回值里。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/audiodrm"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/store"
	"fanqie-go/internal/webapi"
)

// Service 持有可复用的客户端实例（appapi 内部有节流与设备状态，必须复用同一份）。
type Service struct {
	api *appapi.AppApi
	// narrationAPI 仅用于替换真人主播响应来源；生产环境始终为 nil。
	narrationAPI        audioNarrationProvider
	audioInfoAPI        audioPlayInfoProvider
	narrationCatalogAPI interface {
		NarrationCatalog(abookID string) ([]appapi.NarrationEpisode, error)
	}
	prepareAudio func(itemID, toneID, srcURL, key string, logf func(string, ...any)) (string, error)
	audioPrepMu  sync.Mutex
	audioPreps   map[string]*audioPrepCall
	preheatMu    sync.Mutex
	preheatQueue []string
	preheatDoing map[string]bool
	preheating   bool
	// detailCache 缓存详情结果：书架/历史一次要对几十本书补详情，
	// 每次都打 App 接口会撞上 6 秒节流，一本就要等好几秒。
	detailMu    sync.Mutex
	detailCache map[string]detailEntry
	// audioEditionCache 记录「正文版 → 有声版」的搜索结果。详情接口不返回
	// 这层关系，只能按书名再搜一次；书架/历史一次补几十本详情时不能每次都搜。
	audioMu             sync.Mutex
	audioEditionCache   map[string]audioEditionEntry
	audioOriginCache    map[string]audioOriginEntry
	dramaDownloadMu     sync.Mutex
	dramaDownloads      map[string]dramaDownloadState
	dramaQueueOnce      sync.Once
	dramaRunSeq         uint64
	dramaDownloadQueue  chan dramaDownloadQueueItem
	dramaTranscodeQueue chan dramaDownloadQueueItem
	dramaPrepMu         sync.Mutex
	dramaPrep           map[string]dramaPrepState
	dramaPrepCalls      map[string]*dramaPrepCall
	dramaWarmOnce       sync.Once
	dramaWarmQueue      chan dramaWarmTask
	dramaWarmMu         sync.Mutex
	dramaWarmQueued     map[string]bool
	dramaWarmRunMu      sync.Mutex
	dramaWarmRunning    map[string]bool
	dramaWarmHookMu     sync.RWMutex
	dramaWarmHook       func(videoID, quality string, src webapi.DramaSource)
	dramaSourceFetch    func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error)
	dramaDownloadOnce   func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error)
	dramaTranscodeOnce  func(dir, encPath string, src dramavid.Source, logf func(string, ...any), progress func(percent int, bytes, total int64)) (string, error)
	dramaEnrichMu       sync.Mutex
	dramaEnrichTried    map[string]bool
	dramaEnrichPending  int
	msgCacheMu          sync.Mutex
	msgCenterCache      *messageCenterCacheEntry
	convInfoMu          sync.Mutex
	convInfoCache       map[string]convInfoCacheEntry
	topicMetaMu         sync.Mutex
	topicMetaCache      map[string]communityTopicMeta
}

type audioNarrationProvider interface {
	AudioNarration(bookID, itemID, abookID string) (any, error)
	NarrationScript(abookID, itemID string) (appapi.Chapter, error)
	NarrationCues(abookID, itemID string) ([]appapi.NarrationCue, error)
}

type audioPlayInfoProvider interface {
	AudioPlayInfo(itemID, toneID string) (any, error)
}

type audioPrepCall struct {
	wg   sync.WaitGroup
	path string
	err  error
}

// 详情缓存有效期：书名封面这类信息变动很慢，10 分钟足够，
// 太长会在改书名后一直显示旧的，太短又压不住书架/历史的重复拉取。
const detailCacheTTL = 10 * time.Minute

// 缓存条目上限，防止长时间开着把内存撑大（历史 500 本也只会用到几百条）。
const detailCacheMax = 2000

// 有声版关系变动很慢，缓存久一点；空结果也缓存，避免没有有声版的书反复搜。
const audioEditionTTL = 24 * time.Hour
const audioOriginTTL = 24 * time.Hour

type detailEntry struct {
	book any
	at   time.Time
}

type audioEditionEntry struct {
	id string
	at time.Time
}

type audioOriginEntry struct {
	origin appapi.AudioOrigin
	at     time.Time
}

// New 创建业务门面。
func New() *Service {
	s := &Service{
		api:                 appapi.New(),
		detailCache:         make(map[string]detailEntry),
		audioEditionCache:   make(map[string]audioEditionEntry),
		audioOriginCache:    make(map[string]audioOriginEntry),
		dramaDownloads:      make(map[string]dramaDownloadState),
		dramaDownloadQueue:  make(chan dramaDownloadQueueItem, 2048),
		dramaTranscodeQueue: make(chan dramaDownloadQueueItem, 2048),
		dramaPrep:           make(map[string]dramaPrepState),
		dramaEnrichTried:    make(map[string]bool),
	}
	s.api.SetDeviceChangeHandler(func(device appapi.Device) {
		accountID := account.CurrentAccountID()
		if accountID == "" {
			return
		}
		_ = account.BindDevice(accountID, device.DeviceID)
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(device))
	})
	return s
}

// API 暴露底层 App 客户端：正文缓存（chapters）要与网关共用同一个实例，
// 否则会重复注册设备、各走一套节流。
func (s *Service) API() *appapi.AppApi { return s.api }

// BookList 兼容两种形状：裸数组，以及 {books:[...]} 包装。
func BookList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		if arr, ok := t["books"].([]any); ok {
			return arr
		}
	}
	return nil
}

// Search 搜索书籍（page 从 0 开始），优先走 App 接口；网页端已不再服务端渲染
// 搜索结果，仅在第 0 页兜底。第 2 页起 App 无结果时返回空页，避免把网页第 1 页
// 的内容当作第 N 页重复追加。
func (s *Service) Search(query string, page int64) (any, error) {
	q := strings.TrimSpace(query)
	if page < 0 {
		page = 0
	}
	if q == "" {
		return nil, errors.New("query 不能为空")
	}
	v, err := s.api.SearchBooks(q, page)
	if err == nil {
		if books := BookList(v); len(books) > 0 {
			books = mergeAudioEditions(books)
			s.enrichComicCandidates(books)
			out := map[string]any{
				"source":  "app",
				"count":   len(books),
				"books":   books,
				"total":   len(books),
				"hasMore": len(books) >= 10,
				"page":    page,
			}
			if m, ok := v.(map[string]any); ok {
				if total, ok := m["total"]; ok && total != nil {
					out["total"] = total
				}
				if hasMore, ok := m["hasMore"].(bool); ok {
					out["hasMore"] = hasMore
				}
			}
			return out, nil
		}
		if page > 0 {
			return map[string]any{
				"source": "app", "count": 0, "books": []any{},
				"total": 0, "hasMore": false, "page": page,
			}, nil
		}
	}
	if page > 0 {
		return map[string]any{
			"source": "app", "count": 0, "books": []any{},
			"total": 0, "hasMore": false, "page": page,
			"note": "APP 搜索暂不可用",
		}, nil
	}
	web, _ := webapi.Search(q, page)
	webMap, _ := web.(map[string]any)
	books := []any{}
	total := any(0)
	if webMap != nil {
		if b, ok := webMap["books"].([]any); ok {
			books = b
		}
		if t, ok := webMap["total"]; ok && t != nil {
			total = t
		}
	}
	return map[string]any{
		"source":  "web",
		"books":   books,
		"total":   total,
		"hasMore": false,
		"page":    page,
		"result":  web,
		"note":    "APP 搜索未命中，以下是网页端兜底结果",
	}, nil
}

// mergeAudioEditions 把同名有声版合并回正文版。
//
// 搜索「Re：从零开始的异世界生活」时，上游会同时返回普通正文版和
// book_type=1 的有声版。有声版没有目录、字数为 0，点进去读不了正文；
// 但正文版本身支持听书。这里给正文版补 audio 标记并去掉有声版，
// 搜索里的「听书」结果就会落回小说正文。
func mergeAudioEditions(books []any) []any {
	textByTitle := make(map[string]map[string]any)
	for _, raw := range books {
		m, ok := raw.(map[string]any)
		if !ok || m["audio"] == true || fcutil.Num(m["wordCount"]) <= 0 {
			continue
		}
		key := searchTitleKey(fcutil.StrOf(m["title"]))
		if key == "" {
			continue
		}
		if prev := textByTitle[key]; prev == nil || fcutil.Num(m["wordCount"]) > fcutil.Num(prev["wordCount"]) {
			textByTitle[key] = m
		}
	}
	if len(textByTitle) == 0 {
		return books
	}
	drop := make(map[string]bool)
	for _, raw := range books {
		m, ok := raw.(map[string]any)
		if !ok || m["audio"] != true {
			continue
		}
		text := textByTitle[searchTitleKey(fcutil.StrOf(m["title"]))]
		if text == nil {
			continue
		}
		// 同名不同作者（例如同名网文）不合并，避免把别人的有声版挂到正文上。
		a, b := primaryAuthorKey(fcutil.StrOf(m["author"])), primaryAuthorKey(fcutil.StrOf(text["author"]))
		if a != "" && b != "" && a != b {
			continue
		}
		text["audio"] = true
		if fcutil.StrOf(text["audioBookId"]) == "" {
			text["audioBookId"] = fcutil.StrOf(m["id"])
		}
		drop[fcutil.StrOf(m["id"])] = true
	}
	if len(drop) == 0 {
		return books
	}
	out := make([]any, 0, len(books)-len(drop))
	for _, raw := range books {
		if m, ok := raw.(map[string]any); ok && drop[fcutil.StrOf(m["id"])] {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// primaryAuthorKey 取第一作者做同名书合并判据。有声版的 author 常写成
// 「长月达平（主播：空格键，狩生崎）」，正文版则是「长月达平，大塚真一郎，黄敏贤」，
// 全串比较会把同一本书拆成两条；只比第一作者既能把有声版挂回正文，又不会
// 把同名不同作者的书误合并。
func primaryAuthorKey(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "，,、;；/（("); i >= 0 {
		s = s[:i]
	}
	return searchTitleKey(s)
}

// searchTitleKey 只保留文字和数字，忽略全角/半角标点、空格和大小写差异。
func searchTitleKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// comicCandidateWorkers 搜索回填详情时的并发上限。搜索一次最多 10 条，
// 候选通常只有一两条；限并发是为了不把 App 接口的节流队列挤爆。
const comicCandidateWorkers = 3

// enrichComicCandidates 搜索列表只有 genre 能提示漫画，必须再用详情严格复核。
// 详情失败就静默保留普通书目，不影响搜索结果本身；最后统一删掉内部候选标记。
func (s *Service) enrichComicCandidates(books []any) {
	candidates := make([]map[string]any, 0, len(books))
	for _, raw := range books {
		m, ok := raw.(map[string]any)
		if !ok || m["comicCandidate"] != true {
			continue
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		return
	}
	sem := make(chan struct{}, comicCandidateWorkers)
	var wg sync.WaitGroup
	for _, entry := range candidates {
		id := fcutil.StrOf(entry["id"])
		if id == "" {
			continue
		}
		wg.Add(1)
		go func(entry map[string]any, id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			detail, err := s.BookDetailCached(id)
			if err != nil {
				return
			}
			applyComicDetail(entry, detail)
		}(entry, id)
	}
	wg.Wait()
	for _, entry := range candidates {
		delete(entry, "comicCandidate")
	}
}

// applyComicDetail 把详情里的漫画结论回填到搜索条目。
// 详情明确为非漫画时必须清掉旧值：搜索列表可能命中过漫画候选或旧缓存，
// 留着的 comic/comicLayout 会让图文读物被阅读器当成漫画。
func applyComicDetail(entry map[string]any, detail any) {
	d, ok := detail.(map[string]any)
	if !ok {
		return
	}
	if d["comic"] != true && !appapi.IsComicInfoStrict(d) {
		delete(entry, "comic")
		delete(entry, "comicLayout")
		return
	}
	entry["comic"] = true
	layout := fcutil.StrOf(d["comicLayout"])
	if layout == "" {
		layout = appapi.ComicLayout(d)
	}
	if layout != "" {
		entry["comicLayout"] = layout
	}
}

// enrichShelfComicCandidates 复核书架条目里的漫画候选。
//
// 云书架书目来自 /api/bookshelf/multidetail，它只给 genre、不给 comic_book_type；
// genre=1 是可靠候选，但必须再用 App 详情确认，否则带插图的出版小说会被误标漫画。
// limit<=0 表示只清理内部标记、不查详情（历史动辄几百本，不能同步等几十秒）。
func (s *Service) enrichShelfComicCandidates(items []any, limit int) {
	type candidate struct {
		book map[string]any
		id   string
	}
	all := make([]candidate, 0, 8)
	for _, it := range items {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		book, ok := item["book"].(map[string]any)
		if !ok {
			continue
		}
		if book["comicCandidate"] == true {
			all = append(all, candidate{book: book, id: fcutil.StrOf(book["id"])})
		}
	}
	work := all
	if limit > 0 && len(work) > limit {
		work = work[:limit]
	}
	checked := make(map[string]bool, len(work))
	sem := make(chan struct{}, comicCandidateWorkers)
	var wg sync.WaitGroup
	for _, c := range work {
		if c.id == "" {
			continue
		}
		checked[c.id] = true
		wg.Add(1)
		go func(book map[string]any, id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			detail, err := s.BookDetailCached(id)
			if err != nil {
				return
			}
			applyComicDetail(book, detail)
			if book["comic"] != true {
				book["comic"] = false
			}
		}(c.book, c.id)
	}
	wg.Wait()
	for _, c := range all {
		// 超出复核预算的条目保留候选标记，前端先按「漫」展示；
		// 下次进入详情/书架复核后再落定，避免历史里的漫画永久丢角标。
		if checked[c.id] {
			delete(c.book, "comicCandidate")
		}
	}
}

// BookDetail 取书籍详情。
func (s *Service) BookDetail(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	return s.BookDetailCached(id)
}

// BookDetailCached 带 TTL 缓存的详情：返回上一次结果，0 次网络请求。
// 书架、历史、离线这些一次要几十本的场景都走这条；单本详情页也走它，
// 改书名最多滞后 10 分钟，比每次等 6 秒节流划算。
func (s *Service) BookDetailCached(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	if book, ok := s.cachedDetail(id); ok {
		return book, nil
	}
	// 网页详情页 2026-11-30 起整站返回空响应，改走 App 签名通道。
	info, err := s.api.BookInfo(id)
	if err != nil {
		return nil, fmt.Errorf("取详情失败: %w", err)
	}
	book := appapi.NormalizeBook(info)
	if book == nil {
		return nil, errors.New("未取到该书详情，请确认 book_id")
	}
	// 详情接口的 related_audio_book_id 实测恒为 0（Re:Zero 也一样），只有
	// latest_listen_item_id 能提示本书存在有声版。命中提示时按书名搜一次，
	// 把有声版 id 写回 audioBookId，前端才能列出真人主播音色并走主播时间轴。
	if audioID := s.detailAudioEdition(book); audioID != "" {
		book["audio"] = true
		book["audioBookId"] = audioID
	}
	s.storeDetail(id, book)
	return book, nil
}

func (s *Service) detailAudioEdition(book map[string]any) string {
	if book["audio"] == true || fcutil.Num(book["wordCount"]) <= 0 {
		return ""
	}
	bookID := fcutil.StrOf(book["id"])
	// 有声版目前集中在出版书（genre=6）：网文搜索上游不返回 book_type=1。
	// 不收窄范围的话，书架几十本网文每本都要多打一次搜索。
	if bookID == "" || fcutil.StrOf(book["genre"]) != "6" {
		return ""
	}
	s.audioMu.Lock()
	if e, ok := s.audioEditionCache[bookID]; ok && time.Since(e.at) < audioEditionTTL {
		s.audioMu.Unlock()
		return e.id
	}
	s.audioMu.Unlock()

	title := fcutil.StrOf(book["title"])
	if title == "" {
		return ""
	}
	res, err := s.api.SearchBooks(title, 0)
	if err != nil {
		log.Printf("查找有声版失败 book=%s title=%q: %v", bookID, title, err)
		return ""
	}
	found := pickAudioEdition(book, BookList(res))
	s.audioMu.Lock()
	if s.audioEditionCache == nil {
		s.audioEditionCache = make(map[string]audioEditionEntry)
	}
	if len(s.audioEditionCache) >= detailCacheMax {
		s.audioEditionCache = make(map[string]audioEditionEntry)
	}
	s.audioEditionCache[bookID] = audioEditionEntry{id: found, at: time.Now()}
	s.audioMu.Unlock()
	return found
}

// AudioOrigin 把听书与它的原小说正文互相关联。
// 榜单里的有声书点开后要直接进原小说目录 + 全屏口播稿，需要这里先解析出正文 id。
func (s *Service) AudioOrigin(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	s.audioMu.Lock()
	if e, ok := s.audioOriginCache[id]; ok && time.Since(e.at) < audioOriginTTL {
		s.audioMu.Unlock()
		return e.origin, nil
	}
	s.audioMu.Unlock()
	origin, err := s.api.AudioOrigin(id)
	if err != nil {
		return nil, err
	}
	s.audioMu.Lock()
	if s.audioOriginCache == nil {
		s.audioOriginCache = make(map[string]audioOriginEntry)
	}
	if len(s.audioOriginCache) >= detailCacheMax {
		s.audioOriginCache = make(map[string]audioOriginEntry)
	}
	s.audioOriginCache[id] = audioOriginEntry{origin: origin, at: time.Now()}
	s.audioMu.Unlock()
	return origin, nil
}

// pickAudioEdition 从搜索结果里挑同名同作者的有声版。有声版的 author 常带
// 「（主播：…）」，所以作者只比第一作者，和 mergeAudioEditions 保持一致。
func pickAudioEdition(book map[string]any, candidates []any) string {
	titleKey := searchTitleKey(fcutil.StrOf(book["title"]))
	bookID := fcutil.StrOf(book["id"])
	authorKey := primaryAuthorKey(fcutil.StrOf(book["author"]))
	if titleKey == "" {
		return ""
	}
	for _, raw := range candidates {
		m, ok := raw.(map[string]any)
		if !ok || m["audio"] != true {
			continue
		}
		id := fcutil.StrOf(m["id"])
		if id == "" || id == bookID || searchTitleKey(fcutil.StrOf(m["title"])) != titleKey {
			continue
		}
		a := primaryAuthorKey(fcutil.StrOf(m["author"]))
		if authorKey != "" && a != "" && a != authorKey {
			continue
		}
		return id
	}
	return ""
}

func (s *Service) cachedDetail(id string) (any, bool) {
	s.detailMu.Lock()
	defer s.detailMu.Unlock()
	e, ok := s.detailCache[id]
	if !ok || time.Since(e.at) > detailCacheTTL {
		return nil, false
	}
	return e.book, true
}

func (s *Service) storeDetail(id string, book any) {
	s.detailMu.Lock()
	defer s.detailMu.Unlock()
	if s.detailCache == nil {
		s.detailCache = make(map[string]detailEntry)
	}
	// 满了直接清空重来：比维护 LRU 简单，条目都是可再生的小对象
	if len(s.detailCache) >= detailCacheMax {
		s.detailCache = make(map[string]detailEntry)
	}
	s.detailCache[id] = detailEntry{book: book, at: time.Now()}
}

// 目录分页默认值与上限。
const (
	DefaultChapterLimit = 100
	MaxChapterLimit     = 1000
)

// Chapters 取章节目录并分页：长书可达数百章，整份返回会撑爆客户端上下文。
func (s *Service) Chapters(bookID string, offset, limit int) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	// 同理：目录也走 App 通道，一次拿全量章节。
	raw, err := s.api.Catalog(id)
	if err != nil {
		return nil, fmt.Errorf("取目录失败: %w", err)
	}
	all := appapi.NormalizeCatalog(id, raw)
	if len(all) == 0 {
		return nil, errors.New("目录为空，请确认 book_id")
	}
	if limit <= 0 {
		limit = DefaultChapterLimit
	}
	if limit > MaxChapterLimit {
		limit = MaxChapterLimit
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	out := map[string]any{
		"total":    len(all),
		"offset":   offset,
		"count":    end - offset,
		"chapters": all[offset:end],
	}
	if end < len(all) {
		out["note"] = fmt.Sprintf("还有 %d 章未返回，用 offset=%d 继续", len(all)-end, end)
	}
	return out, nil
}

// ChapterContent 取正文、解密并分段。para_idx 是段评定位用的原始 idx，没有时为 -1。
func (s *Service) ChapterContent(itemID, bookID string) (any, error) {
	iid := strings.TrimSpace(itemID)
	if iid == "" {
		return nil, errors.New("item_id 不能为空")
	}
	m, err := s.api.FetchChapters([]string{iid}, strings.TrimSpace(bookID), 2)
	if err != nil {
		return nil, fmt.Errorf("拉取正文失败: %w", err)
	}
	raw, ok := m[iid]
	if !ok {
		return nil, errors.New("服务器未返回该章节，可能是付费章或需要登录")
	}
	ch := appapi.ParseChapterXhtml(raw)
	// 漫画章只有图片没有段落，不能按段落数判空
	if len(ch.Paragraphs) == 0 && len(ch.Images) == 0 {
		return nil, errors.New("正文解析为空，章节可能不是正文结构")
	}
	return map[string]any{
		"item_id":    iid,
		"paragraphs": ch.Paragraphs,
		"para_idx":   ch.ParaIdx,
		"images":     ch.Images,
		"count":      len(ch.Paragraphs),
		"comic":      len(ch.Images) > 0,
	}, nil
}

// Bookshelf 读取本地书架。
func (s *Service) Bookshelf() any { return store.GetBookshelf() }

// CloudShelf 读取番茄账号的云书架（需登录），只取书籍本身。
func (s *Service) CloudShelf() (any, error) {
	items, err := s.mergedCloudShelf()
	if err != nil {
		return nil, err
	}
	s.enrichShelfComicCandidates(items, 4)
	books := make([]any, 0, len(items))
	for _, it := range items {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := item["book"].(map[string]any); ok {
			books = append(books, b)
		}
	}
	// items 保留每本书的云端进度（lastReadChapterId / progress / updatedAt），首页的「继续阅读」要用
	return map[string]any{
		"source": "cloud",
		"count":  len(books),
		"books":  books,
		"items":  items,
	}, nil
}

// mergedCloudShelf 把小说书架与视频书架（短剧收藏）并在一起。
// 视频书架是短剧收藏的唯一正确来源；旧版本把 series_id 当普通书加进小说书架，
// 这些污染条目会以视频流地址显示成正文，因此同 ID 的小说条目一律先剔除。
func (s *Service) mergedCloudShelf() ([]any, error) {
	type novelResult struct {
		items []any
		err   error
	}
	type videoResult struct {
		items []any
		err   error
	}
	novels := make(chan novelResult, 1)
	videos := make(chan videoResult, 1)
	go func() {
		v, err := account.GetCloudShelf()
		items, _ := v.([]any)
		novels <- novelResult{items: items, err: err}
	}()
	go func() {
		items, err := s.videoShelfItems()
		videos <- videoResult{items: items, err: err}
	}()
	novel := <-novels
	video := <-videos
	if novel.err != nil {
		return nil, novel.err
	}
	if video.err != nil {
		log.Printf("短剧书架拉取失败，仅返回小说书架: %v", video.err)
	}
	return mergeShelfItems(novel.items, video.items), nil
}

// mergeShelfItems 合并小说书架与视频书架。
// 小说书架里任何带短剧特征的条目都是旧版错误收藏留下的污染数据：
// 它们可能是已取消收藏的短剧，视频书架里已经找不到同 ID，因此不能只按
// 当前视频书架 ID 过滤，必须按条目自身的 drama/seriesId/episodeCount 一律剔除。
func mergeShelfItems(items, videos []any) []any {
	dramaIDs := make(map[string]bool, len(videos))
	for _, it := range videos {
		if b, ok := itemBook(it); ok {
			dramaIDs[fcutil.StrOf(b["id"])] = true
		}
	}
	out := make([]any, 0, len(items)+len(videos))
	for _, it := range items {
		if b, ok := itemBook(it); ok {
			if fcutil.Truthy(b["drama"]) || fcutil.StrOf(b["seriesId"]) != "" || fcutil.Num(b["episodeCount"]) > 0 {
				continue
			}
			if dramaIDs[fcutil.StrOf(b["id"])] {
				continue
			}
		}
		out = append(out, it)
	}
	out = append(out, videos...)
	return out
}

// videoShelfItems 把视频书架整形成与小说书架一致的 BookshelfItem 形状。
func (s *Service) videoShelfItems() ([]any, error) {
	cookie := account.GetCookieHeader()
	if strings.TrimSpace(cookie) == "" {
		return nil, errors.New("未登录番茄账号")
	}
	uid := ""
	if user, ok := account.GetUser().(map[string]any); ok {
		uid = fcutil.StrOf(user["id"])
	}
	rows, err := s.api.VideoShelf(cookie, uid)
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(rows))
	for _, r := range rows {
		ms := r.UpdateMs
		if ms <= 0 {
			ms = r.CollectMs
		}
		stamp := time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00")
		status := "连载中"
		if r.Status == 2 {
			status = "已完结"
		}
		category := r.Category
		if category == "" {
			category = "短剧"
		}
		book := map[string]any{
			"id":            r.SeriesID,
			"title":         r.Title,
			"author":        "",
			"cover":         r.Cover,
			"description":   r.Intro,
			"category":      category,
			"wordCount":     0,
			"status":        status,
			"latestChapter": "",
			"drama":         true,
			"seriesId":      r.SeriesID,
			"vid":           r.Vid,
			"episodeCount":  r.EpisodeCount,
		}
		out = append(out, map[string]any{
			"book":                 book,
			"lastReadChapterId":    "",
			"lastReadChapterTitle": "",
			"progress":             0,
			"addedAt":              stamp,
			"updatedAt":            stamp,
		})
	}
	// 收藏时间不是观看时间：用短剧观看历史把进度、当前集和最近观看时间覆盖上去。
	if watch, werr := account.GetVideoWatchHistory(); werr == nil {
		applyVideoWatchProgress(out, watch)
	}
	return out, nil
}

// applyVideoWatchProgress 把短剧观看历史按 seriesId 覆盖到视频书架条目上。
// 书架条目自己的标题/封面/简介更完整，只合并观看进度相关字段。
func applyVideoWatchProgress(items, watch []any) {
	byID := make(map[string]any, len(watch))
	for _, it := range watch {
		if b, ok := itemBook(it); ok {
			byID[fcutil.StrOf(b["id"])] = it
		}
	}
	for _, it := range items {
		b, ok := itemBook(it)
		if !ok {
			continue
		}
		id := fcutil.StrOf(b["seriesId"])
		if id == "" {
			id = fcutil.StrOf(b["id"])
		}
		w, ok := byID[id].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{
			"lastReadChapterId", "lastReadChapterTitle", "progress",
			"videoIndex", "videoPositionMs", "videoDurationMs", "videoCumulativeMs",
		} {
			if v, ok := w[key]; ok {
				it.(map[string]any)[key] = v
			}
		}
		if wb, ok := w["book"].(map[string]any); ok {
			if v := fcutil.StrOf(wb["vid"]); v != "" {
				b["vid"] = v
			}
			if fcutil.Num(b["episodeCount"]) <= 0 && fcutil.Num(wb["episodeCount"]) > 0 {
				b["episodeCount"] = wb["episodeCount"]
			}
		}
		if stamp := fcutil.StrOf(w["updatedAt"]); stamp > fcutil.StrOf(it.(map[string]any)["updatedAt"]) {
			it.(map[string]any)["updatedAt"] = stamp
		}
	}
}

// AddVideoToShelf 收藏短剧到视频书架（不能走小说书架的 add）。
func (s *Service) AddVideoToShelf(seriesID string) error {
	// 旧版把短剧 series_id 当作普通书加进了小说书架，留下同 ID 的污染条目。
	// 先清掉它再收藏到视频书架，保证短剧只有视频书架这一条来源。
	_ = account.RemoveFromCloudShelf(seriesID)
	return s.api.VideoShelfUpdate(account.GetCookieHeader(), currentUserID(), seriesID, false)
}

// RemoveVideoFromShelf 从视频书架取消收藏短剧。
func (s *Service) RemoveVideoFromShelf(seriesID string) error {
	if err := s.api.VideoShelfUpdate(account.GetCookieHeader(), currentUserID(), seriesID, true); err != nil {
		return err
	}
	// 取消收藏后，旧版留在小说书架里的污染条目会重新露出来，必须一并清掉。
	_ = account.RemoveFromCloudShelf(seriesID)
	return nil
}

func currentUserID() string {
	if user, ok := account.GetUser().(map[string]any); ok {
		return fcutil.StrOf(user["id"])
	}
	return ""
}

// History 返回阅读历史：以 /reading/bookapi/read_history/list 为主干（番茄 App「历史」
// 页用的就是这个，500 条一页可真翻页，且包含只点开过书封页、没读正文的书），
// 再并上云书架里从没打开过的书。多数历史书并不在书架里，只读云书架会漏掉大半。
func (s *Service) History() (any, error) {
	hist, err := account.GetReadHistory()
	if err != nil {
		return nil, err
	}
	items, _ := hist.([]any)
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if b, ok := itemBook(it); ok {
			seen[fcutil.StrOf(b["id"])] = true
		}
	}

	// 云书架补漏：加到书架但从没打开过的书，read_history 里不会有记录。
	if shelf, serr := s.mergedCloudShelf(); serr == nil {
		for _, it := range shelf {
			b, ok := itemBook(it)
			if !ok || !fcutil.Truthy(b["id"]) || seen[fcutil.StrOf(b["id"])] {
				continue
			}
			// 没有 lastReadChapterId 的书也带上：前端会把这类条目的章节行渲染成
			// 「书封页」占位，与番茄 App 的历史页保持一致。
			seen[fcutil.StrOf(b["id"])] = true
			items = append(items, it)
		}
	}
	// 历史条数太多，不能在这里逐本查 App 详情；只清掉内部候选标记。
	s.enrichShelfComicCandidates(items, 0)

	out := make([]any, 0, len(items))
	for _, it := range items {
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return cloudUpdatedAt(out[i]) > cloudUpdatedAt(out[j])
	})
	return map[string]any{
		"source": "cloud-progress",
		"count":  len(out),
		"items":  out,
	}, nil
}

func itemBook(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	b, ok := m["book"].(map[string]any)
	return b, ok
}

func mgetStr(v any, key string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return fcutil.StrOf(m[key])
}

func cloudUpdatedAt(item any) string {
	m, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	if v, ok := m["updatedAt"].(string); ok && v != "" {
		return v
	}
	if v, ok := m["readAt"].(string); ok {
		return v
	}
	return ""
}

// ---- 段评 / 章评（Rust 版 comment_* 那组命令的对应实现）----

// CommentStats 段落评论数：{段落 idx: 数量}，只返回有评论的段。
func (s *Service) CommentStats(itemID string) (any, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return nil, errors.New("item_id 不能为空")
	}
	v, err := s.api.CommentStats(id, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取段评数量失败: %w", err)
	}
	return v, nil
}

// CommentList 取某段的评论列表；sort 1 热门、3 最新，cursor 传空表示第一页。
func (s *Service) CommentList(itemID, bookID string, paraIndex int64, cursor string, sort int64) (any, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return nil, errors.New("item_id 不能为空")
	}
	if sort != 3 {
		sort = 1
	}
	v, err := s.api.CommentList(id, strings.TrimSpace(bookID), paraIndex, cursor, sort, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取评论失败: %w", err)
	}
	return v, nil
}

// BookReviews 书评列表（只读）；sort 支持 all/latest/likes/long，未知值回退全部。
// 7.5.1 真包抓包确认：all=sort1+fold_type1；latest=sort3+fold_type0；
// likes 无 sort、business_param.tag_id=888273007；long 无 sort、tag_id=-5888420563323975634。
func (s *Service) BookReviews(bookID, sort, cursor string, count int64) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	v, err := s.api.BookReviewsBySort(id, strings.TrimSpace(cursor), sort, count, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取书评失败: %w", err)
	}
	return v, nil
}

func bookReviewSortValue(sort string) int64 {
	switch strings.ToLower(strings.TrimSpace(sort)) {
	case "latest", "new", "time", "time_desc", "3":
		return 3
	default:
		return 1
	}
}

// BookReviewSummary 书评摘要：{score,total,scoreCount,dist:[],distAvailable:false}。
func (s *Service) BookReviewSummary(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	v, err := s.api.BookReviewSummary(id, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取书评摘要失败: %w", err)
	}
	return v, nil
}

// CommentReplies 楼中楼回复；cursor 传空表示第一页。
func (s *Service) CommentReplies(commentID, cursor string) (any, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return nil, errors.New("comment_id 不能为空")
	}
	v, err := s.api.CommentReplies(cid, cursor, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取回复失败: %w", err)
	}
	return v, nil
}

// CommentAdd 发段评；para_text 是这一段原文，服务端用来定位。
func (s *Service) CommentAdd(itemID, bookID string, paraIndex int64, paraText, text string) (any, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return nil, errors.New("item_id 不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("评论内容不能为空")
	}
	v, err := s.api.CommentAdd(id, strings.TrimSpace(bookID), paraIndex, paraText, text, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("发评论失败: %w", err)
	}
	return v, nil
}

// ReplyAdd 回复某条评论；toReplyID 只在回复楼中楼时给。
func (s *Service) ReplyAdd(itemID, bookID string, paraIndex int64, paraText, rootID, toUserID, text, toReplyID string) (any, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return nil, errors.New("item_id 不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("回复内容不能为空")
	}
	if strings.TrimSpace(rootID) == "" || strings.TrimSpace(toUserID) == "" {
		return nil, errors.New("root_id 与 to_user_id 都不能为空")
	}
	v, err := s.api.ReplyAdd(id, strings.TrimSpace(bookID), paraIndex, paraText, rootID, toUserID, text, toReplyID, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("回复失败: %w", err)
	}
	return v, nil
}

// CommentDigg 点赞 / 取消点赞；isReply 表示目标是回复而不是主评论。
func (s *Service) CommentDigg(bookID, id string, like, isReply bool, serviceID int64) (any, error) {
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(id) == "" {
		return nil, errors.New("book_id 与 id 都不能为空")
	}
	if err := s.api.CommentDigg(strings.TrimSpace(bookID), strings.TrimSpace(id), like, isReply, serviceID, account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("点赞失败: %w", err)
	}
	return map[string]any{"ok": true}, nil
}

// Emojis 评论可用表情。
func (s *Service) Emojis() (any, error) {
	v, err := webapi.GetEmojis()
	if err != nil {
		return nil, fmt.Errorf("取表情失败: %w", err)
	}
	return v, nil
}

// ---- 分类 / 排行 / 推荐（首页与书城用）----

// Categories 全部分类。
func (s *Service) Categories() (any, error) {
	v, err := webapi.GetCategories()
	if err != nil {
		return nil, fmt.Errorf("取分类失败: %w", err)
	}
	return v, nil
}

// DefaultRankID 排行榜默认分类（与 Rust 版 api_ranking 的缺省值一致）。
const DefaultRankID = "1_2_1141"

// Ranking 榜单；rankID 传空用默认榜单。
func (s *Service) Ranking(rankID string, page int64) (any, error) {
	id := strings.TrimSpace(rankID)
	if id == "" {
		id = DefaultRankID
	}
	if page < 0 {
		page = 0
	}
	v, err := webapi.GetRanking(id, page)
	if err != nil {
		return nil, fmt.Errorf("取榜单失败: %w", err)
	}
	return v, nil
}

// RankBoards 榜单目录：前端据此渲染 tab（名称与说明都来自这里，不在前端写死）。
func (s *Service) RankBoards() any { return webapi.GetRankBoards() }

// RankBoard 取一个榜单的书。limit 只对「换一批」这类随机榜生效。
// cell 榜走 App 签名通道（与 App 里看到的同一批个性化榜），巅峰榜与换一批走网页通道。
func (s *Service) RankBoard(id string, limit int64) (any, error) {
	v, err := webapi.GetRankBoard(s.api, strings.TrimSpace(id), limit, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取榜单失败: %w", err)
	}
	if m, ok := v.(map[string]any); ok {
		s.enrichComicCandidates(BookList(m["books"]))
	}
	return v, nil
}

func dramaPlayEpisodes(seriesID string, play map[string]any, fallbackTitle, fallbackCover string) map[string]offline.DramaMeta {
	seriesID = strings.TrimSpace(seriesID)
	if play == nil || seriesID == "" {
		return nil
	}
	title := strings.TrimSpace(fcutil.StrOf(play["title"]))
	if title == "" {
		title = strings.TrimSpace(fallbackTitle)
	}
	cover := strings.TrimSpace(fcutil.StrOf(play["cover"]))
	if cover == "" {
		cover = strings.TrimSpace(fallbackCover)
	}
	episodeCount := int(fcutil.Num(play["episodeCount"]))
	episodes, _ := play["episodes"].([]any)
	if episodeCount <= 0 {
		episodeCount = len(episodes)
	}
	out := make(map[string]offline.DramaMeta, len(episodes))
	maxIndex := 0
	for rawIndex, raw := range episodes {
		episode, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		videoID := strings.TrimSpace(fcutil.StrOf(episode["videoId"]))
		if videoID == "" {
			continue
		}
		index := int(fcutil.Num(episode["index"]))
		if index <= 0 {
			index = rawIndex + 1
		}
		if index > maxIndex {
			maxIndex = index
		}
		out[videoID] = offline.DramaMeta{
			SeriesID:     seriesID,
			Title:        title,
			Cover:        cover,
			EpisodeCount: episodeCount,
			Index:        index,
		}
	}
	if maxIndex > episodeCount {
		episodeCount = maxIndex
		for videoID, meta := range out {
			meta.EpisodeCount = episodeCount
			out[videoID] = meta
		}
	}
	return out
}

// DramaPlay 取一部短剧的分集列表和某一集的播放地址；videoID 为空时从第一集开始。
// quality 是播放器当前清晰度，用于后台排队预热下一集；为空时按接口默认档预热。
func (s *Service) DramaPlay(seriesID, videoID string, quality ...string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	q := ""
	if len(quality) > 0 {
		q = strings.TrimSpace(quality[0])
	}
	// 断网时优先走本地：manifest 里有分集表、磁盘上有成品就不必再等上游超时。
	if netstate.Offline() {
		if v, ok := s.offlineDramaPlay(seriesID, videoID, q); ok {
			return v, nil
		}
		if strings.TrimSpace(videoID) != "" {
			if _, ok := s.offlineDramaPlay(seriesID, "", q); ok {
				return nil, errDramaEpisodeOfflineMissing
			}
		}
	}
	v, err := webapi.GetDramaPlay(s.api, seriesID, videoID, account.GetCookieHeader())
	if err != nil {
		netstate.Note(err)
		if fallback, ok := s.offlineDramaPlay(seriesID, videoID, q); ok {
			return fallback, nil
		}
		if strings.TrimSpace(videoID) != "" {
			if _, ok := s.offlineDramaPlay(seriesID, "", q); ok {
				return nil, errDramaEpisodeOfflineMissing
			}
		}
		return nil, fmt.Errorf("取短剧失败: %w", err)
	}
	// 前端拿到地址马上就要播，先在后台把这一集转好，<video> 请求过来时多半已经命中成品。
	if m, ok := v.(map[string]any); ok {
		// 播放详情是旧下载文件反查剧集的唯一入口：拿到完整分集表后一次写入映射。
		s.rememberDramaEpisodes(dramaPlayEpisodes(seriesID, m, "", ""))
		if q == "" {
			q = fcutil.StrOf(m["defaultResolution"])
		}
		// 官网回退的明文 H.264 直接 Range 代理秒开，但轻预热仍可先缓存 moov，
		// 不再下载整集；CENC 源由后台 hook 预拉首个 block。
		s.warmDrama(m, q)
	}
	return v, nil
}

// DramaResolutions 取某一集可切换的清晰度列表；本地有元数据不出网，缺了才补拉 App 多档信息。
func (s *Service) DramaResolutions(videoID string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return nil, errors.New("video_id 不能为空")
	}
	if netstate.Offline() {
		if v, ok := s.offlineDramaResolutionsResult(videoID); ok {
			return v, nil
		}
	}
	v, err := webapi.GetDramaResolutions(s.api, videoID, account.GetCookieHeader())
	if err != nil {
		netstate.Note(err)
		if fallback, ok := s.offlineDramaResolutionsResult(videoID); ok {
			return fallback, nil
		}
		return nil, fmt.Errorf("取清晰度列表失败: %w", err)
	}
	return v, nil
}

// DramaRecommendations 取短剧详情页的「猜你喜欢」。
func (s *Service) DramaRecommendations(seriesID string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	v, err := webapi.GetDramaRecommendations(s.api, seriesID, account.GetCookieHeader())
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取短剧推荐失败: %w", err)
	}
	return v, nil
}

// DramaLike 给当前短剧分集点赞或取消点赞。
func (s *Service) DramaLike(videoID string, like bool) (any, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return nil, errors.New("video_id 不能为空")
	}
	if err := s.api.DramaLike(videoID, like, account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("短剧点赞失败: %w", err)
	}
	webapi.UpdateCachedDramaLike(videoID, like)
	return map[string]any{"videoId": videoID, "liked": like}, nil
}

// DramaDanmaku 取某一集的弹幕；startOffsetMS 是当前播放进度（毫秒），durationSec 是单集时长（秒）。
func (s *Service) DramaDanmaku(seriesID, videoID string, startOffsetMS, durationSec int64, cursor string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	videoID = strings.TrimSpace(videoID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if videoID == "" {
		return nil, errors.New("video_id 不能为空")
	}
	if !dramavid.ValidID(seriesID) {
		return nil, errors.New("series_id 格式不正确")
	}
	if !dramavid.ValidID(videoID) {
		return nil, errors.New("video_id 格式不正确")
	}
	if startOffsetMS < 0 {
		startOffsetMS = 0
	}
	if durationSec < 0 {
		durationSec = 0
	}

	v, err := s.api.DramaDanmaku(
		videoID,
		seriesID,
		startOffsetMS,
		durationSec*1000,
		strings.TrimSpace(cursor),
		account.GetCookieHeader(),
	)
	if err != nil {
		return nil, fmt.Errorf("取短剧弹幕失败: %w", err)
	}
	return v, nil
}

// DramaComments 取一部短剧的评论；channel=34 是 App 内评论列表，
// 33 是详情页外层列表，46 是评论板。一般用 34。
func (s *Service) DramaComments(seriesID string, count, channel int, cursor string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if !dramavid.ValidID(seriesID) {
		return nil, errors.New("series_id 格式不正确")
	}
	v, err := s.api.DramaComments(seriesID, count, channel, strings.TrimSpace(cursor), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取短剧评论失败: %w", err)
	}
	return v, nil
}

// warmDrama 后台预热当前集和下一集：一次性任务，失败只记日志，不影响这次返回。
// 下一集也备好是为了连播——播完一集切过去不用重新等转码。
// DramaCommentFeed 取短剧评论。kind: "series" 剧评 / "ep" 集评。
// 剧评挂 series_id（source=1,type=2,group=1,ch=34）；
// 集评挂 vid（source=4,type=4,group=30,ch=50），后者是 App 里
// 「第一集评论 289」的真实来源，四个枚举缺一不可。
func (s *Service) DramaCommentFeed(targetID, kind string, count int, cursor string) (any, error) {
	id := strings.TrimSpace(targetID)
	if id == "" {
		return nil, errors.New("目标 ID 不能为空")
	}
	if !dramavid.ValidID(id) {
		return nil, errors.New("目标 ID 格式不正确")
	}
	if count <= 0 || count > 100 {
		count = 100
	}
	// 剧评列表：App 实抓 server_channel=4（34 也能回但条数不同）；集评仍是 50。
	source, ctype, gtype, channel := 1, 2, 1, 4
	if kind == "ep" {
		source, ctype, gtype, channel = 4, 4, 30, 50
	}
	return retryCommentFetch(func() (string, error) {
		return s.api.RawComments(id, source, ctype, gtype, channel, count, strings.TrimSpace(cursor), account.GetCookieHeader())
	}, "data_list", "comment_list", "comments", "list", "item_list")
}

// DramaProbe 轻量探活：这部短剧到底能不能打开。
// 只读短剧详情（自带 TTL 缓存），不取播放地址、不预热、不触发转码，
// 正文里的「剧」入口先问它，避免没有改编剧的书点进去报 101121。
func (s *Service) DramaProbe(seriesID string) (any, error) {
	sid := strings.TrimSpace(seriesID)
	if sid == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if !dramavid.ValidID(sid) {
		return nil, errors.New("series_id 格式不正确")
	}
	v, err := webapi.DramaSeriesInfo(s.api, sid, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("探活短剧失败: %w", err)
	}
	return v, nil
}

// DramaProbeBatch 批量探活改编剧，供目录页「其他改编」一次取全。
func (s *Service) DramaProbeBatch(seriesIDs []string) (any, error) {
	ids := make([]string, 0, len(seriesIDs))
	for _, raw := range seriesIDs {
		id := strings.TrimSpace(raw)
		if id == "" || !dramavid.ValidID(id) {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return map[string]any{}, nil
	}
	infos, err := webapi.DramaSeriesInfoBatch(s.api, ids, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("批量探活短剧失败: %w", err)
	}
	return infos, nil
}

// DramaSeasons 取一部短剧所属合集的多季列表（含无原著短剧）。
func (s *Service) DramaSeasons(seriesID string) (any, error) {
	sid := strings.TrimSpace(seriesID)
	if sid == "" {
		return nil, errors.New("series_id 不能为空")
	}
	if !dramavid.ValidID(sid) {
		return nil, errors.New("series_id 格式不正确")
	}
	v, err := webapi.GetDramaSeasons(s.api, sid, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("获取短剧季列表失败: %w", err)
	}
	return v, nil
}

// DramaReplyFeed 取某条短剧评论下的回复（楼中楼）。
// comment_source 必须是 504（NovelItemReply），4 或 501 直接参数错误。
func (s *Service) DramaReplyFeed(commentID, groupID string, count int, cursor string) (any, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return nil, errors.New("comment_id 不能为空")
	}
	gid := strings.TrimSpace(groupID)
	if gid == "" {
		return nil, errors.New("group_id 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	return retryCommentFetch(func() (string, error) {
		return s.api.RawReplies(cid, gid, 504, 4, 30, 50, count, strings.TrimSpace(cursor), account.GetCookieHeader())
	}, "reply_list", "comment_list_info", "replies", "list", "item_list")
}

// DramaTimePoint 取剧集与原著章节的映射。
func (s *Service) DramaTimePoint(bookID string, videoSeriesID ...string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	cookie := account.GetCookieHeader()
	raw, err := s.api.VideoTimePoint(id, cookie)
	if err != nil {
		return nil, fmt.Errorf("取剧集原著映射失败: %w", err)
	}
	// 原著查询负责“其他改编剧”封面；当前剧 series id + req_type=4 才拿得到
	// 它自己的逐集章节。两份合并，避免拿别的改编剧的 video_id 做无效匹配。
	seriesID := ""
	if len(videoSeriesID) > 0 {
		seriesID = strings.TrimSpace(videoSeriesID[0])
	}
	if seriesID != "" {
		if seriesRaw, seriesErr := s.api.SeriesVideoTimePoint(seriesID, cookie); seriesErr == nil {
			raw = mergeDramaTimePointRaw(raw, seriesRaw)
		}
	}
	return decodeRawJSON(raw), nil
}

// mergeDramaTimePointRaw 把当前剧的 VideoToNovelMap 合进原著响应。
// 接口外层可能是 {code,data:{...}}，也可能直接是 data，两种都保留。
func mergeDramaTimePointRaw(baseRaw, extraRaw string) string {
	baseValue, baseErr := fcutil.DecodeJSON([]byte(baseRaw))
	extraValue, extraErr := fcutil.DecodeJSON([]byte(extraRaw))
	if baseErr != nil || extraErr != nil {
		return baseRaw
	}
	base := dramaTimePointData(baseValue)
	extra := dramaTimePointData(extraValue)
	if base == nil || extra == nil {
		return baseRaw
	}
	merged := false
	for _, key := range []string{"VideoToNovelMap", "video_to_novel_map", "TtvVideoToNovelMap", "ttv_video_to_novel_map"} {
		source, _ := extra[key].(map[string]any)
		if len(source) == 0 {
			continue
		}
		target, _ := base[key].(map[string]any)
		if target == nil {
			target = map[string]any{}
			base[key] = target
		}
		for videoID, entries := range source {
			target[videoID] = entries
			merged = true
		}
	}
	if !merged {
		return baseRaw
	}
	encoded, err := json.Marshal(baseValue)
	if err != nil {
		return baseRaw
	}
	return string(encoded)
}

func dramaTimePointData(value any) map[string]any {
	root, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	if data, ok := root["data"].(map[string]any); ok {
		return data
	}
	return root
}

// DramaEmoticon 取 App 侧表情包。
func (s *Service) DramaEmoticon(bookID string) (any, error) {
	raw, err := s.api.EmoticonList(strings.TrimSpace(bookID), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取表情失败: %w", err)
	}
	return decodeRawJSON(raw), nil
}

// decodeRawJSON 把 App 接口原样返回的 JSON 文本解析成对象。
// 前端按字段取值，拿到字符串只会解析失败、渲染成空白；解析不了时退回原文，
// 至少把服务端原文暴露出来，而不是让整个接口报错。
func decodeRawJSON(raw string) any {
	text := strings.TrimSpace(raw)
	if text == "" {
		return raw
	}
	v, err := fcutil.DecodeJSON([]byte(text))
	if err != nil {
		return raw
	}
	return v
}

func commentPayloadHas(v any, keys ...string) bool {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			return false
		}
		for _, key := range keys {
			if _, ok := t[key]; ok {
				return true
			}
		}
		return false
	case []any:
		return true
	default:
		return false
	}
}

// 短剧评论/回复上游偶尔连续返回 {}（没有 data_list / reply_list），
// 这是瞬时空包而不是“没有评论”；在服务端重试几次，避免前端每次打开抽屉都空。
func retryCommentFetch(fetch func() (string, error), readyKeys ...string) (any, error) {
	const maxAttempts = 6
	var last any
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*200) * time.Millisecond)
		}
		raw, err := fetch()
		if err != nil {
			lastErr = err
			continue
		}
		decoded := decodeRawJSON(raw)
		last = decoded
		if commentPayloadHas(decoded, readyKeys...) {
			return decoded, nil
		}
	}
	if last != nil {
		return last, nil
	}
	if lastErr != nil {
		return nil, fmt.Errorf("取评论失败: %w", lastErr)
	}
	return map[string]any{}, nil
}

// DramaCommentAdd 发短剧评论。kind: "series" 剧评 / "ep" 集评；score 为 10 分制（前端星级 ×2），
// watchSeconds 是本次观看秒数（服务端用来校验「观看满 5 分钟」等规则）。
func (s *Service) DramaCommentAdd(targetID, kind, seriesID, text string, score, watchSeconds int) (any, error) {
	id := strings.TrimSpace(targetID)
	if id == "" {
		return nil, errors.New("目标 ID 不能为空")
	}
	if !dramavid.ValidID(id) {
		return nil, errors.New("目标 ID 格式不正确")
	}
	kind, text, err := appapi.NormalizeDramaCommentInput(kind, text, score)
	if err != nil {
		return nil, err
	}
	if watchSeconds < 0 {
		watchSeconds = 0
	}
	v, err := s.api.DramaCommentAdd(id, kind, seriesID, text, score, watchSeconds, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("发短剧评论失败: %w", err)
	}
	return v, nil
}

// DramaCommentDelete 删除自己的短剧剧评/集评。
func (s *Service) DramaCommentDelete(commentID string, serviceID int64) (any, error) {
	id := strings.TrimSpace(commentID)
	if id == "" {
		return nil, errors.New("评论 ID 不能为空")
	}
	if !dramavid.ValidID(id) {
		return nil, errors.New("评论 ID 格式不正确")
	}
	if serviceID < 2 || serviceID > 4 {
		return nil, errors.New("评论类型不正确")
	}
	v, err := s.api.DramaCommentDelete(id, int(serviceID), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("删除短剧评论失败: %w", err)
	}
	return v, nil
}

// DramaCommentDigg 给短剧评论/回复点赞或取消点赞。
// serviceID 是评论自身的 service_id（2/3/4），上游用于定位评论类型。
func (s *Service) DramaCommentDigg(commentID string, serviceID int64, like bool) (any, error) {
	id := strings.TrimSpace(commentID)
	if id == "" {
		return nil, errors.New("评论 ID 不能为空")
	}
	if !dramavid.ValidID(id) {
		return nil, errors.New("评论 ID 格式不正确")
	}
	if serviceID < 2 || serviceID > 4 {
		return nil, errors.New("评论类型不正确")
	}
	if err := s.api.DramaCommentDigg(id, int(serviceID), like, account.GetCookieHeader()); err != nil {
		if like {
			return nil, fmt.Errorf("点赞失败: %w", err)
		}
		return nil, fmt.Errorf("取消点赞失败: %w", err)
	}
	return map[string]any{"ok": true, "liked": like}, nil
}

// DramaDanmakuAdd 发一条弹幕。offsetMS 是相对本集开头的毫秒数。
func (s *Service) DramaDanmakuAdd(videoID, seriesID, text string, offsetMS int64) (any, error) {
	vid := strings.TrimSpace(videoID)
	sid := strings.TrimSpace(seriesID)
	if vid == "" || sid == "" {
		return nil, errors.New("video_id 与 series_id 都不能为空")
	}
	if !dramavid.ValidID(vid) || !dramavid.ValidID(sid) {
		return nil, errors.New("video_id 或 series_id 格式不正确")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("弹幕内容不能为空")
	}
	if len([]rune(text)) > 100 {
		return nil, errors.New("弹幕内容超过 100 字")
	}
	v, err := s.api.DramaDanmakuAdd(vid, sid, text, offsetMS, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("发弹幕失败: %w", err)
	}
	return v, nil
}

// DramaReplyAdd 回一条短剧评论（楼中楼）。groupID 是被回复评论所在的 group_id
// （剧评列表传 seriesId、集评列表传 videoId），rootID 是被回复的一级评论，
// toReplyID 只在回复「回复」时才传。
func (s *Service) DramaReplyAdd(groupID, rootID, toUserID, toReplyID, text string) (any, error) {
	gid := strings.TrimSpace(groupID)
	if gid == "" || !dramavid.ValidID(gid) {
		return nil, errors.New("group_id 不能为空或格式不正确")
	}
	if strings.TrimSpace(rootID) == "" {
		return nil, errors.New("被回复的评论不能为空")
	}
	if strings.TrimSpace(toUserID) == "" {
		return nil, errors.New("被回复的用户不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("回复内容不能为空")
	}
	if len([]rune(text)) > 1000 {
		return nil, errors.New("回复内容超过 1000 字")
	}
	v, err := s.api.DramaReplyAdd(gid, rootID, toUserID, toReplyID, text, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("回复短剧评论失败: %w", err)
	}
	return v, nil
}

type dramaWarmTask struct {
	videoID string
	quality string
}

const dramaWarmWindow = 3

func (s *Service) warmDrama(play map[string]any, quality string) {
	for _, next := range dramaNextVideoIDs(play, dramaWarmWindow) {
		s.queueDramaWarm(next, quality)
	}
}

// SetDramaWarmHook 注入轻预热的流式首块预热实现（由 cmd 层提供，避免循环依赖）。
func (s *Service) SetDramaWarmHook(fn func(videoID, quality string, src webapi.DramaSource)) {
	s.dramaWarmHookMu.Lock()
	s.dramaWarmHook = fn
	s.dramaWarmHookMu.Unlock()
}

func (s *Service) dramaWarmHookFunc() func(videoID, quality string, src webapi.DramaSource) {
	s.dramaWarmHookMu.RLock()
	fn := s.dramaWarmHook
	s.dramaWarmHookMu.RUnlock()
	return fn
}

func (s *Service) queueDramaWarm(videoID, quality string) {
	if !dramavid.ValidID(videoID) {
		return
	}
	s.dramaWarmOnce.Do(func() {
		s.dramaWarmQueue = make(chan dramaWarmTask, 8)
		s.dramaWarmQueued = make(map[string]bool)
		go func() {
			for task := range s.dramaWarmQueue {
				key := dramaWarmKey(task.videoID, task.quality)
				s.warmDramaOne(task.videoID, task.quality)
				s.dramaWarmMu.Lock()
				delete(s.dramaWarmQueued, key)
				s.dramaWarmMu.Unlock()
			}
		}()
	})
	key := dramaWarmKey(videoID, quality)
	s.dramaWarmMu.Lock()
	if s.dramaWarmQueued[key] {
		s.dramaWarmMu.Unlock()
		return
	}
	s.dramaWarmQueued[key] = true
	s.dramaWarmMu.Unlock()
	select {
	case s.dramaWarmQueue <- dramaWarmTask{videoID: videoID, quality: quality}:
	default:
		s.dramaWarmMu.Lock()
		delete(s.dramaWarmQueued, key)
		s.dramaWarmMu.Unlock()
		log.Printf("短剧预热队列已满，跳过 %s (%s)", videoID, quality)
	}
}

func dramaWarmKey(videoID, quality string) string {
	return strings.TrimSpace(videoID) + "|" + strings.TrimSpace(quality)
}

func dramaNextVideoID(play map[string]any) string {
	ids := dramaNextVideoIDs(play, 1)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// dramaNextVideoIDs 按集序号取当前集之后最多 limit 个未锁定（!needUnlock）的后续集。
func dramaEpisodeIndex(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n)
		}
	}
	return int(fcutil.Num(v))
}

func dramaNextVideoIDs(play map[string]any, limit int) []string {
	if limit <= 0 {
		return nil
	}
	cur := dramaEpisodeIndex(play["index"])
	eps, _ := play["episodes"].([]any)
	type candidate struct {
		index int
		id    string
	}
	candidates := make([]candidate, 0, len(eps))
	for _, it := range eps {
		ep, _ := it.(map[string]any)
		if ep == nil {
			continue
		}
		idx := dramaEpisodeIndex(ep["index"])
		if idx <= cur || fcutil.Truthy(ep["needUnlock"]) {
			continue
		}
		id := strings.TrimSpace(fcutil.StrOf(ep["videoId"]))
		if id == "" {
			continue
		}
		candidates = append(candidates, candidate{index: idx, id: id})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].index < candidates[j].index })
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.id)
	}
	return out
}

// warmDramaOne 做轻预热：只刷新签名地址/模型缓存并预取 moov 与首个 2MiB block，
// 不再后台抢跑整集下载解密落盘。
func (s *Service) warmDramaOne(videoID, quality string) {
	if _, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		return
	}
	runKey := dramaWarmKey(videoID, quality)
	s.dramaWarmRunMu.Lock()
	if s.dramaWarmRunning == nil {
		s.dramaWarmRunning = make(map[string]bool)
	}
	if s.dramaWarmRunning[runKey] {
		s.dramaWarmRunMu.Unlock()
		return
	}
	s.dramaWarmRunning[runKey] = true
	s.dramaWarmRunMu.Unlock()
	defer func() {
		s.dramaWarmRunMu.Lock()
		delete(s.dramaWarmRunning, runKey)
		s.dramaWarmRunMu.Unlock()
	}()
	src, err := s.DramaSourceWithPref(videoID, quality, true)
	if err != nil {
		log.Printf("短剧预热 %s (%s) 取片源失败：%v", videoID, quality, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch {
	case src.Direct:
		if err := dramavid.PrefetchMoovWithBackup(ctx, src.URL, src.Backup); err != nil {
			log.Printf("短剧预热 %s (%s) 预取 moov 失败：%v", videoID, quality, err)
		}
	case src.Encrypt:
		if err := dramavid.PrefetchCencWithBackup(ctx, src.URL, src.Backup); err != nil {
			log.Printf("短剧预热 %s (%s) 预取 CENC moov 失败：%v", videoID, quality, err)
		}
	default:
		if err := dramavid.PrefetchMoovWithBackup(ctx, src.URL, src.Backup); err != nil {
			log.Printf("短剧预热 %s (%s) 预取 moov 失败：%v", videoID, quality, err)
		}
	}
	if hook := s.dramaWarmHookFunc(); hook != nil {
		hook(videoID, quality, src)
	}
}

// dramaCacheDir 是短剧成品（解密 + 转码后的 H.264）的落盘目录。
func dramaCacheDir() string {
	return filepath.Join(fcutil.DataDir(), "drama")
}

// CachedDramaVideo 报某一集是否已经转好。有成品就不用再取一次播放地址。
func (s *Service) CachedDramaVideo(videoID string) (string, bool) {
	return s.CachedDramaVideoQuality(videoID, "")
}

// dramaVariantID 把清晰度编进缓存键：默认档仍用原 video_id，其他档加后缀，
// 这样同一集切清晰度不会互相覆盖，离线下载的默认文件也还能按原 id 找到。
func dramaVariantID(videoID, quality string) string {
	return webapi.DramaVariantID(videoID, quality)
}

// CachedDramaVideoQuality 按清晰度查成品。quality 为空时等同于默认 720p 档。
func (s *Service) CachedDramaVideoQuality(videoID, quality string) (string, bool) {
	return s.CachedDramaVideoQualityWithPref(videoID, quality, true)
}

// CachedDramaVideoQualityWithPref 按客户端 HEVC 能力匹配同档位不同编码的成品。
func (s *Service) CachedDramaVideoQualityWithPref(videoID, quality string, hevcNative bool) (string, bool) {
	// 离线下载的剧集不能按转码缓存的 72 小时规则删掉，否则断网后
	// 第一次能播、过几天换集就找不到文件了。
	return webapi.CachedDramaVariantPathWithPref(dramaCacheDir(), videoID, quality, hevcNative)
}

// PrepareDramaVideo 确保某一集的 H.264 成品在本地，返回文件路径。
// 首次要下载密文再转码，720p 一集约十几秒；同一集并发进来只转一份。
func (s *Service) PrepareDramaVideo(videoID string) (string, error) {
	return s.PrepareDramaVideoWithProgress(videoID, nil)
}

func (s *Service) PrepareDramaVideoWithProgress(videoID string, progress dramavid.ProgressFunc) (string, error) {
	return s.PrepareDramaVideoQualityWithProgress(videoID, "", progress)
}

// PrepareDramaVideoQuality 按播放器选中的清晰度准备成品；quality 为空时用默认档。
func (s *Service) PrepareDramaVideoQuality(videoID, quality string) (string, error) {
	return s.PrepareDramaVideoQualityWithProgress(videoID, quality, nil)
}

// DramaSource 取一集的原始片源信息；/drama-stream 用它判断能否走明文 Range 透明代理。
func (s *Service) DramaSource(videoID, quality string) (webapi.DramaSource, error) {
	return s.DramaSourceWithPref(videoID, quality, true)
}

// DramaSourceWithPref 按客户端 HEVC 能力选同档位编码。
func (s *Service) DramaSourceWithPref(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
	return s.fetchDramaSourceWithPref(videoID, quality, hevcNative)
}

type dramaPrepState struct {
	Stage   string
	Percent int
}

type dramaPrepCall struct {
	mu        sync.Mutex
	done      chan struct{}
	callbacks []dramavid.ProgressFunc
	path      string
	err       error
}

func newDramaPrepCall() *dramaPrepCall {
	return &dramaPrepCall{done: make(chan struct{})}
}

func (c *dramaPrepCall) addProgress(fn dramavid.ProgressFunc) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.callbacks = append(c.callbacks, fn)
	c.mu.Unlock()
}

func (c *dramaPrepCall) progress(stage string, percent int) {
	c.mu.Lock()
	callbacks := append([]dramavid.ProgressFunc(nil), c.callbacks...)
	c.mu.Unlock()
	for _, fn := range callbacks {
		fn(stage, percent)
	}
}

func (s *Service) setDramaPrep(key, stage string, percent int) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	s.dramaPrepMu.Lock()
	if s.dramaPrep == nil {
		s.dramaPrep = make(map[string]dramaPrepState)
	}
	s.dramaPrep[key] = dramaPrepState{Stage: stage, Percent: percent}
	s.dramaPrepMu.Unlock()
}

// DramaProgress 返回某一集某一清晰度的准备/转码进度，供前端轮询展示。
func (s *Service) DramaProgress(videoID, quality string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return nil, errors.New("video id 不合法")
	}
	quality = strings.TrimSpace(quality)
	if p, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		if st, err := os.Stat(p); err == nil {
			return map[string]any{
				"videoId": videoID,
				"quality": quality,
				"stage":   "done",
				"percent": 100,
				"cached":  true,
				"bytes":   st.Size(),
			}, nil
		}
		return map[string]any{
			"videoId": videoID,
			"quality": quality,
			"stage":   "done",
			"percent": 100,
			"cached":  true,
		}, nil
	}
	key := dramaVariantID(videoID, quality)
	s.dramaPrepMu.Lock()
	st, ok := s.dramaPrep[key]
	s.dramaPrepMu.Unlock()
	if !ok {
		st = dramaPrepState{Stage: "idle", Percent: 0}
	}
	return map[string]any{
		"videoId": videoID,
		"quality": quality,
		"stage":   st.Stage,
		"percent": st.Percent,
	}, nil
}

func (s *Service) PrepareDramaVideoQualityWithProgress(videoID, quality string, progress dramavid.ProgressFunc) (string, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return "", errors.New("video_id 不能为空")
	}
	key := dramaVariantID(videoID, quality)
	if p, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		s.setDramaPrep(key, "done", 100)
		if progress != nil {
			progress("done", 100)
		}
		return p, nil
	}

	s.dramaPrepMu.Lock()
	if s.dramaPrepCalls == nil {
		s.dramaPrepCalls = make(map[string]*dramaPrepCall)
	}
	if call := s.dramaPrepCalls[key]; call != nil {
		call.addProgress(progress)
		s.dramaPrepMu.Unlock()
		<-call.done
		return call.path, call.err
	}
	call := newDramaPrepCall()
	call.addProgress(progress)
	s.dramaPrepCalls[key] = call
	prev, hasPrev := s.dramaPrep[key]
	s.dramaPrepMu.Unlock()
	report := func(stage string, percent int) {
		s.setDramaPrep(key, stage, percent)
		call.progress(stage, percent)
	}
	if !hasPrev || prev.Stage == "error" {
		report("queued", 0)
	}
	path, err := s.prepareDramaVideoQualityOnce(videoID, quality, key, report)
	s.dramaPrepMu.Lock()
	call.path = path
	call.err = err
	delete(s.dramaPrepCalls, key)
	s.dramaPrepMu.Unlock()
	close(call.done)
	return path, err
}

func (s *Service) prepareDramaVideoQualityOnce(videoID, quality, key string, report dramavid.ProgressFunc) (string, error) {
	if p, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		report("done", 100)
		return p, nil
	}
	maxAttempts := dramaRetryMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var lastErr error
	attempts := 0
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attempts = attempt
		if attempt > 1 {
			if p, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
				report("done", 100)
				return p, nil
			}
			delay := dramaRetryDelay(attempt-1, lastErr)
			log.Printf("短剧 %s：第 %d 次尝试失败（%v），%.1fs 后重新取播放地址重试", videoID, attempt-1, lastErr, delay.Seconds())
			report("downloading", 1)
			if !s.sleepDramaRetry("", 0, delay) {
				report("error", 0)
				return "", fmt.Errorf("短剧 %s 准备片源已取消", videoID)
			}
			webapi.ForgetDramaModel(videoID)
		}
		src, err := s.fetchDramaSourceWithPref(videoID, quality, true)
		if err != nil {
			lastErr = fmt.Errorf("取播放地址失败: %w", err)
			if !isTransientDramaFailure(err) {
				break
			}
			continue
		}
		if err := validateDramaDownloadSource(quality, src); err != nil {
			lastErr = err
			break
		}
		actualQuality := strings.TrimSpace(src.Quality)
		p, err := dramavid.PrepareWithProgressOnce(dramaCacheDir(), dramavid.Source{
			VideoID:        webapi.DramaArtifactID(videoID, actualQuality, src.Codec),
			SeriesID:       offline.DramaSeriesID(videoID),
			URL:            src.URL,
			SpadeA:         src.SpadeA,
			Codec:          src.Codec,
			Duration:       src.Duration,
			Direct:         src.Direct,
			Quality:        actualQuality,
			DeclaredHeight: src.Height,
		}, log.Printf, report)
		if err != nil {
			lastErr = err
			if !isTransientDramaFailure(err) {
				break
			}
			continue
		}
		return p, nil
	}
	report("error", 0)
	return "", fmt.Errorf("短剧 %s 准备片源失败: %w", videoID, describeDramaPrepareError(lastErr, attempts))
}

type dramaDownloadState struct {
	videoID         string
	quality         string
	actualQuality   string
	runID           uint64
	encPath         string
	meta            offline.DramaMeta
	src             webapi.DramaSource
	state           string
	stage           string
	percent         int
	bytes           int64
	totalBytes      int64
	downloadedBytes int64
	err             string
	cancel          bool
	startedAt       int64
	updatedAt       int64
	endedAt         int64
	lastAt          time.Time
	lastBytes       int64
	lastPercent     int
	speedBps        float64
	etaSec          float64
	percentRate     float64
}

type dramaDownloadQueueItem struct {
	key   string
	runID uint64
}

func normalizeDramaQuality(quality string) string {
	return strings.ToLower(strings.TrimSpace(quality))
}

// validateDramaDownloadSource 守住显式档位：片源必须带与请求一致的清晰度标签，
// 不能拿官网公开回退/无档位/其它档位的源冒充 1080p 落盘。自动档不校验。
func validateDramaDownloadSource(requested string, src webapi.DramaSource) error {
	req := normalizeDramaQuality(requested)
	if req == "" {
		return nil
	}
	if src.Direct {
		return fmt.Errorf("片源清晰度与所选 %s 不一致（官网公开回退只有单路自动画质），已拒绝缓存", req)
	}
	actual := normalizeDramaQuality(src.Quality)
	if actual == "" {
		return fmt.Errorf("片源未提供清晰度标签，无法确认所选 %s，已拒绝缓存", req)
	}
	if actual != req {
		return fmt.Errorf("片源清晰度与所选 %s 不一致（实际 %s），已拒绝缓存", req, actual)
	}
	return nil
}

func dramaDownloadKey(videoID, quality string) string {
	return strings.TrimSpace(videoID) + "|" + normalizeDramaQuality(quality)
}

func (s *Service) cachedDramaFiles(videoIDs []string, quality ...string) []any {
	order := make([]string, 0, len(videoIDs))
	seen := make(map[string]bool, len(videoIDs))
	q := ""
	if len(quality) > 0 {
		q = strings.TrimSpace(quality[0])
	}
	for _, raw := range videoIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || !dramavid.ValidID(id) {
			continue
		}
		seen[id] = true
		order = append(order, id)
	}
	found := webapi.CachedDramaVariantPaths(dramaCacheDir(), order, q)
	out := make([]any, 0, len(found))
	for _, id := range order {
		p, ok := found[id]
		if !ok {
			continue
		}
		var size int64
		if st, err := os.Stat(p); err == nil {
			size = st.Size()
		}
		out = append(out, map[string]any{
			"videoId": id,
			"cached":  true,
			"bytes":   size,
		})
	}
	return out
}

func (s *Service) dramaDownloadSnapshot(videoID, quality string) map[string]any {
	quality = normalizeDramaQuality(quality)
	if p, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		var size int64
		if st, err := os.Stat(p); err == nil {
			size = st.Size()
		}
		return map[string]any{
			"videoId":         videoID,
			"quality":         quality,
			"state":           "done",
			"stage":           "done",
			"percent":         100,
			"cached":          true,
			"bytes":           size,
			"totalBytes":      size,
			"downloadedBytes": size,
			"speedBps":        0,
			"etaSec":          0,
		}
	}
	key := dramaDownloadKey(videoID, quality)
	s.dramaDownloadMu.Lock()
	st, ok := s.dramaDownloads[key]
	s.dramaDownloadMu.Unlock()
	if !ok {
		return map[string]any{
			"videoId":         videoID,
			"quality":         quality,
			"state":           "idle",
			"stage":           "",
			"percent":         0,
			"cached":          false,
			"bytes":           0,
			"totalBytes":      0,
			"downloadedBytes": 0,
			"speedBps":        0,
			"etaSec":          0,
		}
	}
	out := map[string]any{
		"videoId":         videoID,
		"quality":         quality,
		"state":           st.state,
		"stage":           st.stage,
		"percent":         st.percent,
		"cached":          false,
		"bytes":           st.bytes,
		"totalBytes":      st.totalBytes,
		"downloadedBytes": st.downloadedBytes,
		"speedBps":        st.speedBps,
		"etaSec":          st.etaSec,
		"startedAt":       st.startedAt,
		"updatedAt":       st.updatedAt,
	}
	if st.err != "" {
		out["error"] = st.err
	}
	if actual := strings.TrimSpace(st.actualQuality); actual != "" {
		out["actualQuality"] = actual
	}
	if st.endedAt > 0 {
		out["endedAt"] = st.endedAt
	}
	return out
}

// CachedDramaVideos checks the real files before a batch download starts.
func (s *Service) CachedDramaVideos(videoIDs []string, quality ...string) any {
	return map[string]any{"items": s.cachedDramaFiles(videoIDs, quality...)}
}

type shelfDrama struct {
	seriesID     string
	title        string
	cover        string
	episodeCount int
	videoID      string
}

func shelfDramaBooks(v any) []shelfDrama {
	books := BookList(v)
	out := make([]shelfDrama, 0, len(books))
	seen := map[string]bool{}
	for _, raw := range books {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		book, ok := item["book"].(map[string]any)
		if !ok {
			continue
		}
		seriesID := strings.TrimSpace(fcutil.StrOf(book["seriesId"]))
		if seriesID == "" && fcutil.Truthy(book["drama"]) {
			seriesID = strings.TrimSpace(fcutil.StrOf(book["id"]))
		}
		if seriesID == "" || seen[seriesID] {
			continue
		}
		seen[seriesID] = true
		out = append(out, shelfDrama{
			seriesID:     seriesID,
			title:        strings.TrimSpace(fcutil.StrOf(book["title"])),
			cover:        strings.TrimSpace(fcutil.StrOf(book["cover"])),
			episodeCount: int(fcutil.Num(book["episodeCount"])),
			videoID:      strings.TrimSpace(fcutil.StrOf(book["vid"])),
		})
	}
	return out
}

func (s *Service) rememberDramaEpisode(videoID string, meta offline.DramaMeta) {
	if strings.TrimSpace(meta.SeriesID) == "" {
		return
	}
	s.rememberDramaEpisodes(map[string]offline.DramaMeta{videoID: meta})
}

func (s *Service) rememberDramaEpisodes(episodes map[string]offline.DramaMeta) {
	if len(episodes) == 0 {
		return
	}
	if err := offline.RecordDramaEpisodes(episodes); err != nil {
		log.Printf("记录短剧离线映射失败: %v", err)
	}
}

// OfflineItems 返回离线列表，并先把书架里的短剧注册进 manifest。
// 分集表按剧集去重后放在后台补全，首屏不被短剧详情请求拖慢。
func (s *Service) OfflineItems() []offline.Item {
	dramas := shelfDramaBooks(store.GetBookshelf())
	for _, drama := range dramas {
		if drama.videoID == "" {
			continue
		}
		s.rememberDramaEpisode(drama.videoID, offline.DramaMeta{
			SeriesID:     drama.seriesID,
			Title:        drama.title,
			Cover:        drama.cover,
			EpisodeCount: drama.episodeCount,
		})
	}
	s.startDramaEpisodeEnrichment(dramas)
	return offline.List()
}

func (s *Service) startDramaEpisodeEnrichment(dramas []shelfDrama) {
	pending := make([]shelfDrama, 0, len(dramas))
	s.dramaEnrichMu.Lock()
	if s.dramaEnrichTried == nil {
		s.dramaEnrichTried = make(map[string]bool)
	}
	for _, drama := range dramas {
		if drama.seriesID == "" || s.dramaEnrichTried[drama.seriesID] {
			continue
		}
		s.dramaEnrichTried[drama.seriesID] = true
		pending = append(pending, drama)
	}
	if len(pending) > 0 {
		s.dramaEnrichPending++
	}
	s.dramaEnrichMu.Unlock()
	if len(pending) == 0 {
		return
	}
	go func() {
		defer func() {
			s.dramaEnrichMu.Lock()
			if s.dramaEnrichPending > 0 {
				s.dramaEnrichPending--
			}
			s.dramaEnrichMu.Unlock()
		}()
		s.enrichDramaEpisodes(pending)
	}()
}

// DramaOfflineEnriching 表示书架短剧分集表仍在后台补全，前端据此继续刷新离线列表。
func (s *Service) DramaOfflineEnriching() bool {
	s.dramaEnrichMu.Lock()
	defer s.dramaEnrichMu.Unlock()
	return s.dramaEnrichPending > 0
}

func (s *Service) enrichDramaEpisodes(dramas []shelfDrama) {
	if s.api == nil {
		return
	}
	cookie := account.GetCookieHeader()
	for _, drama := range dramas {
		play, err := webapi.GetDramaPlay(s.api, drama.seriesID, "", cookie)
		if err != nil {
			log.Printf("补全短剧离线分集 %s 失败: %v", drama.seriesID, err)
			continue
		}
		info, _ := play.(map[string]any)
		if info == nil {
			continue
		}
		s.rememberDramaEpisodes(dramaPlayEpisodes(drama.seriesID, info, drama.title, drama.cover))
	}
}

// StartDramaDownload 把一集加入短剧下载队列。下载与转码分两个队列：
// 下载 worker 先把一批密文拉完，转码 worker 再串行产出 H.264 成品。
// 重复调用同一集同一清晰度会复用现有任务。
func (s *Service) StartDramaDownload(videoID, quality string, meta ...offline.DramaMeta) (any, error) {
	videoID = strings.TrimSpace(videoID)
	quality = normalizeDramaQuality(quality)
	if !dramavid.ValidID(videoID) {
		return nil, errors.New("video id 不合法")
	}
	if len(meta) > 0 {
		s.rememberDramaEpisode(videoID, meta[0])
	}
	s.dramaQueueOnce.Do(s.startDramaDownloadWorkers)
	if _, ok := s.CachedDramaVideoQuality(videoID, quality); ok {
		return s.dramaDownloadSnapshot(videoID, quality), nil
	}
	key := dramaDownloadKey(videoID, quality)
	now := time.Now().UnixMilli()
	s.dramaDownloadMu.Lock()
	if st, ok := s.dramaDownloads[key]; ok && !st.cancel &&
		(st.state == "queued" || st.state == "downloading" || st.state == "waiting_transcode" || st.state == "transcoding") {
		s.dramaDownloadMu.Unlock()
		return s.dramaDownloadSnapshot(videoID, quality), nil
	}
	s.dramaRunSeq++
	runID := s.dramaRunSeq
	st := dramaDownloadState{
		videoID: videoID, quality: quality, runID: runID,
		state: "queued", stage: "queued", startedAt: now, updatedAt: now,
	}
	if len(meta) > 0 {
		st.meta = meta[0]
	}
	s.dramaDownloads[key] = st
	s.dramaDownloadMu.Unlock()
	s.dramaDownloadQueue <- dramaDownloadQueueItem{key: key, runID: runID}
	return s.dramaDownloadSnapshot(videoID, quality), nil
}

func (s *Service) startDramaDownloadWorkers() {
	for i := 0; i < 3; i++ {
		go s.dramaDownloadWorker()
	}
	go s.dramaTranscodeWorker()
}

func (s *Service) dramaDownloadWorker() {
	for item := range s.dramaDownloadQueue {
		s.prepareDramaDownload(item.key, item.runID)
	}
}

func (s *Service) dramaRunActive(key string, runID uint64) bool {
	s.dramaDownloadMu.Lock()
	defer s.dramaDownloadMu.Unlock()
	st, ok := s.dramaDownloads[key]
	return ok && st.runID == runID && !st.cancel
}

func (s *Service) prepareDramaDownload(key string, runID uint64) {
	s.dramaDownloadMu.Lock()
	st, ok := s.dramaDownloads[key]
	if !ok || st.runID != runID || st.cancel || st.state != "queued" {
		s.dramaDownloadMu.Unlock()
		return
	}
	videoID, quality := st.videoID, st.quality
	st.state = "downloading"
	st.stage = "downloading"
	st.percent = 1
	st.updatedAt = time.Now().UnixMilli()
	st.lastAt = time.Time{}
	st.lastBytes = 0
	st.lastPercent = 1
	st.speedBps = 0
	st.percentRate = 0
	st.etaSec = 0
	s.dramaDownloads[key] = st
	s.dramaDownloadMu.Unlock()

	srcFor := func(src webapi.DramaSource, actualQuality string) dramavid.Source {
		return dramavid.Source{
			VideoID:        dramaVariantID(videoID, actualQuality),
			SeriesID:       offline.DramaSeriesID(videoID),
			URL:            src.URL,
			SpadeA:         src.SpadeA,
			Codec:          src.Codec,
			Duration:       src.Duration,
			Direct:         src.Direct,
			Quality:        actualQuality,
			DeclaredHeight: src.Height,
		}
	}

	maxAttempts := dramaRetryMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var (
		encPath  string
		src      webapi.DramaSource
		lastErr  error
		attempts int
	)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attempts = attempt
		if !s.dramaRunActive(key, runID) {
			cleanupDramaTempFile(encPath)
			return
		}
		if attempt > 1 {
			delay := dramaRetryDelay(attempt-1, lastErr)
			log.Printf("短剧 %s 第 %d 次尝试失败（%v），%.1fs 后重新取址重试", videoID, attempt-1, lastErr, delay.Seconds())
			// 重试等待期间保持 downloading 非最终状态，不提前 markDramaDownloadError。
			s.updateDramaDownload(key, runID, "downloading", "downloading", 1, 0, 0)
			if !s.sleepDramaRetry(key, runID, delay) {
				cleanupDramaTempFile(encPath)
				return
			}
			// 每次重试都重新取址，避免复用已经过期/被限流的直链。
			webapi.ForgetDramaModel(videoID)
		}
		var err error
		src, err = s.fetchDramaSourceWithPref(videoID, quality, true)
		if err != nil {
			lastErr = fmt.Errorf("取播放地址失败: %w", err)
			if !isTransientDramaFailure(err) {
				break
			}
			continue
		}
		if err := validateDramaDownloadSource(quality, src); err != nil {
			lastErr = err
			break
		}
		actualQuality := strings.TrimSpace(src.Quality)
		s.dramaDownloadMu.Lock()
		if cur, ok := s.dramaDownloads[key]; ok && cur.runID == runID && !cur.cancel {
			cur.src = src
			cur.actualQuality = actualQuality
			cur.updatedAt = time.Now().UnixMilli()
			s.dramaDownloads[key] = cur
		}
		s.dramaDownloadMu.Unlock()
		encPath, err = s.downloadDramaOnce(
			dramaCacheDir(),
			srcFor(src, actualQuality),
			runID,
			log.Printf,
			func(percent int, loaded, total int64) {
				s.updateDramaDownload(key, runID, "downloading", "downloading", 1+percent*54/100, loaded, total)
			},
		)
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = err
		cleanupDramaTempFile(encPath)
		if !isTransientDramaFailure(err) {
			break
		}
	}
	if lastErr != nil {
		s.markDramaDownloadError(key, runID, describeDramaDownloadError(lastErr, attempts))
		return
	}
	if !s.dramaRunActive(key, runID) {
		cleanupDramaTempFile(encPath)
		return
	}
	var size int64
	if info, err := os.Stat(encPath); err == nil {
		size = info.Size()
	}
	if size <= 0 {
		s.markDramaDownloadError(key, runID, errors.New("下载完成但片源文件为空"))
		cleanupDramaTempFile(encPath)
		return
	}
	s.updateDramaDownload(key, runID, "waiting_transcode", "waiting_transcode", 55, size, size)
	s.dramaDownloadMu.Lock()
	if cur, ok := s.dramaDownloads[key]; ok && cur.runID == runID && !cur.cancel {
		cur.encPath = encPath
		cur.downloadedBytes = size
		cur.bytes = size
		cur.totalBytes = size
		cur.speedBps = 0
		cur.percentRate = 0
		cur.etaSec = 0
		s.dramaDownloads[key] = cur
	} else {
		s.dramaDownloadMu.Unlock()
		cleanupDramaTempFile(encPath)
		return
	}
	s.dramaDownloadMu.Unlock()
	s.dramaTranscodeQueue <- dramaDownloadQueueItem{key: key, runID: runID}
}

func (s *Service) dramaTranscodeWorker() {
	for item := range s.dramaTranscodeQueue {
		s.transcodeDramaDownload(item.key, item.runID)
	}
}

func (s *Service) transcodeDramaDownload(key string, runID uint64) {
	s.dramaDownloadMu.Lock()
	st, ok := s.dramaDownloads[key]
	if !ok || st.runID != runID {
		s.dramaDownloadMu.Unlock()
		return
	}
	if st.cancel {
		s.dramaDownloadMu.Unlock()
		s.cleanupDramaEncrypted(st)
		return
	}
	if st.state != "waiting_transcode" {
		s.dramaDownloadMu.Unlock()
		return
	}
	st.state = "transcoding"
	st.stage = "transcoding"
	st.percent = 56
	st.bytes = 0
	st.updatedAt = time.Now().UnixMilli()
	st.lastAt = time.Time{}
	st.lastBytes = 0
	st.lastPercent = 56
	st.speedBps = 0
	st.percentRate = 0
	st.etaSec = 0
	src := st.src
	videoID, quality := st.videoID, st.actualQuality
	downloaded := st.downloadedBytes
	encPath := st.encPath
	s.dramaDownloads[key] = st
	s.dramaDownloadMu.Unlock()

	variantID := dramaVariantID(videoID, quality)
	srcStruct := dramavid.Source{
		VideoID:        variantID,
		SeriesID:       offline.DramaSeriesID(videoID),
		URL:            src.URL,
		SpadeA:         src.SpadeA,
		Codec:          src.Codec,
		Duration:       src.Duration,
		Direct:         src.Direct,
		Quality:        quality,
		DeclaredHeight: src.Height,
	}
	out, err := s.transcodeDramaOnce(
		dramaCacheDir(),
		encPath,
		srcStruct,
		log.Printf,
		func(pct int, outBytes, total int64) {
			if total <= 0 {
				total = downloaded
			}
			s.updateDramaDownload(key, runID, "transcoding", "transcoding", 56+pct*43/100, outBytes, total)
		},
	)
	if err != nil {
		s.dramaDownloadMu.Lock()
		if cur, ok := s.dramaDownloads[key]; ok && (cur.cancel || cur.runID != runID) {
			s.dramaDownloadMu.Unlock()
			cleanupDramaTempFile(out)
			return
		}
		s.dramaDownloadMu.Unlock()
		s.markDramaDownloadError(key, runID, err)
		return
	}
	var size int64
	if info, statErr := os.Stat(out); statErr == nil {
		size = info.Size()
	}
	s.dramaDownloadMu.Lock()
	cur, ok := s.dramaDownloads[key]
	if !ok || cur.runID != runID || cur.cancel {
		s.dramaDownloadMu.Unlock()
		// 转码期间被取消/替换：不能把刚生成的成品留在磁盘上复活。
		cleanupDramaTempFile(out)
		return
	}
	cur.state = "done"
	cur.stage = "done"
	cur.percent = 100
	cur.bytes = size
	cur.totalBytes = size
	if size > cur.downloadedBytes {
		cur.downloadedBytes = size
	}
	cur.speedBps = 0
	cur.percentRate = 0
	cur.etaSec = 0
	cur.err = ""
	cur.endedAt = time.Now().UnixMilli()
	cur.updatedAt = cur.endedAt
	s.dramaDownloads[key] = cur
	s.dramaDownloadMu.Unlock()
}

func (s *Service) cleanupDramaEncrypted(st dramaDownloadState) {
	if st.encPath != "" {
		cleanupDramaTempFile(st.encPath)
		return
	}
	quality := st.actualQuality
	if strings.TrimSpace(quality) == "" {
		quality = st.quality
	}
	variantID := dramaVariantID(st.videoID, quality)
	enc, _ := dramavid.EncryptedPath(dramaCacheDir(), dramavid.Source{
		VideoID:  variantID,
		SeriesID: offline.DramaSeriesID(st.videoID),
	})
	if enc != "" {
		cleanupDramaTempFile(enc)
	}
}

// cleanupDramaTempFile 删除下载/转码产生的临时或已取消成品，并在父目录为空时顺手清掉
// 该剧/分集子目录（绝不删除 drama 根目录或 _items 本身）。
func cleanupDramaTempFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	_ = os.Remove(path)
	dir := filepath.Dir(path)
	cleanDir := filepath.Clean(dir)
	if cleanDir == filepath.Clean(dramaCacheDir()) || filepath.Base(cleanDir) == "_items" {
		return
	}
	_ = os.Remove(cleanDir)
}

func (s *Service) updateDramaDownload(key string, runID uint64, state, stage string, percent int, loaded, total int64) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	now := time.Now()
	s.dramaDownloadMu.Lock()
	st, ok := s.dramaDownloads[key]
	if !ok || st.runID != runID || st.cancel {
		s.dramaDownloadMu.Unlock()
		return
	}
	if st.stage != stage || st.state != state {
		st.lastAt = now
		st.lastBytes = loaded
		st.lastPercent = percent
		st.speedBps = 0
		st.percentRate = 0
		st.etaSec = 0
	} else if !st.lastAt.IsZero() {
		dt := now.Sub(st.lastAt).Seconds()
		if dt >= 0.15 {
			if loaded >= st.lastBytes {
				delta := loaded - st.lastBytes
				instBps := float64(delta) / dt
				if st.speedBps > 0 {
					st.speedBps = st.speedBps*0.65 + instBps*0.35
				} else {
					st.speedBps = instBps
				}
			} else {
				st.speedBps = 0
			}
			if percent != st.lastPercent {
				deltaPct := percent - st.lastPercent
				if deltaPct > 0 {
					instPct := float64(deltaPct) / dt
					if st.percentRate > 0 {
						st.percentRate = st.percentRate*0.65 + instPct*0.35
					} else {
						st.percentRate = instPct
					}
				}
			}
			if st.speedBps > 0 {
				st.speedBps = float64(int64(st.speedBps))
			}
			st.lastAt = now
			st.lastBytes = loaded
			st.lastPercent = percent
		}
	} else {
		st.lastAt = now
		st.lastBytes = loaded
		st.lastPercent = percent
	}
	st.state = state
	st.stage = stage
	st.percent = percent
	st.err = ""
	st.bytes = loaded
	if total > 0 {
		st.totalBytes = total
	} else if loaded > st.totalBytes {
		st.totalBytes = loaded
	}
	if state == "downloading" || state == "waiting_transcode" {
		if loaded > st.downloadedBytes {
			st.downloadedBytes = loaded
		}
	}
	if percent >= 100 {
		st.etaSec = 0
	} else if state == "downloading" && st.totalBytes > loaded && st.speedBps > 0 {
		st.etaSec = float64(st.totalBytes-loaded) / st.speedBps
	} else if st.percentRate > 0 {
		st.etaSec = float64(100-percent) / st.percentRate
	}
	st.updatedAt = now.UnixMilli()
	s.dramaDownloads[key] = st
	s.dramaDownloadMu.Unlock()
}

func (s *Service) markDramaDownloadError(key string, runID uint64, err error) {
	s.dramaDownloadMu.Lock()
	st, ok := s.dramaDownloads[key]
	if ok && st.runID == runID && !st.cancel {
		st.state = "error"
		st.stage = "error"
		st.err = err.Error()
		st.speedBps = 0
		st.percentRate = 0
		st.etaSec = 0
		st.endedAt = time.Now().UnixMilli()
		st.updatedAt = st.endedAt
		s.dramaDownloads[key] = st
	}
	s.dramaDownloadMu.Unlock()
}

func (s *Service) CancelDramaDownload(videoID, quality string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	quality = normalizeDramaQuality(quality)
	if !dramavid.ValidID(videoID) {
		return nil, errors.New("video id 不合法")
	}
	key := dramaDownloadKey(videoID, quality)
	s.dramaDownloadMu.Lock()
	if st, ok := s.dramaDownloads[key]; ok {
		st.cancel = true
		if st.state != "done" {
			st.state = "canceled"
			st.stage = "canceled"
			st.speedBps = 0
			st.etaSec = 0
			st.endedAt = time.Now().UnixMilli()
			st.updatedAt = st.endedAt
		}
		s.dramaDownloads[key] = st
	}
	s.dramaDownloadMu.Unlock()
	return s.dramaDownloadSnapshot(videoID, quality), nil
}

func (s *Service) DramaDownloadStatus(videoID string, quality ...string) (any, error) {
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(videoID) {
		return nil, errors.New("video id 不合法")
	}
	q := ""
	if len(quality) > 0 {
		q = quality[0]
	}
	return s.dramaDownloadSnapshot(videoID, q), nil
}

func (s *Service) transcodeDramaOnce(dir, encPath string, src dramavid.Source, logf func(string, ...any), progress func(percent int, bytes, total int64)) (string, error) {
	if s.dramaTranscodeOnce != nil {
		return s.dramaTranscodeOnce(dir, encPath, src, logf, progress)
	}
	return dramavid.TranscodeEncrypted(dir, encPath, src, logf, progress)
}

func (s *Service) DramaDownloadStatuses(videoIDs []string, quality string) any {
	out := make([]any, 0, len(videoIDs))
	seen := make(map[string]bool, len(videoIDs))
	for _, raw := range videoIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || !dramavid.ValidID(id) {
			continue
		}
		seen[id] = true
		out = append(out, s.dramaDownloadSnapshot(id, quality))
	}
	return map[string]any{"items": out}
}

// dramaFolderOpener 是打开文件夹的注入点：单测替换为 fake，避免在开发/测试机弹出 Explorer。
var dramaFolderOpener = defaultDramaFolderOpener

// dramaOpenFolderCommand 构造打开目录的命令与参数数组（不经 shell 拼接）。
func dramaOpenFolderCommand(goos, dir string) (string, []string) {
	switch goos {
	case "windows":
		return "explorer", []string{dir}
	case "darwin":
		return "open", []string{dir}
	default:
		return "xdg-open", []string{dir}
	}
}

func defaultDramaFolderOpener(dir string) error {
	name, args := dramaOpenFolderCommand(runtime.GOOS, dir)
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

// DramaOpenFolder 打开某部短剧的本机缓存目录（不存在则先创建）。
func (s *Service) DramaOpenFolder(seriesID string) (any, error) {
	dir, err := offline.DramaSeriesDir(seriesID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建短剧文件夹失败: %w", err)
	}
	if err := dramaFolderOpener(dir); err != nil {
		return nil, fmt.Errorf("打开文件夹失败: %w", err)
	}
	return map[string]any{"ok": true, "dir": dir}, nil
}

// cancelDramaDownloadsForVideoIDs 取消指定分集的所有清晰度在途下载（含排队/转码），
// 阻止 worker 在取消后继续重试或把文件写回来。
func (s *Service) cancelDramaDownloadsForVideoIDs(videoIDs []string) int {
	if len(videoIDs) == 0 {
		return 0
	}
	set := make(map[string]bool, len(videoIDs))
	for _, raw := range videoIDs {
		if id := strings.TrimSpace(raw); id != "" {
			set[id] = true
		}
	}
	if len(set) == 0 {
		return 0
	}
	now := time.Now().UnixMilli()
	canceled := 0
	s.dramaDownloadMu.Lock()
	for key, st := range s.dramaDownloads {
		if !set[strings.TrimSpace(st.videoID)] {
			continue
		}
		if st.cancel {
			continue
		}
		st.cancel = true
		if st.state != "done" {
			st.state = "canceled"
			st.stage = "canceled"
			st.speedBps = 0
			st.etaSec = 0
			st.endedAt = now
			st.updatedAt = now
		}
		s.dramaDownloads[key] = st
		canceled++
	}
	s.dramaDownloadMu.Unlock()
	return canceled
}

// DramaDeleteFiles 删除某部短剧的本机文件：先取消全部在途下载/转码，再清理系列目录、
// 平铺画质变体与临时文件、清晰度元数据及 manifest 映射。
func (s *Service) DramaDeleteFiles(seriesID string, videoIDs []string) (any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if !offline.ValidDramaID(seriesID) {
		return nil, errors.New("seriesId 不合法")
	}
	extra := make([]string, 0, len(videoIDs))
	for _, raw := range videoIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if !offline.ValidDramaID(id) {
			return nil, errors.New("videoId 不合法")
		}
		extra = append(extra, id)
	}
	targets := offline.DramaDeleteVideoIDs(seriesID, extra)
	s.cancelDramaDownloadsForVideoIDs(targets)
	res, err := offline.DeleteDramaSeriesFiles(seriesID, extra)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":           res.FailedCount == 0,
		"removedFiles": res.RemovedFiles,
		"freedBytes":   res.FreedBytes,
		"failedCount":  res.FailedCount,
	}, nil
}

// Recommend 首页推荐。
func (s *Service) Recommend() (any, error) {
	v, err := webapi.GetRecommend()
	if err != nil {
		return nil, fmt.Errorf("取推荐失败: %w", err)
	}
	return v, nil
}

// AudioPlay 取某章某音色的音频地址（普通 HTTP 音频流，无需解密）。
// audioProxyVersion 变了就换 URL，避免浏览器继续命中旧版坏音频的 HTTP 缓存。
const audioProxyVersion = "2"

func (s *Service) AudioPlay(itemID, toneID string) (any, error) {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(toneID) == "" {
		return nil, errors.New("item_id 与 tone_id 都不能为空")
	}
	id := strings.TrimSpace(itemID)
	tone := strings.TrimSpace(toneID)
	// 已缓存就直接返回本地代理地址，不再请求上游；断网时听书仍能续播。
	if _, ok := audiodrm.Cached(id, tone); ok {
		proxy := "/audio/" + id + "?tone=" + tone + "&v=" + audioProxyVersion
		return map[string]any{
			"url":       proxy,
			"backupUrl": "",
			"encrypted": false,
			"proxyUrl":  proxy,
			"cached":    true,
		}, nil
	}
	if netstate.Offline() {
		return nil, errors.New("离线状态下本章没有可用的听书缓存")
	}
	// 下一章预热已在排队或准备中：直接返回代理地址，避免再打一次上游 playinfo
	//（冷启动可能十几秒）；/audio/ 请求会复用同一个 audioPreps。
	if s.audioPreparePending(id, tone) || s.audioPreheatPending(id, tone) {
		proxy := "/audio/" + id + "?tone=" + tone + "&v=" + audioProxyVersion
		return map[string]any{
			"url":       proxy,
			"backupUrl": "",
			"encrypted": false,
			"proxyUrl":  proxy,
			"preparing": true,
		}, nil
	}
	audiodrm.ClearError(id, tone)
	v, err := s.api.AudioPlayInfo(strings.TrimSpace(itemID), strings.TrimSpace(toneID))
	if err != nil {
		netstate.Note(err)
		audiodrm.Log("音频 %s/%s 取地址失败：%v", strings.TrimSpace(itemID), strings.TrimSpace(toneID), err)
		return nil, fmt.Errorf("取音频地址失败: %w", err)
	}
	m, _ := v.(map[string]any)
	if m != nil {
		s.attachAudioProxy(m, strings.TrimSpace(itemID), strings.TrimSpace(toneID))
	}
	return v, nil
}

// attachAudioProxy 把上游播放信息改写成走本地 /audio/ 代理，并后台预热。
// 音频 CDN 挑 TLS 指纹，而且 mdat 是 CENC 密文，浏览器拿到也播不了；
// 代理那边负责下载、解密、转 AAC。
func attachAudioProxy(m map[string]any, itemID, toneID string) {
	attachAudioProxyWithPreheat(m, itemID, toneID, true)
}

func (s *Service) attachAudioProxy(m map[string]any, itemID, toneID string) {
	s.attachAudioProxyWithPreheat(m, itemID, toneID, true)
}

func (s *Service) attachAudioProxyWithPreheat(m map[string]any, itemID, toneID string, preheat bool) {
	canPreheat := preheat && fcutil.StrOf(m["url"]) != "" && fcutil.StrOf(m["encryptionKey"]) != ""
	attachAudioProxyWithPreheat(m, itemID, toneID, false)
	if canPreheat && strings.TrimSpace(itemID) != "" && strings.TrimSpace(toneID) != "" {
		go func() {
			if _, perr := s.PrepareAudio(itemID, toneID); perr != nil {
				log.Printf("音频预热 %s/%s 失败：%v", itemID, toneID, perr)
			}
		}()
	}
}

// QueueAudioPreheat 在开始播放后登记下一章/下一集音频。
// 只做一次入队和去重（按 章节+音色，换音色不会误命中旧任务），真正回源由
// 单线程队列执行，避免与当前播放抢 CDN 连接。返回实际新入队的数量。
func (s *Service) QueueAudioPreheat(itemIDs []string, toneID string) int {
	toneID = strings.TrimSpace(toneID)
	if toneID == "" {
		return 0
	}
	s.preheatMu.Lock()
	seen := make(map[string]bool, len(itemIDs)+len(s.preheatQueue)+len(s.preheatDoing))
	for _, queued := range s.preheatQueue {
		seen[queued] = true
	}
	for key := range s.preheatDoing {
		seen[key] = true
	}
	added := 0
	for _, itemID := range itemIDs {
		itemID = strings.TrimSpace(itemID)
		if itemID == "" {
			continue
		}
		key := itemID + "/" + toneID
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, cached := audiodrm.Cached(itemID, toneID); cached {
			continue
		}
		s.preheatQueue = append(s.preheatQueue, key)
		if s.preheatDoing == nil {
			s.preheatDoing = make(map[string]bool)
		}
		s.preheatDoing[key] = true
		added++
	}
	if added == 0 {
		s.preheatMu.Unlock()
		return 0
	}
	if s.preheating {
		s.preheatMu.Unlock()
		return added
	}
	s.preheating = true
	s.preheatMu.Unlock()
	go s.runAudioPreheat()
	return added
}

// PreheatAudio 把指定章节/音色加入后台预热队列（AI 音色下一章预取用）。
// 复用 QueueAudioPreheat 的单线程队列与去重，缓存命中或离线时不入队。
func (s *Service) PreheatAudio(itemID, toneID string) (any, error) {
	id := strings.TrimSpace(itemID)
	tone := strings.TrimSpace(toneID)
	if id == "" || tone == "" {
		return nil, errors.New("item_id 与 tone_id 都不能为空")
	}
	if netstate.Offline() {
		return map[string]any{"queued": 0, "itemIds": []string{}}, nil
	}
	added := s.QueueAudioPreheat([]string{id}, tone)
	if added == 0 {
		return map[string]any{"queued": 0, "itemIds": []string{}}, nil
	}
	return map[string]any{"queued": added, "itemIds": []string{id}}, nil
}

func (s *Service) audioPreparePending(id, tone string) bool {
	s.audioPrepMu.Lock()
	defer s.audioPrepMu.Unlock()
	_, ok := s.audioPreps[id+"/"+tone]
	return ok
}

func (s *Service) audioPreheatPending(id, tone string) bool {
	s.preheatMu.Lock()
	defer s.preheatMu.Unlock()
	return s.preheatDoing[id+"/"+tone]
}

func (s *Service) runAudioPreheat() {
	for {
		s.preheatMu.Lock()
		if len(s.preheatQueue) == 0 {
			s.preheating = false
			s.preheatMu.Unlock()
			return
		}
		key := s.preheatQueue[0]
		s.preheatQueue = s.preheatQueue[1:]
		s.preheatMu.Unlock()
		itemID, toneID, ok := strings.Cut(key, "/")
		release := func() {
			s.preheatMu.Lock()
			delete(s.preheatDoing, key)
			s.preheatMu.Unlock()
		}
		if !ok {
			release()
			continue
		}
		if _, cached := audiodrm.Cached(itemID, toneID); cached {
			release()
			continue
		}
		if s.api == nil && s.audioInfoAPI == nil && s.prepareAudio == nil {
			release()
			continue
		}
		// 走 s.PrepareAudio：复用 audioPreps 同集合并，用户紧接着点下一章时不会与预热并发抢同一 CDN。
		if _, err := s.PrepareAudio(itemID, toneID); err != nil {
			log.Printf("音频预热队列 %s/%s 失败: %v", itemID, toneID, err)
		}
		release()
	}
}

func (s *Service) PreheatNarrationNext(abookID, itemID string) (any, error) {
	abook := strings.TrimSpace(abookID)
	item := strings.TrimSpace(itemID)
	if abook == "" || item == "" {
		return nil, errors.New("abook_id 与 item_id 都不能为空")
	}
	if netstate.Offline() {
		return map[string]any{"queued": 0, "itemIds": []string{}}, nil
	}
	provider := s.narrationCatalogAPI
	if provider == nil {
		provider = s.api
	}
	episodes, err := provider.NarrationCatalog(abook)
	if err != nil {
		return nil, fmt.Errorf("取主播目录失败: %w", err)
	}
	next := []string{}
	for i, episode := range episodes {
		if episode.ID == item && i+1 < len(episodes) {
			next = append(next, episodes[i+1].ID)
			break
		}
	}
	s.QueueAudioPreheat(next, "0")
	return map[string]any{"queued": len(next), "itemIds": next}, nil
}

func attachAudioProxyWithPreheat(m map[string]any, itemID, toneID string, preheat bool) {
	if m == nil {
		return
	}
	key, _ := m["encryptionKey"].(string)
	delete(m, "encryptionKey")
	if itemID == "" || toneID == "" {
		return
	}
	m["proxyUrl"] = "/audio/" + itemID + "?tone=" + toneID + "&v=" + audioProxyVersion
	// 前端拿到地址马上就要播，先转好，请求过来时多半直接命中成品
	if src, _ := m["url"].(string); preheat && src != "" && key != "" {
		go func() {
			if _, perr := audiodrm.Prepare(itemID, toneID, src, key, log.Printf); perr != nil {
				log.Printf("音频预热 %s/%s 失败：%v", itemID, toneID, perr)
			}
		}()
	}
}

// PrepareAudio 确保某一章某一音色的成品（解密 + 转 AAC）在本地，返回文件路径。
// 供网关 /audio/ 代理调用；首次要等下载 + 转码，之后直接命中缓存。
// 失败路径统一落 audio.log，桌面壳看不到 stderr，落盘才能定位。
func (s *Service) PrepareAudio(itemID, toneID string) (string, error) {
	id := strings.TrimSpace(itemID)
	tone := strings.TrimSpace(toneID)
	if id == "" || tone == "" {
		return "", errors.New("item_id 与 tone_id 都不能为空")
	}
	if p, ok := audiodrm.Cached(id, tone); ok {
		return p, nil
	}
	if netstate.Offline() {
		return "", errors.New("离线状态下本章没有可用的听书缓存")
	}
	key := id + "/" + tone
	s.audioPrepMu.Lock()
	if call, ok := s.audioPreps[key]; ok {
		s.audioPrepMu.Unlock()
		call.wg.Wait()
		return call.path, call.err
	}
	call := &audioPrepCall{}
	call.wg.Add(1)
	if s.audioPreps == nil {
		s.audioPreps = map[string]*audioPrepCall{}
	}
	s.audioPreps[key] = call
	s.audioPrepMu.Unlock()

	call.path, call.err = s.prepareAudioOnce(id, tone)

	s.audioPrepMu.Lock()
	delete(s.audioPreps, key)
	s.audioPrepMu.Unlock()
	call.wg.Done()
	return call.path, call.err
}

func (s *Service) prepareAudioOnce(id, tone string) (string, error) {
	prepare := audiodrm.Prepare
	if s.prepareAudio != nil {
		prepare = s.prepareAudio
	}
	var lastErr error
	const maxAttempts = 3
	for attempt := 0; attempt < maxAttempts; attempt++ {
		audiodrm.ClearError(id, tone)
		audiodrm.ReportProgress(id, tone, "retry", 0, 0, 0)
		var provider audioPlayInfoProvider = s.api
		if s.audioInfoAPI != nil {
			provider = s.audioInfoAPI
		}
		v, err := provider.AudioPlayInfo(id, tone)
		if err != nil {
			audiodrm.Log("音频 %s/%s 第 %d 次取地址失败：%v", id, tone, attempt+1, err)
			lastErr = fmt.Errorf("取音频地址失败: %w", err)
			if attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 1500 * time.Millisecond)
			}
			continue
		}
		m, _ := v.(map[string]any)
		primary := fcutil.StrOf(m["url"])
		backup := fcutil.StrOf(m["backupUrl"])
		src := primary
		if attempt%2 == 1 && backup != "" {
			src = backup
		}
		if src == "" {
			src = backup
		}
		key := fcutil.StrOf(m["encryptionKey"])
		if src == "" {
			lastErr = errors.New("这一章没有音频地址")
			audiodrm.Log("音频 %s/%s 第 %d 次无可用地址", id, tone, attempt+1)
			continue
		}
		path, err := prepare(id, tone, src, key, log.Printf)
		if err == nil {
			return path, nil
		}
		lastErr = err
		audiodrm.Log("音频 %s/%s 第 %d 次准备失败：%v", id, tone, attempt+1, err)
		if attempt < maxAttempts-1 {
			// 让正在等待同一把回源锁的其他集先完成，避免连续重试持续撞击 CDN。
			time.Sleep(time.Duration(attempt+1) * 1500 * time.Millisecond)
		}
	}
	audiodrm.ReportProgress(id, tone, "error", 0, 0, -1)
	return "", lastErr
}

// AudioTimeline 取逐段朗读时间轴：[{start, end, para}]，单位毫秒，para 对应段落的 idx。
func (s *Service) AudioTimeline(bookID, itemID, toneID string) (any, error) {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(toneID) == "" {
		return nil, errors.New("item_id 与 tone_id 都不能为空")
	}
	if netstate.Offline() {
		return []any{}, nil
	}
	v, err := s.api.AudioTimepoints(strings.TrimSpace(bookID), strings.TrimSpace(itemID), strings.TrimSpace(toneID))
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取朗读时间轴失败: %w", err)
	}
	return v, nil
}

// AudioTones 取听书音色列表。toneinfo 按 book_id 分侧返回（正文版只有 AI
// 音色、有声版只有真人主播），所以这里先解析本书的有声版 id，两侧都查再合并。
func (s *Service) AudioTones(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	if netstate.Offline() {
		return nil, errors.New("离线状态下无法获取音色，正在改用本地听书缓存")
	}
	v, err := s.api.AudioTonesFor(id, s.audioEditionID(id))
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取音色失败: %w", err)
	}
	return v, nil
}

// audioEditionID 解析本书的有声版（abook）id：优先详情缓存，其次离线快照。
// 解析失败返回空串，接口只查正文版一侧。
func (s *Service) audioEditionID(bookID string) string {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return ""
	}
	if book, ok := s.cachedDetail(id); ok {
		if v, ok := book.(map[string]any); ok {
			if abook := fcutil.StrOf(v["audioBookId"]); abook != "" {
				return abook
			}
		}
	}
	if book, ok := offline.CatalogBook(id); ok {
		return fcutil.StrOf(book["audioBookId"])
	}
	return ""
}

// AudioNarration 取整章朗读的合成音轨信息（abook_id 来自 AudioTones）。
func (s *Service) AudioNarration(bookID, itemID, abookID string) (any, error) {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(abookID) == "" {
		return nil, errors.New("item_id 与 abook_id 都不能为空")
	}
	book := strings.TrimSpace(bookID)
	item := strings.TrimSpace(itemID)
	abook := strings.TrimSpace(abookID)
	if entry, ok := audiodrm.CachedNarration(book, item, abook); ok {
		if cached, complete := cachedNarrationInfo(entry); complete {
			return cached, nil
		}
		if netstate.Offline() {
			if cached, ok := legacyCachedNarrationInfo(entry); ok {
				return cached, nil
			}
		}
	}
	if netstate.Offline() {
		return nil, errors.New("离线状态下本章没有完整的真人主播缓存")
	}
	var provider audioNarrationProvider = s.api
	if s.narrationAPI != nil {
		provider = s.narrationAPI
	}
	v, err := provider.AudioNarration(book, item, abook)
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取朗读音轨失败: %w", err)
	}
	m, _ := v.(map[string]any)
	if m != nil {
		segs, complete := normalizeNarrationSegments(m)
		audioID := fcutil.StrOf(m["audioItemId"])
		// 一章跨多集时每段都要走本地解密代理，否则前端拿到的是带 CENC 的 CDN 原链。
		for _, raw := range segs {
			seg := raw.(map[string]any)
			// 多段只由顶层首集预热，避免一章跨多集时同时触发多路下载/转码。
			s.attachAudioProxyWithPreheat(seg, fcutil.StrOf(seg["itemId"]), "0", false)
		}
		if !complete {
			// 格式不完整时不缓存，但仍要清理上游可能放在每段里的密钥。
			if rawSegments, _ := m["segments"].([]any); rawSegments != nil {
				for _, raw := range rawSegments {
					if seg, ok := raw.(map[string]any); ok {
						s.attachAudioProxyWithPreheat(seg, fcutil.StrOf(seg["itemId"]), "0", false)
					}
				}
			}
		}
		s.attachAudioProxy(m, audioID, "0")
		if complete && audioID != "" {
			rememberNarrationSnapshot(book, item, abook, audioID, m, segs)
		}
	}
	return v, nil
}

const narrationCacheSchema = "fanqie-narration-segments-v1"

// normalizeNarrationSegments 把单集旧响应和多集新响应统一成同一契约。
// segments 内的 points 只含 para/start/end；allPoints 额外带 segment/audioItemId。
func normalizeNarrationSegments(m map[string]any) ([]any, bool) {
	return normalizeNarrationSegmentsWithOptions(m, false)
}

func normalizeNarrationSegmentsWithOptions(m map[string]any, requireMetadata bool) ([]any, bool) {
	rawSegments, _ := m["segments"].([]any)
	if len(rawSegments) == 0 {
		audioID := fcutil.StrOf(m["audioItemId"])
		if audioID == "" {
			return nil, false
		}
		rawSegments = []any{map[string]any{
			"itemId":        audioID,
			"title":         m["title"],
			"index":         m["index"],
			"startMs":       m["startMs"],
			"endMs":         m["endMs"],
			"url":           m["url"],
			"backupUrl":     m["backupUrl"],
			"encrypted":     m["encrypted"],
			"encryptionKey": m["encryptionKey"],
			"duration":      m["duration"],
			"points":        m["points"],
		}}
	}

	segments := make([]any, 0, len(rawSegments))
	allPoints := []any{}
	for i, raw := range rawSegments {
		seg, ok := raw.(map[string]any)
		if !ok {
			return nil, false
		}
		audioID := strings.TrimSpace(fcutil.StrOf(seg["itemId"]))
		if audioID == "" {
			return nil, false
		}
		rawPoints, hasPoints := seg["points"]
		if requireMetadata && !hasPoints {
			return nil, false
		}
		points, ok := normalizeNarrationPoints(rawPoints)
		if !ok {
			return nil, false
		}
		title := fcutil.StrOf(seg["title"])
		if requireMetadata && strings.TrimSpace(title) == "" {
			return nil, false
		}
		if title == "" && i == 0 {
			title = fcutil.StrOf(m["title"])
		}
		indexValue := seg["index"]
		if requireMetadata && indexValue == nil {
			return nil, false
		}
		if indexValue == nil && i == 0 {
			indexValue = m["index"]
		}
		indexNumber := fcutil.Num(indexValue)
		if strings.TrimSpace(title) == "" {
			title = fmt.Sprintf("第%d集", int(indexNumber)+1)
		}
		durationValue := seg["duration"]
		if durationValue == nil && i == 0 {
			durationValue = m["duration"]
		}
		seg["itemId"] = audioID
		seg["title"] = title
		seg["index"] = fcutil.NumJSON(indexNumber)
		seg["duration"] = fcutil.NumJSON(fcutil.Num(durationValue))
		seg["points"] = points
		if _, ok := seg["url"]; !ok {
			seg["url"] = ""
		}
		seg["backupUrl"] = fcutil.StrOf(seg["backupUrl"])
		seg["encrypted"] = fcutil.Truthy(seg["encrypted"])
		startValue := seg["startMs"]
		if startValue == nil && i == 0 {
			startValue = m["startMs"]
		}
		startMs := fcutil.Num(startValue)
		delete(seg, "startMs")
		if startMs > 0 {
			seg["startMs"] = fcutil.NumJSON(startMs)
		}
		endValue := seg["endMs"]
		if endValue == nil && i == 0 {
			endValue = m["endMs"]
		}
		endMs := fcutil.Num(endValue)
		delete(seg, "endMs")
		if endMs > startMs && endMs > 0 {
			seg["endMs"] = fcutil.NumJSON(endMs)
		}

		for _, rawPoint := range points {
			point := rawPoint.(map[string]any)
			enriched := make(map[string]any, len(point)+2)
			for key, value := range point {
				enriched[key] = value
			}
			enriched["segment"] = i
			enriched["audioItemId"] = audioID
			allPoints = append(allPoints, enriched)
		}
		segments = append(segments, seg)
	}
	if len(segments) == 0 {
		return nil, false
	}

	first := segments[0].(map[string]any)
	firstID := fcutil.StrOf(first["itemId"])
	m["audioItemId"] = firstID
	m["segments"] = segments
	m["allPoints"] = allPoints
	m["points"] = first["points"]
	m["url"] = first["url"]
	m["backupUrl"] = first["backupUrl"]
	m["encrypted"] = first["encrypted"]
	m["duration"] = first["duration"]
	m["title"] = first["title"]
	m["index"] = first["index"]
	if value, ok := first["startMs"]; ok {
		m["startMs"] = value
	}
	if value, ok := first["endMs"]; ok {
		m["endMs"] = value
	}
	if key, ok := first["encryptionKey"]; ok {
		m["encryptionKey"] = key
	}
	return segments, true
}

func normalizeNarrationPoints(raw any) ([]any, bool) {
	if raw == nil {
		return []any{}, true
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	points := make([]any, 0, len(list))
	for _, value := range list {
		point, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		end := fcutil.Num(point["end"])
		if end >= 9007199254740991 {
			end = 9007199254740991
		}
		points = append(points, map[string]any{
			"para":  fcutil.NumJSON(fcutil.Num(point["para"])),
			"start": fcutil.NumJSON(fcutil.Num(point["start"])),
			"end":   fcutil.NumJSON(end),
		})
	}
	return points, true
}

func normalizeCachedNarrationSegments(m map[string]any) ([]any, bool) {
	return normalizeNarrationSegmentsWithOptions(m, true)
}

func rememberNarrationSnapshot(book, item, abook, audioID string, m map[string]any, segments []any) {
	cachedSegments := make([]any, 0, len(segments))
	for _, raw := range segments {
		seg := raw.(map[string]any)
		cached := map[string]any{
			"itemId":   seg["itemId"],
			"title":    seg["title"],
			"index":    seg["index"],
			"duration": seg["duration"],
			"points":   seg["points"],
		}
		if value, ok := seg["startMs"]; ok {
			cached["startMs"] = value
		}
		if value, ok := seg["endMs"]; ok {
			cached["endMs"] = value
		}
		cachedSegments = append(cachedSegments, cached)
	}
	snapshot := map[string]any{
		"schema":   narrationCacheSchema,
		"sync":     m["sync"],
		"segments": cachedSegments,
	}
	// audiodrm.NarrationEntry.Points 是数组；版本化信封放在首个元素，
	// 旧的普通时间点数组没有 schema，会被安全识别为不完整缓存。
	_ = audiodrm.RememberNarration(book, item, abook, audioID, []any{snapshot})
}

func cachedNarrationInfo(entry audiodrm.NarrationEntry) (map[string]any, bool) {
	if len(entry.Points) != 1 {
		return nil, false
	}
	snapshot, ok := entry.Points[0].(map[string]any)
	if !ok || fcutil.StrOf(snapshot["schema"]) != narrationCacheSchema {
		return nil, false
	}
	rawSegments, _ := cloneJSONValue(snapshot["segments"]).([]any)
	if len(rawSegments) == 0 {
		return nil, false
	}
	m := map[string]any{
		"audioItemId": entry.AudioItemID,
		"segments":    rawSegments,
	}
	segments, ok := normalizeCachedNarrationSegments(m)
	if !ok || fcutil.StrOf(m["audioItemId"]) != entry.AudioItemID {
		return nil, false
	}
	for _, raw := range segments {
		seg := raw.(map[string]any)
		audioID := fcutil.StrOf(seg["itemId"])
		// 一章可能跨多集；只要其中一集尚未落盘，整章缓存就不能算离线可用，
		// 否则前段能播、后半段才暴露出缺失的集，用户看到的就是听书莫名中断。
		if _, ok := audiodrm.Cached(audioID, "0"); !ok {
			return nil, false
		}
		proxy := "/audio/" + audioID + "?tone=0&v=" + audioProxyVersion
		seg["url"] = proxy
		seg["proxyUrl"] = proxy
		seg["backupUrl"] = ""
		seg["encrypted"] = false
	}
	first := segments[0].(map[string]any)
	firstID := fcutil.StrOf(first["itemId"])
	proxy := "/audio/" + firstID + "?tone=0&v=" + audioProxyVersion
	out := map[string]any{
		"url":         proxy,
		"backupUrl":   "",
		"encrypted":   false,
		"proxyUrl":    proxy,
		"cached":      true,
		"audioItemId": firstID,
		"title":       first["title"],
		"index":       first["index"],
		"duration":    first["duration"],
		"points":      first["points"],
		"segments":    segments,
		"allPoints":   m["allPoints"],
	}
	if value, ok := first["startMs"]; ok {
		out["startMs"] = value
	}
	if value, ok := first["endMs"]; ok {
		out["endMs"] = value
	}
	if sync := fcutil.StrOf(snapshot["sync"]); sync != "" {
		out["sync"] = sync
	}
	return out, true
}

// legacyCachedNarrationInfo 兼容 1.5.42 及以前只保存段落时间点的单集映射。
// 在线时仍优先重建完整 segments（以便一章跨多集）；断网且音频成品还在时，
// 旧映射已经足够恢复这一集的代理播放，不应逼用户重新联网一次。
func legacyCachedNarrationInfo(entry audiodrm.NarrationEntry) (map[string]any, bool) {
	points := []any{}
	if len(entry.Points) > 0 {
		if snapshot, ok := entry.Points[0].(map[string]any); ok {
			if _, versioned := snapshot["schema"]; versioned {
				return nil, false
			}
		}
		var ok bool
		points, ok = normalizeNarrationPoints(cloneJSONValue(entry.Points))
		if !ok {
			return nil, false
		}
	}
	audioID := strings.TrimSpace(entry.AudioItemID)
	if audioID == "" {
		return nil, false
	}
	proxy := "/audio/" + audioID + "?tone=0&v=" + audioProxyVersion
	segment := map[string]any{
		"itemId": audioID, "title": "已缓存有声集", "index": json.Number("-1"),
		"url": proxy, "backupUrl": "", "encrypted": false, "duration": json.Number("0"),
		"points": points,
	}
	allPoints := make([]any, 0, len(points))
	for _, raw := range points {
		point := raw.(map[string]any)
		point["segment"] = 0
		point["audioItemId"] = audioID
		allPoints = append(allPoints, point)
	}
	return map[string]any{
		"url": proxy, "backupUrl": "", "encrypted": false, "proxyUrl": proxy,
		"cached": true, "audioItemId": audioID, "title": "已缓存有声集",
		"index": json.Number("-1"), "duration": json.Number("0"),
		"points": points, "segments": []any{segment}, "allPoints": allPoints, "sync": "para",
	}, true
}

func cloneJSONValue(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	cloned, err := fcutil.DecodeJSON(raw)
	if err != nil {
		return nil
	}
	return cloned
}

// NarrationAudioItemIDs 批量解析正文目录到有声目录，只供缓存统计/清理使用。
func (s *Service) NarrationAudioItemIDs(bookID string, itemIDs []string, abookID string) (map[string]string, error) {
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(abookID) == "" {
		return nil, errors.New("book_id 与 abook_id 都不能为空")
	}
	return s.api.AudioNarrationItemIDs(bookID, itemIDs, abookID)
}

// NarrationCatalog 真人主播的播放目录（有声书自己的集，不是小说章）。
func (s *Service) NarrationCatalog(abookID string) (any, error) {
	eps, err := s.api.NarrationCatalog(abookID)
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取主播目录失败: %w", err)
	}
	out := make([]any, 0, len(eps))
	for _, e := range eps {
		out = append(out, map[string]any{
			"id": e.ID, "title": e.Title, "index": e.Index,
		})
	}
	return out, nil
}

// NarrationScript 一集主播口播稿（App 里边听边读显示的字幕正文）。
func (s *Service) NarrationScript(abookID, itemID string) (any, error) {
	if strings.TrimSpace(abookID) == "" || strings.TrimSpace(itemID) == "" {
		return nil, errors.New("abook_id 与 item_id 都不能为空")
	}
	provider := audioNarrationProvider(s.api)
	if s.narrationAPI != nil {
		provider = s.narrationAPI
	}
	ch, err := provider.NarrationScript(abookID, itemID)
	if err != nil {
		netstate.Note(err)
		if appapi.IsNarrationScriptPending(err) {
			return nil, &codedError{Code: "narration_script_pending", Message: "本集文稿正在制作中，请耐心等待；不影响音频收听"}
		}
		return nil, fmt.Errorf("取主播剧本失败: %w", err)
	}
	paras := make([]any, 0, len(ch.Paragraphs))
	for i, p := range ch.Paragraphs {
		idx := int64(-1)
		if i < len(ch.ParaIdx) {
			idx = ch.ParaIdx[i]
		}
		paras = append(paras, map[string]any{"index": i, "idx": idx, "text": p})
	}
	return map[string]any{
		"abookId": abookID, "itemId": itemID, "paragraphs": paras, "cached": true,
	}, nil
}

// CacheNarrationText 在下载主播音频时同步落盘口播稿与字幕时间轴。
// 文稿制作中或字幕缺失不会让音频下载失败；返回状态可让前端识别待补项。
func (s *Service) CacheNarrationText(abookID, itemID string) (any, error) {
	abook := strings.TrimSpace(abookID)
	item := strings.TrimSpace(itemID)
	if abook == "" || item == "" {
		return nil, errors.New("abook_id 与 item_id 都不能为空")
	}
	provider := audioNarrationProvider(s.api)
	if s.narrationAPI != nil {
		provider = s.narrationAPI
	}
	scriptPending := false
	scriptError := ""
	script, scriptErr := provider.NarrationScript(abook, item)
	if scriptErr != nil {
		if appapi.IsNarrationScriptPending(scriptErr) {
			scriptPending = true
		}
		scriptError = scriptErr.Error()
	}
	cuesError := ""
	cues, cuesErr := provider.NarrationCues(abook, item)
	if cuesErr != nil {
		cuesError = cuesErr.Error()
	}
	appapi.RememberNarrationText(abook, item, script, cues)
	scriptExists, cuesExist, updatedAt := appapi.NarrationTextState(abook, item)
	return map[string]any{
		"abookId": abook, "itemId": item,
		"script": scriptExists, "cues": cuesExist,
		"pending":     scriptPending,
		"updatedAt":   updatedAt,
		"scriptError": scriptError, "cuesError": cuesError,
	}, nil
}

type codedError struct {
	Code    string
	Message string
}

func (e *codedError) Error() string { return e.Message }

func ErrorCode(err error) string {
	var coded *codedError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

// NarrationCues 一集的字幕时间轴：段落 + 段内字符偏移 + 毫秒。
func (s *Service) NarrationCues(abookID, itemID string) (any, error) {
	if strings.TrimSpace(abookID) == "" || strings.TrimSpace(itemID) == "" {
		return nil, errors.New("abook_id 与 item_id 都不能为空")
	}
	provider := audioNarrationProvider(s.api)
	if s.narrationAPI != nil {
		provider = s.narrationAPI
	}
	cues, err := provider.NarrationCues(abookID, itemID)
	if err != nil {
		netstate.Note(err)
		return nil, fmt.Errorf("取字幕时间轴失败: %w", err)
	}
	out := make([]any, 0, len(cues))
	for _, c := range cues {
		out = append(out, map[string]any{
			"para":  c.Para,
			"start": c.Start, "end": c.End,
		})
	}
	return out, nil
}
