package main

// native.go 面向「Tauri 前端平替」：把 fanqie-desktop 的 NativeAPI（camelCase 方法名与参数）
// 一对一映射到本网关能力，返回值形状与 Rust 命令层保持一致。
//
// 与 main.go 那套 snake_case 方法并存：snake_case 给 MCP / 脚本用，camelCase 给网页前端用。

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/fonts"
	"fanqie-go/internal/netstate"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/service"
	"fanqie-go/internal/store"
	"fanqie-go/internal/webapi"
)

var (
	errBookID    = errors.New("bookId 不能为空")
	errItemID    = errors.New("itemId 不能为空")
	errNoContent = errors.New("未能获取正文，可能需要登录或网络异常")
	errFontID    = errors.New("id 不能为空")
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

func pickStrings(p map[string]any, keys ...string) []string {
	for _, k := range keys {
		switch values := p[k].(type) {
		case []string:
			return values
		case []any:
			out := make([]string, 0, len(values))
			for _, value := range values {
				if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		}
	}
	return nil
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

// pickAny 按顺序取第一个存在的原始值（用于 map 入参的数值/嵌套字段）。
func pickAny(p map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			return v
		}
	}
	return nil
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

// searchPageParam 读取 search 的 page 参数（数字/字符串都容错），负数归零。
func searchPageParam(p map[string]any) int64 {
	page := int64(pickN(p, "page"))
	if page < 0 {
		page = 0
	}
	return page
}

func rpcInt64(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	default:
		return int64(fcutil.Num(v))
	}
}

// normalizeSearchRPCResult 统一 search RPC 返回 {books,total,hasMore,page}，
// 兼容 App 结果、网页兜底（result 嵌套）与旧调用方字段。
func normalizeSearchRPCResult(v any, page int64) map[string]any {
	if page < 0 {
		page = 0
	}
	res := map[string]any{"books": []any{}, "total": 0, "hasMore": false, "page": page}
	r, _ := v.(map[string]any)
	if r == nil {
		return res
	}
	if inner, ok := r["result"].(map[string]any); ok {
		if b, ok := inner["books"].([]any); ok {
			res["books"] = b
		}
		if t, ok := inner["total"]; ok && t != nil {
			res["total"] = t
		}
		if hm, ok := inner["hasMore"].(bool); ok {
			res["hasMore"] = hm
		}
	}
	if b, ok := r["books"].([]any); ok {
		res["books"] = b
	}
	if t, ok := r["total"]; ok && t != nil {
		res["total"] = t
	}
	if hm, ok := r["hasMore"].(bool); ok {
		res["hasMore"] = hm
	}
	if p, ok := r["page"]; ok && p != nil {
		res["page"] = rpcInt64(p)
	}
	if _, ok := r["hasMore"]; !ok && fcutil.StrOf(r["source"]) == "app" {
		if books, ok := res["books"].([]any); ok {
			res["hasMore"] = len(books) >= 10
		}
	}
	if t, ok := res["total"]; !ok || t == nil {
		if books, ok := res["books"].([]any); ok {
			res["total"] = len(books)
		}
	}
	for _, k := range []string{"type", "source", "note"} {
		if v, ok := r[k]; ok && v != nil {
			res[k] = v
		}
	}
	return res
}

// nativeMethods 返回 camelCase 方法表，由 newGateway 合并进网关。
func nativeMethods(svc *service.Service) map[string]methodFunc {
	m := map[string]methodFunc{}

	// ---- 书城 ----

	// search(query, page) → {books,total,hasMore,page}
	m["search"] = func(p map[string]any) (any, error) {
		page := searchPageParam(p)
		searchType := service.NormalizeSearchType(pickS(p, "type", "searchType", "search_type", "tab"))
		v, err := svc.SearchTyped(pickS(p, "query"), page, searchType)
		if err != nil {
			return nil, err
		}
		out := normalizeSearchRPCResult(v, page)
		if _, ok := out["type"]; !ok {
			out["type"] = searchType
		}
		return out, nil
	}

	// searchTab(query, tab?, offset?, count?, passback?) → 7.5.1 搜索分类真实结果
	// tab 支持 all/community/drama/manju/comic/audio/book/buybook/fulltext/user（或数字 tab_type）。
	m["searchTab"] = func(p map[string]any) (any, error) {
		offset := int64(pickN(p, "offset"))
		if _, ok := p["offset"]; !ok {
			if _, hasPage := p["page"]; hasPage {
				offset = int64(pickN(p, "page")) * 10
			}
		}
		return svc.SearchTab(
			pickS(p, "query", "keyword", "q"),
			pickS(p, "tab", "tabType", "tab_type", "type"),
			offset,
			int64(pickN(p, "count")),
			pickS(p, "passback", "pass_back"),
		)
	}

	// bookDetail(bookId) → Book
	// 在线成功就顺手留一份本地快照；失败时先读快照，再退到离线记录拼出来的详情。
	// 没有这层兜底，整本书明明已经下到本地，断网打开详情页却显示「书籍不存在」。
	m["bookDetail"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		// 已经判定断网就不打上游了：详情走签名通道，断网要干等 15 秒超时，
		// 而本地多半有快照，直接给出去比转圈快得多。
		var v any
		var err error
		online := !netstate.Offline()
		if online {
			v, err = svc.BookDetail(bookID)
			if err != nil {
				netstate.Note(err)
			}
		}
		if online && err == nil {
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				offline.SaveCatalogBook(bookID, m)
				return v, nil
			}
		}
		// 本地优先：断网 / 上游失败 / 上游给了空壳，都读快照与离线记录。
		if m, ok := offline.CatalogBook(bookID); ok {
			return m, nil
		}
		if m, ok := offline.SyntheticBook(bookID); ok {
			return m, nil
		}
		if !online || err != nil {
			// 断网且本地什么都没有：给一句能看懂的，而不是上游的 dial 错误
			return nil, errors.New("这本书还没有离线缓存，联网后再打开一次")
		}
		return v, nil
	}

	// audioOrigin(bookId) → {novelId, audioBookId, fromAudio}
	// 听书榜里拿到的是有声书 id，打开时要切到原小说目录并起主播口播稿。
	m["audioOrigin"] = func(p map[string]any) (any, error) {
		return svc.AudioOrigin(pickS(p, "bookId", "book_id"))
	}

	// chapters(bookId) → Chapter[]（前端当裸数组用；顺带登记顺序以便预取后几章）
	m["chapters"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		// 目录走 App 通道（网页详情页已失效），一次全量返回。
		// 断网时不打上游，直接用本地快照 / 离线记录拼出来的目录。
		var v any
		var err error
		online := !netstate.Offline()
		if online {
			v, err = svc.Chapters(bookID, 0, service.MaxChapterLimit)
			if err != nil {
				netstate.Note(err)
			}
		}
		arr := []any{}
		if online && err == nil {
			arr = service.BookList(mget(v, "chapters"))
			if len(arr) > 0 {
				offline.SaveCatalogChapters(bookID, arr)
			}
		}
		// 没联网、或联网没拿到任何章：一律走本地。快照优先（标题分级都全），
		// 没有快照就用离线记录里的章节顺序拼一份，至少能点进去读。
		if len(arr) == 0 {
			if saved := offline.CatalogChapters(bookID); len(saved) > 0 {
				arr = saved
			} else {
				arr = offline.SyntheticChapters(bookID)
			}
		}
		if len(arr) == 0 {
			if err != nil {
				return nil, err
			}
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

	// chapterPayload 把缓存的章节转成前端要的形状，顺手把每张图的取图信息写到侧车。
	// 在线读取和断网只读本地两条路都走它，免得两边各写一遍。
	chapterPayload := func(d chapters.ChapterData, comicQuality string, allowLocalFallback bool) map[string]any {
		// 漫画图要先记下"怎么取回来"（地址 + 章级密钥），前端才能通过 /comic-img 拿到明文；
		// 侧车写失败不影响阅读，只是那张图会退化成直接连 CDN。
		for _, im := range d.Images {
			_ = chapters.SaveImageSourceQuality(im, comicQuality)
		}
		return map[string]any{
			"content": d.Content,
			"fontCss": "",
			"paraIdx": d.ParaIdx,
			"images":  localImages(d.Images, comicQuality, allowLocalFallback),
		}
	}

	// chapterContent(itemId) → {content, fontCss, paraIdx}
	m["chapterContent"] = func(p map[string]any) (any, error) {
		itemID := pickS(p, "itemId", "item_id")
		if itemID == "" {
			return nil, errItemID
		}
		force := false
		if v, ok := p["force"].(bool); ok {
			force = v
		}
		comicQuality := appapi.NormalizeComicQuality(pickS(p, "comicQuality", "comic_quality", "quality"))
		// 断网时一次上游都不会发：正文这条路失败要干等 15~30 秒超时，最后
		// 还是抛一句 dial 错误，前端只能把它翻成"网络连接失败"，用户根本不知道
		// 是「这章没下到本地」。有缓存就给缓存，没有就明说。
		if netstate.Offline() {
			if d, ok := chapters.CachedData(itemID); ok && (d.Content != "" || len(d.Images) > 0) {
				return chapterPayload(d, comicQuality, true), nil
			}
			return nil, errors.New("这一章还没有缓存到本地，联网后再打开一次")
		}
		// 先走 App 接口 + 本地缓存（含后台预取），失败再退网页端。
		// force 用于漫画单页重试：绕过章节缓存，拿回新的图片签名地址。
		var (
			d   chapters.ChapterData
			err error
		)
		if force {
			d, err = chapters.RefreshChapter(svc.API(), itemID)
		} else {
			d, err = chapters.GetChapter(svc.API(), itemID)
		}
		if err == nil {
			// 老缓存缺 encrypt_key 的重拉已经在 chapters.GetChapter 里做了（ImagesResolvable 判据），
			// 这里不再重复请求，否则每打开一次坏缓存章就多打一次网络。
			return chapterPayload(d, comicQuality, false), nil
		} else {
			netstate.Note(err)
		}
		v, err := webapi.GetChapterContent(itemID)
		if err != nil {
			netstate.Note(err)
			// 两条通道都失败时才看本地：走到这里说明要么没缓存，要么缓存被判坏了。
			if d, ok := chapters.CachedData(itemID); ok && (d.Content != "" || len(d.Images) > 0) {
				return chapterPayload(d, comicQuality, true), nil
			}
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
	// dramaPlay(seriesId, videoId, quality) → 短剧分集 + 某一集的 mp4 直链（videoId 空则第一集）
	m["dramaPlay"] = func(p map[string]any) (any, error) {
		return svc.DramaPlay(
			pickS(p, "seriesId", "series_id"),
			pickS(p, "videoId", "video_id"),
			pickS(p, "quality"),
		)
	}
	// offlineDramaPlay(seriesId, videoId, quality) → 只含本地已下载分集的离线全剧数据。
	m["offlineDramaPlay"] = func(p map[string]any) (any, error) {
		return svc.OfflineDramaPlay(
			pickS(p, "seriesId", "series_id"),
			pickS(p, "videoId", "video_id"),
			pickS(p, "quality"),
		)
	}
	// dramaSeasons(seriesId) → 短剧所属合集的多季列表（不依赖原著）。
	m["dramaSeasons"] = func(p map[string]any) (any, error) {
		return svc.DramaSeasons(pickS(p, "seriesId", "series_id"))
	}
	m["dramaResolutions"] = func(p map[string]any) (any, error) {
		return svc.DramaResolutions(pickS(p, "videoId", "video_id"))
	}
	m["dramaRecommendations"] = func(p map[string]any) (any, error) {
		return svc.DramaRecommendations(pickS(p, "seriesId", "series_id"))
	}
	m["dramaLike"] = func(p map[string]any) (any, error) {
		return svc.DramaLike(pickS(p, "videoId", "video_id"), pickB(p, "like"))
	}
	// dramaComments(seriesId, count, channel, cursor) → 短剧评论列表
	m["dramaComments"] = func(p map[string]any) (any, error) {
		return svc.DramaComments(
			pickS(p, "seriesId", "series_id"),
			pickN(p, "count"),
			pickN(p, "channel", "serverChannel", "server_channel"),
			pickS(p, "cursor"),
		)
	}
	// dramaCommentFeed(targetId, kind, count, cursor): short-drama comments.
	// kind = "series" (series-level) or "ep" (episode-level), max 100 per call.
	m["dramaCommentFeed"] = func(p map[string]any) (any, error) {
		return svc.DramaCommentFeed(
			pickS(p, "targetId", "target_id", "id"),
			pickS(p, "kind"),
			pickN(p, "count"),
			pickS(p, "cursor"),
		)
	}
	// dramaReplyFeed(commentId, groupId, count, cursor): threaded replies.
	m["dramaReplyFeed"] = func(p map[string]any) (any, error) {
		return svc.DramaReplyFeed(
			pickS(p, "commentId", "comment_id"),
			pickS(p, "groupId", "group_id"),
			pickN(p, "count"),
			pickS(p, "cursor"),
		)
	}
	// dramaTimePoint(bookId): episode-to-chapter mapping.
	m["dramaTimePoint"] = func(p map[string]any) (any, error) {
		return svc.DramaTimePoint(
			pickS(p, "bookId", "book_id"),
			pickS(p, "seriesId", "series_id"),
		)
	}
	// dramaEmoticon(bookId): app-side emoji pack.
	m["dramaEmoticon"] = func(p map[string]any) (any, error) {
		return svc.DramaEmoticon(pickS(p, "bookId", "book_id"))
	}
	// dramaProbe(seriesId): 轻量探活，只读短剧详情缓存，确认这本书有没有可播放的改编剧。
	m["dramaProbe"] = func(p map[string]any) (any, error) {
		return svc.DramaProbe(pickS(p, "seriesId", "series_id", "id"))
	}
	// dramaProbeBatch(seriesIds): 并发探活一批改编剧，供“其他改编”一次取全。
	m["dramaProbeBatch"] = func(p map[string]any) (any, error) {
		return svc.DramaProbeBatch(dramaSeriesIDList(p))
	}
	// dramaCommentAdd(targetId, kind, seriesId, text, score, watchSeconds): post a drama comment.
	// watchSeconds 是本次观看秒数，服务端用它校验「观看满 N 分钟」类规则。
	m["dramaCommentAdd"] = func(p map[string]any) (any, error) {
		return svc.DramaCommentAdd(
			pickS(p, "targetId", "target_id", "id"),
			pickS(p, "kind"),
			pickS(p, "seriesId", "series_id"),
			pickS(p, "text"),
			pickN(p, "score"),
			pickN(p, "watchSeconds", "watch_seconds"),
		)
	}
	// dramaCommentDelete(commentId): 删除自己的短剧剧评/集评。
	m["dramaCommentDelete"] = func(p map[string]any) (any, error) {
		return svc.DramaCommentDelete(
			pickS(p, "commentId", "comment_id", "id"),
			int64(pickN(p, "serviceId", "service_id")),
		)
	}
	// dramaCommentDigg(commentId, serviceId, like): 给短剧评论/回复点赞或取消点赞。
	m["dramaCommentDigg"] = func(p map[string]any) (any, error) {
		return svc.DramaCommentDigg(
			pickS(p, "commentId", "comment_id", "id"),
			int64(pickN(p, "serviceId", "service_id")),
			pickB(p, "like"),
		)
	}
	// dramaDanmakuAdd(videoId, seriesId, text, offsetMs): post one danmaku.
	m["dramaDanmakuAdd"] = func(p map[string]any) (any, error) {
		return svc.DramaDanmakuAdd(
			pickS(p, "videoId", "video_id"),
			pickS(p, "seriesId", "series_id"),
			pickS(p, "text"),
			int64(pickN(p, "offsetMs", "offset_ms", "offset")),
		)
	}
	// dramaReplyAdd(groupId, rootId, toUserId, toReplyId, text): reply to a drama comment.
	// groupId 是被回复评论所在的 group_id（剧评传 seriesId、集评传 videoId），必填。
	// 这里不接受 seriesId 回退：集评的 group_id 必须是 vid，回退成 seriesId 会静默发到错误的组，
	// 宁可直接报「group_id 不能为空」。
	m["dramaReplyAdd"] = func(p map[string]any) (any, error) {
		return svc.DramaReplyAdd(
			pickS(p, "groupId", "group_id"),
			pickS(p, "rootId", "root_id", "commentId", "comment_id"),
			pickS(p, "toUserId", "to_user_id", "userId", "user_id"),
			pickS(p, "toReplyId", "to_reply_id"),
			pickS(p, "text"),
		)
	}
	m["dramaCached"] = func(p map[string]any) (any, error) {
		return svc.CachedDramaVideos(pickStrings(p, "videoIds", "video_ids"), pickS(p, "quality")), nil
	}
	m["dramaDownload"] = func(p map[string]any) (any, error) {
		return svc.StartDramaDownload(pickS(p, "videoId", "video_id"), pickS(p, "quality"), offline.DramaMeta{
			SeriesID:     pickS(p, "seriesId", "series_id"),
			Title:        pickS(p, "title"),
			Cover:        pickS(p, "cover"),
			EpisodeCount: pickN(p, "episodeCount", "episode_count"),
			Index:        pickN(p, "index"),
		})
	}
	m["dramaDownloadStatus"] = func(p map[string]any) (any, error) {
		return svc.DramaDownloadStatus(pickS(p, "videoId", "video_id"), pickS(p, "quality"))
	}
	m["dramaDownloadStatuses"] = func(p map[string]any) (any, error) {
		return svc.DramaDownloadStatuses(pickStrings(p, "videoIds", "video_ids"), pickS(p, "quality")), nil
	}
	m["dramaDownloadCancel"] = func(p map[string]any) (any, error) {
		return svc.CancelDramaDownload(pickS(p, "videoId", "video_id"), pickS(p, "quality"))
	}
	m["dramaOpenFolder"] = func(p map[string]any) (any, error) {
		return svc.DramaOpenFolder(pickS(p, "seriesId", "series_id"))
	}
	m["dramaDeleteFiles"] = func(p map[string]any) (any, error) {
		return svc.DramaDeleteFiles(pickS(p, "seriesId", "series_id"), pickStrings(p, "videoIds", "video_ids"))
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
	// bookReviews(bookId, sort?, cursor?, count?) → {items,cursor,hasMore,total}
	// bookReviewSummary(bookId) → {score,total,scoreCount,dist,distAvailable}
	m["bookReviews"] = func(p map[string]any) (any, error) {
		return svc.BookReviews(
			pickS(p, "bookId", "book_id"), pickS(p, "sort"), pickS(p, "cursor"), int64(pickN(p, "count")),
		)
	}
	m["bookReviewSummary"] = func(p map[string]any) (any, error) {
		return svc.BookReviewSummary(pickS(p, "bookId", "book_id"))
	}
	// bookReviewLike(bookId, reviewId, liked|action) → {liked, likedCount, status, bookId, reviewId}
	m["bookReviewLike"] = func(p map[string]any) (any, error) {
		liked := false
		if action := strings.ToLower(strings.TrimSpace(pickS(p, "action"))); action != "" {
			switch action {
			case "like", "digg", "agree":
				liked = true
			case "unlike", "undigg", "cancel", "cancel_like":
				liked = false
			default:
				return nil, errors.New("action 只能是 like 或 unlike")
			}
		} else if _, ok := p["liked"]; ok {
			liked = pickB(p, "liked", "like")
		} else {
			return nil, errors.New("liked 或 action 参数不能为空")
		}
		return svc.BookReviewLike(
			pickS(p, "bookId", "book_id"), pickS(p, "reviewId", "review_id", "commentId", "comment_id"), liked,
		)
	}
	// bookReviewReplies(reviewId, bookId?, cursor?, count?) → {items,cursor,hasMore,total}
	m["bookReviewReplies"] = func(p map[string]any) (any, error) {
		return svc.BookReviewReplies(
			pickS(p, "reviewId", "review_id", "commentId", "comment_id"), pickS(p, "cursor"), pickN(p, "count"),
		)
	}
	// userProfile(userId?) → 公开资料；userId 为空/self 表示当前登录用户
	m["userProfile"] = func(p map[string]any) (any, error) {
		return svc.UserProfile(pickS(p, "userId", "user_id", "uid"))
	}
	// userBookshelf(userId?, cursor?, count?, tabName?) → {items,filters,total,cursor,hasMore}
	m["userBookshelf"] = func(p map[string]any) (any, error) {
		return svc.UserBookshelf(
			pickS(p, "userId", "user_id", "uid"), pickS(p, "cursor"), pickN(p, "count"),
			pickS(p, "tabName", "tab_name", "tab"),
		)
	}
	// userReviews(userId?, cursor?, count?) → {items,cursor,hasMore,total}
	m["userReviews"] = func(p map[string]any) (any, error) {
		return svc.UserReviews(
			pickS(p, "userId", "user_id", "uid"), pickS(p, "cursor"), pickN(p, "count"),
		)
	}
	// authorProfile(userId, offset?, count?) → {userId, profile, books, total, hasMore, nextOffset}
	m["authorProfile"] = func(p map[string]any) (any, error) {
		return svc.AuthorProfile(
			pickS(p, "userId", "user_id", "uid", "authorId", "author_id"),
			int64(pickN(p, "offset")), int64(pickN(p, "count")),
		)
	}
	// userProfileTab(userId, tab, cursor?, count?) → {userId, tab, tabType, items, cursor, hasMore, total, tabs, subTabs}
	// tab: reviews(18)|creation(17)|discussion(19)|author(2)
	m["userProfileTab"] = func(p map[string]any) (any, error) {
		return svc.UserProfileTab(
			pickS(p, "userId", "user_id", "uid"),
			pickS(p, "tab", "tabType", "tab_type", "type"),
			pickS(p, "cursor"), int64(pickN(p, "count")),
		)
	}
	// userCreation(userId, cursor?, count?) → 用户主页「创作」tab
	m["userCreation"] = func(p map[string]any) (any, error) {
		return svc.UserProfileTab(
			pickS(p, "userId", "user_id", "uid"), "creation",
			pickS(p, "cursor"), int64(pickN(p, "count")),
		)
	}
	// userDiscussion(userId, cursor?, count?) → 用户主页「讨论」tab
	m["userDiscussion"] = func(p map[string]any) (any, error) {
		return svc.UserProfileTab(
			pickS(p, "userId", "user_id", "uid"), "discussion",
			pickS(p, "cursor"), int64(pickN(p, "count")),
		)
	}
	// audioFeed(offset?, cellId?, planId?, sessionId?, algoType?) → 书城「听书」频道 feed
	m["audioFeed"] = func(p map[string]any) (any, error) {
		return svc.AudioFeed(
			int64(pickN(p, "offset")),
			pickS(p, "cellId", "cell_id"),
			pickS(p, "planId", "plan_id"),
			pickS(p, "sessionId", "session_id"),
			int64(pickN(p, "algoType", "algo_type")),
		)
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
	m["narrationCatalog"] = func(p map[string]any) (any, error) {
		return svc.NarrationCatalog(pickS(p, "abookId", "abook_id"))
	}
	m["narrationScript"] = func(p map[string]any) (any, error) {
		return svc.NarrationScript(pickS(p, "abookId", "abook_id"), pickS(p, "itemId", "item_id"))
	}
	m["narrationCues"] = func(p map[string]any) (any, error) {
		return svc.NarrationCues(pickS(p, "abookId", "abook_id"), pickS(p, "itemId", "item_id"))
	}
	m["narrationEpisodeLocation"] = func(p map[string]any) (any, error) {
		return svc.API().NarrationEpisodeLocation(
			pickS(p, "abookId", "abook_id"), pickS(p, "itemId", "item_id"),
		)
	}
	m["cacheNarrationText"] = func(p map[string]any) (any, error) {
		return svc.CacheNarrationText(pickS(p, "abookId", "abook_id"), pickS(p, "itemId", "item_id"))
	}
	m["preheatNarrationNext"] = func(p map[string]any) (any, error) {
		return svc.PreheatNarrationNext(pickS(p, "abookId", "abook_id"), pickS(p, "itemId", "item_id"))
	}
	m["preheatAudio"] = func(p map[string]any) (any, error) {
		return svc.PreheatAudio(pickS(p, "itemId", "item_id"), pickS(p, "toneId", "tone_id"))
	}
	m["audioCacheStats"] = func(p map[string]any) (any, error) {
		return audioCacheStats(svc, p)
	}
	m["audioCacheClear"] = func(p map[string]any) (any, error) {
		return audioCacheClear(svc, p)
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
	// 书架分组只存本地，和云书架同步互不影响
	m["getShelfGroups"] = func(map[string]any) (any, error) { return store.GetShelfGroups(), nil }
	m["saveShelfGroups"] = func(p map[string]any) (any, error) {
		return store.SaveShelfGroups(p["groups"]), nil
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

	// ---- 导入字体 ----
	// 上游是 Tauri 的系统选择框；网关里改成前端把 { name, data(base64) } 传上来，
	// 字节走 JSON 是无奈之举：WS 通道只有这一条，字体一般几 MB，够用。

	// fontList() → {id,name}[]
	m["fontList"] = func(map[string]any) (any, error) { return fonts.List(), nil }

	// fontImport(name, data) → {id,name}：data 是 base64 的字体文件
	m["fontImport"] = func(p map[string]any) (any, error) {
		name := pickS(p, "name", "fileName", "file_name")
		if name == "" {
			return nil, errors.New("缺少字体文件名")
		}
		raw, _ := p["data"].(string)
		if raw == "" {
			return nil, errors.New("缺少字体文件内容")
		}
		// 前端传的可能带 data: 前缀，剥掉再解
		if i := strings.Index(raw, ","); strings.HasPrefix(raw, "data:") && i > 0 {
			raw = raw[i+1:]
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New("字体内容不是合法的 base64")
		}
		return fonts.Import(name, data)
	}

	// fontData(id) → { data(base64), name }：字体文件原始字节
	m["fontData"] = func(p map[string]any) (any, error) {
		id := pickS(p, "id")
		if id == "" {
			return nil, errFontID
		}
		data, err := fonts.Data(id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": base64.StdEncoding.EncodeToString(data)}, nil
	}

	// fontRemove(id) → 剩余清单
	m["fontRemove"] = func(p map[string]any) (any, error) {
		id := pickS(p, "id")
		if id == "" {
			return nil, errFontID
		}
		return fonts.Remove(id)
	}

	m["getAppearance"] = func(map[string]any) (any, error) { return store.GetAppearance(), nil }
	m["setAppearance"] = func(p map[string]any) (any, error) {
		return store.SaveAppearance(pickS(p, "mode"))
	}
	// 网关没有全局快捷键：前端据此显示「无老板键」，不当错误。
	m["bossKeyRegistered"] = func(map[string]any) (any, error) { return false, nil }

	// ---- 账号 ----

	m["getQrcode"] = func(map[string]any) (any, error) {
		svc.RememberCurrentAccountFingerprint()
		return account.GetQRCode()
	}
	m["checkQrcode"] = func(p map[string]any) (any, error) {
		result, err := account.CheckQRCode(pickS(p, "token"))
		if err == nil {
			if rm, ok := result.(map[string]any); ok && rm["status"] == "success" {
				if deviceErr := svc.ActivateCurrentAccountDevice(); deviceErr != nil {
					rm["deviceWarning"] = deviceErr.Error()
				}
			}
		}
		return result, err
	}
	m["getUser"] = func(map[string]any) (any, error) {
		user := account.GetUser()
		if user != nil {
			_ = svc.EnsureCurrentAccountDevice()
		}
		return user, nil
	}
	m["logout"] = func(map[string]any) (any, error) {
		account.Logout()
		if account.CurrentAccountID() != "" {
			_ = svc.EnsureCurrentAccountDevice()
		}
		return nil, nil
	}
	m["cancelLogin"] = func(map[string]any) (any, error) {
		account.CancelLogin()
		return map[string]any{"ok": true}, nil
	}
	m["listAccounts"] = func(map[string]any) (any, error) { return svc.ListAccounts(), nil }
	m["switchAccount"] = func(p map[string]any) (any, error) {
		return svc.SwitchAccount(pickS(p, "accountId", "account_id"))
	}
	m["removeAccount"] = func(p map[string]any) (any, error) {
		if err := svc.RemoveAccount(pickS(p, "accountId", "account_id")); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	}
	m["getCloudShelf"] = func(map[string]any) (any, error) {
		// 断网时云书架拉不到，但本地存着上一次同步的结果：给出去比报错好，
		// 前端那句话也就不会糊到用户脸上。
		var items []any
		var err error
		if !netstate.Offline() {
			v, serr := svc.CloudShelf()
			err = serr
			if serr != nil {
				netstate.Note(err)
			} else if payload, ok := v.(map[string]any); ok {
				items, _ = payload["items"].([]any)
			}
		}
		if items == nil {
			// 拉不到就用本地书架顶着：里面已经是上一次同步合并后的结果，
			// 断网时用户看到的书架不该是空的。
			if cached, ok := store.GetBookshelf().([]any); ok && len(cached) > 0 {
				return cached, nil
			}
			if !netstate.Offline() && err != nil {
				return nil, err
			}
			return []any{}, nil
		}
		// 与 Rust 版一致：最近读过的排在最前
		sort.SliceStable(items, func(i, j int) bool {
			return fcutil.StrOf(mget(items[i], "updatedAt")) > fcutil.StrOf(mget(items[j], "updatedAt"))
		})
		backfillBooks(items, historyBackfillLimit, svc.BookDetailCached)
		return items, nil
	}
	// history() → BookshelfItem[]：数据源是 read_history/list（含只点开过书封页的书）
	// 并上云书架里从没打开过的书，形状与 getCloudShelf 相同，前端照书架卡片渲染。
	m["history"] = func(map[string]any) (any, error) {
		v, err := svc.History()
		if err != nil {
			netstate.Note(err)
			// 断网时历史拉不到：本地书架是上一次同步的结果，拿它顶着，
			// 比让用户对着「网络连接失败」的空页强。
			if netstate.Offline() || netstate.IsNetworkError(err) {
				if cached, ok := store.GetBookshelf().([]any); ok && len(cached) > 0 {
					return cached, nil
				}
			}
			return nil, err
		}
		items, _ := v.(map[string]any)["items"].([]any)
		if items == nil {
			items = []any{}
		}
		// 历史条目和书架条目一样缺作者：详情接口只给书名封面简介。
		// 历史动辄上百本，全查一遍太久，只补最前面这些（页面上先看到的）。
		// 走带缓存的详情：同一本书第二次进来直接命中，不再吃 6 秒节流。
		backfillBooks(items, historyBackfillLimit, svc.BookDetailCached)
		sort.SliceStable(items, func(i, j int) bool {
			return fcutil.StrOf(mget(items[i], "updatedAt")) > fcutil.StrOf(mget(items[j], "updatedAt"))
		})
		return items, nil
	}
	m["addToCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, account.AddToCloudShelf(pickS(p, "bookId", "book_id"))
	}
	m["removeFromCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, account.RemoveFromCloudShelf(
			pickS(p, "bookId", "book_id"),
			pickS(p, "bookType", "book_type"),
		)
	}
	// 短剧收藏走独立的视频书架接口，不能复用小说书架的 add/delete。
	m["addVideoToCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, svc.AddVideoToShelf(pickS(p, "seriesId", "series_id", "bookId", "book_id"))
	}
	m["removeVideoFromCloudShelf"] = func(p map[string]any) (any, error) {
		return nil, svc.RemoveVideoFromShelf(pickS(p, "seriesId", "series_id", "bookId", "book_id"))
	}
	m["updateCloudProgress"] = func(p map[string]any) (any, error) {
		return nil, account.UpdateCloudProgress(
			pickS(p, "bookId", "book_id"), pickS(p, "itemId", "item_id"),
			int64(pickN(p, "index")), pickF(p, "progress"),
		)
	}
	m["updateVideoCloudProgress"] = func(p map[string]any) (any, error) {
		return nil, account.UpdateVideoProgress(
			pickS(p, "seriesId", "series_id", "bookId", "book_id"),
			pickS(p, "videoId", "video_id", "itemId", "item_id"),
			int64(pickN(p, "index")),
			int64(pickN(p, "positionMs", "position_ms")),
			int64(pickN(p, "cumulativeMs", "cumulative_ms")),
			int64(pickN(p, "totalMs", "total_ms")),
			int64(pickN(p, "episodeCount", "episode_count")),
		)
	}

	// ---- 离线下载 ----
	// 正文落在章节缓存盘里，断网也能读；索引单本一个 json 放在 <root>/offline。

	// offlineList() → OfflineItem[]：全部离线记录，正在下载的排最前
	m["offlineList"] = func(map[string]any) (any, error) {
		items := svc.OfflineItems()
		out := make([]any, 0, len(items))
		for _, it := range items {
			out = append(out, offlineItem(it))
		}
		return out, nil
	}

	// offlineDramaEnriching() → bool：书架短剧分集表是否仍在后台补全
	m["offlineDramaEnriching"] = func(map[string]any) (any, error) {
		return svc.DramaOfflineEnriching(), nil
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
		// from / to 是用户在正文页自己圈的范围，不传就是整本
		opts := offline.Options{
			From:         pickS(p, "from", "startChapterId", "start_chapter_id"),
			To:           pickS(p, "to", "endChapterId", "end_chapter_id"),
			Cover:        pickS(p, "cover"),
			ComicLayout:  pickS(p, "comicLayout", "comic_layout"),
			ComicQuality: pickS(p, "comicQuality", "comic_quality", "quality"),
		}
		it, err := offline.Start(svc.API(), bookID, title, ids, opts)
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

	// chapterCached(bookId) → string[]：这本书哪些章的正文已经在本地。
	// 目录抽屉拿它给已缓存的章打勾，用户不用点进去才知道哪章下过了。
	m["chapterCached"] = func(p map[string]any) (any, error) {
		bookID := pickS(p, "bookId", "book_id")
		if bookID == "" {
			return nil, errBookID
		}
		ids, err := chapterIDs(svc, bookID)
		if err != nil {
			return nil, err
		}
		hit := chapters.CachedIDs(ids, bookID)
		out := make([]any, 0, len(hit))
		for _, id := range ids {
			if hit[id] {
				out = append(out, id)
			}
		}
		return out, nil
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

	// ---- 消息中心（只读） ----
	m["messageCenter"] = func(p map[string]any) (any, error) {
		return svc.MessageCenter(pickB(p, "refresh"))
	}
	m["messageList"] = func(p map[string]any) (any, error) {
		return svc.MessageList(
			pickS(p, "kind"),
			pickS(p, "cursor"),
			pickN(p, "count"),
			pickB(p, "refresh"),
		)
	}

	// ---- 我的群聊（只读） ----
	m["imGroups"] = func(p map[string]any) (any, error) {
		return svc.IMGroups(pickS(p, "cursor"), pickN(p, "limit"), pickB(p, "refresh"))
	}
	m["imMessages"] = func(p map[string]any) (any, error) {
		conversationID := pickS(p, "conversationId", "conversation_id")
		if conversationID == "" {
			return nil, errors.New("conversationId 不能为空")
		}
		return svc.IMMessages(
			conversationID,
			pickS(p, "conversationShortId", "conversation_short_id"),
			pickN(p, "conversationType", "conversation_type"),
			pickN(p, "direction"),
			int64(pickN(p, "anchorIndex", "anchor_index")),
			pickN(p, "limit"),
			pickS(p, "cursor"),
		)
	}

	// ---- 社区广场（只读） ----
	m["plazaFeed"] = func(p map[string]any) (any, error) {
		return svc.PlazaFeed(pickB(p, "refresh"))
	}
	m["plazaMore"] = func(p map[string]any) (any, error) {
		return svc.PlazaMore(
			pickS(p, "sessionId", "session_id"),
			int64(pickN(p, "nextOffset", "next_offset")),
			pickS(p, "cellId", "cell_id"),
			pickS(p, "cellSubId", "cell_sub_id"),
			pickN(p, "limit"),
		)
	}
	m["postDetail"] = func(p map[string]any) (any, error) {
		postID := pickS(p, "postId", "post_id")
		if postID == "" {
			return nil, errors.New("postId 不能为空")
		}
		return svc.PostDetail(postID)
	}
	m["postComments"] = func(p map[string]any) (any, error) {
		postID := pickS(p, "postId", "post_id")
		if postID == "" {
			return nil, errors.New("postId 不能为空")
		}
		return svc.PostComments(postID, pickS(p, "cursor"), pickN(p, "count"))
	}
	m["circleList"] = func(p map[string]any) (any, error) {
		return svc.CircleList(pickS(p, "category"), pickS(p, "cursor"), pickN(p, "limit"), pickB(p, "refresh"))
	}
	// circleSync(cursor?, count?) → 当前账号已订阅/同步圈子 {items,cursor,hasMore,total}
	m["circleSync"] = func(p map[string]any) (any, error) {
		return svc.CircleSync(pickS(p, "cursor"), pickN(p, "count", "limit"))
	}
	m["circleFeed"] = func(p map[string]any) (any, error) {
		return svc.CircleFeed(
			pickS(p, "forumId", "forum_id"),
			pickS(p, "sort"),
			pickS(p, "cursor"),
			pickN(p, "limit"),
			pickB(p, "refresh"),
		)
	}

	// ---- 社区广场（只读） ----
	m["communityFeed"] = func(p map[string]any) (any, error) {
		var cursor *service.CommunityFeedCursor
		if cm, ok := p["cursor"].(map[string]any); ok {
			cursor = &service.CommunityFeedCursor{
				Offset:      int64(fcutil.Num(pickAny(cm, "offset"))),
				SessionID:   pickS(cm, "sessionId", "session_id"),
				CellID:      pickS(cm, "cellId", "cell_id"),
				CellSubID:   pickS(cm, "cellSubId", "cell_sub_id"),
				VersionTag:  pickS(cm, "versionTag", "version_tag"),
				AlgoType:    int64(fcutil.Num(pickAny(cm, "algoType", "algo_type"))),
				BookstoreID: pickS(cm, "bookstoreId", "bookstore_id"),
			}
		}
		return svc.CommunityFeed(pickS(p, "tab"), cursor, pickB(p, "refresh"))
	}
	m["communityPostDetail"] = func(p map[string]any) (any, error) {
		postID := pickS(p, "postId", "post_id")
		if postID == "" {
			return nil, errors.New("postId 不能为空")
		}
		return svc.CommunityPostDetail(
			postID,
			pickS(p, "forumBookId", "forum_book_id"),
			pickS(p, "relativeId", "relative_id"),
			pickS(p, "relativeType", "relative_type"),
			pickS(p, "sourceType", "source_type"),
		)
	}
	m["communityTopicDetail"] = func(p map[string]any) (any, error) {
		topicID := pickS(p, "topicId", "topic_id")
		if topicID == "" {
			return nil, errors.New("topicId 不能为空")
		}
		return svc.CommunityTopicDetail(topicID)
	}
	m["communityTopicFeed"] = func(p map[string]any) (any, error) {
		topicID := pickS(p, "topicId", "topic_id")
		if topicID == "" {
			return nil, errors.New("topicId 不能为空")
		}
		return svc.CommunityTopicFeedWithHints(
			topicID,
			pickS(p, "tagId", "tag_id"),
			int64(pickN(p, "offset")),
			pickN(p, "count"),
			pickS(p, "sessionId", "session_id"),
			pickS(p, "kind"),
			pickS(p, "tagName", "tag_name"),
			int64(pickN(p, "topicType", "topic_type")),
		)
	}
	m["communityCommentDetail"] = func(p map[string]any) (any, error) {
		commentID := pickS(p, "commentId", "comment_id")
		if commentID == "" {
			return nil, errors.New("commentId 不能为空")
		}
		return svc.CommunityCommentDetail(
			commentID,
			pickS(p, "groupId", "group_id", "topicId", "topic_id"),
			pickS(p, "bookId", "book_id"),
			pickS(p, "serviceId", "service_id"),
			pickS(p, "sourceType", "source_type"),
		)
	}
	m["communityHotSearch"] = func(map[string]any) (any, error) {
		return svc.CommunityHotSearch(), nil
	}
	m["communitySearchCue"] = func(p map[string]any) (any, error) {
		return svc.CommunitySearchCue(pickB(p, "login")), nil
	}
	m["communitySearch"] = func(p map[string]any) (any, error) {
		query := strings.TrimSpace(pickS(p, "query", "keyword", "word", "hotword"))
		if query == "" {
			return nil, errors.New("query 不能为空")
		}
		return svc.CommunitySearchWithOptions(
			query, int64(pickN(p, "offset")), pickN(p, "limit"),
			pickS(p, "source"), pickS(p, "searchSource", "search_source"), pickN(p, "tabType", "tab_type"),
		), nil
	}

	// ---- r4：社区话题搜索（与 APP 搜索页「社区」tab 同源，tab_type=4） ----
	m["communityTopicSearch"] = func(p map[string]any) (any, error) {
		query := strings.TrimSpace(pickS(p, "query", "keyword", "word"))
		if query == "" {
			return nil, errors.New("query 不能为空")
		}
		offset := pickN(p, "offset")
		passback := pickS(p, "passback", "cursor")
		if passback != "" && offset == 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(passback), 10, 64); err == nil && n > 0 {
				offset = int(n)
			}
		}
		return svc.CommunityTopicSearch(query, int64(offset), passback)
	}

	// ---- r4：社区/圈子帖子详情评论链路与互动写接口 ----
	m["postCommentList"] = func(p map[string]any) (any, error) {
		postID := pickS(p, "postId", "post_id", "groupId", "group_id")
		if postID == "" {
			return nil, errors.New("postId 不能为空")
		}
		return svc.PostCommentsWithBook(postID, pickS(p, "bookId", "book_id", "forumBookId", "forum_book_id"), pickS(p, "cursor"), pickN(p, "count"))
	}
	m["postCommentReplies"] = func(p map[string]any) (any, error) {
		postID := pickS(p, "postId", "post_id", "groupId", "group_id")
		if postID == "" {
			return nil, errors.New("postId 不能为空")
		}
		return svc.PostCommentReplies(postID, pickS(p, "commentId", "comment_id"), pickS(p, "bookId", "book_id", "forumBookId", "forum_book_id"), pickS(p, "cursor"), pickN(p, "count"))
	}
	m["postCommentAdd"] = func(p map[string]any) (any, error) {
		return svc.PostCommentAdd(
			pickS(p, "postId", "post_id", "groupId", "group_id"),
			pickS(p, "bookId", "book_id", "forumBookId", "forum_book_id"),
			pickS(p, "text", "content"),
		)
	}
	m["postCommentReply"] = func(p map[string]any) (any, error) {
		return svc.PostCommentReply(
			pickS(p, "postId", "post_id", "groupId", "group_id"),
			pickS(p, "commentId", "comment_id", "replyToCommentId", "reply_to_comment_id"),
			pickS(p, "userId", "user_id", "toUserId", "to_user_id", "replyToUserId", "reply_to_userid"),
			pickS(p, "replyId", "reply_id", "toReplyId", "to_reply_id"),
			pickS(p, "bookId", "book_id", "forumBookId", "forum_book_id"),
			pickS(p, "text", "content"),
		)
	}
	m["postCommentDelete"] = func(p map[string]any) (any, error) {
		isReply := pickB(p, "isReply", "is_reply")
		if dt := pickN(p, "dataType", "data_type"); dt == 9 {
			isReply = true
		}
		return svc.PostCommentDelete(pickS(p, "commentId", "comment_id", "replyId", "reply_id"), isReply, pickS(p, "serviceId", "service_id"))
	}
	m["postLike"] = func(p map[string]any) (any, error) {
		return svc.PostLike(pickS(p, "postId", "post_id"), pickB(p, "like", "liked"))
	}
	m["postCommentLike"] = func(p map[string]any) (any, error) {
		return svc.PostCommentLike(pickS(p, "commentId", "comment_id"), pickB(p, "like", "liked"))
	}
	m["userFollow"] = func(p map[string]any) (any, error) {
		return svc.UserFollow(pickS(p, "userId", "user_id", "authorId", "author_id", "uid", "relativeId", "relative_id"), pickB(p, "follow", "followed"))
	}

	return m
}

func dramaSeriesIDList(p map[string]any) []string {
	for _, key := range []string{"seriesIds", "series_ids", "ids"} {
		switch value := p[key].(type) {
		case []string:
			return value
		case []any:
			out := make([]string, 0, len(value))
			for _, item := range value {
				out = append(out, strings.TrimSpace(fmt.Sprint(item)))
			}
			return out
		case string:
			return strings.FieldsFunc(value, func(r rune) bool {
				return r == ',' || r == '\n' || r == ' '
			})
		}
	}
	return nil
}

// localImages 给每张图补一个 local 标记：已下载到本地的，前端改用 /offline-img/<md5>，
// 断网时也能看。现算不写缓存——图片随时可能被下载或被清掉。
//
// 不管有没有下到本地，都会额外给一个 gateway 地址 /comic-img/<md5>：
// 番茄自有漫画的图是密文，浏览器的 <img> 打不开，必须由后端取回解密再吐。
func localImages(images []appapi.ComicImage, quality string, allowLocalFallback bool) []any {
	q := appapi.NormalizeComicQuality(quality)
	out := make([]any, 0, len(images))
	for _, im := range images {
		cacheID := chapters.ImageCacheID(im, q)
		selectedQuality := q
		local := cacheID != "" && chapters.ImageLocal(cacheID)
		if !local && allowLocalFallback {
			altQuality := "high"
			if q == "low" {
				altQuality = "low"
			}
			altID := chapters.ImageCacheID(im, altQuality)
			if altID != "" && chapters.ImageLocal(altID) {
				selectedQuality = altQuality
				cacheID = altID
				local = true
			}
		}
		rawURL, originURL, _, width, height := im.Variant(selectedQuality)
		item := map[string]any{
			"md5":         cacheID,
			"originalMd5": im.MD5,
			"url":         rawURL,
			"originUrl":   originURL,
			"width":       width,
			"height":      height,
			"quality":     selectedQuality,
			"local":       local,
		}
		if cacheID != "" {
			item["gateway"] = "/comic-img/" + cacheID
			// encrypted 让前端知道这张图必须走网关（直连 CDN 只会拿到密文），
			// ready=false 表示后端还缺密钥，需要重新打开本话补。
			item["encrypted"] = im.Encrypted || im.EncryptKey != ""
			item["ready"] = chapters.ImageResolvableQuality(im, selectedQuality)
		}
		out = append(out, item)
	}
	return out
}

// offlineItem 转成前端直接能用的 JSON 形状（字段名与 Rust 侧 camelCase 对齐）
func offlineItem(it offline.Item) map[string]any {
	pct := 0
	// 离线卡片画的是「本地已有多少章」，不能用本次任务新下章数；
	// 迁移后的旧书 Done 可能还是 0，按磁盘实查结果重算才不会显示空进度。
	if it.Chapters > 0 {
		pct = it.Cached * 100 / it.Chapters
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
		// 漫画书：comic 用来显示「漫」角标，images/imagesDone 显示图片下载进度
		"comic":        it.Comic,
		"comicLayout":  it.ComicLayout,
		"comicQuality": it.ComicQuality,
		"images":       it.Images,
		"imagesDone":   it.ImagesDone,
		"cachedOnly":   it.CachedOnly,
		// chapters / cached 给「已缓存 12 / 540 章」，小说和漫画都适用
		"chapters": it.Chapters,
		"cached":   it.Cached,
		"cover":    it.Cover,
		"author":   it.Author,
		"category": it.Category,
		// 短剧离线条目：按剧集聚合，episodes 是全剧集数，done/cached 是已落盘集数，bytes 是真实文件占用
		"drama":    it.Drama,
		"seriesId": it.SeriesID,
		"episodes": it.Episodes,
		"bytes":    it.Bytes,
	}
}

// detailForSnapshot 给离线快照留一份详情：作者、分类、封面这些断网时补不回来。
// 走缓存那条路，命中不到才发一次请求；失败就返回 nil，不影响下载本身。
func detailForSnapshot(svc *service.Service, bookID string) map[string]any {
	if netstate.Offline() {
		return nil
	}
	v, err := svc.BookDetail(bookID)
	if err != nil {
		netstate.Note(err)
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

// chapterIDs 取全书章节 id（动作/目录与 chapters 同一通道），顺带登记顺序供预取使用
func chapterIDs(svc *service.Service, bookID string) ([]string, error) {
	collect := func(items []any) []string {
		ids := make([]string, 0, len(items))
		for _, it := range items {
			if id := fcutil.StrOf(mget(it, "id")); id != "" {
				ids = append(ids, id)
			}
		}
		return ids
	}
	var v any
	var err error
	if !netstate.Offline() {
		v, err = svc.Chapters(bookID, 0, service.MaxChapterLimit)
		if err != nil {
			netstate.Note(err)
		}
	}
	if err == nil {
		if arr := service.BookList(mget(v, "chapters")); len(arr) > 0 {
			// 下载前先把目录和详情钉进本地：这本书一旦下到本地，断网也要能打开目录
			offline.SaveCatalogChapters(bookID, arr)
			offline.SaveCatalogBook(bookID, detailForSnapshot(svc, bookID))
			if ids := collect(arr); len(ids) > 0 {
				return ids, nil
			}
		}
	}
	// 断网时目录拿不到，退回本地快照，再退到离线记录里的章节顺序，
	// 否则离线书在断网状态下连「继续下载 / 查看已下载」都点不动。
	if ids := collect(offline.CatalogChapters(bookID)); len(ids) > 0 {
		return ids, nil
	}
	if ids := collect(offline.SyntheticChapters(bookID)); len(ids) > 0 {
		return ids, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("这本书没有可下载的章节")
}

// shelfList 本地书架统一成数组形状：nil 会让前端 map 直接抛错。
func shelfList() any {
	if arr, ok := store.GetBookshelf().([]any); ok {
		return arr
	}
	return []any{}
}

// 历史一次最多补多少本详情。详情接口有 6 秒全局限速：
// 40 本实测等 30.8 秒，12 本 9.1 秒，只有首屏那几本真会被看到，
// 所以压到 4（约 3 秒），其余留给详情页自己去补。
const historyBackfillLimit = 4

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
	// comic/comicLayout 的权威来源是服务端：本地书架里可能还留着旧版本的
	// 误判（Re:Zero 这类图文小说被标成漫画），从缓存回填会把刚纠正的
	// comic=false 又覆盖成 true。这里只补书目信息字段。
	cacheFields := []string{"author", "category", "wordCount", "cover", "latestChapter", "description"}
	detailFields := append(append([]string{}, cacheFields...), "comic", "comicLayout")

	need := make([]map[string]any, 0, len(items))
	for _, it := range items {
		book, ok := mget(it, "book").(map[string]any)
		if !ok {
			continue
		}
		if fcutil.Truthy(book["drama"]) {
			continue
		}
		if c, ok := cached[fcutil.StrOf(book["id"])].(map[string]any); ok {
			for _, k := range cacheFields {
				if !fcutil.Truthy(book[k]) && fcutil.Truthy(c[k]) {
					book[k] = c[k]
				}
			}
		}
		// 只补「缺作者」的：卡片上作者是唯一来自详情的字段，
		// comic 角标历史条目走 multidetail 时已按 genre 判过，不必再查。
		// 这条判据曾经让 500 本里几乎全部排进补详情队列，每本一次 6 秒节流，
		// 同步实测要 30.8 秒；现在靠 historyBackfillLimit 把数量压到一屏之内。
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
			for _, k := range detailFields {
				if x := mget(v, k); fcutil.Truthy(x) {
					b[k] = x
				}
			}
		}(book)
	}
	wg.Wait()
}

// ---- 设置页：数据目录 / 缓存占用 / 外部组件 ----

// getAppPaths 返回各缓存目录的绝对路径，供设置页展示。
func (g *gateway) mGetAppPaths(p map[string]any) (any, error) {
	return fcutil.Paths(), nil
}

// cacheStats 各缓存目录的占用（文件数 + 字节数），设置页展示。
func (g *gateway) mCacheStats(p map[string]any) (any, error) {
	return fcutil.CacheStats(), nil
}

func (g *gateway) mMigrateCacheLayout(p map[string]any) (any, error) {
	if err := fcutil.MigrateLayout(); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// clearCache 清掉某个缓存子目录。kind: chapters/images/offline/audio/drama/fonts。
func (g *gateway) mClearCache(p map[string]any) (any, error) {
	kind := pickS(p, "kind")
	root := fcutil.Paths()
	var dir string
	switch kind {
	case "chapters":
		dir = root.Chapters
	case "images":
		dir = root.Images
	case "offline":
		dir = root.Offline
	case "audio":
		dir = root.Audio
	case "drama":
		dir = root.Drama
	case "fonts":
		dir = root.Fonts
	default:
		return nil, errors.New("未知缓存类型: " + kind)
	}
	removed, freed, err := removeDirContents(dir)
	if err != nil {
		return nil, err
	}
	return map[string]any{"removed": removed, "bytes": freed}, nil
}

// removeDirContents 删除目录内所有文件与子目录，保留目录本身。返回删除文件数与释放字节数。
func removeDirContents(dir string) (int, int64, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	if !info.IsDir() {
		return 0, 0, errors.New("不是目录: " + dir)
	}
	removed := 0
	var freed int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			// 先统计再删
			inner := fcutil.StatDir(full)
			freed += inner.Bytes
			if err := os.RemoveAll(full); err != nil {
				return removed, freed, err
			}
			removed += inner.Files
			continue
		}
		if fi, err := e.Info(); err == nil {
			freed += fi.Size()
		}
		if err := os.Remove(full); err != nil {
			return removed, freed, err
		}
		removed++
	}
	return removed, freed, nil
}

// setDataDir 迁移数据目录：把旧目录里的内容合并复制到新目录，全部成功后再切换根目录。
// 只迁移 cache/offline/data 三块缓存；固定 ConfigDir 里的配置文件不受影响。
func (g *gateway) mSetDataDir(p map[string]any) (any, error) {
	newRoot := pickS(p, "dir")
	if newRoot == "" {
		return nil, errors.New("缺少新数据目录")
	}
	if abs, err := filepath.Abs(newRoot); err == nil {
		newRoot = filepath.Clean(abs)
	}
	old := fcutil.Paths()
	if newRoot == old.Root {
		return map[string]any{"moved": 0, "files": 0, "bytes": 0, "root": newRoot}, nil
	}

	parts := []struct {
		name string
		src  string
		dst  string
	}{
		{"cache", filepath.Join(old.Root, "cache"), filepath.Join(newRoot, "cache")},
		{"offline", filepath.Join(old.Root, "offline"), filepath.Join(newRoot, "offline")},
		{"data", filepath.Join(old.Root, "data"), filepath.Join(newRoot, "data")},
	}
	// ConfigDir 必须在待删除的旧目录之外，否则迁移完会把配置一起删掉。
	cfgDir := fcutil.ConfigDir()
	for _, part := range parts {
		if pathWithin(cfgDir, part.src) {
			return nil, fmt.Errorf("配置目录 %s 位于旧缓存目录 %s 内，拒绝迁移；请把 FANQIE_CONFIG_DIR 指到数据目录之外", cfgDir, part.src)
		}
	}
	// 新目录不能落在要复制的源目录里，否则 WalkDir 会边复制边遍历，甚至递归。
	for _, part := range parts {
		if pathWithin(newRoot, part.src) {
			return nil, fmt.Errorf("新数据目录不能位于旧缓存目录 %s 内", part.src)
		}
	}

	if err := fcutil.MigrateLegacyConfig(old.Root); err != nil {
		return nil, fmt.Errorf("迁移旧配置到 %s 失败: %w", cfgDir, err)
	}
	if err := os.MkdirAll(newRoot, 0o755); err != nil {
		return nil, err
	}

	moved := 0
	files := 0
	var bytes int64
	for _, part := range parts {
		info, err := os.Stat(part.src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("检查 %s 失败: %w", part.name, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s 不是目录: %s", part.name, part.src)
		}
		n, size, err := copyTree(part.src, part.dst)
		if err != nil {
			return nil, fmt.Errorf("迁移 %s 失败: %w", part.name, err)
		}
		moved++
		files += n
		bytes += size
	}

	// 先记下选择再切根：记录失败时保持原目录不动，避免重启后找不到新数据。
	if err := fcutil.SaveDataDirChoice(newRoot); err != nil {
		return nil, fmt.Errorf("记录数据目录选择失败: %w", err)
	}
	fcutil.SetRoot(newRoot)

	// 复制全部成功后旧目录才清掉；旧根本身保留（里面有 ws-token.txt 等）。
	for _, part := range parts {
		if err := os.RemoveAll(part.src); err != nil {
			fmt.Fprintf(os.Stderr, "清理旧缓存目录 %s 失败: %v\n", part.src, err)
		}
	}
	return map[string]any{"moved": moved, "files": files, "bytes": bytes, "root": newRoot}, nil
}

// pathWithin 判断 child 是否等于 parent 或位于 parent 目录树内。
func pathWithin(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// copyTree 把 src 目录合并复制到 dst：目标已存在也逐文件覆盖/补齐，保留目标里的额外文件。
// 返回复制的文件数与字节数；大文件用 io.Copy 流式搬运。
func copyTree(src, dst string) (int, int64, error) {
	info, err := os.Stat(src)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	if !info.IsDir() {
		return 0, 0, fmt.Errorf("不是目录: %s", src)
	}

	files := 0
	var bytes int64
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		n, err := copyFileStream(p, target)
		if err != nil {
			return err
		}
		files++
		bytes += n
		return nil
	})
	return files, bytes, err
}

// copyFileStream 流式复制单个文件并尽量保留权限位。
func copyFileStream(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		return n, err
	}
	if err := out.Close(); err != nil {
		return n, err
	}
	return n, nil
}

// ---- 短剧：弹幕 / 播放控制（gateway 侧新端点） ----

// dramaDanmaku 取某一集的弹幕；startOffsetTime 是毫秒，durationSeconds 是单集秒数。
func (g *gateway) mDramaDanmaku(p map[string]any) (any, error) {
	return g.svc.DramaDanmaku(
		pickS(p, "seriesId", "series_id"),
		pickS(p, "videoId", "video_id"),
		int64(pickN(p, "startOffsetTime", "start_offset_time")),
		int64(pickN(p, "durationSeconds", "duration_seconds", "duration")),
		pickS(p, "cursor"),
	)
}
