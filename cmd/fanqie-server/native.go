package main

// native.go 面向「Tauri 前端平替」：把 fanqie-desktop 的 NativeAPI（camelCase 方法名与参数）
// 一对一映射到本网关能力，返回值形状与 Rust 命令层保持一致。
//
// 与 main.go 那套 snake_case 方法并存：snake_case 给 MCP / 脚本用，camelCase 给网页前端用。

import (
	"errors"
	"sort"
	"sync"

	"fanqie-go/internal/account"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/service"
	"fanqie-go/internal/store"
	"fanqie-go/internal/webapi"
)

var (
	errBookID    = errors.New("bookId 不能为空")
	errItemID    = errors.New("itemId 不能为空")
	errNoContent = errors.New("未能获取正文，可能需要登录或网络异常")
)

// mget 取 map 里的键，非 map 返回 nil。
func mget(v any, key string) any {
	if m, ok := v.(map[string]any); ok {
		return m[key]
	}
	return nil
}

// pickS 按顺序取第一个存在的字符串参数：先试前端传来的 camelCase，再退到 snake_case。
func pickS(p map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := p[k]
		if !ok || v == nil {
			continue
		}
		if s, isStr := v.(string); isStr {
			return s
		}
		return fcutil.StrOf(v)
	}
	return ""
}

// pickN 按顺序取第一个存在的整数参数。
func pickN(p map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			return int(fcutil.Num(v))
		}
	}
	return 0
}

// pickB 按顺序取第一个存在的布尔参数。
func pickB(p map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			return fcutil.Truthy(v)
		}
	}
	return false
}

// pickF 按顺序取第一个存在的浮点参数。
func pickF(p map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			return fcutil.Num(v)
		}
	}
	return 0
}

