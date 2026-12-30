package service

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"fanqie-go/internal/account"
)

// BookItem 是帖子/书单/话题携带的书籍条目。
type BookItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Cover  string `json:"cover"`
}

// FeedItem 是广场 feed 的归一化条目。
type FeedItem struct {
	Type         string     `json:"type"`
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Text         string     `json:"text"`
	AuthorName   string     `json:"authorName"`
	AuthorAvatar string     `json:"authorAvatar"`
	Cover        string     `json:"cover"`
	ReplyCount   int64      `json:"replyCount"`
	DiggCount    int64      `json:"diggCount"`
	CreateTime   int64      `json:"createTime"`
	Images       []string   `json:"images"`
	Books        []BookItem `json:"books"`
	Schema       string     `json:"schema"`
	ForumID      string     `json:"forumId"`
}

// PlazaCell 是广场 feed 分组。
type PlazaCell struct {
	Name      string     `json:"name"`
	ShowType  int64      `json:"showType"`
	CellID    string     `json:"cellId"`
	CellSubID string     `json:"cellSubId"`
	Items     []FeedItem `json:"items"`
}

// PlazaFeedResult 是 plazaFeed / plazaMore 的返回结构。
type PlazaFeedResult struct {
	SessionID  string      `json:"sessionId"`
	NextOffset int64       `json:"nextOffset"`
	HasMore    bool        `json:"hasMore"`
	Cells      []PlazaCell `json:"cells"`
}

// PostDetailPost 是帖子详情里的 post。
type PostDetailPost struct {
	FeedItem
	CollectCount int64  `json:"collectCount"`
	ForumTitle   string `json:"forumTitle"`
	ForumCover   string `json:"forumCover"`
	ForumSchema  string `json:"forumSchema"`

	ForumLikeCount       int64 `json:"forumLikeCount"`
	ForumReplyCount      int64 `json:"forumReplyCount"`
	ForumCollectCount    int64 `json:"forumCollectCount"`
	ForumViewCount       int64 `json:"forumViewCount"`
	ForumDiscussionCount int64 `json:"forumDiscussionCount"`
	ForumUpdatedAt       int64 `json:"forumUpdatedAt"`
}

// PostComment 是评论列表项。
type PostComment struct {
	ID           string   `json:"id"`
	Text         string   `json:"text"`
	AuthorName   string   `json:"authorName"`
	AuthorAvatar string   `json:"authorAvatar"`
	Time         int64    `json:"time"`
	LikeCount    int64    `json:"likeCount"`
	ReplyCount   int64    `json:"replyCount"`
	Images       []string `json:"images"`
}

// CommentPage 是评论分页结果。
type CommentPage struct {
	Items   []PostComment `json:"items"`
	Cursor  string        `json:"cursor"`
	HasMore bool          `json:"hasMore"`
	Total   int64         `json:"total"`
	Error   string        `json:"error,omitempty"`
}

// PostDetailResult 是 postDetail 的返回结构。
type PostDetailResult struct {
	Post     PostDetailPost `json:"post"`
	Comments CommentPage    `json:"comments"`
}

func mCoverURL(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		return mHTTPURL(mStr(t["url"]), mStr(t["cover"]), mStr(t["cover_url"]), mStr(t["thumb_url"]), mStr(t["image_url"]), mStr(t["expand_web_url"]), mStr(t["web_url"]))
	}
	return ""
}

func mExtractBooks(vals ...any) []BookItem {
	out := []BookItem{}
	seen := map[string]bool{}
	addOne := func(m map[string]any) {
		if m == nil {
			return
		}
		id := mFirst(mStr(m["book_id"]), mStr(m["id"]), mStr(m["bookId"]))
		title := mFirst(mStr(m["book_name"]), mStr(m["title"]), mStr(m["name"]))
		author := mFirst(mStr(m["author"]), mStr(m["author_name"]), mStr(m["authorName"]))
		cover := mHTTPURL(mStr(m["thumb_url"]), mStr(m["cover"]), mStr(m["cover_url"]), mStr(m["book_cover"]), mStr(m["icon"]))
		if id == "" && title == "" {
			return
		}
		key := id + "|" + title
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, BookItem{ID: id, Title: title, Author: author, Cover: cover})
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				walk(it)
			}
		case map[string]any:
			// 可能是单本书，也可能是包装对象
			if mAny(t, "book_id", "book_name", "bookId") != nil {
				addOne(t)
				return
			}
			for _, k := range []string{"book_list", "books", "book_card", "book_info"} {
				if sub := t[k]; sub != nil {
					walk(sub)
				}
			}
		}
	}
	for _, v := range vals {
		walk(v)
	}
	return out
}

