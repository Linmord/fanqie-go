package webapi

// 书城「漫画」推荐。
//
// 漫画不是 cell 榜，而是书城 tab 流里的一页（/reading/bookapi/bookmall/tab/v1/）：
// 服务端在 tab_item 里给出 tab_type=9 的一页，它下面通常只有一个 show_type=187 的 cell，
// 书目放在 book_data（不是 books），一次 20 本、没有 has_more，每请求一次都重新排。
//
// App 的漫画页请求传 tab_index=0，服务端按 tab_type 选页并在 data.tab_index 回传实际下标。
// 不能再按回传下标二次请求：实测第二次会偶发回退成 tab_index=0 导致解析失败，还多一次慢请求。
// 另外这里拿到的书已经确定是漫画，直接打 comic 标记，不再逐本走详情复核（20 次详情要 1 分半）。

import (
	"fmt"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const comicBoardID = "comic"

// comicTabStream 漫画 tab 一次下发的书目数量，服务端固定 20，不接受别的值。
const comicTabStream = 20

// fetchComicBoard 拉漫画 tab 的书。
func fetchComicBoard(api *appapi.AppApi, b RankBoard, cookie string) (any, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			// 漫画 tab 按设备/iid 灰度下发：这台设备只给 9 个 tab（没有漫画）时重新注册一台再试。
			if err := api.RenewDevice(); err != nil {
				lastErr = err
				break
			}
		}
		raw, err := api.BookmallTab(appapi.BookstoreTabTypeComic, 0, 0, comicTabStream, cookie)
		if err != nil {
			lastErr = err
			continue
		}
		books, desc, perr := parseComicTabServer(raw)
		if perr != nil {
			lastErr = perr
			if hasComicTab(raw) {
				break // tab 在但解析失败，换设备也没用
			}
			continue
		}
		if desc == "" {
			desc = b.Desc
		}
		return map[string]any{
			"id": b.ID, "name": b.Name, "desc": desc,
			"books": books, "total": len(books), "hasMore": false,
		}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("漫画榜没有数据")
	}
	return nil, lastErr
}

// hasComicTab 看这次响应的 tab 列表里有没有漫画入口。
func hasComicTab(raw string) bool {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return false
	}
	items, _ := at(at(payload, "data"), "tab_item").([]any)
	for _, it := range items {
		cells, _ := at(it, "cell_data").([]any)
		if int(fcutil.Num(at(it, "tab_type"))) == appapi.BookstoreTabTypeComic && len(cells) > 0 {
			return true
		}
	}
	return false
}

// parseComicTabServer 按服务端回传的 tab_index 解析，避免写死下标或二次请求。
func parseComicTabServer(raw string) ([]any, string, error) {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, "", err
	}
	idx := int(fcutil.Num(at(at(payload, "data"), "tab_index")))
	return parseComicTab(raw, idx)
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
				// 漫画 tab 下发的所有条目都按漫画处理，不再当 comicCandidate 去逐本查详情。
				n["comic"] = true
				delete(n, "comicCandidate")
				books = append(books, n)
			}
		}
	}
	return books, desc, nil
}
