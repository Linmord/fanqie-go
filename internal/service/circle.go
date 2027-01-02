package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
)

// CircleCategory 是圈子发现页的左侧分类。
type CircleCategory struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// CircleInfo 是圈子/话题圈的基础信息与统计。
type CircleInfo struct {
	ID              string `json:"id"`
	ForumID         string `json:"forumId,omitempty"`
	Name            string `json:"name"`
	Avatar          string `json:"avatar"`
	Description     string `json:"description"`
	MemberCount     int64  `json:"memberCount"`
	PostCount       int64  `json:"postCount"`
	DiscussionCount int64  `json:"discussionCount"`
	ViewCount       int64  `json:"viewCount"`
	UpdatedAt       int64  `json:"updatedAt"`
	Schema          string `json:"schema"`
}

// CircleListResult 是 circleList 的返回结构。
type CircleListResult struct {
	Categories       []CircleCategory `json:"categories"`
	SelectedCategory string           `json:"selectedCategory"`
	Circles          []CircleInfo     `json:"circles"`
	Cursor           string           `json:"cursor"`
	HasMore          bool             `json:"hasMore"`
}

// CircleFeedResult 是 circleFeed 的返回结构。
type CircleFeedResult struct {
	Forum   CircleInfo `json:"forum"`
	Items   []FeedItem `json:"items"`
	Sort    string     `json:"sort"`
	Cursor  string     `json:"cursor"`
	HasMore bool       `json:"hasMore"`
}

type circleListCursor struct {
	Offset    int64  `json:"offset"`
	SessionID string `json:"sessionId,omitempty"`
}

type circleFeedCursor struct {
	Offset    appapi.CircleOffset `json:"offset"`
	SessionID string              `json:"sessionId,omitempty"`
}

type circleSquareCell struct {
	ID      int64
	Name    string
	Data    []any
	HasMore bool
}