func normalizePostMap(p map[string]any) FeedItem {
	if p == nil {
		return FeedItem{Images: []string{}, Books: []BookItem{}}
	}
	content := p["content"]
	parsedTitle, parsedText, parsedCover, images := mContent(content)
	images = append(images, mStringList(p["images"])...)
	title := mFirst(mStr(p["title"]), parsedTitle)
	text := mFirst(mStr(p["pure_content"]), parsedText)
	authorName, authorAvatar := mUserInfo(p, "user_info", "author", "author_info")
	cover := mHTTPURL(
		mCoverURL(p["cover_url"]), mCoverURL(p["cover"]), mCoverURL(p["cover_info"]),
		mStr(p["cover_vertical"]), parsedCover,
	)
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	books := mExtractBooks(p["book_card"], p["book_list"], p["book_info"])
	schema := mFirst(mStr(p["post_schema"]), mStr(p["schema"]))
	forumID := mStr(p["forum_id"])
	if forumID == "" {
		if rt := mMap(p["related_topic_data"]); rt != nil {
			forumID = mFirst(mStr(rt["forum_id"]), mStr(rt["forumId"]))
		}
	}
	if images == nil {
		images = []string{}
	}
	if books == nil {
		books = []BookItem{}
	}
	return FeedItem{
		Type:         "post",
		ID:           mFirst(mStr(p["post_id"]), mStr(p["id"]), mStr(p["relative_id"])),
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Cover:        cover,
		ReplyCount:   mInt(mFirstAny(p["reply_cnt"], p["reply_count"])),
		DiggCount:    mInt(mFirstAny(p["digg_cnt"], p["digg_count"])),
		CreateTime:   mSeconds(mFirstAny(p["create_time"], p["create_timestamp"])),
		Images:       images,
		Books:        books,
		Schema:       schema,
		ForumID:      forumID,
	}
}

func normalizeBookGroup(g map[string]any) FeedItem {
	if g == nil {
		return FeedItem{Images: []string{}, Books: []BookItem{}}
	}
	typ := "booklist"
	if mInt(g["booklist_type"]) == 2 {
		typ = "topic"
	}
	title := mFirst(mStr(g["title"]), mStr(g["name"]))
	text := mFirst(mStr(g["desc"]), mStr(g["description"]), mStr(g["pure_content"]), mStr(g["content"]))
	authorName, authorAvatar := mUserInfo(g, "user_info", "author", "creator")
	cover := mRealCoverURL(
		mStr(g["cover"]), mStr(g["cover_url"]), mStr(g["rectangle_cover_url"]),
		parsedCoverFrom(g["content"]), mStr(g["icon_url"]), mStr(g["icon"]),
		mCoverURL(g["icon"]),
	)
	books := mExtractBooks(g["book_list"], g["books"])
	return FeedItem{
		Type:         typ,
		ID:           mFirst(mStr(g["id"]), mStr(g["booklist_id"]), mStr(g["topic_id"])),
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Cover:        cover,
		ReplyCount:   mInt(mFirstAny(g["reply_cnt"], g["reply_count"], g["discussion_count"])),
		DiggCount:    mInt(mFirstAny(g["digg_cnt"], g["digg_count"])),
		CreateTime:   mSeconds(mFirstAny(g["create_time"], g["timestamp"])),
		Images:       []string{},
		Books:        books,
		Schema:       mFirst(mStr(g["schema"]), mStr(g["jump_schema"])),
		ForumID:      mStr(g["forum_id"]),
	}
}

func parsedCoverFrom(v any) string {
	_, _, cover, _ := mContent(v)
	return cover
}

