package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"fanqie-go/internal/account"
	"fanqie-go/internal/fcutil"
)

// ---- 搜索分类 tab（7.5.1 真包接口 /reading/bookapi/search/tab/v）----

// SearchTabType 归一化搜索 tab（中文/英文/数字都接受）。
func SearchTabType(raw string) (key string, tabType int, title string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "1", "all", "综合", "全部", "default":
		return "all", 1, "综合"
	case "4", "community", "circle", "社区", "圈子", "话题":
		return "community", 4, "社区"
	case "11", "drama", "short", "shortplay", "短剧":
		return "drama", 11, "短剧"
	case "19", "manju", "manhua_drama", "dongman", "漫剧":
		return "manju", 19, "漫剧"
	case "8", "comic", "comics", "manhua", "漫画":
		return "comic", 8, "漫画"
	case "2", "audio", "listen", "audiobook", "听书", "有声":
		return "audio", 2, "听书"
	case "3", "book", "novel", "books", "书籍", "小说":
		return "book", 3, "书籍"
	case "13", "buybook", "buy_book", "publish", "买书", "出版":
		return "buybook", 13, "买书"
	case "5", "fulltext", "full_text", "全文":
		return "fulltext", 5, "全文"
	case "6", "user", "users", "用户":
		return "user", 6, "用户"
	default:
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return "tab_" + strconv.Itoa(n), n, ""
		}
		return "all", 1, "综合"
	}
}

// SearchTab 调上游搜索分类 tab 并归一化为前端统一结构。
func (s *Service) SearchTab(query, tab string, offset int64, count int64, passback string) (any, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("query 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	key, tabType, title := SearchTabType(tab)
	payload, err := s.api.SearchTab(q, tabType, int(offset), strings.TrimSpace(passback), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("搜索分类失败: %w", err)
	}
	tabsRaw := mSlice(payload["search_tabs"])
	tabsMeta := make([]any, 0, len(tabsRaw))
	selectedIdx := int(mNum(payload["selected_tab_idx"]))
	var selected map[string]any
	for i, raw := range tabsRaw {
		tm := mMap(raw)
		if tm == nil {
			continue
		}
		tt := int(mNum(tm["tab_type"]))
		data := mSlice(tm["data"])
		meta := map[string]any{
			"tabType":       tt,
			"title":         mStr(tm["title"]),
			"hasMore":       mBool(tm["has_more"]),
			"nextOffset":    fcutil.NumJSON(mNum(tm["next_offset"])),
			"passback":      fcutil.StrOf(tm["passback"]),
			"searchId":      mStr(tm["search_id"]),
			"searchScene":   fcutil.NumJSON(mNum(tm["search_scene"])),
			"selected":      i == selectedIdx || tt == tabType,
			"dataAvailable": len(data) > 0,
		}
		tabsMeta = append(tabsMeta, meta)
		if tt == tabType && len(data) > 0 && selected == nil {
			selected = tm
		}
	}
	if selected == nil && selectedIdx >= 0 && selectedIdx < len(tabsRaw) {
		if tm := mMap(tabsRaw[selectedIdx]); tm != nil && len(mSlice(tm["data"])) > 0 {
			selected = tm
		}
	}
	if selected == nil {
		for _, raw := range tabsRaw {
			tm := mMap(raw)
			if tm != nil && len(mSlice(tm["data"])) > 0 {
				selected = tm
				break
			}
		}
	}
	out := map[string]any{
		"query":          q,
		"tab":            key,
		"tabType":        tabType,
		"title":          title,
		"tabs":           tabsMeta,
		"selectedTabIdx": selectedIdx,
		"items":          []any{},
		"hasMore":        false,
		"nextOffset":     fcutil.NumJSON(0),
		"passback":       "",
		"searchId":       "",
		"source":         "app-search-tab",
	}
	if selected != nil {
		st := int(mNum(selected["tab_type"]))
		data := mSlice(selected["data"])
		items := make([]any, 0, len(data))
		seen := map[string]bool{}
		normalizeSearchTabData(data, st, 0, &items, seen, 30)
		// 上游会在结果里混入「相关搜索」等聚合提示 cell（无有效 book_id/series_id），
		// 不能当作书籍条目塞进 items；这里再兜底过滤一次，避免前端渲染出伪书。
		filtered := make([]any, 0, len(items))
		for _, raw := range items {
			it := mMap(raw)
			if it == nil {
				continue
			}
			if strings.TrimSpace(mStr(it["title"])) == "相关搜索" {
				continue
			}
			filtered = append(filtered, raw)
		}
		items = filtered
		if len(items) > 30 {
			items = items[:30]
		}
		out["selectedTabType"] = st
		out["selectedTitle"] = mStr(selected["title"])
		out["items"] = items
		out["total"] = len(items)
		out["hasMore"] = mBool(selected["has_more"])
		out["nextOffset"] = fcutil.NumJSON(mNum(selected["next_offset"]))
		out["passback"] = fcutil.StrOf(selected["passback"])
		out["searchId"] = mStr(selected["search_id"])
		if v := mNum(selected["search_scene"]); v > 0 {
			out["searchScene"] = fcutil.NumJSON(v)
		}
	} else {
		out["selectedTabType"] = tabType
		out["selectedTitle"] = title
		out["total"] = 0
	}
	return out, nil
}

func searchHL(item map[string]any, field string) string {
	hl := mMap(item["search_high_light"])
	if hl == nil {
		return ""
	}
	return strings.TrimSpace(mStr(mMap(hl[field])["text"]))
}

func searchHLRich(item map[string]any, field string) string {
	hl := mMap(item["search_high_light"])
	if hl == nil {
		return ""
	}
	return strings.TrimSpace(mStr(mMap(hl[field])["rich_text"]))
}

func parseCategoryNames(v any) string {
	if v == nil {
		return ""
	}
	var raws []any
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return ""
		}
		var parsed any
		if err := json.Unmarshal([]byte(t), &parsed); err == nil {
			raws = mSlice(parsed)
		}
		if len(raws) == 0 {
			return t
		}
	case []any:
		raws = t
	default:
		return ""
	}
	names := make([]string, 0, len(raws))
	for _, r := range raws {
		m := mMap(r)
		if m != nil {
			if n := strings.TrimSpace(mStr(m["name"])); n != "" {
				names = append(names, n)
			}
		} else if s := strings.TrimSpace(mStr(r)); s != "" {
			names = append(names, s)
		}
	}
	return strings.Join(names, ",")
}