func encodeCircleCursor(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCircleCursor(cursor string, out any) bool {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return true
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

func normalizeCircleForum(f map[string]any) CircleInfo {
	if f == nil {
		return CircleInfo{}
	}
	fc := mMap(f["common"])
	if fc == nil {
		fc = f
	}
	stat := mMap(f["stat"])
	if stat == nil {
		stat = f
	}
	id := mFirst(mStr(f["forum_id"]), mStr(fc["forum_id"]), mStr(f["id"]), mStr(fc["id"]))
	name := mFirst(mStr(f["forum_name"]), mStr(fc["forum_name"]), mStr(f["title"]), mStr(fc["title"]), mStr(f["name"]), mStr(fc["name"]))
	avatar := mHTTPURL(
		mCoverURL(f["cover"]), mCoverURL(fc["cover"]),
		mCoverURL(f["avatar"]), mCoverURL(fc["avatar"]),
		mStr(f["cover_url"]), mStr(fc["cover_url"]),
	)
	description := mFirst(mStr(f["description"]), mStr(fc["description"]), mStr(f["desc"]), mStr(fc["desc"]), mStr(f["content"]), mStr(fc["content"]))
	memberCount := mInt(mFirstAny(stat["join_count"], stat["member_count"], stat["memberCount"], stat["joinCount"]))
	postCount := mInt(mFirstAny(stat["post_count"], stat["postCount"]))
	totalCount := mInt(mFirstAny(stat["total_count"], stat["totalCount"]))
	if postCount == 0 && totalCount > 0 {
		postCount = totalCount
	}
	discussionCount := mInt(mFirstAny(
		stat["DiscussionCount"], stat["discussion_count"], stat["discussionCount"],
		stat["topic_count"], stat["topicCount"],
	))
	if discussionCount == 0 && totalCount > 0 {
		discussionCount = totalCount
	}
	viewCount := mInt(mFirstAny(
		stat["ShowPV"], stat["show_pv"], stat["showPV"],
		stat["read_uv"], stat["readUV"],
		stat["view_count"], stat["viewCount"], stat["visit_count"],
	))
	updatedAt := mSeconds(mFirstAny(
		stat["last_update_time"], stat["lastUpdateTime"], stat["update_time"],
		f["last_update_time"], f["update_time"],
	))
	schema := mFirst(mStr(f["schema"]), mStr(fc["schema"]))
	return CircleInfo{
		ID:              id,
		ForumID:         id,
		Name:            name,
		Avatar:          avatar,
		Description:     description,
		MemberCount:     memberCount,
		PostCount:       postCount,
		DiscussionCount: discussionCount,
		ViewCount:       viewCount,
		UpdatedAt:       updatedAt,
		Schema:          schema,
	}
}

func parseCircleSquareCells(data map[string]any) ([]CircleCategory, []circleSquareCell) {
	if data == nil {
		return []CircleCategory{}, []circleSquareCell{}
	}
	cellData := mMap(data["cell_data"])
	if cellData == nil {
		return []CircleCategory{}, []circleSquareCell{}
	}
	rawCells := mSlice(cellData["1"])
	if len(rawCells) == 0 {
		keys := make([]string, 0, len(cellData))
		for k := range cellData {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if arr := mSlice(cellData[k]); len(arr) > 0 {
				rawCells = arr
				break
			}
		}
	}
	categories := make([]CircleCategory, 0, len(rawCells))
	cells := make([]circleSquareCell, 0, len(rawCells))
	for idx, raw := range rawCells {
		cm := mMap(raw)
		if cm == nil {
			continue
		}
		cn := mMap(cm["cell_name"])
		if cn == nil {
			cn = cm
		}
		cellID := mInt(mFirstAny(cn["cell_id"], cn["cellId"]))
		name := mFirst(mStr(cn["name"]), mStr(cn["title"]))
		id := "cat_" + strconv.FormatInt(cellID, 10)
		title := name
		if len(categories) == 0 {
			id = "recommend"
			if title == "" {
				title = "推荐"
			}
		} else if name == "" {
			title = "分类" + strconv.Itoa(idx+1)
		}
		if cellID == 0 && len(categories) > 0 {
			id = "cat_" + strconv.Itoa(idx+1)
		}
		categories = append(categories, CircleCategory{ID: id, Title: title})
		cells = append(cells, circleSquareCell{
			ID:      cellID,
			Name:    name,
			Data:    mSlice(cm["data"]),
			HasMore: mBool(cm["has_more"]),
		})
	}
	return categories, cells
}

func normalizeCircleEntries(entries []any) []CircleInfo {
	out := make([]CircleInfo, 0, len(entries))
	seen := map[string]bool{}
	for _, raw := range entries {
		entry := mMap(raw)
		if entry == nil {
			continue
		}
		forum := mMap(entry["forum"])
		if forum == nil && entry["forum_id"] != nil && entry["forum_name"] != nil {
			forum = entry
		}
		if forum == nil {
			continue
		}
		info := normalizeCircleForum(forum)
		if info.ID == "" && info.Name == "" {
			continue
		}
		key := info.ID
		if key == "" {
			key = info.Name
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, info)
	}
	return out
}

func normalizeCircleListPage(entries []any, offset int64, limit int64) ([]CircleInfo, int64) {
	circles := normalizeCircleEntries(entries)
	if limit > 0 && int64(len(circles)) > limit {
		circles = circles[:limit]
	}
	return circles, offset + int64(len(circles))
}

// CircleList 返回圈子发现页的分类与圈子列表。
func (s *Service) CircleList(category, cursor string, limit int, refresh bool) (*CircleListResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	cookie := account.GetCookieHeader()
	square, err := s.api.CircleForumSquare(cookie)
	if err != nil {
		return nil, fmt.Errorf("加载圈子列表失败: %w", err)
	}
	categories, cells := parseCircleSquareCells(square)
	// 追加「我订阅的」分类（category=mine），支持复用 circleList 查看已同步圈子。
	categories = append(categories, CircleCategory{ID: "mine", Title: "我订阅的"})
	result := &CircleListResult{
		Categories:       categories,
		SelectedCategory: strings.TrimSpace(category),
		Circles:          []CircleInfo{},
	}
	selected := result.SelectedCategory
	if selected == "" && len(categories) > 0 {
		selected = categories[0].ID
		result.SelectedCategory = selected
	}
	if selected == "mine" || selected == "subscribed" || selected == "my" {
		circles, next, hasMore, _ := circleSubscribedPage(square, cursor, int64(limit))
		result.SelectedCategory = "mine"
		result.Circles = circles
		result.HasMore = hasMore
		result.Cursor = next
		return result, nil
	}
	if len(categories) == 0 {
		return result, nil
	}
	idx := -1
	for i, c := range categories {
		if c.ID == selected {
			idx = i
			break
		}
	}
	if idx < 0 {
		return result, nil
	}
	cell := cells[idx]
	var cur circleListCursor
	if cursor != "" && !decodeCircleCursor(cursor, &cur) {
		cur = circleListCursor{}
	}
	if idx == 0 && cursor == "" && len(cell.Data) > 0 {
		circles, nextOffset := normalizeCircleListPage(cell.Data, cur.Offset, int64(limit))
		result.Circles = circles
		result.Cursor = encodeCircleCursor(circleListCursor{Offset: nextOffset})
		result.HasMore = cell.HasMore && len(circles) > 0 && nextOffset > cur.Offset
		if !result.HasMore {
			result.Cursor = ""
		}
		return result, nil
	}
	offset := cur.Offset
	page, err := s.api.CircleForumSquareCell(cookie, 1, cell.ID, cell.Name, cur.SessionID, offset, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("加载圈子分类失败: %w", err)
	}
	cellData := mMap(page["cell_data"])
	entries := mSlice(cellData["data"])
	circles, nextOffset := normalizeCircleListPage(entries, offset, int64(limit))
	nextSession := mFirst(mStr(page["session_id"]), cur.SessionID)
	hasMore := mBool(page["has_more"])
	if !hasMore && cellData != nil {
		hasMore = mBool(cellData["has_more"])
	}
	if serverOffset := mInt(page["offset"]); serverOffset > offset {
		nextOffset = serverOffset
	}
	if len(circles) == 0 {
		hasMore = false
		nextOffset = offset
	}
	if nextOffset <= offset && len(circles) > 0 {
		nextOffset = offset + int64(len(circles))
	}
	if nextOffset <= offset {
		hasMore = false
	}
	result.Circles = circles
	result.HasMore = hasMore
	if hasMore {
		result.Cursor = encodeCircleCursor(circleListCursor{Offset: nextOffset, SessionID: nextSession})
	}
	return result, nil
}

func normalizeCircleSort(sort string) string {
	switch strings.ToLower(strings.TrimSpace(sort)) {
	case "hot":
		return "hot"
	case "new":
		return "new"
	default:
		return "recommend"
	}
}

func circleSortTabType(sort string) int {
	switch sort {
	case "hot":
		return 1 // TabType.Hot
	case "new":
		return 2 // TabType.New
	default:
		return 8 // TabType.Recommend
	}
}

func circleFeedHasMore(reqOffset, nextOffset appapi.CircleOffset, rawHasMore bool, itemCount int) bool {
	return rawHasMore && itemCount > 0 && nextOffset != reqOffset
}

func circleOffsetFromMap(m map[string]any) appapi.CircleOffset {
	if m == nil {
		return appapi.CircleOffset{}
	}
	return appapi.CircleOffset{
		SelfOffset:        mInt(m["self_offset"]),
		BookNextOffset:    mInt(m["book_next_offset"]),
		PostNextOffset:    mInt(m["post_next_offset"]),
		TopicNextOffset:   mInt(m["topic_next_offset"]),
		CommentNextOffset: mInt(m["comment_next_offset"]),
	}
}

func normalizeCirclePostData(p map[string]any, forumID string) (FeedItem, bool) {
	if p == nil {
		return FeedItem{}, false
	}
	merged := map[string]any{}
	for k, v := range p {
		merged[k] = v
	}
	inner := mMap(p["post"])
	if inner == nil {
		inner = p
	}
	if post := mMap(inner["post"]); post != nil {
		for k, v := range post {
			if _, ok := merged[k]; !ok {
				merged[k] = v
			}
		}
	}
	for _, subKey := range []string{"common", "expand", "stat", "user_action"} {
		sub := mMap(inner[subKey])
		if sub == nil {
			sub = mMap(p[subKey])
		}
		if sub == nil {
			continue
		}
		for k, v := range sub {
			if _, ok := merged[k]; !ok {
				merged[k] = v
			}
		}
	}
	item := normalizePostMap(merged)
	if item.ID == "" {
		item.ID = mFirst(mStr(merged["post_id"]), mStr(merged["group_id"]), mStr(inner["post_id"]))
	}
	if item.ForumID == "" {
		if fm := mMap(merged["forum"]); fm != nil {
			item.ForumID = mFirst(mStr(fm["forum_id"]), mStr(mMap(fm["common"])["forum_id"]), mStr(fm["id"]))
		}
	}
	if item.ForumID == "" {
		item.ForumID = forumID
	}
	if item.ID == "" && item.Title == "" && item.Text == "" && len(item.Books) == 0 {
		return FeedItem{}, false
	}
	if item.Images == nil {
		item.Images = []string{}
	}
	if item.Books == nil {
		item.Books = []BookItem{}
	}
	return item, true
}

func normalizeCircleTopic(tp map[string]any, forumID string) (FeedItem, bool) {
	if tp == nil {
		return FeedItem{}, false
	}
	title := mFirst(mStr(tp["topic_title"]), mStr(tp["title"]), mStr(tp["name"]))
	text := mFirst(mStr(tp["pure_content"]), mStr(tp["topic_content"]), mStr(tp["content"]), mStr(tp["text"]))
	if text == "" {
		_, parsed, _, _ := mContent(tp["content"])
		text = parsed
	}
	authorName, authorAvatar := mUserInfo(tp, "user_info", "author", "author_info")
	author := mAuthorInfo(tp, "user_info", "author", "author_info")
	if author != nil {
		if authorName == "" {
			authorName = author.Nickname
		}
		if authorAvatar == "" {
			authorAvatar = author.Avatar
		}
	}
	cover := mHTTPURL(
		mCoverURL(tp["topic_cover"]), mCoverURL(tp["expand_topic_cover"]),
		mCoverURL(tp["cover"]), mCoverURL(tp["cover_url"]),
	)
	images := mStringList(tp["images"])
	if images == nil {
		images = []string{}
	}
	_, _, parsedCover, contentImages := mContent(tp["content"])
	for _, img := range contentImages {
		images = appendUnique(images, img)
	}
	if cover == "" {
		cover = mFirst(mCoverURL(parsedCover), mCoverURL(tp["topic_cover"]))
		if cover == "" && len(images) > 0 {
			cover = images[0]
		}
	}
	books := mExtractBooks(tp["booklist"], tp["book_list"], tp["books"], tp["book_card"])
	id := mFirst(mStr(tp["topic_id"]), mStr(tp["id"]))
	if id == "" && title == "" && text == "" {
		return FeedItem{}, false
	}
	replyCount := mInt(mFirstAny(
		tp["comment_count"], tp["reply_count"], tp["reply_cnt"], tp["discussion_count"],
	))
	diggCount := mInt(mFirstAny(tp["digg_count"], tp["like_count"], tp["digg_cnt"]))
	liked := mBool(mFirstAny(tp["has_digg"], tp["user_digg"], tp["is_liked"], tp["liked"]))
	authorID := ""
	if author != nil {
		authorID = author.UserID
	}
	return FeedItem{
		Type:         "post",
		Kind:         "topic",
		ID:           id,
		TopicID:      id,
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		AuthorID:     authorID,
		UserID:       authorID,
		Author:       author,
		User:         author,
		Cover:        cover,
		ReplyCount:   replyCount,
		DiggCount:    diggCount,
		LikedCount:   diggCount,
		CommentCount: replyCount,
		IsLiked:      liked,
		Liked:        liked,
		CreateTime:   mSeconds(mFirstAny(tp["create_time"], tp["create_timestamp"], tp["timestamp"])),
		Images:       images,
		Books:        books,
		Schema:       mFirst(mStr(tp["topic_schema"]), mStr(tp["schema"])),
		ForumID:      mFirst(mStr(tp["forum_id"]), forumID),
		GroupID:      id,
	}, true
}

func normalizeCircleMixedItems(info map[string]any, forumID string) []FeedItem {
	out := []FeedItem{}
	if info == nil {
		return out
	}
	seen := map[string]bool{}
	for _, raw := range mSlice(info["data"]) {
		entry := mMap(raw)
		if entry == nil {
			continue
		}
		var item FeedItem
		var ok bool
		if pd := mMap(entry["post_data"]); pd != nil {
			item, ok = normalizeCirclePostData(pd, forumID)
		}
		if !ok {
			if tp := mMap(entry["topic"]); tp != nil {
				item, ok = normalizeCircleTopic(tp, forumID)
			}
		}
		if !ok {
			continue
		}
		if item.ID != "" {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
		}
		if item.ForumID == "" {
			item.ForumID = forumID
		}
		if item.Images == nil {
			item.Images = []string{}
		}
		if item.Books == nil {
			item.Books = []BookItem{}
		}
		out = append(out, item)
	}
	return out
}

// CircleFeed 返回某个圈子下的只读 feed（推荐/最热/最新 + 翻页）。
func (s *Service) CircleFeed(forumID, sort, cursor string, limit int, refresh bool) (*CircleFeedResult, error) {
	forumID = strings.TrimSpace(forumID)
	sort = normalizeCircleSort(sort)
	result := &CircleFeedResult{
		Forum: CircleInfo{ID: forumID, ForumID: forumID},
		Items: []FeedItem{},
		Sort:  sort,
	}
	if forumID == "" {
		return result, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	var cur circleFeedCursor
	if cursor != "" && !decodeCircleCursor(cursor, &cur) {
		cur = circleFeedCursor{}
	}
	if cur.Offset.SelfOffset < 0 || cur.Offset.PostNextOffset < 0 || cur.Offset.TopicNextOffset < 0 ||
		cur.Offset.BookNextOffset < 0 || cur.Offset.CommentNextOffset < 0 {
		cur = circleFeedCursor{}
	}
	cookie := account.GetCookieHeader()
	detail, derr := s.api.CircleForumDetail(cookie, forumID)
	if derr == nil {
		if forum := mMap(detail["forum"]); forum != nil {
			result.Forum = normalizeCircleForum(forum)
			if result.Forum.ID == "" {
				result.Forum.ID = forumID
			}
		}
	}
	mixed, merr := s.api.CircleForumMixed(cookie, forumID, circleSortTabType(sort), cur.Offset, cur.SessionID, limit)
	if merr != nil {
		// 上游偶发限流/瞬时错误时重试一次，避免圈子页首屏误显示为空。
		time.Sleep(150 * time.Millisecond)
		mixed, merr = s.api.CircleForumMixed(cookie, forumID, circleSortTabType(sort), cur.Offset, cur.SessionID, limit)
	}
	if merr != nil {
		if derr != nil {
			return nil, fmt.Errorf("加载圈子内容失败: %s", safeErrText(merr))
		}
		return nil, fmt.Errorf("加载圈子内容失败: %s", safeErrText(merr))
	}
	if result.Forum.ID == "" {
		result.Forum.ID = forumID
	}
	if f := mMap(mixed["forum"]); f != nil {
		mf := normalizeCircleForum(f)
		if mf.ID == "" {
			mf.ID = forumID
		}
		result.Forum = mf
	}
	items := normalizeCircleMixedItems(mixed, forumID)
	nextOffset := circleOffsetFromMap(mMap(mixed["next_offset"]))
	nextSession := mStr(mixed["session_id"])
	hasMore := circleFeedHasMore(cur.Offset, nextOffset, mBool(mixed["has_more"]), len(items))
	result.Items = items
	result.HasMore = hasMore
	if hasMore {
		result.Cursor = encodeCircleCursor(circleFeedCursor{Offset: nextOffset, SessionID: nextSession})
	}
	return result, nil
}