func normalizeBannerCell(cell map[string]any) []FeedItem {
	var out []FeedItem
	add := func(m map[string]any) {
		if m == nil {
			return
		}
		id := mFirst(mStr(m["activity_id"]), mStr(m["material_id"]), mStr(m["id"]))
		title := mStr(m["title"])
		text := mFirst(mStr(m["sub_title"]), mStr(m["desc"]), mStr(m["description"]))
		cover := mFirst(mStr(m["picture"]), mStr(m["picture_url"]), mStr(m["image"]), mStr(m["image_url"]), mStr(m["cover"]))
		schema := mFirst(mStr(m["url"]), mStr(m["schema"]), mStr(m["jump_schema"]))
		if id == "" && title == "" && cover == "" && schema == "" {
			return
		}
		out = append(out, FeedItem{
			Type: "banner", ID: id, Title: title, Text: text, Cover: cover,
			Images: []string{}, Books: []BookItem{}, Schema: schema,
		})
	}
	if arr := mSlice(cell["picture_data"]); len(arr) > 0 {
		for _, it := range arr {
			add(mMap(it))
		}
	}
	if len(out) == 0 {
		// 兜底：cell 自身带 banner 字段
		add(cell)
	}
	return out
}

type plazaCollector struct {
	cells []PlazaCell
	index map[string]int
	meta  map[string][2]string
}

func (c *plazaCollector) noteMeta(name, cellID, cellSubID string) {
	if name == "" {
		return
	}
	if c.meta == nil {
		c.meta = map[string][2]string{}
	}
	cur := c.meta[name]
	if cur[0] == "" && cellID != "" {
		cur[0] = cellID
	}
	if cur[1] == "" && cellSubID != "" {
		cur[1] = cellSubID
	}
	if cur[1] == "" {
		cur[1] = "0"
	}
	c.meta[name] = cur
}

func (c *plazaCollector) add(name string, showType int64, items []FeedItem) {
	if len(items) == 0 {
		return
	}
	if c.index == nil {
		c.index = map[string]int{}
	}
	meta := c.meta[name]
	if meta[1] == "" {
		meta[1] = "0"
	}
	if idx, ok := c.index[name]; ok {
		c.cells[idx].Items = append(c.cells[idx].Items, items...)
		if c.cells[idx].ShowType == 0 {
			c.cells[idx].ShowType = showType
		}
		if c.cells[idx].CellID == "" {
			c.cells[idx].CellID = meta[0]
		}
		if c.cells[idx].CellSubID == "" {
			c.cells[idx].CellSubID = meta[1]
		}
		return
	}
	c.index[name] = len(c.cells)
	c.cells = append(c.cells, PlazaCell{Name: name, ShowType: showType, CellID: meta[0], CellSubID: meta[1], Items: items})
}

func mCellID(v any) string {
	s := strings.TrimSpace(mStr(v))
	if s == "0" {
		return ""
	}
	return s
}

func collectPlazaCell(c *plazaCollector, cell map[string]any, inheritedName string, inheritedType int64, inheritedCellID, inheritedSubID string) {
	if cell == nil {
		return
	}
	name := mFirst(mStr(cell["cell_name"]), mStr(cell["name"]), mStr(cell["title"]), inheritedName)
	st := mInt(cell["show_type"])
	if st == 0 {
		st = inheritedType
	}
	cellID := mFirst(mCellID(cell["cell_id"]), mCellID(cell["cell_id_str"]), inheritedCellID)
	subID := mFirst(mStr(cell["cell_sub_id"]), mStr(cell["cell_sub_id_str"]), inheritedSubID)
	if subID == "" {
		subID = "0"
	}
	c.noteMeta(name, cellID, subID)
	var items []FeedItem
	switch st {
	case 339:
		for _, it := range mSlice(cell["post_data"]) {
			if m := mMap(it); m != nil {
				items = append(items, normalizePostMap(m))
			}
		}
		for _, it := range mSlice(cell["book_group_list"]) {
			if m := mMap(it); m != nil {
				items = append(items, normalizeBookGroup(m))
			}
		}
	case 100:
		items = append(items, normalizeBannerCell(cell)...)
	}
	c.add(name, st, items)
	switch children := cell["cell_data"].(type) {
	case map[string]any:
		collectPlazaCell(c, children, name, st, cellID, subID)
	case []any:
		for _, ch := range children {
			if m := mMap(ch); m != nil {
				collectPlazaCell(c, m, name, st, cellID, subID)
			}
		}
	}
}