// nativeMethods 返回 camelCase 方法表，由 newGateway 合并进网关。
func nativeMethods(svc *service.Service) map[string]methodFunc {
	m := map[string]methodFunc{}

	// ---- 书城 ----

	// search(query, page) → {books,total,hasMore}
	m["search"] = func(p map[string]any) (any, error) {
		v, err := svc.Search(pickS(p, "query"))
		if err != nil {
			return nil, err
		}
		res := map[string]any{"books": []any{}, "total": 0, "hasMore": false}
		r, _ := v.(map[string]any)
		if fcutil.StrOf(r["source"]) == "app" {
			books := service.BookList(r["books"])
			res["books"] = books
			res["total"] = len(books)
			// App 搜索每页 10 条，凑满一页就认为还有下一页
			res["hasMore"] = len(books) >= 10
			return res, nil
		}
		if inner, ok := r["result"].(map[string]any); ok {
			if b, ok := inner["books"].([]any); ok {
				res["books"] = b
				res["total"] = inner["total"]
				res["hasMore"] = inner["hasMore"]
			}
		}
		return res, nil
	}

	m["bookDetail"] = func(p map[string]any) (any, error) {
		return svc.BookDetail(pickS(p, "bookId", "book_id"))
	}

	// chapters(bookId) → Chapter[]（前端当裸数组用；顺带登记顺序以便预取后几章）
	m["chapters"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		// 目录走 App 通道（网页详情页已失效），一次全量返回
		v, err := svc.Chapters(bookID, 0, service.MaxChapterLimit)
		if err != nil {
			return nil, err
		}
		arr := service.BookList(mget(v, "chapters"))
		if len(arr) == 0 {
			return []any{}, nil
		}
		ids := make([]string, 0, len(arr))
		for _, it := range arr {
			if id := fcutil.StrOf(mget(it, "id")); id != "" {
				ids = append(ids, id)
			}
		}
		chapters.RegisterBook(bookID, ids)
		return arr, nil
	}

	// chapterContent(itemId) → {content, fontCss, paraIdx}
	m["chapterContent"] = func(p map[string]any) (any, error) {
		itemID := pickS(p, "itemId", "item_id")
		if itemID == "" {
			return nil, errItemID
		}
		// 先走 App 接口 + 本地缓存（含后台预取），失败再退网页端
		if d, err := chapters.GetChapter(svc.API(), itemID); err == nil {
			return map[string]any{"content": d.Content, "fontCss": "", "paraIdx": d.ParaIdx}, nil
		}
		v, err := webapi.GetChapterContent(itemID)
		if err != nil {
			return nil, err
		}
		if s := fcutil.StrOf(mget(v, "content")); s != "" {
			return map[string]any{"content": s, "fontCss": mget(v, "fontCss"), "paraIdx": []int64{}}, nil
		}
		return nil, errNoContent
	}

	m["categories"] = func(map[string]any) (any, error) { return svc.Categories() }
	m["recommend"] = func(map[string]any) (any, error) { return svc.Recommend() }

	// rankBoards() → [{id,name,desc,group}]：榜单 tab 目录
	m["rankBoards"] = func(map[string]any) (any, error) { return svc.RankBoards(), nil }
	// rankBoard(id, limit) → {id,name,desc,books,total,hasMore}
	m["rankBoard"] = func(p map[string]any) (any, error) {
		id := pickS(p, "id", "boardId", "board_id")
		if id == "" {
			id = "recommend"
		}
		return svc.RankBoard(id, int64(pickN(p, "limit")))
	}
	m["ranking"] = func(p map[string]any) (any, error) {
		rankID := pickS(p, "rankId", "rank_id")
		if rankID == "" {
			rankID = service.DefaultRankID
		}
		return svc.Ranking(rankID, int64(pickN(p, "page")))
	}

	// ---- 段评 ----

	m["commentStats"] = func(p map[string]any) (any, error) {
		return svc.CommentStats(pickS(p, "itemId", "item_id"))
	}
	m["commentList"] = func(p map[string]any) (any, error) {
		return svc.CommentList(
			pickS(p, "itemId", "item_id"), pickS(p, "bookId", "book_id"),
			int64(pickN(p, "paraIndex", "para_index")), pickS(p, "cursor"), int64(pickN(p, "sort")),
		)
	}
	m["commentReplies"] = func(p map[string]any) (any, error) {
		return svc.CommentReplies(pickS(p, "commentId", "comment_id"), pickS(p, "cursor"))
	}
	m["commentAdd"] = func(p map[string]any) (any, error) {
		return svc.CommentAdd(
			pickS(p, "itemId", "item_id"), pickS(p, "bookId", "book_id"),
			int64(pickN(p, "paraIndex", "para_index")), pickS(p, "paraText", "para_text"), pickS(p, "text"),
		)
	}
	m["commentReply"] = func(p map[string]any) (any, error) {
		return svc.ReplyAdd(
			pickS(p, "itemId", "item_id"), pickS(p, "bookId", "book_id"),
			int64(pickN(p, "paraIndex", "para_index")), pickS(p, "paraText", "para_text"),
			pickS(p, "rootId", "root_id"), pickS(p, "toUserId", "to_user_id"),
			pickS(p, "text"), pickS(p, "toReplyId", "to_reply_id"),
		)
	}
	m["commentDigg"] = func(p map[string]any) (any, error) {
		return svc.CommentDigg(
			pickS(p, "bookId", "book_id"), pickS(p, "id"),
			pickB(p, "like"), pickB(p, "isReply", "is_reply"), int64(pickN(p, "serviceId", "service_id")),
		)
	}
	m["commentEmojis"] = func(map[string]any) (any, error) { return svc.Emojis() }

	// ---- 听书 ----

	m["audioTones"] = func(p map[string]any) (any, error) {
		return svc.AudioTones(pickS(p, "bookId", "book_id"))
	}
	m["audioPlayInfo"] = func(p map[string]any) (any, error) {
		return svc.AudioPlay(pickS(p, "itemId", "item_id"), pickS(p, "toneId", "tone_id"))
	}
	m["audioTimepoints"] = func(p map[string]any) (any, error) {
		return svc.AudioTimeline(pickS(p, "bookId", "book_id"), pickS(p, "itemId", "item_id"), pickS(p, "toneId", "tone_id"))
	}
	m["audioNarration"] = func(p map[string]any) (any, error) {
		return svc.AudioNarration(pickS(p, "bookId", "book_id"), pickS(p, "itemId", "item_id"), pickS(p, "abookId", "abook_id"))
	}

	// ---- 本地书架 / 设置 / 书签 ----

	m["getBookshelf"] = func(map[string]any) (any, error) { return shelfList(), nil }
	m["addToBookshelf"] = func(p map[string]any) (any, error) {
		return store.AddToBookshelf(p["item"]), nil
	}
	m["removeFromBookshelf"] = func(p map[string]any) (any, error) {
		return store.RemoveFromBookshelf(pickS(p, "bookId", "book_id")), nil
	}
	m["updateBookshelfItem"] = func(p map[string]any) (any, error) {
		return store.UpdateBookshelfItem(pickS(p, "bookId", "book_id"), p["data"]), nil
	}
	m["replaceBookshelf"] = func(p map[string]any) (any, error) {
		return store.ReplaceBookshelf(p["items"]), nil
	}
	m["getBookmarks"] = func(p map[string]any) (any, error) {
		return store.GetBookmarks(pickS(p, "bookId", "book_id")), nil
	}
	m["saveBookmarks"] = func(p map[string]any) (any, error) {
		return store.SaveBookmarks(pickS(p, "bookId", "book_id"), p["list"]), nil
	}
	m["getSettings"] = func(map[string]any) (any, error) { return store.GetSettings(), nil }
	m["saveSettings"] = func(p map[string]any) (any, error) {
		return store.SaveSettings(p["settings"]), nil
	}
	m["getAppearance"] = func(map[string]any) (any, error) { return store.GetAppearance(), nil }
	m["setAppearance"] = func(p map[string]any) (any, error) {
		return store.SaveAppearance(pickS(p, "mode"))
	}
	// 网关没有全局快捷键：前端据此显示「无老板键」，不当错误。
	m["bossKeyRegistered"] = func(map[string]any) (any, error) { return false, nil }

	// ---- 摸鱼窗口偏好（窗口由浏览器实现，这里只存偏好） ----

	m["getMoyuPrefs"] = func(map[string]any) (any, error) { return store.GetMoyu(), nil }
	m["saveMoyuPrefs"] = func(p map[string]any) (any, error) {
		return store.SaveMoyu(p["patch"]), nil
	}

	// ---- 账号 ----

	m["getQrcode"] = func(map[string]any) (any, error) { return account.GetQRCode() }
	m["checkQrcode"] = func(p map[string]any) (any, error) {
		return account.CheckQRCode(pickS(p, "token"))
	}
	m["getUser"] = func(map[string]any) (any, error) { return account.GetUser(), nil }
	m["logout"] = func(map[string]any) (any, error) { account.Logout(); return nil, nil }
	m["getCloudShelf"] = func(map[string]any) (any, error) {
		v, err := account.GetCloudShelf()
		if err != nil {
			return nil, err
		}
		items, _ := v.([]any)
		if items == nil {
			items = []any{}
		}
		backfillBooks(items, 0, svc.BookDetail)
		// 与 Rust 版一致：最近读过的排在最前
		sort.SliceStable(items, func(i, j int) bool {
			return fcutil.StrOf(mget(items[i], "updatedAt")) > fcutil.StrOf(mget(items[j], "updatedAt"))
		})
		return items, nil
	}
	// history() → BookshelfItem[]：数据源是 read_history/list（含只点开过书封页的书）
	// 并上云书架里从没打开过的书，形状与 getCloudShelf 相同，前端照书架卡片渲染。
	m["history"] = func(map[string]any) (any, error) {
		v, err := svc.History()
		if err != nil {
			return nil, err
		}
		items, _ := v.(map[string]any)["items"].([]any)
		if items == nil {
			items = []any{}
		}
		// 历史条目和书架条目一样缺作者：详情接口只给书名封面简介。
		// 历史动辄上百本，全查一遍太久，只补最前面这些（页面上先看到的）。
		backfillBooks(items, historyBackfillLimit, svc.BookDetail)
		sort.SliceStable(items, func(i, j int) bool {
			return fcutil.StrOf(mget(items[i], "updatedAt")) > fcutil.StrOf(mget(items[j], "updatedAt"))
		})
		return items, nil
	}
	m["addToCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, account.AddToCloudShelf(pickS(p, "bookId", "book_id"))
	}
	m["removeFromCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, account.RemoveFromCloudShelf(pickS(p, "bookId", "book_id"))
	}
	m["updateCloudProgress"] = func(p map[string]any) (any, error) {
		return nil, account.UpdateCloudProgress(
			pickS(p, "bookId", "book_id"), pickS(p, "itemId", "item_id"),
			int64(pickN(p, "index")), pickF(p, "progress"),
		)
	}

	// ---- 离线下载 ----
	// 正文落在章节缓存盘里，断网也能读；索引单本一个 json 放在 <root>/offline。

	// offlineList() → OfflineItem[]：全部离线记录，正在下载的排最前
	m["offlineList"] = func(map[string]any) (any, error) {
		items := offline.List()
		out := make([]any, 0, len(items))
		for _, it := range items {
			out = append(out, offlineItem(it))
		}
		return out, nil
	}

	// offlineStatus(bookId) → OfflineItem|null
	m["offlineStatus"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		it, ok := offline.Status(bookID)
		if !ok {
			return nil, nil
		}
		return offlineItem(it), nil
	}

	// offlineDownload(bookId, title) → OfflineItem：目录由网关自己拉，前端不必先取一遍
	m["offlineDownload"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		title := pickS(p, "title", "bookName", "book_name")
		ids, err := chapterIDs(svc, bookID)
		if err != nil {
			return nil, err
		}
		it, err := offline.Start(svc.API(), bookID, title, ids)
		if err != nil {
			return nil, err
		}
		return offlineItem(it), nil
	}

	m["offlineCancel"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		it, err := offline.Cancel(bookID)
		if err != nil {
			return nil, err
		}
		return offlineItem(it), nil
	}

	m["offlineRemove"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		return nil, offline.Remove(bookID)
	}

	// ---- 版本与更新 ----
	// 版本号就是 main.go 的 serverVersion，前端拿它显示与比对；
	// checkUpdate 先看仓库根目录的 version.json，取不到再退到 Releases API。

	m["appVersion"] = func(map[string]any) (any, error) {
		return map[string]any{"version": serverVersion, "repo": releaseRepo, "page": releasePage}, nil
	}

	m["checkUpdate"] = func(map[string]any) (any, error) {
		return checkUpdate(serverVersion)
	}

	return m
}