func normalizeSearchTabData(data []any, tabType, depth int, out *[]any, seen map[string]bool, limit int) {
	for _, raw := range data {
		if len(*out) >= limit {
			return
		}
		it := mMap(raw)
		if it == nil {
			continue
		}
		// 嵌套 cell（综合 tab 的系列剧/社区聚合卡片等）
		cells := mSlice(it["cell_data"])
		if len(cells) > 0 && depth < 2 {
			normalizeSearchTabData(cells, tabType, depth+1, out, seen, limit)
			if _, ok := it["book_data"]; !ok {
				continue
			}
		}
		if vids := mSlice(it["video_data"]); len(vids) > 0 {
			typ := "drama"
			if tabType == 19 {
				typ = "manju"
			}
			for _, vraw := range vids {
				vm := mMap(vraw)
				if vm == nil {
					continue
				}
				n := normalizeSearchVideo(vm, it, typ)
				if n == nil {
					continue
				}
				key := mStr(n["id"])
				if key != "" && seen[key] {
					continue
				}
				if key != "" {
					seen[key] = true
				}
				*out = append(*out, n)
				if len(*out) >= limit {
					return
				}
			}
			continue
		}
		if users := mSlice(it["search_user_data"]); len(users) > 0 {
			for _, uraw := range users {
				um := mMap(uraw)
				if um == nil {
					continue
				}
				n := normalizeSearchUser(um, it)
				key := "u:" + mStr(n["id"])
				if mStr(n["id"]) != "" && seen[key] {
					continue
				}
				seen[key] = true
				*out = append(*out, n)
				if len(*out) >= limit {
					return
				}
			}
			continue
		}
		if topics := mSlice(it["topic_data"]); len(topics) > 0 {
			for _, traw := range topics {
				tm := mMap(traw)
				if tm == nil {
					continue
				}
				n := normalizeSearchTopic(tm, it)
				key := "t:" + mStr(n["id"])
				if mStr(n["id"]) != "" && seen[key] {
					continue
				}
				seen[key] = true
				*out = append(*out, n)
				if len(*out) >= limit {
					return
				}
			}
			continue
		}
		if books := mSlice(it["book_data"]); len(books) > 0 {
			typ := searchTabBookType(tabType)
			for _, braw := range books {
				bm := mMap(braw)
				if bm == nil {
					continue
				}
				n := normalizeSearchBook(bm, it, typ, tabType)
				key := "b:" + mStr(n["id"])
				if mStr(n["id"]) != "" && seen[key] {
					continue
				}
				seen[key] = true
				*out = append(*out, n)
				if len(*out) >= limit {
					return
				}
			}
			continue
		}
		if posts := mSlice(it["post_data"]); len(posts) > 0 {
			for _, praw := range posts {
				pm := mMap(praw)
				if pm == nil {
					continue
				}
				n := normalizeSearchPost(pm, it)
				key := "p:" + mStr(n["id"])
				if mStr(n["id"]) != "" && seen[key] {
					continue
				}
				seen[key] = true
				*out = append(*out, n)
				if len(*out) >= limit {
					return
				}
			}
			continue
		}
		// 兜底：保留 cell 基本信息，避免结构化字段不认识时丢失条目。
		// 但「相关搜索」提示 cell、以及既无 book_id 也无 series_id 的聚合提示 cell 必须剔除，
		// 它们不是可点击的书籍/短剧条目。
		title := firstNonEmptyStr(mStr(mMap(mMap(it["search_high_light"])["title"])["text"]), mStr(it["cell_name"]))
		if title == "" || strings.TrimSpace(title) == "相关搜索" {
			continue
		}
		cellID := firstNonEmptyStr(mStr(it["book_id"]), mStr(it["series_id"]))
		if cellID == "" {
			continue
		}
		key := "c:" + title
		if seen[key] {
			continue
		}
		seen[key] = true
		*out = append(*out, map[string]any{
			"type":     searchTabBookType(tabType),
			"id":       cellID,
			"title":    title,
			"abstract": mStr(it["cell_abstract"]),
			"cover":    "",
			"cellName": mStr(it["cell_name"]),
		})
	}
}