func countPlazaItems(cells []PlazaCell) int {
	n := 0
	for _, c := range cells {
		n += len(c.Items)
	}
	return n
}

func finalizeFeed(out *PlazaFeedResult) *PlazaFeedResult {
	if out.Cells == nil {
		out.Cells = []PlazaCell{}
	}
	if countPlazaItems(out.Cells) == 0 {
		out.HasMore = false
	}
	return out
}

func normalizePlazaFeed(data map[string]any) *PlazaFeedResult {
	out := &PlazaFeedResult{Cells: []PlazaCell{}}
	if data == nil {
		return out
	}
	collect := &plazaCollector{}
	var selected map[string]any
	switch tv := data["tab_item"].(type) {
	case map[string]any:
		selected = tv
		collectPlazaCell(collect, selected, "", 0, "", "")
	case []any:
		for _, it := range tv {
			m := mMap(it)
			if m == nil {
				continue
			}
			if mInt(m["tab_type"]) == 33 {
				selected = m
				collectPlazaCell(collect, m, "", 0, "", "")
				break
			}
		}
	}
	// tab/v 未下发 tab_type=33 时，上游兜底会返回 cell_view（结构与 cell_data 同构）。
	if selected == nil {
		switch cv := data["cell_view"].(type) {
		case map[string]any:
			collectPlazaCell(collect, cv, "", 0, "", "")
		case []any:
			for _, it := range cv {
				if m := mMap(it); m != nil {
					collectPlazaCell(collect, m, "", 0, "", "")
				}
			}
		}
	}
	out.Cells = collect.cells
	if out.Cells == nil {
		out.Cells = []PlazaCell{}
	}
	out.SessionID = mStr(data["session_id"])
	if v := mAny(data, "next_offset"); v != nil {
		out.NextOffset = mInt(v)
	}
	if v := mAny(data, "has_more"); v != nil {
		out.HasMore = mBool(v)
	}
	if selected != nil {
		if out.SessionID == "" {
			out.SessionID = mStr(selected["session_id"])
		}
		if mAny(data, "next_offset") == nil {
			out.NextOffset = mInt(selected["next_offset"])
		}
		if mAny(data, "has_more") == nil {
			out.HasMore = mBool(selected["has_more"])
		}
	}
	return finalizeFeed(out)
}

// PlazaFeed 读取社区广场首屏（只读）。
func (s *Service) PlazaFeed(refresh bool) (any, error) {
	data, err := s.api.PlazaFeed(account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("加载社区广场失败: %w", err)
	}
	return normalizePlazaFeed(data), nil
}

func normalizePlazaMore(data map[string]any, inSession string, inNextOffset int64) *PlazaFeedResult {
	out := &PlazaFeedResult{SessionID: inSession, NextOffset: inNextOffset, HasMore: false, Cells: []PlazaCell{}}
	if data == nil {
		return out
	}
	collect := &plazaCollector{}
	switch cv := data["cell_view"].(type) {
	case map[string]any:
		collectPlazaCell(collect, cv, "", 0, "", "")
	case []any:
		for _, it := range cv {
			if m := mMap(it); m != nil {
				collectPlazaCell(collect, m, "", 0, "", "")
			}
		}
	}
	if collect.cells != nil {
		out.Cells = collect.cells
	}
	if v := mStr(data["session_id"]); v != "" {
		out.SessionID = v
	}
	newOffset := inNextOffset
	if v := mAny(data, "next_offset"); v != nil {
		newOffset = mInt(v)
	}
	out.NextOffset = newOffset
	upstreamMore := mBool(data["has_more"])
	// 没有条目（含上游失败的空结果）时保留入参游标，避免前端推进到空页面。
	if countPlazaItems(out.Cells) == 0 {
		out.Cells = []PlazaCell{}
		out.HasMore = false
		out.SessionID = inSession
		out.NextOffset = inNextOffset
		return out
	}
	// 防无限加载：游标没有前进时，绝不返回 hasMore=true。
	if upstreamMore && newOffset > inNextOffset {
		out.HasMore = true
	}
	return out
}