// offlineItem 转成前端直接能用的 JSON 形状（字段名与 Rust 侧 camelCase 对齐）
func offlineItem(it offline.Item) map[string]any {
	pct := 0
	if it.Total > 0 {
		pct = it.Done * 100 / it.Total
		if pct > 100 {
			pct = 100
		}
	}
	return map[string]any{
		"bookId":    it.BookID,
		"title":     it.Title,
		"total":     it.Total,
		"done":      it.Done,
		"failed":    it.Failed,
		"percent":   pct,
		"state":     it.State,
		"error":     it.Error,
		"missing":   len(it.Missing),
		"startedAt": it.StartedAt,
		"updatedAt": it.UpdatedAt,
	}
}

// chapterIDs 取全书章节 id（动作/目录与 chapters 同一通道），顺带登记顺序供预取使用
func chapterIDs(svc *service.Service, bookID string) ([]string, error) {
	v, err := svc.Chapters(bookID, 0, service.MaxChapterLimit)
	if err != nil {
		return nil, err
	}
	arr := service.BookList(mget(v, "chapters"))
	ids := make([]string, 0, len(arr))
	for _, it := range arr {
		if id := fcutil.StrOf(mget(it, "id")); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("这本书没有可下载的章节")
	}
	return ids, nil
}

// shelfList 本地书架统一成数组形状：nil 会让前端 map 直接抛错。
func shelfList() any {
	if arr, ok := store.GetBookshelf().([]any); ok {
		return arr
	}
	return []any{}
}