func searchTabBookType(tabType int) string {
	switch tabType {
	case 2:
		return "audio"
	case 8:
		return "comic"
	case 13:
		return "buybook"
	case 5:
		return "fulltext"
	case 3:
		return "book"
	default:
		return "book"
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func normalizeSearchVideo(v map[string]any, item map[string]any, typ string) map[string]any {
	detail := mMap(v["video_detail"])
	title := firstNonEmptyStr(mStr(v["title"]), mStr(detail["series_title"]), searchHL(item, "title"), mStr(item["cell_name"]))
	seriesID := firstNonEmptyStr(mStr(v["series_id"]), mStr(detail["series_id"]))
	vid := mStr(v["vid"])
	id := firstNonEmptyStr(seriesID, vid)
	if id == "" && title == "" {
		return nil
	}
	cover := firstNonEmptyStr(mStr(v["cover"]), mStr(detail["series_cover"]), mStr(v["horiz_cover"]))
	epCount := mNum(v["episode_cnt"])
	if epCount == 0 {
		epCount = mNum(detail["episode_cnt"])
	}
	playCount := mNum(v["play_cnt"])
	if playCount == 0 {
		playCount = mNum(detail["series_play_cnt"])
	}
	out := map[string]any{
		"type":           typ,
		"id":             id,
		"vid":            vid,
		"seriesId":       seriesID,
		"title":          title,
		"author":         firstNonEmptyStr(mStr(v["copyright"]), mStr(v["rec_text"])),
		"cover":          cover,
		"abstract":       firstNonEmptyStr(mStr(detail["series_intro"]), mStr(v["video_desc"]), mStr(v["rec_text"])),
		"highlightTitle": searchHL(item, "title"),
		"category":       parseCategoryNames(v["category_schema"]),
		"drama":          typ == "drama",
		"manju":          typ == "manju",
	}
	if s := mStr(v["score"]); s != "" {
		out["score"] = fcutil.NumJSON(mNum(v["score"]))
	}
	if epCount > 0 {
		out["episodeCount"] = fcutil.NumJSON(epCount)
	}
	if playCount > 0 {
		out["playCount"] = fcutil.NumJSON(playCount)
	}
	if d := mNum(v["duration"]); d > 0 {
		out["duration"] = fcutil.NumJSON(d)
	}
	if ep := mNum(v["episode"]); ep > 0 {
		out["episode"] = fcutil.NumJSON(ep)
	}
	if rt := firstNonEmptyStr(mStr(v["rec_text"]), mStr(v["show_rec_text"])); rt != "" {
		out["recText"] = rt
	}
	if raw := mStr(v["raw_book_name"]); raw != "" {
		out["rawBookName"] = raw
	}
	if biz := mStr(item["book_id"]); biz != "" {
		out["bookId"] = biz
	}
	if hl := searchHL(item, "title"); hl != "" {
		out["highlightTitle"] = hl
	}
	return out
}

func normalizeSearchBook(b map[string]any, item map[string]any, typ string, tabType int) map[string]any {
	title := firstNonEmptyStr(mStr(b["book_name"]), searchHL(item, "title"), mStr(item["cell_name"]))
	id := mStr(b["book_id"])
	if id == "" && title == "" {
		return nil
	}
	out := map[string]any{
		"type":           typ,
		"id":             id,
		"title":          title,
		"author":         mStr(b["author"]),
		"cover":          firstNonEmptyStr(mStr(b["thumb_url"]), mStr(b["horiz_thumb_url"]), mStr(b["audio_thumb_uri"])),
		"abstract":       firstNonEmptyStr(searchHL(item, "abstract"), mStr(b["abstract"]), mStr(b["book_abstract_v2"])),
		"highlightTitle": searchHL(item, "title"),
		"category":       mStr(b["category"]),
		"tags":           tagsToString(b["tags"]),
		"latestChapter":  mStr(b["last_chapter_title"]),
		"bookType":       mStr(b["book_type"]),
	}
	if c := searchHL(item, "content"); c != "" {
		out["highlightContent"] = c
	}
	if r := searchHLRich(item, "title"); r != "" {
		out["highlightTitleRich"] = r
	}
	if r := searchHLRich(item, "abstract"); r != "" {
		out["highlightAbstractRich"] = r
	}
	if s := mNum(b["score"]); s > 0 {
		out["score"] = fcutil.NumJSON(s)
	}
	if w := mNum(b["word_number"]); w > 0 {
		out["wordCount"] = fcutil.NumJSON(w)
	}
	if rc := mNum(b["read_count"]); rc > 0 {
		out["readCount"] = fcutil.NumJSON(rc)
	}
	if lc := mNum(b["listen_count"]); lc > 0 {
		out["listenCount"] = fcutil.NumJSON(lc)
	}
	if sc := mNum(b["serial_count"]); sc > 0 {
		out["serialCount"] = fcutil.NumJSON(sc)
	}
	if cs := mStr(b["creation_status"]); cs != "" {
		out["creationStatus"] = cs
		if cs == "0" {
			out["status"] = "已完结"
		} else {
			out["status"] = "连载中"
		}
	}
	if rt := mStr(b["read_cnt_text"]); rt != "" {
		out["readCntText"] = rt
	}
	if nid := mStr(b["related_novel_bookid"]); nid != "" && nid != "0" && nid != id {
		out["relatedNovelId"] = nid
	}
	switch typ {
	case "audio":
		out["audio"] = true
	case "comic":
		out["comic"] = true
	case "drama", "manju":
		out["drama"] = true
	}
	if tabType == 2 || mStr(b["book_type"]) == "1" {
		out["audio"] = true
	}
	return out
}

func normalizeSearchUser(u map[string]any, item map[string]any) map[string]any {
	uid := mStr(u["user_id"])
	name := mStr(u["user_name"])
	out := map[string]any{
		"type":           "user",
		"id":             uid,
		"userId":         uid,
		"title":          name,
		"author":         name,
		"cover":          firstNonEmptyStr(mStr(u["user_avatar"]), mStr(u["expand_user_avatar"])),
		"avatar":         firstNonEmptyStr(mStr(u["user_avatar"]), mStr(u["expand_user_avatar"])),
		"abstract":       mStr(u["description"]),
		"isAuthor":       mBool(u["is_author"]),
		"isVip":          mBool(u["is_vip"]),
		"canFollow":      mBool(u["can_follow"]),
		"encodeUserId":   mStr(u["encode_user_id"]),
		"recommendText":  mStr(u["recommend_text"]),
		"highlightTitle": searchHL(item, "title"),
	}
	if d := strings.TrimSpace(mStr(u["description"])); d != "" {
		out["description"] = d
	}
	return out
}

// searchHLFromTopic 优先从话题项自身（topic_data 子项，真实位置）读取高亮，
// 再回退到底层 cell（兼容不同 tab 布局）。
func searchHLFromTopic(t, item map[string]any, field string, rich bool) string {
	pick := func(m map[string]any) string {
		if rich {
			return searchHLRich(m, field)
		}
		return searchHL(m, field)
	}
	if v := pick(t); v != "" {
		return v
	}
	if v := pick(item); v != "" {
		return v
	}
	if rich {
		if v := searchHL(t, field); v != "" {
			return v
		}
		return searchHL(item, field)
	}
	return ""
}

func normalizeSearchTopic(t map[string]any, item map[string]any) map[string]any {
	desc := mMap(t["topic_desc"])
	if desc == nil {
		desc = map[string]any{}
	}
	title := firstNonEmptyStr(mStr(desc["topic_title"]), mStr(t["title"]), searchHLFromTopic(t, item, "title", false))
	id := firstNonEmptyStr(mStr(desc["topic_id"]), mStr(t["recommend_group_id"]), mStr(t["title"]))
	if id == "" && title == "" {
		return nil
	}
	abstract := firstNonEmptyStr(mStr(desc["topic_content"]), mStr(desc["pure_content"]))
	cover := firstNonEmptyStr(mStr(desc["topic_cover"]), mStr(desc["expand_topic_cover"]))
	hlTitle := firstNonEmptyStr(searchHLFromTopic(t, item, "title", true), searchHLFromTopic(t, item, "title", false))
	hlContent := firstNonEmptyStr(searchHLFromTopic(t, item, "content", true), searchHLFromTopic(t, item, "content", false))
	if hlContent == "" {
		hlContent = firstNonEmptyStr(searchHLFromTopic(t, item, "abstract", true), searchHLFromTopic(t, item, "abstract", false))
	}
	out := map[string]any{
		"type":              "community",
		"id":                id,
		"topicId":           firstNonEmptyStr(mStr(desc["topic_id"]), id),
		"recommendGroupId":  mStr(t["recommend_group_id"]),
		"title":             title,
		"topicTitle":        title,
		"abstract":          abstract,
		"content":           abstract,
		"cover":             cover,
		"highlightTitle":    hlTitle,
		"highlightAbstract": hlContent,
		"highlightContent":  hlContent,
		"commentCount":      fcutil.NumJSON(mNum(desc["comment_count"])),
		"visitCount":        fcutil.NumJSON(mNum(desc["visit_count"])),
		"likedCount":        fcutil.NumJSON(mNum(desc["digg_count"])),
	}
	if n := mNum(desc["with_book_count"]); n > 0 {
		out["withBookCount"] = fcutil.NumJSON(n)
	}
	if s := mStr(desc["user_id"]); s != "" {
		out["userId"] = s
	}
	if s := firstNonEmptyStr(mStr(desc["user_name"]), mStr(desc["author_name"]), mStr(desc["nickname"])); s != "" {
		out["userName"] = s
	}
	if s := mStr(desc["topic_schema"]); s != "" {
		out["schema"] = s
	}
	return out
}

func normalizeSearchPost(p map[string]any, item map[string]any) map[string]any {
	common := mMap(p["common"])
	if common == nil {
		common = mMap(p["post_data"])
	}
	content := mMap(common["content"])
	title := firstNonEmptyStr(mStr(common["title"]), searchHL(item, "title"), mStr(item["cell_name"]), mStr(item["cell_abstract"]))
	id := firstNonEmptyStr(mStr(p["post_id"]), mStr(common["topic_id"]))
	out := map[string]any{
		"type":           "community",
		"id":             id,
		"title":          title,
		"abstract":       firstNonEmptyStr(mStr(content["pure_text"]), mStr(content["text"]), mStr(item["cell_abstract"])),
		"highlightTitle": searchHL(item, "title"),
		"cover":          mStr(common["cover"]),
	}
	if n := mNum(mMap(p["stat"])["digg_count"]); n > 0 {
		out["likedCount"] = fcutil.NumJSON(n)
	}
	if n := mNum(mMap(p["stat"])["comment_count"]); n > 0 {
		out["commentCount"] = fcutil.NumJSON(n)
	}
	return out
}

func tagsToString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			if s := strings.TrimSpace(mStr(x)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	default:
		return ""
	}
}

// ---- 作者主页 ----

// AuthorProfile 作者主页：用户公开资料 + 作品列表（真实接口 author_book/get/v）。
func (s *Service) AuthorProfile(userID string, offset, count int64) (any, error) {
	uid, _, err := resolveUserID(userID)
	if err != nil {
		return nil, err
	}
	if offset < 0 {
		offset = 0
	}
	if count <= 0 {
		count = 10
	}
	if count > 50 {
		count = 50
	}
	profile, perr := s.UserProfile(uid)
	raw, berr := s.api.UserAuthorBooks(uid, offset, count, account.GetCookieHeader())
	if berr != nil {
		if perr != nil {
			return nil, fmt.Errorf("获取作者主页失败: %w", berr)
		}
		return nil, fmt.Errorf("取作者作品失败: %w", berr)
	}
	books := make([]any, 0)
	for _, braw := range mSlice(raw["data"]) {
		bm := mMap(braw)
		if bm == nil {
			continue
		}
		if n := normalizeAuthorBook(bm); n != nil {
			books = append(books, n)
		}
	}
	out := map[string]any{
		"userId":     uid,
		"profile":    profile,
		"books":      books,
		"items":      books,
		"total":      fcutil.NumJSON(mNum(raw["total"])),
		"hasMore":    mBool(raw["has_more"]),
		"nextOffset": fcutil.NumJSON(float64(offset + int64(len(books)))),
		"source":     "author_book",
	}
	return out, nil
}

func normalizeAuthorBook(b map[string]any) map[string]any {
	id := mStr(b["book_id"])
	title := mStr(b["book_name"])
	if id == "" && title == "" {
		return nil
	}
	out := map[string]any{
		"type":          "book",
		"id":            id,
		"title":         title,
		"author":        mStr(b["author"]),
		"cover":         firstNonEmptyStr(mStr(b["thumb_url"]), mStr(b["expand_thumb_url"]), mStr(b["detail_page_thumb_url"]), mStr(b["horiz_thumb_url"])),
		"description":   firstNonEmptyStr(mStr(b["abstract"]), mStr(b["book_abstract_v2"])),
		"category":      mStr(b["category"]),
		"tags":          tagsToString(b["tags"]),
		"latestChapter": mStr(b["last_chapter_title"]),
	}
	if s := mNum(b["score"]); s > 0 {
		out["score"] = fcutil.NumJSON(s)
	}
	if w := mNum(b["word_number"]); w > 0 {
		out["wordCount"] = fcutil.NumJSON(w)
	}
	if rc := mNum(b["read_count"]); rc > 0 {
		out["readCount"] = fcutil.NumJSON(rc)
	}
	if lc := mNum(b["listen_count"]); lc > 0 {
		out["listenCount"] = fcutil.NumJSON(lc)
	}
	if sc := mNum(b["serial_count"]); sc > 0 {
		out["serialCount"] = fcutil.NumJSON(sc)
	}
	if rt := mStr(b["read_cnt_text"]); rt != "" {
		out["readCntText"] = rt
	}
	if bt := mStr(b["book_type"]); bt != "" {
		out["bookType"] = bt
		if bt == "1" {
			out["audio"] = true
		}
	}
	if cs := mStr(b["creation_status"]); cs != "" {
		out["creationStatus"] = cs
		if cs == "0" {
			out["status"] = "已完结"
		} else {
			out["status"] = "连载中"
		}
	}
	return out
}

// ---- 用户主页 tab（创作/讨论/点评/作者有话说）----

// UserProfileTabType 归一化用户主页 tab：reviews=18 / creation=17 / discussion=19 / author=2。
func UserProfileTabType(raw string) (key string, tabType int) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "18", "reviews", "review", "comments", "comment", "点评", "书评":
		return "reviews", 18
	case "17", "creation", "create", "creations", "创作", "推书贴", "推书帖":
		return "creation", 17
	case "19", "discussion", "discussions", "discuss", "讨论", "段评":
		return "discussion", 19
	case "2", "author", "author_posts", "author_say", "作者有话说", "作者说":
		return "author", 2
	default:
		if n, err := strconv.Atoi(s); err == nil {
			switch n {
			case 18, 17, 19, 2:
				return "tab_" + strconv.Itoa(n), n
			}
		}
		return "reviews", 18
	}
}