// PlazaMore 调用 cell/change 读取广场下一页（只读）。
func (s *Service) PlazaMore(sessionID string, nextOffset int64, cellID, cellSubID string, limit int) (any, error) {
	empty := &PlazaFeedResult{SessionID: sessionID, NextOffset: nextOffset, HasMore: false, Cells: []PlazaCell{}}
	cellID = strings.TrimSpace(cellID)
	if cellID == "" {
		return empty, nil
	}
	if limit <= 0 {
		limit = 10
	}
	data, err := s.api.PlazaCellChange(account.GetCookieHeader(), sessionID, cellID, cellSubID, int(nextOffset), limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "广场翻页失败，返回空结果: %v\n", err)
		return empty, nil
	}
	out := normalizePlazaMore(data, sessionID, nextOffset)
	if len(out.Cells) == 0 || countPlazaItems(out.Cells) == 0 {
		out.Cells = []PlazaCell{}
		out.HasMore = false
	}
	return out, nil
}

// ---- 帖子详情 / 评论 ----

func normalizePostDetail(data map[string]any, postID string) (*PostDetailPost, bool) {
	if data == nil {
		return nil, false
	}
	entries := mSlice(data["mix_data"])
	var chosen map[string]any
	var parent map[string]any
	for _, it := range entries {
		entry := mMap(it)
		if entry == nil {
			continue
		}
		post := mMap(entry["post"])
		if post == nil {
			if mAny(entry, "post_id", "common") != nil {
				post = entry
			}
		}
		if post == nil {
			continue
		}
		pid := mFirst(mStr(post["post_id"]), mStr(mMap(post["common"])["post_id"]))
		if chosen == nil || (postID != "" && pid == postID) {
			chosen = post
			parent = mMap(entry["parent"])
			if postID != "" && pid == postID {
				break
			}
		}
	}
	if chosen == nil {
		if p := mMap(data["post_data"]); p != nil {
			chosen = p
		} else if arr := mSlice(data["post_data"]); len(arr) > 0 {
			chosen = mMap(arr[0])
		}
	}
	if chosen == nil {
		return nil, false
	}
	common := mMap(chosen["common"])
	if common == nil {
		common = chosen
	}
	expand := mMap(chosen["expand"])
	stat := mMap(chosen["stat"])
	_, parsedText, parsedCover, images := mContent(common["content"])
	if parsedText == "" {
		_, parsedText, parsedCover, images = mContent(chosen["content"])
	}
	if parsedText == "" {
		parsedText = mFirst(mStr(chosen["pure_content"]), mStr(common["pure_text"]))
	}
	images = append(images, mStringList(common["images"])...)
	authorName, authorAvatar := mUserInfo(common, "user_info", "author", "author_info")
	if authorName == "" {
		authorName, authorAvatar = mUserInfo(chosen, "user_info", "author", "author_info")
	}
	cover := mHTTPURL(
		mCoverURL(common["cover_url"]), mCoverURL(chosen["cover_url"]), parsedCover,
		mCoverURL(expand["cover_url"]), mCoverURL(expand["cover"]),
	)
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	books := mExtractBooks(expand["book_list"], expand["book_card"], chosen["book_card"])
	schema := mFirst(mStr(expand["schema"]), mStr(chosen["schema"]), mStr(common["schema"]))
	replyCount := mInt(mFirstAny(stat["reply_count"], stat["reply_cnt"], common["reply_count"], chosen["reply_count"]))
	diggCount := mInt(mFirstAny(stat["digg_count"], stat["digg_cnt"], common["digg_count"], chosen["digg_count"]))
	collectCount := mInt(mFirstAny(stat["collect_count"], stat["favorite_count"], common["collect_count"], chosen["favorite_cnt"], chosen["collect_count"]))
	id := mFirst(mStr(chosen["post_id"]), mStr(common["post_id"]), mStr(common["group_id"]), postID)

	post := &PostDetailPost{
		FeedItem: FeedItem{
			Type:         "post",
			ID:           id,
			Title:        mFirst(mStr(common["title"]), mStr(chosen["title"])),
			Text:         parsedText,
			AuthorName:   authorName,
			AuthorAvatar: authorAvatar,
			Cover:        cover,
			ReplyCount:   replyCount,
			DiggCount:    diggCount,
			CreateTime:   mSeconds(mFirstAny(common["create_timestamp"], common["create_time"], chosen["create_time"])),
			Images:       images,
			Books:        books,
			Schema:       schema,
			ForumID:      mStr(chosen["forum_id"]),
		},
		CollectCount: collectCount,
	}
	if post.Images == nil {
		post.Images = []string{}
	}
	if post.Books == nil {
		post.Books = []BookItem{}
	}
	if parent != nil {
		forum := mMap(parent["forum"])
		if forum == nil && (mAny(parent, "forum_id", "forumId") != nil) {
			forum = parent
		}
		if forum != nil {
			fc := mMap(forum["common"])
			if fc == nil {
				fc = forum
			}
			fe := mMap(forum["expand"])
			fid := mFirst(mStr(forum["forum_id"]), mStr(fc["forum_id"]), mStr(forum["id"]))
			post.ForumID = mFirst(fid, post.ForumID)
			post.ForumTitle = mFirst(mStr(fc["title"]), mStr(fc["name"]), mStr(forum["title"]), mStr(forum["name"]))
			post.ForumCover = mFirst(mStr(fc["cover"]), mStr(fc["cover_url"]), mStr(forum["cover"]), mStr(forum["cover_url"]))
			if fe != nil {
				post.ForumSchema = mStr(fe["schema"])
			}
			if post.ForumSchema == "" {
				post.ForumSchema = mStr(forum["schema"])
			}
			fstat := mMap(forum["stat"])
			if fstat == nil {
				fstat = mMap(fc["stat"])
			}
			if fstat == nil {
				fstat = forum
			}
			post.ForumLikeCount = mInt(mFirstAny(
				fstat["like_count"], fstat["like_cnt"], fstat["digg_count"], fstat["digg_cnt"],
				fstat["agree_count"], fstat["praise_count"],
			))
			post.ForumReplyCount = mInt(mFirstAny(
				fstat["reply_count"], fstat["reply_cnt"], fstat["comment_count"], fstat["comment_cnt"],
			))
			post.ForumCollectCount = mInt(mFirstAny(
				fstat["collect_count"], fstat["collect_cnt"], fstat["favorite_count"], fstat["favorite_cnt"],
			))
			post.ForumViewCount = mInt(mFirstAny(
				fstat["view_count"], fstat["view_cnt"], fstat["show_pv"], fstat["ShowPV"],
				fstat["read_uv"], fstat["visit_count"], fc["show_pv"], fc["read_uv"],
			))
			post.ForumDiscussionCount = mInt(mFirstAny(
				fstat["DiscussionCount"], fstat["discussion_count"], fstat["discussion_cnt"],
				fstat["topic_count"], fstat["post_count"], fstat["total_count"],
			))
			post.ForumUpdatedAt = mSeconds(mFirstAny(
				fstat["last_update_time"], fstat["update_time"], fstat["create_timestamp"],
				fc["create_timestamp"], fstat["create_time"], forum["last_update_time"], fc["last_update_time"],
			))
		}
	}
	return post, true
}