const historyBackfillLimit = 40

// backfillBooks 云书架只带 id 与标题，作者/分类要补：先用本地书架缓存，
// 仍缺作者的书再并发查详情（对应 Rust 版 account_get_cloud_shelf）。
// limit <= 0 表示不设上限。
func backfillBooks(items []any, limit int, detail func(string) (any, error)) {
	cached := map[string]any{}
	for _, it := range service.BookList(store.GetBookshelf()) {
		if book, ok := mget(it, "book").(map[string]any); ok {
			if id := fcutil.StrOf(book["id"]); id != "" {
				cached[id] = book
			}
		}
	}
	fields := []string{"author", "category", "wordCount", "cover", "latestChapter", "description"}

	need := make([]map[string]any, 0, len(items))
	for _, it := range items {
		book, ok := mget(it, "book").(map[string]any)
		if !ok {
			continue
		}
		if c, ok := cached[fcutil.StrOf(book["id"])].(map[string]any); ok {
			for _, k := range fields {
				if !fcutil.Truthy(book[k]) && fcutil.Truthy(c[k]) {
					book[k] = c[k]
				}
			}
		}
		if !fcutil.Truthy(book["author"]) {
			need = append(need, book)
		}
	}
	if limit > 0 && len(need) > limit {
		need = need[:limit]
	}
	if len(need) == 0 {
		return
	}

	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, book := range need {
		wg.Add(1)
		go func(b map[string]any) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if detail == nil {
				return
			}
			v, err := detail(fcutil.StrOf(b["id"]))
			if err != nil {
				return
			}
			for _, k := range fields {
				if x := mget(v, k); fcutil.Truthy(x) {
					b[k] = x
				}
			}
		}(book)
	}
	wg.Wait()
}