// UserProfileTab 用户主页创作/讨论/点评/作者有话说列表。
func (s *Service) UserProfileTab(userID, tab, cursor string, count int64) (any, error) {
	uid, _, err := resolveUserID(userID)
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	key, tabType := UserProfileTabType(tab)
	raw, err := s.api.UserProfileTab(uid, tabType, cursor, count, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取用户主页内容失败: %w", err)
	}
	info := mMap(raw["common_list_info"])
	items := make([]any, 0)
	for _, iraw := range mSlice(raw["data_list"]) {
		it := mMap(iraw)
		if it == nil {
			continue
		}
		if n := flattenProfileItem(it, key); n != nil {
			items = append(items, n)
		}
	}
	tabsAll := make([]any, 0)
	var subTabs []any
	total := mNum(mMap(raw["hightlight"])["total"])
	for _, traw := range mSlice(raw["tabs"]) {
		tm := mMap(traw)
		if tm == nil {
			continue
		}
		tt := int(mNum(tm["tab_type"]))
		subs := make([]any, 0)
		for _, sraw := range mSlice(tm["sub_tabs"]) {
			sm := mMap(sraw)
			if sm == nil {
				continue
			}
			subs = append(subs, map[string]any{
				"name":    mStr(sm["name"]),
				"tabType": fcutil.NumJSON(mNum(sm["tab_type"])),
				"total":   fcutil.NumJSON(mNum(sm["total"])),
			})
		}
		tabsAll = append(tabsAll, map[string]any{
			"name":    mStr(tm["name"]),
			"tabType": fcutil.NumJSON(mNum(tm["tab_type"])),
			"total":   fcutil.NumJSON(mNum(tm["total"])),
			"subTabs": subs,
		})
		if tt == tabType {
			subTabs = subs
			if total == 0 {
				total = mNum(tm["total"])
			}
		}
	}
	cursorOut := mStr(info["cursor"])
	hasMore := mBool(info["has_more"])
	if !hasMore && cursorOut != "" {
		var cm map[string]any
		if err := json.Unmarshal([]byte(cursorOut), &cm); err == nil {
			if b, ok := cm["has_more"].(bool); ok {
				hasMore = b
			}
		}
	}
	return map[string]any{
		"userId":    uid,
		"tab":       key,
		"tabType":   tabType,
		"items":     items,
		"cursor":    cursorOut,
		"hasMore":   hasMore,
		"total":     fcutil.NumJSON(total),
		"tabs":      tabsAll,
		"subTabs":   subTabs,
		"highlight": raw["hightlight"],
		"source":    "user_profile_tab",
	}, nil
}