// PostDetail 读取帖子详情，并尝试加载首屏评论（评论失败不拖垮详情）。
func (s *Service) PostDetail(postID string) (any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, fmt.Errorf("postId 不能为空")
	}
	data, err := s.api.PlazaPostDetail(account.GetCookieHeader(), postID)
	if err != nil {
		return nil, fmt.Errorf("加载帖子详情失败: %w", err)
	}
	post, ok := normalizePostDetail(data, postID)
	if !ok {
		return nil, fmt.Errorf("帖子不存在或已被删除")
	}
	commentRes, cerr := s.PostComments(postID, "", 20)
	var page CommentPage
	if cerr != nil {
		page = CommentPage{Items: []PostComment{}, Cursor: "", HasMore: false, Total: 0, Error: cerr.Error()}
	} else if cp, ok := commentRes.(*CommentPage); ok && cp != nil {
		page = *cp
	} else if cp, ok := commentRes.(CommentPage); ok {
		page = cp
	} else {
		page = CommentPage{Items: []PostComment{}}
	}
	if page.Items == nil {
		page.Items = []PostComment{}
	}
	return &PostDetailResult{Post: *post, Comments: page}, nil
}

func parseCommentItem(entry map[string]any) PostComment {
	if entry == nil {
		return PostComment{Images: []string{}}
	}
	c := mMap(entry["comment"])
	if c == nil {
		c = entry
	}
	common := mMap(c["common"])
	if common == nil {
		common = c
	}
	content := mMap(common["content"])
	if content == nil {
		content = mMap(c["content"])
	}
	text := ""
	images := []string{}
	if content != nil {
		text = mFirst(mStr(content["pure_text"]), mStr(content["pure_content"]), mStr(content["text"]))
		for _, k := range []string{"image_data_list", "images", "image_list", "pic_list"} {
			if arr := content[k]; arr != nil {
				images = append(images, mStringList(arr)...)
			}
		}
	} else {
		text = mStr(mFirstAny(common["content"], c["content"]))
	}
	if text == "" {
		text = mFirst(mStr(common["text"]), mStr(c["text"]))
	}
	if text == "" {
		text = mFirst(communityTextExtsText(c["text_exts"]), communityTextExtsText(common["text_exts"]))
	}
	authorName, authorAvatar := mUserInfo(common, "user_info", "author")
	if authorName == "" {
		authorName, authorAvatar = mUserInfo(c, "user_info", "author")
	}
	stat := mMap(c["stat"])
	likeCount := mInt(mFirstAny(stat["digg_count"], stat["like_count"], c["digg_count"], c["like_count"]))
	replyCount := mInt(mFirstAny(stat["reply_count"], stat["reply_cnt"], c["reply_count"], c["reply_cnt"]))
	if images == nil {
		images = []string{}
	}
	return PostComment{
		ID:           mFirst(mStr(c["comment_id"]), mStr(common["comment_id"]), mStr(c["reply_id"]), mStr(c["id"])),
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Time:         mSeconds(mFirstAny(common["create_timestamp"], common["create_time"], c["create_time"], c["timestamp"])),
		LikeCount:    likeCount,
		ReplyCount:   replyCount,
		Images:       images,
	}
}

