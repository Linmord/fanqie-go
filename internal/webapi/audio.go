package webapi

import (
	"fmt"
	"sync"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	audioTabType = 5
	audioBoardID = "audio"
)

var (
	audioTabMu  sync.Mutex
	audioTabIdx = -1

	audioFeedMu     sync.Mutex
	audioFeedCell   string
	audioFeedSess   string
	audioFeedNext   int
	audioFeedMore   bool
	audioFeedActive bool
)

func resolveAudioTabIndex(api *appapi.AppApi, cookie string) (int, error) {
	audioTabMu.Lock()
	defer audioTabMu.Unlock()
	if audioTabIdx >= 0 {
		return audioTabIdx, nil
	}
	raw, err := api.BookmallTab(audioTabType, 0, 0, 0, cookie)
	if err != nil {
		return 0, err
	}
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return 0, err
	}
	items, _ := at(at(v, "data"), "tab_item").([]any)
	for i, it := range items {
		if int(fcutil.Num(at(it, "tab_type"))) == audioTabType {
			audioTabIdx = i
			return i, nil
		}
	}
	return 0, fmt.Errorf("当前账号没有下发的听书 tab")
}

func forgetAudioTabIndex() {
	audioTabMu.Lock()
	audioTabIdx = -1
	audioTabMu.Unlock()
}

func resetAudioFeed() {
	audioFeedCell = ""
	audioFeedSess = ""
	audioFeedNext = 0
	audioFeedMore = false
	audioFeedActive = false
}

func collectAudioBooks(v any, seen map[string]bool, books *[]any) {
	switch x := v.(type) {
	case map[string]any:
		if raw, ok := x["book_data"]; ok {
			switch arr := raw.(type) {
			case []any:
				for _, it := range arr {
					if n, ok := normalizeRankBook(it); ok {
						id := fcutil.StrOf(n["id"])
						if id != "" && !seen[id] {
							seen[id] = true
							*books = append(*books, n)
						}
					}
				}
				return
			case map[string]any:
				if n, ok := normalizeRankBook(arr); ok {
					id := fcutil.StrOf(n["id"])
					if id != "" && !seen[id] {
						seen[id] = true
						*books = append(*books, n)
					}
				}
				return
			}
		}
		if _, ok := x["book_id"]; ok {
			if n, ok := normalizeRankBook(x); ok {
				id := fcutil.StrOf(n["id"])
				if id != "" && !seen[id] {
					seen[id] = true
					*books = append(*books, n)
				}
			}
			return
		}
		for _, child := range x {
			if child != nil {
				collectAudioBooks(child, seen, books)
			}
		}
	case []any:
		for _, child := range x {
			collectAudioBooks(child, seen, books)
		}
	}
}

func audioTabPage(raw string, idx int) (books []any, cellID, session, desc string, nextOffset int, hasMore bool, err error) {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, "", "", "", 0, false, err
	}
	if code := fcutil.Num(at(payload, "code")); code != 0 {
		return nil, "", "", "", 0, false, fmt.Errorf("听书 tab 接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
	}
	if sel := int(fcutil.Num(at(at(payload, "data"), "tab_index"))); sel != idx {
		return nil, "", "", "", 0, false, fmt.Errorf("服务端把 tab_index 回退成了 %d（要的是 %d）", sel, idx)
	}
	items, _ := at(at(payload, "data"), "tab_item").([]any)
	if idx < 0 || idx >= len(items) {
		return nil, "", "", "", 0, false, fmt.Errorf("下发列表里没有第 %d 项（共 %d 项）", idx, len(items))
	}
	item := items[idx]
	if t := int(fcutil.Num(at(item, "tab_type"))); t != audioTabType {
		return nil, "", "", "", 0, false, fmt.Errorf("第 %d 项是 tab_type=%d，不是听书", idx, t)
	}
	seen := map[string]bool{}
	books = make([]any, 0, 24)
	collectAudioBooks(at(item, "cell_data"), seen, &books)
	cellID = firstAudioCellID(at(item, "cell_data"))
	session = fcutil.StrOf(at(item, "session_id"))
	nextOffset = int(fcutil.Num(at(item, "next_offset")))
	hasMore = fcutil.Truthy(at(item, "has_more"))
	desc = firstNonEmpty(
		fcutil.StrOf(at(item, "cell_alias")),
		fcutil.StrOf(at(item, "cell_abstract")),
		firstAudioCellDesc(at(item, "cell_data")),
	)
	return books, cellID, session, desc, nextOffset, hasMore, nil
}

