package webapi

// 书城「漫画」推荐。
//
// 漫画不是 cell 榜，而是书城 tab 流里的一页（/reading/bookapi/bookmall/tab/v1/）：
// 服务端在 tab_item 里给出 tab_type=9 的一页，它下面通常只有一个 show_type=187 的 cell，
// 书目放在 book_data（不是 books），一次 20 本、没有 has_more，每请求一次都重新排。
// 这一页的下标由服务端按账号定（本机实测 8），写死会在别的账号上静默回退成推荐页，
// 所以先拉一次列表定位下标，再按位置请求；定位结果进程内缓存，出错时清掉重来。

import (
	"fmt"
	"sync"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const comicBoardID = "comic"

// comicTabStream 漫画 tab 一次下发的书目数量，服务端固定 20，不接受别的值。
const comicTabStream = 20

var (
	comicIdxMu  sync.Mutex
	comicTabIdx = -1 // 漫画 tab 在服务端 tab_item 里的位置，-1 = 还没定位
)

// fetchComicBoard 拉漫画 tab 的书。
func fetchComicBoard(api *appapi.AppApi, b RankBoard, cookie string) (any, error) {
	idx, err := resolveComicTabIndex(api, cookie)
	if err != nil {
		return nil, err
	}
	raw, err := api.BookmallTab(appapi.BookstoreTabTypeComic, idx, 0, comicTabStream, cookie)
	if err != nil {
		// 真发出去失败了，缓存的定位可能已经过期，下次重新定位
		forgetComicTabIndex()
		return nil, err
	}
	books, desc, err := parseComicTab(raw, idx)
	if err != nil {
		forgetComicTabIndex()
		return nil, err
	}
	if desc == "" {
		desc = b.Desc
	}
	return map[string]any{
		"id": b.ID, "name": b.Name, "desc": desc,
		"books": books, "total": len(books), "hasMore": false,
	}, nil
}

// resolveComicTabIndex 定位漫画 tab 在服务端列表里的下标（进程内缓存）。
func resolveComicTabIndex(api *appapi.AppApi, cookie string) (int, error) {
	comicIdxMu.Lock()
	defer comicIdxMu.Unlock()
	if comicTabIdx >= 0 {
		return comicTabIdx, nil
	}
	raw, err := api.BookmallTab(appapi.BookstoreTabTypeComic, 0, 0, 0, cookie)
	if err != nil {
		return 0, err
	}
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return 0, err
	}
	items, _ := at(at(v, "data"), "tab_item").([]any)
	for i, it := range items {
		if int(fcutil.Num(at(it, "tab_type"))) == appapi.BookstoreTabTypeComic {
			comicTabIdx = i
			return i, nil
		}
	}
	return 0, fmt.Errorf("当前账号没有下发漫画 tab，书城里看不到这个入口")
}

func forgetComicTabIndex() {
	comicIdxMu.Lock()
	comicTabIdx = -1
	comicIdxMu.Unlock()
}

// parseComicTab 从 tab 流响应里取出第 idx 页（漫画页）的书。
// idx 必须与服务端本次选中的 tab_index 一致，否则说明服务端回退了，取到的会是别的页。
func parseComicTab(raw string, idx int) ([]any, string, error) {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, "", err
	}
	if code := fcutil.Num(at(payload, "code")); code != 0 {
		return nil, "", fmt.Errorf("漫画 tab 接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
	}
	if sel := int(fcutil.Num(at(at(payload, "data"), "tab_index"))); sel != idx {
		return nil, "", fmt.Errorf("服务端把 tab_index 回退成了 %d（要的是 %d）", sel, idx)
	}
	items, _ := at(at(payload, "data"), "tab_item").([]any)
	if idx < 0 || idx >= len(items) {
		return nil, "", fmt.Errorf("下发列表里没有第 %d 页（共 %d 页）", idx, len(items))
	}
	item := items[idx]
	if t := int(fcutil.Num(at(item, "tab_type"))); t != appapi.BookstoreTabTypeComic {
		return nil, "", fmt.Errorf("第 %d 页是 tab_type=%d，不是漫画", idx, t)
	}

	cells, _ := at(item, "cell_data").([]any)
	books := make([]any, 0, comicTabStream)
	desc := ""
	for _, c := range cells {
		if desc == "" {
			desc = fcutil.StrOf(at(c, "cell_abstract"))
		}
		// 漫画 cell 用 book_data；另外两种名字是历史版本的兜底
		var arr []any
		for _, key := range []string{"book_data", "books", "book_list"} {
			if got, ok := at(c, key).([]any); ok && len(got) > 0 {
				arr = got
				break
			}
		}
		for _, it := range arr {
			if n, ok := normalizeRankBook(it); ok {
				books = append(books, n)
			}
		}
	}
	return books, desc, nil
}