func normalizeCommentPage(data map[string]any, inCursor string) *CommentPage {
	out := &CommentPage{Items: []PostComment{}, Cursor: "", HasMore: false, Total: 0}
	if data == nil {
		return out
	}
	info := mMap(data["common_list_info"])
	if info == nil {
		info = data
	}
	// cursor 原样透传（通常是 JSON 字符串）
	var cursor string
	switch cv := info["cursor"].(type) {
	case string:
		cursor = cv
	case map[string]any, []any:
		if b, err := json.Marshal(cv); err == nil {
			cursor = string(b)
		}
	default:
		cursor = mStr(cv)
	}
	hasMore := mBool(info["has_more"])
	total := mInt(info["total"])
	arr := mSlice(data["data_list"])
	if arr == nil {
		arr = mSlice(data["comments"])
	}
	if arr == nil {
		arr = mSlice(data["items"])
	}
	for _, it := range arr {
		if m := mMap(it); m != nil {
			out.Items = append(out.Items, parseCommentItem(m))
		}
	}
	if len(out.Items) == 0 {
		return out
	}
	if hasMore {
		if cursor == "" || cursor == inCursor {
			hasMore = false
			cursor = ""
		}
	} else {
		cursor = ""
	}
	out.Cursor = cursor
	out.HasMore = hasMore
	out.Total = total
	return out
}

// PostComments 读取帖子评论列表（只读）。
func (s *Service) PostComments(postID, cursor string, count int) (any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, fmt.Errorf("postId 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	cursor = strings.TrimSpace(cursor)
	data, err := s.api.PlazaPostComments(account.GetCookieHeader(), postID, cursor, count)
	if err != nil {
		return nil, fmt.Errorf("加载评论失败: %w", err)
	}
	return normalizeCommentPage(data, cursor), nil
}
