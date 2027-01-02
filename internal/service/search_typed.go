package service

import (
	"fmt"
	"strings"
)

// SearchTypeAll 等为 search RPC 的 type 归一化结果。
const (
	SearchTypeAll   = "all"
	SearchTypeNovel = "novel"
	SearchTypeDrama = "drama"
	SearchTypeComic = "comic"
	SearchTypeAudio = "audio"
)

// NormalizeSearchType 把前端/别名统一归一化为 all/novel/drama/comic/audio。
// 空值或未知值回退 all，保证旧调用兼容。
func NormalizeSearchType(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", "all", "default", "全部", "综合":
		return SearchTypeAll
	case "novel", "book", "books", "小说", "书籍", "booktype0":
		return SearchTypeNovel
	case "drama", "short", "shortplay", "short_play", "play", "短剧", "短剧榜":
		return SearchTypeDrama
	case "comic", "comics", "manhua", "漫画":
		return SearchTypeComic
	case "audio", "listen", "audiobook", "audio_book", "ting", "听书", "听书榜":
		return SearchTypeAudio
	default:
		return SearchTypeAll
	}
}

// classifySearchItem 根据上游真实字段给搜索结果打类型标记。
// 优先级：有声(bookType=1/audio) > 漫画(comic=true，经详情复核) > 短剧(drama=true) > 小说。
func classifySearchItem(m map[string]any) string {
	if m == nil {
		return SearchTypeNovel
	}
	if mBool(m["audio"]) || strings.TrimSpace(mStr(m["bookType"])) == "1" || strings.TrimSpace(mStr(m["book_type"])) == "1" {
		return SearchTypeAudio
	}
	if mBool(m["comic"]) {
		return SearchTypeComic
	}
	if mBool(m["drama"]) {
		return SearchTypeDrama
	}
	return SearchTypeNovel
}

func searchQueryMatches(q string, fields ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join(fields, " "))
	if strings.Contains(hay, q) {
		return true
	}
	for _, tok := range strings.Fields(q) {
		if tok != "" && !strings.Contains(hay, tok) {
			return false
		}
	}
	return true
}

func typedFeedItems(raw any, typ string) []any {
	m, _ := raw.(map[string]any)
	books := mSlice(m["books"])
	out := make([]any, 0, len(books))
	for _, b := range books {
		item, ok := b.(map[string]any)
		if !ok || item == nil {
			continue
		}
		item["type"] = typ
		if typ == SearchTypeAudio {
			item["audio"] = true
		}
		if typ == SearchTypeComic {
			item["comic"] = true
		}
		if typ == SearchTypeDrama {
			item["drama"] = true
		}
		out = append(out, item)
	}
	return out
}

func filterItemsForQuery(items []any, query string) []any {
	out := make([]any, 0, len(items))
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		if searchQueryMatches(query,
			mStr(m["title"]), mStr(m["author"]), mStr(m["description"]),
			mStr(m["category"]), mStr(m["desc"]), mStr(m["tags"]),
		) {
			out = append(out, m)
		}
	}
	return out
}

func mergeUniqueItems(a, b []any) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(a)+len(b))
	add := func(items []any) {
		for _, raw := range items {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			id := strings.TrimSpace(mStr(m["id"]))
			if id == "" {
				id = strings.TrimSpace(mStr(m["title"]))
			}
			if id != "" && seen[id] {
				continue
			}
			if id != "" {
				seen[id] = true
			}
			out = append(out, m)
		}
	}
	add(a)
	add(b)
	return out
}