func audioCellPage(raw string) (books []any, cellID, session, desc string, nextOffset int, hasMore bool, err error) {
	payload, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, "", "", "", 0, false, err
	}
	if code := fcutil.Num(at(payload, "code")); code != 0 {
		return nil, "", "", "", 0, false, fmt.Errorf("听书推荐接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
	}
	data := at(payload, "data")
	view := at(data, "cell_view")
	seen := map[string]bool{}
	books = make([]any, 0, 24)
	collectAudioBooks(view, seen, &books)
	cellID = fcutil.StrOf(at(view, "cell_id_str"))
	session = fcutil.StrOf(at(data, "session_id"))
	nextOffset = int(fcutil.Num(at(data, "next_offset")))
	hasMore = fcutil.Truthy(at(data, "has_more"))
	desc = firstNonEmpty(
		fcutil.StrOf(at(view, "cell_alias")),
		fcutil.StrOf(at(view, "cell_abstract")),
		fcutil.StrOf(at(view, "cell_name")),
	)
	return books, cellID, session, desc, nextOffset, hasMore, nil
}

func firstAudioCellID(v any) string {
	if m, ok := v.(map[string]any); ok {
		if id := fcutil.StrOf(at(m, "cell_id_str")); id != "" {
			return id
		}
		for _, child := range m {
			if id := firstAudioCellID(child); id != "" {
				return id
			}
		}
	}
	if arr, ok := v.([]any); ok {
		for _, child := range arr {
			if id := firstAudioCellID(child); id != "" {
				return id
			}
		}
	}
	return ""
}

func firstAudioCellDesc(v any) string {
	if m, ok := v.(map[string]any); ok {
		if d := firstNonEmpty(
			fcutil.StrOf(at(m, "cell_alias")),
			fcutil.StrOf(at(m, "cell_abstract")),
		); d != "" {
			return d
		}
		for _, child := range m {
			if d := firstAudioCellDesc(child); d != "" {
				return d
			}
		}
	}
	if arr, ok := v.([]any); ok {
		for _, child := range arr {
			if d := firstAudioCellDesc(child); d != "" {
				return d
			}
		}
	}
	return ""
}

func audioBoardResult(b RankBoard, books []any, desc string, hasMore bool) map[string]any {
	if desc == "" {
		desc = b.Desc
	}
	return map[string]any{
		"id": b.ID, "name": b.Name, "desc": desc,
		"books": books, "total": len(books), "hasMore": hasMore,
	}
}

// fetchAudioFeed 书城「听书」的个性化推荐流：首屏走 bookmall/tab，
// 之后按 tab 下发的 cell_id/session_id/next_offset 走 bookmall/cell/change。
func fetchAudioFeed(api *appapi.AppApi, b RankBoard, cookie string) (any, error) {
	audioFeedMu.Lock()
	defer audioFeedMu.Unlock()

	if audioFeedActive && audioFeedCell != "" && audioFeedMore {
		params := [][2]string{
			{"cell_id", audioFeedCell},
			{"tab_type", fmt.Sprint(audioTabType)},
			{"client_template", "12"},
			{"client_req_type", "2"},
			{"offset", fmt.Sprint(audioFeedNext)},
			{"unlimited_selector_change_type", "1"},
			{"change_type", "0"},
			{"algo_type", "167"},
			{"session_id", audioFeedSess},
			{"version_code", "73932"},
			{"version_name", "7.3.9.32"},
			{"os_version", "15"},
			{"resolution", "1080*2460"},
			{"dpi", "440"},
			{"ecom_page_name", "bookmall"},
		}
		raw, err := api.CellChange("/bookapi/bookmall/cell/change/v1/", params, cookie)
		if err == nil {
			books, cellID, session, _, nextOffset, hasMore, perr := audioCellPage(raw)
			if perr == nil && len(books) > 0 {
				if cellID != "" {
					audioFeedCell = cellID
				}
				if session != "" {
					audioFeedSess = session
				}
				if nextOffset > 0 {
					audioFeedNext = nextOffset
				} else {
					audioFeedNext += 12
				}
				audioFeedMore = hasMore
				return audioBoardResult(b, books, "书城听书推荐 | 根据你的阅读画像", hasMore), nil
			}
		}
		resetAudioFeed()
	}

	idx, err := resolveAudioTabIndex(api, cookie)
	if err != nil {
		return nil, err
	}
	raw, err := api.BookmallTab(audioTabType, idx, 0, 12, cookie)
	if err != nil {
		forgetAudioTabIndex()
		return nil, err
	}
	books, cellID, session, _, nextOffset, hasMore, err := audioTabPage(raw, idx)
	if err != nil {
		forgetAudioTabIndex()
		return nil, err
	}
	if len(books) == 0 {
		return nil, fmt.Errorf("听书推荐这次没有下发内容，过一会儿再换一批")
	}
	audioFeedCell = cellID
	audioFeedSess = session
	audioFeedNext = nextOffset
	audioFeedMore = hasMore
	audioFeedActive = true
	return audioBoardResult(b, books, "书城听书推荐 | 根据你的阅读画像", hasMore), nil
}