func flattenProfileItem(it map[string]any, key string) map[string]any {
	if post := mMap(it["post"]); post != nil {
		common := mMap(post["common"])
		content := mMap(common["content"])
		user := mMap(common["user_info"])
		base := mMap(user["base_info"])
		stat := mMap(post["stat"])
		expand := mMap(post["expand"])
		text := firstNonEmptyStr(mStr(content["pure_text"]), mStr(content["text"]))
		out := map[string]any{
			"type":      "author_post",
			"id":        firstNonEmptyStr(mStr(post["post_id"]), mStr(common["post_id"])),
			"title":     firstNonEmptyStr(mStr(common["title"]), mStr(content["title"])),
			"content":   text,
			"text":      text,
			"images":    serviceCommentImages(content),
			"timestamp": fcutil.NumJSON(mNum(common["create_timestamp"])),
			"user": map[string]any{
				"name":   firstNonEmptyStr(mStr(base["user_name"]), "番茄用户"),
				"avatar": httpsURLOf(mStr(base["user_avatar"])),
				"userId": firstNonEmptyStr(mStr(user["user_id"]), mStr(base["user_id"])),
			},
			"postType": fcutil.NumJSON(mNum(common["post_type"])),
			"dataType": fcutil.NumJSON(mNum(it["data_type"])),
		}
		if n := mNum(stat["digg_count"]); n > 0 {
			out["likedCount"] = fcutil.NumJSON(n)
		}
		if n := mNum(stat["comment_count"]); n > 0 {
			out["replyCount"] = fcutil.NumJSON(n)
		}
		if bookID := mStr(expand["book_id"]); bookID != "" {
			out["bookId"] = bookID
		}
		if bl := mSlice(expand["book_list"]); len(bl) > 0 {
			if bm := mMap(bl[0]); bm != nil {
				out["bookTitle"] = mStr(bm["book_name"])
				out["bookCover"] = httpsURLOf(mStr(bm["thumb_url"]))
			}
		}
		if tags := mSlice(expand["topic_tags"]); len(tags) > 0 {
			names := make([]string, 0, len(tags))
			for _, t := range tags {
				if s := strings.TrimSpace(mStr(t)); s != "" {
					names = append(names, s)
				}
			}
			if len(names) > 0 {
				out["tags"] = strings.Join(names, ",")
			}
		}
		return out
	}
	c := mMap(it["comment"])
	if c == nil {
		return nil
	}
	if key == "reviews" {
		cm0 := mMap(c["common"])
		content0 := mMap(cm0["content"])
		user0 := mMap(cm0["user_info"])
		base0 := mMap(user0["base_info"])
		stat0 := mMap(c["stat"])
		ua0 := mMap(c["user_action"])
		expand0 := mMap(c["expand"])
		out0 := map[string]any{
			"type":       "review",
			"id":         mStr(c["comment_id"]),
			"content":    firstNonEmptyStr(mStr(content0["text"]), mStr(content0["pure_text"])),
			"text":       firstNonEmptyStr(mStr(content0["text"]), mStr(content0["pure_text"])),
			"images":     serviceCommentImages(content0),
			"timestamp":  fcutil.NumJSON(mNum(cm0["create_timestamp"])),
			"userId":     firstNonEmptyStr(mStr(user0["user_id"]), mStr(base0["user_id"])),
			"liked":      mBool(ua0["user_digg"]),
			"likedCount": fcutil.NumJSON(mNum(stat0["digg_count"])),
			"replyCount": fcutil.NumJSON(mNum(stat0["reply_count"])),
			"user": map[string]any{
				"name":   firstNonEmptyStr(mStr(base0["user_name"]), "番茄用户"),
				"avatar": httpsURLOf(mStr(base0["user_avatar"])),
				"userId": firstNonEmptyStr(mStr(user0["user_id"]), mStr(base0["user_id"])),
			},
			"dataType": fcutil.NumJSON(mNum(it["data_type"])),
		}
		if expand0 != nil {
			if bid := mStr(expand0["book_id"]); bid != "" {
				out0["bookId"] = bid
			}
			if bi := mMap(expand0["book_info"]); bi != nil {
				out0["bookTitle"] = mStr(bi["book_name"])
				out0["bookCover"] = httpsURLOf(mStr(bi["thumb_url"]))
			}
			if bl := mSlice(expand0["book_info_list"]); len(bl) > 0 {
				if bm := mMap(bl[0]); bm != nil {
					out0["bookTitle"] = firstNonEmptyStr(mStr(out0["bookTitle"]), mStr(bm["book_name"]))
					out0["bookCover"] = firstNonEmptyStr(mStr(out0["bookCover"]), httpsURLOf(mStr(bm["thumb_url"])))
					if bid := mStr(bm["book_id"]); bid != "" {
						out0["bookId"] = firstNonEmptyStr(mStr(out0["bookId"]), bid)
					}
				}
			}
			if sc := mNum(expand0["score"]); sc > 0 {
				out0["score"] = fcutil.NumJSON(sc)
			}
		}
		return out0
	}
	cm := mMap(c["common"])
	content := mMap(cm["content"])
	user := mMap(cm["user_info"])
	base := mMap(user["base_info"])
	stat := mMap(c["stat"])
	ua := mMap(c["user_action"])
	expand := mMap(c["expand"])
	text := firstNonEmptyStr(mStr(content["text"]), mStr(content["pure_text"]))
	userId := firstNonEmptyStr(mStr(user["user_id"]), mStr(base["user_id"]))
	typ := "discussion"
	if key == "creation" {
		typ = "creation"
	}
	out := map[string]any{
		"type":        typ,
		"id":          mStr(c["comment_id"]),
		"content":     text,
		"text":        text,
		"images":      serviceCommentImages(content),
		"timestamp":   fcutil.NumJSON(mNum(cm["create_timestamp"])),
		"userId":      userId,
		"commentType": fcutil.NumJSON(mNum(cm["comment_type"])),
		"liked":       mBool(ua["user_digg"]),
		"likedCount":  fcutil.NumJSON(mNum(stat["digg_count"])),
		"replyCount":  fcutil.NumJSON(mNum(stat["reply_count"])),
		"dataType":    fcutil.NumJSON(mNum(it["data_type"])),
		"user": map[string]any{
			"name":   firstNonEmptyStr(mStr(base["user_name"]), "番茄用户"),
			"avatar": httpsURLOf(mStr(base["user_avatar"])),
			"userId": userId,
		},
	}
	if parent := mMap(it["parent"]); parent != nil {
		if topic := mMap(parent["topic"]); topic != nil {
			tc := mMap(topic["common"])
			tcontent := mMap(tc["content"])
			tstat := mMap(topic["stat"])
			tout := map[string]any{
				"id":        mStr(topic["topic_id"]),
				"title":     firstNonEmptyStr(mStr(tc["title"]), mStr(tcontent["pure_text"]), mStr(tcontent["text"])),
				"content":   firstNonEmptyStr(mStr(tcontent["pure_text"]), mStr(tcontent["text"])),
				"cover":     httpsURLOf(mStr(tc["cover"])),
				"timestamp": fcutil.NumJSON(mNum(tc["create_timestamp"])),
			}
			if n := mNum(tstat["comment_count"]); n > 0 {
				tout["commentCount"] = fcutil.NumJSON(n)
			}
			if n := mNum(tstat["digg_count"]); n > 0 {
				tout["likedCount"] = fcutil.NumJSON(n)
			}
			if n := mNum(tstat["post_count"]); n > 0 {
				tout["postCount"] = fcutil.NumJSON(n)
			}
			out["topic"] = tout
			if mStr(tout["id"]) != "" {
				out["groupId"] = mStr(tout["id"])
			}
		}
	}
	if expand != nil {
		if bookID := mStr(expand["book_id"]); bookID != "" {
			out["bookId"] = bookID
		}
		if bi := mMap(expand["book_info"]); bi != nil {
			out["bookTitle"] = mStr(bi["book_name"])
			out["bookCover"] = httpsURLOf(mStr(bi["thumb_url"]))
		}
		if ii := mMap(expand["item_info"]); ii != nil {
			out["chapterTitle"] = firstNonEmptyStr(mStr(ii["title"]), mStr(ii["item_name"]), mStr(ii["chapter_title"]))
		}
	}
	return out
}