func paginateItems(items []any, page int64, size int) (pageItems []any, hasMore bool) {
	if page < 0 {
		page = 0
	}
	start := int(page) * size
	if start >= len(items) {
		return []any{}, false
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	return items[start:end], end < len(items)
}

// SearchTyped 扩展搜索：type=all 保持旧行为；novel/drama/comic/audio 返回真实对应类型内容。
// 小说走上游搜索并按真实类型字段过滤；短剧/漫画/听书优先使用上游搜索中的对应类型条目，
// 并合并书城对应频道的真实内容（按关键词过滤），全部来自上游真实数据，不构造假条目。
func (s *Service) SearchTyped(query string, page int64, typ string) (any, error) {
	t := NormalizeSearchType(typ)
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("query 不能为空")
	}
	if page < 0 {
		page = 0
	}
	v, err := s.Search(q, page)
	if err != nil {
		return nil, err
	}
	base, _ := v.(map[string]any)
	if base == nil {
		base = map[string]any{}
	}
	books := mSlice(base["books"])
	out := map[string]any{
		"books":   []any{},
		"total":   base["total"],
		"hasMore": mBool(base["hasMore"]),
		"page":    page,
		"type":    t,
		"source":  mFirst(mStr(base["source"]), "app"),
	}
	annotated := make([]any, 0, len(books))
	for _, raw := range books {
		m, ok := raw.(map[string]any)
		if !ok || m == nil {
			continue
		}
		m["type"] = classifySearchItem(m)
		annotated = append(annotated, m)
	}
	if t == SearchTypeAll {
		out["books"] = annotated
		if _, ok := out["total"]; !ok || out["total"] == nil {
			out["total"] = len(annotated)
		}
		return out, nil
	}
	if t == SearchTypeNovel {
		filtered := make([]any, 0, len(annotated))
		for _, raw := range annotated {
			m, _ := raw.(map[string]any)
			if m != nil && classifySearchItem(m) == SearchTypeNovel {
				filtered = append(filtered, m)
			}
		}
		out["books"] = filtered
		out["total"] = len(filtered)
		if len(filtered) == 0 {
			out["hasMore"] = false
		}
		return out, nil
	}
	// 短剧/漫画/听书：先保留上游搜索命中的同类型条目（第 0 页），再合并书城同类型频道的真实内容。
	searchMatched := make([]any, 0)
	for _, raw := range annotated {
		m, _ := raw.(map[string]any)
		if m != nil && classifySearchItem(m) == t {
			searchMatched = append(searchMatched, m)
		}
	}
	feedID := t
	if t == SearchTypeAudio {
		feedID = "audio"
	}
	feedMatches := []any{}
	feedOK := false
	for attempt := 0; attempt < 2; attempt++ {
		feedRaw, ferr := s.RankBoard(feedID, 24)
		if ferr != nil {
			continue
		}
		feedOK = true
		got := filterItemsForQuery(typedFeedItems(feedRaw, t), q)
		feedMatches = mergeUniqueItems(feedMatches, got)
		if len(feedMatches) >= 10 || page > 0 {
			break
		}
	}
	if feedOK {
		feedItems := feedMatches
		if page == 0 {
			merged := mergeUniqueItems(searchMatched, feedItems)
			pageItems, hasMore := paginateItems(merged, 0, 10)
			// 第 1 页之后的同类型搜索页由上游 search 分页提供；若合并结果不足一页但仍有余项则继续。
			out["books"] = pageItems
			out["total"] = len(merged)
			out["hasMore"] = hasMore
			if !hasMore && mBool(base["hasMore"]) && len(searchMatched) >= 10 {
				out["hasMore"] = true
			}
			return out, nil
		}
		if len(searchMatched) > 0 {
			pageItems, hasMore := paginateItems(searchMatched, page, 10)
			out["books"] = pageItems
			out["total"] = len(searchMatched)
			out["hasMore"] = hasMore
			return out, nil
		}
		pageItems, hasMore := paginateItems(feedItems, page, 10)
		out["books"] = pageItems
		out["total"] = len(feedItems)
		out["hasMore"] = hasMore
		return out, nil
	}
	// 频道接口失败时退回上游搜索里命中的同类型条目。
	pageItems, hasMore := paginateItems(searchMatched, page, 10)
	out["books"] = pageItems
	out["total"] = len(searchMatched)
	out["hasMore"] = hasMore
	if t == SearchTypeDrama {
		out["note"] = "短剧频道数据暂不可用"
	}
	return out, nil
}