// ---- 听书频道 feed（书城顶部「听书」tab，7.5.1 抓包）----

// AudioFeed 听书频道 feed：首屏走 bookmall/tab/v(tab_type=5)，之后走 bookmall/cell/change/v。
func (s *Service) AudioFeed(offset int64, cellID, planID, sessionID string, algoType int64) (any, error) {
	if offset < 0 {
		offset = 0
	}
	cookie := account.GetCookieHeader()
	if offset == 0 && strings.TrimSpace(cellID) == "" {
		data, err := s.api.AudioChannelFirst(cookie)
		if err != nil {
			return nil, fmt.Errorf("取听书频道失败: %w", err)
		}
		var tab map[string]any
		for _, raw := range mSlice(data["tab_item"]) {
			tm := mMap(raw)
			if tm != nil && int(mNum(tm["tab_type"])) == 5 {
				tab = tm
				break
			}
		}
		if tab == nil {
			return nil, errors.New("听书频道未下发 tab_type=5 内容")
		}
		cells := mSlice(tab["cell_data"])
		books := collectAudioBooks(cells)
		firstCellID := ""
		if len(cells) > 0 {
			firstCellID = mStr(mMap(cells[0])["cell_id"])
		}
		nextOffset := int64(mNum(tab["next_offset"]))
		if nextOffset <= offset {
			nextOffset = offset + int64(len(books))
		}
		hasMore := mBool(tab["has_more"]) || mBool(tab["bottom_unlimited"]) || nextOffset > offset
		if algoType <= 0 {
			algoType = 167
		}
		return map[string]any{
			"items":      books,
			"books":      books,
			"total":      len(books),
			"offset":     fcutil.NumJSON(float64(offset)),
			"nextOffset": fcutil.NumJSON(float64(nextOffset)),
			"hasMore":    hasMore,
			"cellId":     firstCellID,
			"planId":     mStr(tab["bookstore_id"]),
			"sessionId":  mStr(tab["session_id"]),
			"algoType":   fcutil.NumJSON(float64(algoType)),
			"tabType":    5,
			"title":      "听书",
			"source":     "bookmall-tab",
		}, nil
	}
	if strings.TrimSpace(cellID) == "" {
		return nil, errors.New("翻页需要 cellId（先请求 offset=0 获取）")
	}
	data, err := s.api.AudioChannelMore(cellID, planID, sessionID, int(offset), int(algoType), cookie)
	if err != nil {
		return nil, fmt.Errorf("取听书频道翻页失败: %w", err)
	}
	view := mMap(data["cell_view"])
	cells := mSlice(view["cell_data"])
	books := collectAudioBooks(cells)
	nextOffset := int64(mNum(data["next_offset"]))
	if nextOffset <= offset {
		nextOffset = offset + int64(len(books))
	}
	sessionOut := mStr(data["session_id"])
	if sessionOut == "" {
		sessionOut = sessionID
	}
	if algoType <= 0 {
		algoType = 167
	}
	return map[string]any{
		"items":      books,
		"books":      books,
		"total":      len(books),
		"offset":     fcutil.NumJSON(float64(offset)),
		"nextOffset": fcutil.NumJSON(float64(nextOffset)),
		"hasMore":    mBool(data["has_more"]),
		"cellId":     cellID,
		"planId":     planID,
		"sessionId":  sessionOut,
		"algoType":   fcutil.NumJSON(float64(algoType)),
		"tabType":    5,
		"title":      "听书",
		"source":     "bookmall-cell-change",
	}, nil
}

func collectAudioBooks(cells []any) []any {
	rawBooks := make([]any, 0, 24)
	collectBookDataRecursive(cells, &rawBooks, 0)
	out := make([]any, 0, len(rawBooks))
	seen := map[string]bool{}
	for _, raw := range rawBooks {
		bm := mMap(raw)
		if bm == nil {
			continue
		}
		n := normalizeAudioBook(bm)
		if n == nil {
			continue
		}
		id := mStr(n["id"])
		if id != "" && seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, n)
	}
	return out
}

func collectBookDataRecursive(node any, out *[]any, depth int) {
	if depth > 8 || len(*out) > 60 {
		return
	}
	switch t := node.(type) {
	case []any:
		for _, it := range t {
			collectBookDataRecursive(it, out, depth+1)
		}
	case map[string]any:
		if bd, ok := t["book_data"]; ok {
			switch b := bd.(type) {
			case []any:
				*out = append(*out, b...)
			case map[string]any:
				*out = append(*out, b)
			}
		}
		for k, v := range t {
			if k == "book_data" {
				continue
			}
			switch v.(type) {
			case []any, map[string]any:
				collectBookDataRecursive(v, out, depth+1)
			}
		}
	}
}

func normalizeAudioBook(b map[string]any) map[string]any {
	id := mStr(b["book_id"])
	title := mStr(b["book_name"])
	if id == "" && title == "" {
		return nil
	}
	out := map[string]any{
		"type":          "audio",
		"id":            id,
		"title":         title,
		"author":        mStr(b["author"]),
		"cover":         firstNonEmptyStr(mStr(b["thumb_url"]), mStr(b["audio_thumb_url_hd"]), mStr(b["audio_thumb_uri"]), mStr(b["expand_thumb_url"])),
		"description":   firstNonEmptyStr(mStr(b["abstract"]), mStr(b["book_abstract_v2"])),
		"category":      mStr(b["category"]),
		"tags":          tagsToString(b["tags"]),
		"latestChapter": mStr(b["last_chapter_title"]),
		"audio":         true,
	}
	if bt := mStr(b["book_type"]); bt != "" {
		out["bookType"] = bt
	}
	if s := mNum(b["score"]); s > 0 {
		out["score"] = fcutil.NumJSON(s)
	}
	if w := mNum(b["word_number"]); w > 0 {
		out["wordCount"] = fcutil.NumJSON(w)
	}
	if rc := mNum(b["read_count"]); rc > 0 {
		out["readCount"] = fcutil.NumJSON(rc)
	}
	if lc := mNum(b["listen_count"]); lc > 0 {
		out["listenCount"] = fcutil.NumJSON(lc)
	}
	if sc := mNum(b["serial_count"]); sc > 0 {
		out["serialCount"] = fcutil.NumJSON(sc)
	}
	if rt := mStr(b["read_cnt_text"]); rt != "" {
		out["readCntText"] = rt
	}
	if nid := mStr(b["related_novel_bookid"]); nid != "" && nid != "0" && nid != id {
		out["relatedNovelId"] = nid
	}
	if cs := mStr(b["creation_status"]); cs != "" {
		out["creationStatus"] = cs
		if cs == "0" {
			out["status"] = "已完结"
		} else {
			out["status"] = "连载中"
		}
	}
	return out
}

// serviceCommentImages 把评论 content 里的配图整理成 {thumb,url,width,height}。
func serviceCommentImages(content any) any {
	cm := mMap(content)
	items := []any{}
	if cm == nil {
		return items
	}
	raws := mSlice(cm["image_data_list"])
	if len(raws) == 0 {
		raws = mSlice(cm["image_data"])
	}
	for _, im := range raws {
		imMap := mMap(im)
		if imMap == nil {
			continue
		}
		url := httpsURLOf(firstNonEmptyStr(mStr(imMap["dynamic_url"]), mStr(imMap["web_url"]), mStr(imMap["web_uri"])))
		if url == "" {
			continue
		}
		thumb := httpsURLOf(firstNonEmptyStr(mStr(imMap["dynamic_url"]), mStr(imMap["web_uri"])))
		if thumb == "" {
			thumb = url
		}
		items = append(items, map[string]any{
			"thumb":  thumb,
			"url":    url,
			"width":  fcutil.NumJSON(mNum(imMap["width"])),
			"height": fcutil.NumJSON(mNum(imMap["height"])),
		})
	}
	return items
}
