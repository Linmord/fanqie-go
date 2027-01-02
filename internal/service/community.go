package service

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
)

// ---- 社区广场（只读）数据结构 ----

const (
	communityTabCommon   = 40
	communityTabTopic    = 41
	communityTabTalk     = 42
	communityTabCreation = 43
)

// CommunityTab 是社区广场顶部 tab 定义。
type CommunityTab struct {
	Tab     string `json:"tab"`
	Title   string `json:"title"`
	TabType int    `json:"tabType"`
}

var communityTabs = []CommunityTab{
	{Tab: "common", Title: "综合", TabType: communityTabCommon},
	{Tab: "topic", Title: "书荒", TabType: communityTabTopic},
	{Tab: "talk", Title: "讨论", TabType: communityTabTalk},
	{Tab: "creation", Title: "创作", TabType: communityTabCreation},
}

// CommunityBookCard 是社区卡片/详情里的书卡。
type CommunityBookCard struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Author        string  `json:"author"`
	Cover         string  `json:"cover"`
	Score         float64 `json:"score"`
	Category      string  `json:"category"`
	Status        string  `json:"status"`
	ReadCountText string  `json:"readCountText"`
	Abstract      string  `json:"abstract"`
}

// CommunityCard 是社区 feed 的统一卡片。
type CommunityCard struct {
	Type         string              `json:"type"`
	ID           string              `json:"id"`
	PostType     int64               `json:"postType,omitempty"`
	Title        string              `json:"title"`
	Text         string              `json:"text"`
	AuthorName   string              `json:"authorName"`
	AuthorAvatar string              `json:"authorAvatar"`
	AuthorID     string              `json:"authorId,omitempty"`
	UserID       string              `json:"userId,omitempty"`
	Cover        string              `json:"cover"`
	Images       []string            `json:"images"`
	ReplyCount   int64               `json:"replyCount"`
	DiggCount    int64               `json:"diggCount"`
	CollectCount int64               `json:"collectCount"`
	PostCount    int64               `json:"post_count,omitempty"`
	DiscussCount int64               `json:"discuss_count,omitempty"`
	Time         int64               `json:"time"`
	Tags         []string            `json:"tags"`
	Books        []CommunityBookCard `json:"books"`
	ForumID      string              `json:"forumId,omitempty"`
	ForumTitle   string              `json:"forumTitle,omitempty"`
	Schema       string              `json:"schema,omitempty"`
	URL          string              `json:"url,omitempty"`
	// Kind 标注卡片真实详情类型：post/comment/topic/tag/forum/booklist。
	// comment 卡片的 ID 是评论 ID，必须走评论详情而不能当普通帖子打开。
	Kind      string `json:"kind,omitempty"`
	TopicType int64  `json:"topicType,omitempty"`
	TagName   string `json:"tagName,omitempty"`
	GroupID   string `json:"groupId,omitempty"`
	ServiceID int64  `json:"serviceId,omitempty"`
	BookID    string `json:"bookId,omitempty"`
}

// CommunityHotTopic 是 642 热议话题条目。
type CommunityHotTopic struct {
	TopicID      string              `json:"topicId"`
	Title        string              `json:"title"`
	HeatText     string              `json:"heatText"`
	CommentCount int64               `json:"commentCount"`
	Label        string              `json:"label"`
	URL          string              `json:"url"`
	Books        []CommunityBookCard `json:"books,omitempty"`
}

// CommunityFeedCursor 是社区 feed 翻页游标。
type CommunityFeedCursor struct {
	Offset      int64  `json:"offset"`
	SessionID   string `json:"sessionId"`
	CellID      string `json:"cellId"`
	CellSubID   string `json:"cellSubId"`
	VersionTag  string `json:"versionTag"`
	AlgoType    int64  `json:"algoType"`
	BookstoreID string `json:"bookstoreId"`
}

// CommunityFeedResult 是 communityFeed 的返回结构。
type CommunityFeedResult struct {
	Tab       string              `json:"tab"`
	TabType   int                 `json:"tabType"`
	Tabs      []CommunityTab      `json:"tabs"`
	HotTopics []CommunityHotTopic `json:"hotTopics"`
	Items     []CommunityCard     `json:"items"`
	Cursor    CommunityFeedCursor `json:"cursor"`
	HasMore   bool                `json:"hasMore"`
}

// CommunityForum 是帖子/话题详情里的圈子卡片。
type CommunityForum struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Avatar          string `json:"avatar"`
	Cover           string `json:"cover"`
	ViewCount       int64  `json:"viewCount"`
	JoinCount       int64  `json:"joinCount"`
	DiscussionCount int64  `json:"discussionCount"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// CommunityTopicInfo 是帖子详情里关联话题的简要信息。
type CommunityTopicInfo struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	CommentCount int64  `json:"commentCount"`
	ForumID      string `json:"forumId"`
}

// CommunityPostDetail 是帖子详情。
type CommunityPostDetail struct {
	ID           string              `json:"id"`
	Title        string              `json:"title"`
	Text         string              `json:"text"`
	PureContent  string              `json:"pureContent"`
	PostType     int64               `json:"postType"`
	AuthorName   string              `json:"authorName"`
	AuthorAvatar string              `json:"authorAvatar"`
	AuthorID     string              `json:"authorId,omitempty"`
	UserID       string              `json:"userId,omitempty"`
	Author       *AuthorInfo         `json:"author,omitempty"`
	User         *AuthorInfo         `json:"user,omitempty"`
	Time         int64               `json:"time"`
	ReplyCount   int64               `json:"replyCount"`
	DiggCount    int64               `json:"diggCount"`
	LikeCount    int64               `json:"likeCount"`
	LikedCount   int64               `json:"likedCount"`
	Liked        bool                `json:"liked"`
	IsLiked      bool                `json:"isLiked"`
	CollectCount int64               `json:"collectCount"`
	ForwardCount int64               `json:"forwardCount"`
	Images       []string            `json:"images"`
	Books        []CommunityBookCard `json:"books"`
	Forum        *CommunityForum     `json:"forum"`
	Topic        *CommunityTopicInfo `json:"topic"`
	Tags         []string            `json:"tags"`
	ForumBookID  string              `json:"forumBookId,omitempty"`
	GroupID      string              `json:"groupId,omitempty"`
	ServiceID    string              `json:"serviceId,omitempty"`
	SourceType   string              `json:"sourceType,omitempty"`
	Schema       string              `json:"schema,omitempty"`
}

// CommunityPostDetailResult 是 communityPostDetail 的返回结构。
type CommunityPostDetailResult struct {
	Post     CommunityPostDetail `json:"post"`
	Comments CommentPage         `json:"comments"`
}

// CommunityHighlightTag 是话题子筛选标签。
type CommunityHighlightTag struct {
	TagID      string `json:"tagId"`
	TagName    string `json:"tagName"`
	TotalCount int64  `json:"totalCount"`
}

// CommunityRichContent 是话题富文本的结构化结果：html 为 skeleton.data，images 为 materials 图片。
type CommunityRichContent struct {
	HTML   string   `json:"html"`
	Images []string `json:"images"`
}

// CommunityTopicDetailTopic 是话题详情主体。
type CommunityTopicDetailTopic struct {
	ID            string                  `json:"id"`
	Title         string                  `json:"title"`
	Content       string                  `json:"content"`
	RichContent   CommunityRichContent    `json:"richContent"`
	Cover         string                  `json:"cover"`
	CommentCount  int64                   `json:"commentCount"`
	DiggCount     int64                   `json:"diggCount"`
	PostCount     int64                   `json:"postCount"`
	Forum         *CommunityForum         `json:"forum"`
	Tags          []string                `json:"tags"`
	HighlightTags []CommunityHighlightTag `json:"highlightTags"`
	Kind          string                  `json:"kind,omitempty"`
	TopicType     int64                   `json:"topicType,omitempty"`
	TagName       string                  `json:"tagName,omitempty"`
}

// CommunityRankBooks 是书友热读榜。
type CommunityRankBooks struct {
	Show  bool                `json:"show"`
	Books []CommunityBookCard `json:"books"`
}

// CommunityTopicCursor 是话题 feed 的翻页游标。
type CommunityTopicCursor struct {
	Offset     int64  `json:"offset"`
	SessionID  string `json:"sessionId"`
	NextOffset int64  `json:"nextOffset"`
}

// CommunityTopicFeedResult 是话题下评论/帖子流。
type CommunityTopicFeedResult struct {
	Items       []CommunityCard      `json:"items"`
	Cursor      CommunityTopicCursor `json:"cursor"`
	HasMore     bool                 `json:"hasMore"`
	Total       int64                `json:"total"`
	ActiveTagID string               `json:"activeTagId"`
	// Related 仅在标签话题上游确实 0 帖时附带真实相关话题，明确与帖子列表区分。
	Related []CommunityCard `json:"related,omitempty"`
	Kind    string          `json:"kind,omitempty"`
	TagName string          `json:"tagName,omitempty"`
}

// CommunityTopicDetailResult 是 communityTopicDetail 的返回结构。
type CommunityTopicDetailResult struct {
	Topic     CommunityTopicDetailTopic `json:"topic"`
	RankBooks CommunityRankBooks        `json:"rankBooks"`
	Feed      CommunityTopicFeedResult  `json:"feed"`
}

// CommunityHotSearchItem 是热搜榜条目。
// 上游真实字段：tag_title(标题)、data(跳转 schema 或目标 id)、is_hot、tag_id、tag_type；
// heat_value/discuss_count/update_date 当前上游未返回，保持空/0，不伪造。
type CommunityHotSearchItem struct {
	Rank         int    `json:"rank"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	HeatValue    string `json:"heatValue"`
	DiscussCount int64  `json:"discussCount"`
	IsOfficial   bool   `json:"isOfficial"`
	IsHot        bool   `json:"isHot,omitempty"`
	Label        string `json:"label,omitempty"`
	Schema       string `json:"schema"`
	URL          string `json:"url,omitempty"`
	TopicID      string `json:"topicId,omitempty"`
	Cover        string `json:"cover,omitempty"`
	TagID        string `json:"tagId,omitempty"`
	TagType      int    `json:"tagType,omitempty"`
	Data         string `json:"data,omitempty"`
	Query        string `json:"query,omitempty"`
	TabType      int    `json:"tabType,omitempty"`
	SearchSource string `json:"searchSource,omitempty"`
	Source       int    `json:"source,omitempty"`
}

// CommunityHotSearchResult 是 communityHotSearch 的返回结构。
type CommunityHotSearchResult struct {
	Available  bool                     `json:"available"`
	Kind       string                   `json:"kind,omitempty"`
	Items      []CommunityHotSearchItem `json:"items"`
	UpdateDate string                   `json:"updateDate"`
	Message    string                   `json:"message"`
}

// CommunitySearchCueResult 是 communitySearchCue 的返回结构。
type CommunitySearchCueResult struct {
	Cues             []string `json:"cues"`
	RotateIntervalMs int64    `json:"rotateIntervalMs"`
}

// CommunitySearchResult 是 communitySearch 的返回结构。
// 上游暂无 total，字段省略；失败时返回 items=[] 与明确的 message 降级。
type CommunitySearchResult struct {
	Query        string          `json:"query"`
	Items        []CommunityCard `json:"items"`
	HasMore      bool            `json:"hasMore"`
	NextOffset   int64           `json:"nextOffset"`
	Total        int64           `json:"total,omitempty"`
	Message      string          `json:"message,omitempty"`
	Source       string          `json:"source,omitempty"`
	SearchSource string          `json:"searchSource,omitempty"`
	TabType      int             `json:"tabType,omitempty"`
}

// ---- 脱敏与通用小工具 ----

var (
	communityURLPattern = regexp.MustCompile(`https?://\S+`)
	communityKVPattern  = regexp.MustCompile(`(?i)(cookie|token|session[_-]?id|passport|authorization|device[_-]?id|iid)=([^&\s;]+)`)
)

// safeErrText 去掉错误里的 URL 与凭据字段，避免回传到前端。
func safeErrText(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	s = communityURLPattern.ReplaceAllString(s, "[链接]")
	s = communityKVPattern.ReplaceAllString(s, "$1=[已脱敏]")
	if len(s) > 180 {
		s = s[:180] + "…"
	}
	return s
}

func communityFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	default:
		s := strings.TrimSpace(mStr(v))
		if s == "" {
			return 0
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return 0
}

func communityTabDef(tab string) (string, int) {
	key := strings.ToLower(strings.TrimSpace(tab))
	switch key {
	case "topic", "41", "书荒":
		return "topic", communityTabTopic
	case "talk", "42", "讨论":
		return "talk", communityTabTalk
	case "creation", "43", "创作", "二创":
		return "creation", communityTabCreation
	case "common", "40", "综合":
		return "common", communityTabCommon
	default:
		return "common", communityTabCommon
	}
}

// ---- 书卡 / 标签 / 作者解析 ----

func parseCommunityBooks(vals ...any) []CommunityBookCard {
	out := []CommunityBookCard{}
	seen := map[string]bool{}
	var addOne func(m map[string]any)
	addOne = func(m map[string]any) {
		if m == nil {
			return
		}
		// 兼容包装一层 book_info / bookInfo 的对象
		if inner := mMap(m["book_info"]); inner != nil && m["book_id"] == nil && m["bookId"] == nil {
			addOne(inner)
			return
		}
		id := mFirst(mStr(m["book_id"]), mStr(m["bookId"]), mStr(m["id"]))
		title := mFirst(mStr(m["book_name"]), mStr(m["bookName"]), mStr(m["title"]), mStr(m["name"]))
		if id == "" || (title == "" && m["book_name"] == nil && m["bookName"] == nil && m["title"] == nil && m["name"] == nil) {
			// 不是书卡本体，交给外层继续找
			return
		}
		if id == "" && title == "" {
			return
		}
		key := id + "|" + title
		if seen[key] {
			return
		}
		seen[key] = true
		cover := mHTTPURL(
			mCoverURL(m["thumb_url"]), mCoverURL(m["thumb"]), mCoverURL(m["cover"]),
			mCoverURL(m["cover_url"]), mStr(m["thumbUrl"]), mStr(m["thumb_url"]),
		)
		out = append(out, CommunityBookCard{
			ID:            id,
			Title:         title,
			Author:        mFirst(mStr(m["author"]), mStr(m["author_name"]), mStr(m["authorName"])),
			Cover:         cover,
			Score:         communityFloat(m["score"]),
			Category:      mFirst(mStr(m["category"]), mStr(m["complete_category"]), mStr(m["category_name"])),
			Status:        mFirst(mStr(m["creation_status"]), mStr(m["creationStatus"]), mStr(m["tomato_book_status"]), mStr(m["status"])),
			ReadCountText: mFirst(mStr(m["read_cnt_short_sub_text"]), mStr(m["read_cnt_sub_text"]), mStr(m["read_cnt_fallback_text"]), mStr(m["read_count_text"])),
			Abstract:      mFirst(mStr(m["abstract"]), mStr(m["book_abstract_v2"]), mStr(m["book_abstract"]), mStr(m["desc"]), mStr(m["description"])),
		})
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				walk(it)
			}
		case map[string]any:
			if mAny(t, "book_id", "bookId") != nil {
				addOne(t)
				// 有的对象同时带 book_info 嵌套
			}
			for _, k := range []string{"book_list", "books", "book_card", "book_info", "book_info_list", "relate_info_list", "relate_book_info"} {
				if sub, ok := t[k]; ok && sub != nil {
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

func communityTagList(vals ...any) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				walk(it)
			}
		case string:
			add(t)
		case map[string]any:
			add(mFirst(
				mStr(t["tag_name"]), mStr(t["tagName"]), mStr(t["title"]), mStr(t["name"]),
				mStr(t["text"]), mStr(t["tag"]), mStr(t["server_topic_tag"]),
			))
		}
	}
	for _, v := range vals {
		walk(v)
	}
	return out
}

func communityParseForum(f map[string]any) *CommunityForum {
	if f == nil {
		return nil
	}
	fc := mMap(f["common"])
	if fc == nil {
		fc = f
	}
	id := mFirst(mStr(f["forum_id"]), mStr(fc["forum_id"]), mStr(f["id"]), mStr(fc["id"]))
	name := mFirst(mStr(f["forum_name"]), mStr(fc["forum_name"]), mStr(f["title"]), mStr(fc["title"]), mStr(f["name"]), mStr(fc["name"]))
	if id == "" && name == "" {
		return nil
	}
	suffix := mFirst(mStr(f["title_suffix"]), mStr(fc["title_suffix"]))
	title := name
	if suffix != "" && title != "" && !strings.HasSuffix(title, suffix) {
		title += suffix
	}
	avatar := mHTTPURL(
		mCoverURL(f["avatar"]), mCoverURL(fc["avatar"]),
		mCoverURL(f["cover"]), mCoverURL(fc["cover"]),
		mStr(f["cover_url"]), mStr(fc["cover_url"]),
	)
	cover := mHTTPURL(mCoverURL(f["cover"]), mCoverURL(fc["cover"]), mStr(f["cover_url"]), mStr(fc["cover_url"]))
	if avatar == "" {
		avatar = cover
	}
	stat := mMap(f["stat"])
	if stat == nil {
		stat = mMap(fc["stat"])
	}
	base := f
	if stat != nil {
		base = stat
	}
	// 统计数据可能在外层，按顺序兜底
	pick := func(keys ...string) int64 {
		if stat != nil {
			for _, k := range keys {
				if v, ok := stat[k]; ok && v != nil && mInt(v) != 0 {
					return mInt(v)
				}
			}
		}
		for _, k := range keys {
			if v, ok := f[k]; ok && v != nil && mInt(v) != 0 {
				return mInt(v)
			}
			if v, ok := fc[k]; ok && v != nil && mInt(v) != 0 {
				return mInt(v)
			}
		}
		return 0
	}
	_ = base
	viewCount := pick("ShowPV", "show_pv", "showPV", "read_uv", "readUV", "view_count", "viewCount", "visit_count")
	joinCount := pick("join_count", "joinCount", "member_count", "memberCount")
	discussionCount := pick("DiscussionCount", "discussion_count", "discussionCount", "topic_count", "topicCount")
	if discussionCount == 0 {
		discussionCount = pick("post_count", "postCount", "total_count", "totalCount")
	}
	updatedRaw := mFirstAny(
		f["last_update_time"], f["lastUpdateTime"], f["update_time"],
		fc["last_update_time"], fc["update_time"],
	)
	if stat != nil {
		updatedRaw = mFirstAny(stat["last_update_time"], f["last_update_time"], f["lastUpdateTime"], fc["last_update_time"])
	}
	return &CommunityForum{
		ID:              id,
		Title:           title,
		Avatar:          avatar,
		Cover:           cover,
		ViewCount:       viewCount,
		JoinCount:       joinCount,
		DiscussionCount: discussionCount,
		UpdatedAt:       mSeconds(updatedRaw),
	}
}

// ---- feed 卡片解析 ----

func communityCardFromPost(p map[string]any) CommunityCard {
	empty := CommunityCard{Type: "post", Kind: "post", Images: []string{}, Tags: []string{}, Books: []CommunityBookCard{}}
	if p == nil {
		return empty
	}
	parsedTitle, parsedText, parsedCover, parsedImages := mContent(p["content"])
	images := []string{}
	for _, s := range parsedImages {
		if mIsPlaceholderCoverURL(s) {
			continue
		}
		images = appendUnique(images, s)
	}
	for _, k := range []string{"images", "image_data_list", "image_data", "pic_list"} {
		for _, s := range mStringList(p[k]) {
			if mIsPlaceholderCoverURL(s) {
				continue
			}
			images = appendUnique(images, s)
		}
	}
	title := mFirst(mStr(p["title"]), parsedTitle)
	text := mFirst(mStr(p["pure_content"]), mStr(p["post_abstract"]), parsedText)
	authorName, authorAvatar := mUserInfo(p, "user_info", "author_info", "author")
	cover := mRealCoverURL(
		mCoverURL(p["cover_url"]), mCoverURL(p["cover"]), mCoverURL(p["cover_info"]),
		mCoverURL(p["cover_vertical"]), mCoverURL(p["rectangle_cover_url"]), parsedCover,
		mCoverURL(p["post_cover"]),
	)
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	books := parseCommunityBooks(p["book_card"], p["book_list"], p["book_info"], p["relate_info_list"])
	forum := mMap(p["forum"])
	forumID := mFirst(mStr(p["forum_id"]), mStr(forum["forum_id"]))
	forumTitle := mFirst(mStr(forum["forum_name"]), mStr(forum["title"]), mStr(forum["name"]))
	schema := mFirst(mStr(p["post_schema"]), mStr(p["schema"]))
	url := mFirst(mStr(p["url"]), schema)
	return CommunityCard{
		Type:         "post",
		Kind:         "post",
		ID:           mFirst(mStr(p["post_id"]), mStr(p["id"]), mStr(p["relative_id"]), mStr(p["content_id"])),
		PostType:     mInt(p["post_type"]),
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		AuthorID:     communityAuthorID(p),
		UserID:       communityAuthorID(p),
		Cover:        cover,
		Images:       images,
		ReplyCount:   mInt(mFirstAny(p["reply_cnt"], p["reply_count"])),
		DiggCount:    mInt(mFirstAny(p["digg_cnt"], p["digg_count"])),
		CollectCount: mInt(mFirstAny(p["favorite_cnt"], p["favorite_count"], p["collect_count"])),
		Time:         mSeconds(mFirstAny(p["create_time"], p["create_timestamp"])),
		Tags:         communityTagList(p["tags"], p["rec_tags"], p["topic_tags"]),
		Books:        books,
		ForumID:      forumID,
		ForumTitle:   forumTitle,
		Schema:       schema,
		URL:          url,
	}
}

var communityCountTextPattern = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*(万|亿)?`)

// communityPostCountFromSuffix 解析 user_suffix_text 中的「N条推书帖」数量；缺失返回 0。
func communityPostCountFromSuffix(vals ...any) int64 {
	for _, v := range vals {
		for _, s := range append(mStringList(v), mStr(v)) {
			s = strings.TrimSpace(s)
			if s == "" || !strings.Contains(s, "推书帖") {
				continue
			}
			m := communityCountTextPattern.FindStringSubmatch(s)
			if len(m) < 2 {
				continue
			}
			f, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				continue
			}
			if len(m) > 2 {
				switch m[2] {
				case "万":
					f *= 10000
				case "亿":
					f *= 100000000
				}
			}
			if f > 0 {
				return int64(f)
			}
		}
	}
	return 0
}

func communityCardFromBookGroup(g map[string]any) CommunityCard {
	empty := CommunityCard{Type: "booklist", Kind: "booklist", Images: []string{}, Tags: []string{}, Books: []CommunityBookCard{}}
	if g == nil {
		return empty
	}
	typ := "booklist"
	kind := "booklist"
	if mInt(g["booklist_type"]) == 2 {
		typ = "topic"
		kind = "topic"
	}
	parsedTitle, parsedText, parsedCover, parsedImages := mContent(g["content"])
	images := []string{}
	for _, s := range parsedImages {
		if mIsPlaceholderCoverURL(s) {
			continue
		}
		images = appendUnique(images, s)
	}
	for _, s := range mStringList(g["images"]) {
		if mIsPlaceholderCoverURL(s) {
			continue
		}
		images = appendUnique(images, s)
	}
	authorName, authorAvatar := mUserInfo(g, "user_info", "author", "creator")
	// 话题书荒卡片上游只给 icon_url（默认橙色 # 占位图），真实封面在
	// rectangle_cover_url；旧逻辑把 icon_url 排在 rectangle_cover_url 前面导致列表全成占位图。
	cover := mRealCoverURL(
		mCoverURL(g["cover"]), mCoverURL(g["cover_url"]),
		mCoverURL(g["rectangle_cover_url"]), parsedCover,
		mCoverURL(g["icon_url"]), mCoverURL(g["icon"]), mCoverURL(g["icon_name"]),
	)
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	title := mFirst(mStr(g["title"]), mStr(g["name"]), parsedTitle)
	text := mFirst(mStr(g["desc"]), mStr(g["description"]), mStr(g["pure_content"]), mStr(g["content"]), parsedText)
	schema := mFirst(mStr(g["schema"]), mStr(g["jump_schema"]))
	return CommunityCard{
		Type:         typ,
		Kind:         kind,
		ID:           mFirst(mStr(g["id"]), mStr(g["booklist_id"]), mStr(g["topic_id"]), mStr(g["group_id"])),
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Cover:        cover,
		Images:       images,
		ReplyCount:   mInt(mFirstAny(g["reply_cnt"], g["reply_count"], g["discussion_count"])),
		DiggCount:    mInt(mFirstAny(g["digg_cnt"], g["digg_count"])),
		CollectCount: mInt(mFirstAny(g["favorite_cnt"], g["favorite_count"], g["collect_count"])),
		PostCount:    mFirstInt64(mFirstAny(g["post_count"], g["postCount"], g["topic_post_count"]), communityPostCountFromSuffix(g["user_suffix_text"], g["userSuffixText"])),
		DiscussCount: mInt(mFirstAny(g["comment_count"], g["commentCount"], g["discuss_count"], g["discussion_count"])),
		Time:         mSeconds(mFirstAny(g["create_time"], g["timestamp"], g["create_timestamp"])),
		Tags:         communityTagList(g["category_tags"], g["tags"], g["tag_topic_tag"], g["server_topic_tags"], g["highlight_tags"]),
		Books:        parseCommunityBooks(g["book_list"], g["books"], g["book_info"], g["book_info_list"]),
		ForumID:      mStr(g["forum_id"]),
		Schema:       schema,
		URL:          schema,
	}
}

func communityHotTopicFromMap(td map[string]any) (CommunityHotTopic, bool) {
	if td == nil {
		return CommunityHotTopic{}, false
	}
	desc := mMap(td["topic_desc"])
	nt := mMap(td["topic_data"])
	topicID := mFirst(
		mStr(desc["topic_id"]), mStr(nt["topic_id"]), mStr(td["topic_id"]),
	)
	title := mFirst(
		mStr(td["title"]), mStr(desc["topic_title"]), mStr(desc["title"]),
		mStr(nt["title"]), mStr(nt["topic_title"]),
	)
	if topicID == "" && title == "" {
		return CommunityHotTopic{}, false
	}
	commentCount := mInt(mFirstAny(desc["comment_count"], nt["comment_count"], td["comment_count"]))
	books := parseCommunityBooks(td["book_rank_list"], desc["book_rank_list"], nt["book_rank_list"])
	item := CommunityHotTopic{
		TopicID:      topicID,
		Title:        title,
		HeatText:     mFirst(mStr(td["heat_text"]), mStr(desc["heat_text"]), mStr(desc["heat_value"])),
		CommentCount: commentCount,
		Label:        mFirst(mStr(td["label"]), mStr(td["display_tag"]), mStr(desc["label"])),
		URL:          mFirst(mStr(td["url"]), mStr(desc["topic_schema"]), mStr(nt["topic_schema"]), mStr(td["schema"]), mStr(td["jump_schema"])),
	}
	if len(books) > 0 {
		item.Books = books
	}
	return item, true
}

// communityCardIsShell 判断是否为缺少任何有效内容的空书单/话题壳卡片。
func communityCardIsShell(c CommunityCard) bool {
	if c.Type != "booklist" && c.Type != "topic" {
		return false
	}
	return strings.TrimSpace(c.Title) == "" &&
		strings.TrimSpace(c.Text) == "" &&
		strings.TrimSpace(c.AuthorName) == "" &&
		strings.TrimSpace(c.AuthorAvatar) == "" &&
		strings.TrimSpace(c.Cover) == "" &&
		len(c.Images) == 0 &&
		len(c.Books) == 0 &&
		len(c.Tags) == 0 &&
		c.Time == 0 &&
		c.ReplyCount == 0 &&
		c.DiggCount == 0 &&
		c.CollectCount == 0
}

// communityCardRichness 用于同一 id 卡片冲突时保留信息更丰富的一张。
func communityCardRichness(c CommunityCard) int {
	score := 0
	if strings.TrimSpace(c.Title) != "" {
		score += 3
	}
	if strings.TrimSpace(c.Text) != "" {
		score += 3
	}
	if strings.TrimSpace(c.AuthorName) != "" {
		score += 1
	}
	if strings.TrimSpace(c.AuthorAvatar) != "" {
		score += 1
	}
	if strings.TrimSpace(c.Cover) != "" {
		score += 2
	}
	if len(c.Images) > 0 {
		score += 2
	}
	if len(c.Books) > 0 {
		score += 4
	}
	if len(c.Tags) > 0 {
		score += 1
	}
	if c.Time > 0 {
		score += 1
	}
	if c.ReplyCount > 0 || c.DiggCount > 0 || c.CollectCount > 0 {
		score += 1
	}
	if strings.TrimSpace(c.Schema) != "" || strings.TrimSpace(c.URL) != "" {
		score += 1
	}
	if strings.TrimSpace(c.ForumID) != "" || strings.TrimSpace(c.ForumTitle) != "" {
		score += 1
	}
	return score
}

func communityCardTypeRank(t string) int {
	switch t {
	case "post":
		return 3
	case "topic":
		return 2
	case "booklist":
		return 1
	default:
		return 0
	}
}

type communityFeedCollector struct {
	hotTopics      []CommunityHotTopic
	items          []CommunityCard
	seenTopics     map[string]bool
	seenCards      map[string]bool
	cardIndex      map[string]int
	showTypes      map[int64]int
	firstCellID    string
	firstCellSubID string
}

func (c *communityFeedCollector) noteCell(cellID, subID string) {
	if cellID == "" {
		return
	}
	if c.firstCellID == "" {
		c.firstCellID = cellID
		c.firstCellSubID = subID
	}
}

func (c *communityFeedCollector) addHotTopic(td map[string]any) {
	ht, ok := communityHotTopicFromMap(td)
	if !ok {
		return
	}
	key := ht.TopicID + "|" + ht.Title
	if key == "|" || c.seenTopics[key] {
		return
	}
	if c.seenTopics == nil {
		c.seenTopics = map[string]bool{}
	}
	c.seenTopics[key] = true
	c.hotTopics = append(c.hotTopics, ht)
}

func (c *communityFeedCollector) addCard(card CommunityCard) {
	if card.ID == "" && strings.TrimSpace(card.Title) == "" && strings.TrimSpace(card.Text) == "" &&
		strings.TrimSpace(card.AuthorName) == "" && strings.TrimSpace(card.Cover) == "" &&
		len(card.Images) == 0 && len(card.Books) == 0 && len(card.Tags) == 0 {
		return
	}
	if communityCardIsShell(card) {
		return
	}
	if card.ID != "" {
		if c.cardIndex == nil {
			c.cardIndex = map[string]int{}
		}
		if idx, ok := c.cardIndex[card.ID]; ok {
			existing := c.items[idx]
			newScore, oldScore := communityCardRichness(card), communityCardRichness(existing)
			if newScore > oldScore || (newScore == oldScore && communityCardTypeRank(card.Type) > communityCardTypeRank(existing.Type)) {
				c.items[idx] = card
			}
			return
		}
		c.cardIndex[card.ID] = len(c.items)
		c.items = append(c.items, card)
		return
	}
	key := card.Type + "|" + card.Title + "|" + card.Text + "|" + card.Cover
	if c.seenCards == nil {
		c.seenCards = map[string]bool{}
	}
	if c.seenCards[key] {
		return
	}
	c.seenCards[key] = true
	c.items = append(c.items, card)
}

func (c *communityFeedCollector) collectCell(cell map[string]any, inheritedType int64, inheritedCellID, inheritedSubID string) {
	if cell == nil {
		return
	}
	if c.showTypes == nil {
		c.showTypes = map[int64]int{}
	}
	st := mInt(cell["show_type"])
	if st == 0 {
		st = inheritedType
	}
	c.showTypes[st]++
	cellID := mFirst(mCellID(cell["cell_id"]), mCellID(cell["cell_id_str"]), inheritedCellID)
	subID := mFirst(mStr(cell["cell_sub_id"]), mStr(cell["cell_sub_id_str"]), inheritedSubID)
	if subID == "" {
		subID = "0"
	}
	c.noteCell(cellID, subID)
	switch st {
	case 642:
		for _, it := range mSlice(cell["topic_data"]) {
			if m := mMap(it); m != nil {
				c.addHotTopic(m)
			}
		}
	case 643:
		for _, it := range mSlice(cell["book_group_list"]) {
			if m := mMap(it); m != nil {
				c.addCard(communityCardFromBookGroup(m))
			}
		}
		for _, it := range mSlice(cell["post_data"]) {
			if m := mMap(it); m != nil {
				c.addCard(communityCardFromPost(m))
			}
		}
	default:
		// 644 帖子卡组 / 100 多图普通流 / 其他多图流
		for _, it := range mSlice(cell["post_data"]) {
			if m := mMap(it); m != nil {
				c.addCard(communityCardFromPost(m))
			}
		}
		for _, it := range mSlice(cell["book_group_list"]) {
			if m := mMap(it); m != nil {
				c.addCard(communityCardFromBookGroup(m))
			}
		}
		// picture_data 多为活动/横向 banner，按要求忽略
	}
	switch children := cell["cell_data"].(type) {
	case map[string]any:
		c.collectCell(children, st, cellID, subID)
	case []any:
		for _, ch := range children {
			if m := mMap(ch); m != nil {
				c.collectCell(m, st, cellID, subID)
			}
		}
	}
}

func (c *communityFeedCollector) collectCells(v any) {
	switch t := v.(type) {
	case map[string]any:
		c.collectCell(t, 0, "", "")
	case []any:
		for _, it := range t {
			if m := mMap(it); m != nil {
				c.collectCell(m, 0, "", "")
			}
		}
	}
}

func (c *communityFeedCollector) showTypeSummary() string {
	if len(c.showTypes) == 0 {
		return "none"
	}
	keys := make([]int64, 0, len(c.showTypes))
	for k := range c.showTypes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d:%d", k, c.showTypes[k]))
	}
	return strings.Join(parts, ",")
}

func selectCommunityTab(data map[string]any, tabType int) map[string]any {
	if data == nil {
		return nil
	}
	switch tv := data["tab_item"].(type) {
	case map[string]any:
		return tv
	case []any:
		var first map[string]any
		for _, it := range tv {
			m := mMap(it)
			if m == nil {
				continue
			}
			if first == nil {
				first = m
			}
			if mInt(m["tab_type"]) == int64(tabType) {
				return m
			}
		}
		return first
	}
	if data["cell_data"] != nil || data["cell_view"] != nil {
		return data
	}
	return nil
}

type communityFeedMeta struct {
	CellID   string
	SubID    string
	Offset   int64
	HasMore  bool
	AlgoType int64
}

// communityCellMeta 复刻客户端 b.b()：643(NovelCommunityTopic) / 384(MultiTabMixedUnlimitedV2)
// 自带分页元数据；其他 show_type 先递归 cell_data 找第一个非空元数据。
func communityCellMeta(cell map[string]any) *communityFeedMeta {
	if cell == nil {
		return nil
	}
	st := mInt(cell["show_type"])
	if st == 643 || st == 384 {
		cellID := mFirst(mCellID(cell["cell_id"]), mCellID(cell["cell_id_str"]))
		subID := mFirst(mStr(cell["cell_sub_id"]), mStr(cell["cell_sub_id_str"]))
		if subID == "" {
			subID = "0"
		}
		meta := &communityFeedMeta{
			CellID:  cellID,
			SubID:   subID,
			Offset:  mInt(cell["next_offset"]),
			HasMore: mBool(cell["has_more"]),
		}
		if st == 384 {
			meta.AlgoType = mInt(mFirstAny(cell["algo"], cell["algo_type"]))
		}
		return meta
	}
	for _, ch := range mSlice(cell["cell_data"]) {
		if m := mMap(ch); m != nil {
			if r := communityCellMeta(m); r != nil {
				return r
			}
		}
	}
	return nil
}

// communityPageMeta 复刻客户端 b.f()：遍历顶层 cell，最后一个非空分页元数据生效。
func communityPageMeta(cells any) *communityFeedMeta {
	var last *communityFeedMeta
	for _, it := range mSlice(cells) {
		if m := mMap(it); m != nil {
			if r := communityCellMeta(m); r != nil {
				last = r
			}
		}
	}
	return last
}

func normalizeCommunityTabFeed(data map[string]any, tab string, tabType int) *CommunityFeedResult {
	out := &CommunityFeedResult{
		Tab:       tab,
		TabType:   tabType,
		Tabs:      append([]CommunityTab(nil), communityTabs...),
		HotTopics: []CommunityHotTopic{},
		Items:     []CommunityCard{},
	}
	selected := selectCommunityTab(data, tabType)
	if selected == nil {
		return out
	}
	c := &communityFeedCollector{}
	c.collectCells(selected["cell_data"])
	out.HotTopics = c.hotTopics
	if out.HotTopics == nil {
		out.HotTopics = []CommunityHotTopic{}
	}
	out.Items = c.items
	if out.Items == nil {
		out.Items = []CommunityCard{}
	}
	sessionID := mFirst(mStr(selected["session_id"]), mStr(data["session_id"]))
	versionTag := mFirst(mStr(selected["version_tag"]), mStr(data["version_tag"]))
	bookstoreID := mFirst(mStr(selected["bookstore_id"]), mStr(data["bookstore_id"]))
	meta := communityPageMeta(selected["cell_data"])
	nextOffset := int64(0)
	hasMore := false
	algoType := int64(0)
	cursor := CommunityFeedCursor{
		SessionID:   sessionID,
		VersionTag:  versionTag,
		BookstoreID: bookstoreID,
	}
	if meta != nil {
		nextOffset = meta.Offset
		hasMore = meta.CellID != "" && meta.CellID != "0" && meta.HasMore
		algoType = meta.AlgoType
		cursor.CellID = meta.CellID
		cursor.CellSubID = meta.SubID
	}
	cursor.Offset = nextOffset
	cursor.AlgoType = algoType
	out.Cursor = cursor
	// 分页 guard：hasMore && nextOffset != 0（翻页时另校验 next_offset != 入参 offset），且必须有条目
	if len(out.Items) == 0 || !hasMore || nextOffset == 0 {
		out.HasMore = false
	} else {
		out.HasMore = true
	}
	if len(out.Items) == 0 {
		fmt.Fprintf(os.Stderr, "communityFeed tab_type=%d 上游无卡片 show_types=%s hot_topics=%d\n", tabType, c.showTypeSummary(), len(out.HotTopics))
	}
	return out
}

func normalizeCommunityCellPage(data map[string]any, inCursor CommunityFeedCursor) *CommunityFeedResult {
	out := &CommunityFeedResult{
		Tabs:      append([]CommunityTab(nil), communityTabs...),
		HotTopics: []CommunityHotTopic{},
		Items:     []CommunityCard{},
		Cursor:    inCursor,
	}
	c := &communityFeedCollector{}
	if cv, ok := data["cell_view"]; ok && cv != nil {
		c.collectCells(cv)
	}
	if list := mSlice(data["cell_view_list"]); len(list) > 0 {
		c.collectCells(list)
	}
	out.Items = c.items
	if out.Items == nil {
		out.Items = []CommunityCard{}
	}
	newOffset := inCursor.Offset
	if v, ok := data["next_offset"]; ok && v != nil {
		newOffset = mInt(v)
	}
	upstreamMore := mBool(data["has_more"])
	sessionID := mFirst(mStr(data["session_id"]), inCursor.SessionID)
	cursor := inCursor
	cursor.Offset = newOffset
	cursor.SessionID = sessionID
	// 客户端 LoadMore 回填时保留入参 cell_id/cell_sub_id（mask 113 语义），仅在缺失时用响应值补齐。
	if cursor.CellID == "" && c.firstCellID != "" {
		cursor.CellID = c.firstCellID
	}
	if cursor.CellSubID == "" && c.firstCellSubID != "" {
		cursor.CellSubID = c.firstCellSubID
	}
	if vt := mStr(data["version_tag"]); vt != "" {
		cursor.VersionTag = vt
	}
	if at, ok := data["algo_type"]; ok && at != nil {
		cursor.AlgoType = mInt(at)
	}
	if bid := mStr(data["bookstore_id"]); bid != "" {
		cursor.BookstoreID = bid
	}
	out.Cursor = cursor
	// 分页 guard：hasMore && nextOffset != 0 && nextOffset != 入参 offset，且必须有新卡片
	if len(out.Items) == 0 || !upstreamMore || newOffset == 0 || newOffset == inCursor.Offset {
		out.HasMore = false
	} else {
		out.HasMore = true
	}
	if len(out.Items) == 0 {
		fmt.Fprintf(os.Stderr, "communityFeed 翻页无卡片 show_types=%s offset=%d next=%d\n", c.showTypeSummary(), inCursor.Offset, newOffset)
	}
	return out
}

// CommunityFeed 读取社区广场 feed（首屏 bookmall/tab/v，翻页 cell/change/v）。
func (s *Service) CommunityFeed(tab string, cursor *CommunityFeedCursor, refresh bool) (*CommunityFeedResult, error) {
	tabKey, tabType := communityTabDef(tab)
	cookie := account.GetCookieHeader()
	paged := cursor != nil && !refresh && strings.TrimSpace(cursor.CellID) != "" && cursor.Offset > 0
	if !paged {
		data, err := s.api.CommunityTabV(cookie, tabType)
		if err != nil {
			return nil, fmt.Errorf("加载社区广场失败：%s", safeErrText(err))
		}
		return normalizeCommunityTabFeed(data, tabKey, tabType), nil
	}
	req := appapi.CommunityCellChangeReq{
		CellID:     cursor.CellID,
		CellSubID:  cursor.CellSubID,
		PlanID:     cursor.BookstoreID,
		Offset:     cursor.Offset,
		Limit:      10,
		TabType:    tabType,
		SessionID:  cursor.SessionID,
		AlgoType:   strconv.FormatInt(cursor.AlgoType, 10),
		VersionTag: cursor.VersionTag,
	}
	data, err := s.api.CommunityCellChange(cookie, req)
	if err != nil {
		return nil, fmt.Errorf("加载社区广场翻页失败：%s", safeErrText(err))
	}
	out := normalizeCommunityCellPage(data, *cursor)
	out.Tab = tabKey
	out.TabType = tabType
	return out, nil
}

// ---- 帖子详情 ----

func normalizeCommunityPostDetail(data map[string]any, postID string) (*CommunityPostDetail, bool) {
	if data == nil || len(data) == 0 {
		return nil, false
	}
	// 某些响应会把 PostData 再包一层 post / post_data
	if inner := mMap(data["post"]); inner != nil && data["post_id"] == nil {
		data = inner
	}
	if inner := mMap(data["post_data"]); inner != nil && data["post_id"] == nil && data["title"] == nil {
		data = inner
	}
	id := mFirst(mStr(data["post_id"]), mStr(data["id"]))
	title := mStr(data["title"])
	if id == "" && title == "" && data["content"] == nil && data["pure_content"] == nil {
		return nil, false
	}
	if id == "" {
		id = postID
	}
	parsedTitle, parsedText, parsedCover, parsedImages := mContent(data["content"])
	images := []string{}
	for _, s := range parsedImages {
		images = appendUnique(images, s)
	}
	for _, k := range []string{"images", "image_data_list", "image_data", "pic_list"} {
		for _, s := range mStringList(data[k]) {
			images = appendUnique(images, s)
		}
	}
	pure := mFirst(mStr(data["pure_content"]), mStr(data["pureContent"]))
	text := mFirst(parsedText, pure, mStr(data["post_abstract"]))
	if pure == "" {
		pure = mFirst(parsedText, mStr(data["post_abstract"]))
	}
	if title == "" {
		title = parsedTitle
	}
	cover := mHTTPURL(
		mCoverURL(data["cover_url"]), mCoverURL(data["cover"]), mCoverURL(data["cover_info"]),
		mCoverURL(data["post_cover"]), parsedCover,
	)
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	authorName, authorAvatar := mUserInfo(data, "user_info", "author_info", "author")
	author := mAuthorInfo(data, "user_info", "author_info", "author")
	if author != nil {
		if authorName == "" {
			authorName = author.Nickname
		}
		if authorAvatar == "" {
			authorAvatar = author.Avatar
		}
	}
	liked := mBool(mFirstAny(data["has_digg"], data["user_digg"], data["is_liked"], data["liked"]))
	if ua := mMap(data["user_action"]); ua != nil {
		liked = mBool(mFirstAny(ua["user_digg"], ua["has_digg"], ua["liked"]))
	}
	diggCount := mInt(mFirstAny(data["digg_cnt"], data["digg_count"], data["like_count"]))
	forumBookID := firstNonEmptyStr(mStr(data["book_id"]), mStr(data["forum_book_id"]))
	if forumBookID == "" {
		if fm := mMap(data["forum"]); fm != nil {
			forumBookID = firstNonEmptyStr(mStr(fm["relative_id"]), mStr(fm["book_id"]))
		}
	}
	authorID := ""
	if author != nil {
		authorID = author.UserID
	}
	books := parseCommunityBooks(data["book_card"])
	if len(books) == 0 {
		books = parseCommunityBooks(data["relate_info_list"], data["book_info"])
	}
	if books == nil {
		books = []CommunityBookCard{}
	}
	var forum *CommunityForum
	if fm := mMap(data["forum"]); fm != nil {
		forum = communityParseForum(fm)
	}
	if forum == nil {
		if fid := mStr(data["forum_id"]); fid != "" {
			forum = &CommunityForum{ID: fid, Title: mStr(data["forum_name"])}
		}
	}
	var topic *CommunityTopicInfo
	tm := mMap(data["topic"])
	topicID := mFirst(mStr(data["topic_id"]), mStr(tm["topic_id"]))
	if tm != nil || topicID != "" {
		topic = &CommunityTopicInfo{
			ID:           topicID,
			Title:        mFirst(mStr(tm["topic_title"]), mStr(tm["title"]), mStr(tm["topic_name"]), mStr(data["topic_title"])),
			CommentCount: mInt(mFirstAny(tm["comment_count"], data["topic_comment_count"])),
			ForumID:      mFirst(mStr(tm["forum_id"]), mStr(data["forum_id"])),
		}
	}
	tags := communityTagList(data["tags"], data["rec_tags"], data["topic_tags"])
	if tags == nil {
		tags = []string{}
	}
	post := &CommunityPostDetail{
		ID:           id,
		Title:        title,
		Text:         text,
		PureContent:  pure,
		PostType:     mInt(data["post_type"]),
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		AuthorID:     authorID,
		UserID:       authorID,
		Author:       author,
		User:         author,
		Time:         mSeconds(mFirstAny(data["create_time"], data["create_timestamp"])),
		ReplyCount:   mInt(mFirstAny(data["reply_cnt"], data["reply_count"])),
		DiggCount:    diggCount,
		LikeCount:    diggCount,
		LikedCount:   diggCount,
		Liked:        liked,
		IsLiked:      liked,
		CollectCount: mInt(mFirstAny(data["favorite_cnt"], data["favorite_count"], data["collect_count"])),
		ForwardCount: mInt(mFirstAny(data["forwarded_count"], data["forward_count"])),
		Images:       images,
		Books:        books,
		Forum:        forum,
		Topic:        topic,
		Tags:         tags,
		ForumBookID:  forumBookID,
		GroupID:      mFirst(mStr(data["group_id"]), id),
		ServiceID:    mStr(data["service_id"]),
		SourceType:   mStr(data["source_type"]),
		Schema:       mStr(data["schema"]),
	}
	return post, true
}

func mFirstInt64(v any, fallback int64) int64 {
	if n := mInt(v); n > 0 {
		return n
	}
	return fallback
}

func communityIntParam(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return def
}

// CommunityPostDetail 读取社区帖子详情，并尝试加载首屏评论（评论失败不影响详情）。
func (s *Service) CommunityPostDetail(postID, forumBookID, relativeID, relativeType, sourceType string) (*CommunityPostDetailResult, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, fmt.Errorf("postId 不能为空")
	}
	// 圈子/社区帖子在 APP 里实际走 /novel/articleapi/post_data/multi_get/v1/（postDetail 同一链路，
	// 返回数值 authorId 与 has_digg/真实评论），优先用它；解析不到再回退旧 ugc/postdata/detail。
	if pres, perr := s.PostDetail(postID); perr == nil {
		var detail *PostDetailResult
		switch d := pres.(type) {
		case *PostDetailResult:
			detail = d
		case PostDetailResult:
			detail = &d
		}
		if detail != nil {
			if post := communityPostFromPlaza(&detail.Post); post != nil {
				page := detail.Comments
				if page.Items == nil {
					page.Items = []PostComment{}
				}
				return &CommunityPostDetailResult{Post: *post, Comments: page}, nil
			}
		}
	}
	cookie := account.GetCookieHeader()
	data, err := s.api.CommunityPostDetail(cookie, appapi.CommunityPostDetailReq{
		PostID:       postID,
		ForumBookID:  strings.TrimSpace(forumBookID),
		RelativeID:   strings.TrimSpace(relativeID),
		RelativeType: communityIntParam(relativeType, 0),
		SourceType:   communityIntParam(sourceType, 16),
	})
	if err != nil {
		return nil, fmt.Errorf("加载帖子详情失败：%s", safeErrText(err))
	}
	post, ok := normalizeCommunityPostDetail(data, postID)
	if !ok || post == nil {
		return nil, fmt.Errorf("帖子不存在或已被删除")
	}
	page := CommentPage{Items: []PostComment{}, Cursor: "", HasMore: false, Total: 0}
	if res, cerr := s.PostCommentsWithBook(postID, post.ForumBookID, "", 20); cerr == nil {
		switch cp := res.(type) {
		case *CommentPage:
			if cp != nil {
				page = *cp
			}
		case CommentPage:
			page = cp
		}
	} else {
		page.Error = safeErrText(cerr)
	}
	if page.Items == nil {
		page.Items = []PostComment{}
	}
	return &CommunityPostDetailResult{Post: *post, Comments: page}, nil
}

// communityPostFromPlaza 把 postDetail（multi_get）的帖子映射成 communityPostDetail 结构，
// 供圈子帖子在旧 ugc/postdata/detail 解析不到时兜底。
func communityPostFromPlaza(p *PostDetailPost) *CommunityPostDetail {
	if p == nil {
		return nil
	}
	var forum *CommunityForum
	if p.ForumID != "" {
		forum = &CommunityForum{ID: p.ForumID}
	}
	out := &CommunityPostDetail{
		ID:           p.ID,
		Title:        p.Title,
		Text:         p.Text,
		PureContent:  p.Text,
		AuthorName:   p.AuthorName,
		AuthorAvatar: p.AuthorAvatar,
		AuthorID:     p.AuthorID,
		UserID:       p.UserID,
		Author:       p.Author,
		User:         p.User,
		Time:         p.CreateTime,
		ReplyCount:   p.ReplyCount,
		DiggCount:    p.DiggCount,
		LikeCount:    p.LikedCount,
		LikedCount:   p.LikedCount,
		Liked:        p.Liked,
		IsLiked:      p.IsLiked,
		Images:       p.Images,
		Books:        []CommunityBookCard{},
		Forum:        forum,
		Tags:         []string{},
		ForumBookID:  p.ForumBookID,
		GroupID:      p.GroupID,
		ServiceID:    p.ServiceID,
		SourceType:   p.SourceType,
		Schema:       p.Schema,
	}
	if out.Images == nil {
		out.Images = []string{}
	}
	return out
}

// normalizeCommunityReplyPage 把 /reading/ugc/reply/topic 的 reply_list 映射为评论分页。
func normalizeCommunityReplyPage(data map[string]any) CommentPage {
	page := CommentPage{Items: []PostComment{}, Cursor: "", HasMore: false, Total: 0}
	if data == nil {
		return page
	}
	for _, raw := range mSlice(data["reply_list"]) {
		if m := mMap(raw); m != nil {
			page.Items = append(page.Items, parseCommentItem(m))
		}
	}
	total := mInt(data["count"])
	if total == 0 {
		total = int64(len(page.Items))
	}
	page.Total = total
	// 首屏一次给足 20 条回复；评论详情页不再用帖子评论游标去拉取，避免误调帖子评论接口。
	page.HasMore = false
	return page
}

// communityPostDetailFromComment 将单条评论(+所属话题)转换为前端帖子详情可渲染的结构。
func (s *Service) communityPostDetailFromComment(cookie string, c map[string]any, groupID string) CommunityPostDetail {
	commentID := mFirst(mStr(c["comment_id"]), mStr(c["commentId"]), mStr(c["id"]))
	groupID = mFirst(strings.TrimSpace(groupID), mStr(c["group_id"]), mStr(c["groupId"]))
	title, text, images := communityCommentTextAndImages(c)
	authorName, authorAvatar := mUserInfo(c, "user_info", "author_info", "author")
	books := parseCommunityBooks(c["book_info_list"], c["book_info"], c["relate_info_list"])
	if books == nil {
		books = []CommunityBookCard{}
	}
	var topic *CommunityTopicInfo
	if groupID != "" {
		meta := s.resolveCommunityTopicMeta(cookie, groupID)
		topicTitle := meta.Title
		if topicTitle == "" {
			topicTitle = mStr(c["topic_title"])
		}
		topic = &CommunityTopicInfo{ID: groupID, Title: topicTitle, CommentCount: meta.CommentCount}
	}
	postTitle := "书评"
	if topic != nil && strings.TrimSpace(topic.Title) != "" {
		postTitle = topic.Title
	} else if strings.TrimSpace(title) != "" {
		postTitle = title
	}
	if text == "" {
		text = strings.TrimSpace(title)
	}
	tags := communityTagList(c["topic_tags"], c["tags"])
	if tags == nil {
		tags = []string{}
	}
	if images == nil {
		images = []string{}
	}
	return CommunityPostDetail{
		ID:           commentID,
		Title:        postTitle,
		Text:         text,
		PureContent:  text,
		PostType:     mInt(c["comment_type"]),
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Time:         mSeconds(mFirstAny(c["create_timestamp"], c["create_time"])),
		ReplyCount:   mInt(mFirstAny(c["reply_count"], c["reply_cnt"])),
		DiggCount:    mInt(mFirstAny(c["digg_count"], c["digg_cnt"])),
		CollectCount: mInt(mFirstAny(c["favorite_cnt"], c["favorite_count"])),
		ForwardCount: mInt(mFirstAny(c["forwarded_count"], c["forward_count"])),
		Images:       images,
		Books:        books,
		Topic:        topic,
		Tags:         tags,
	}
}

// CommunityCommentDetail 读取单条评论（书荒话题推荐卡）的真实详情与回复。
// 上游评论 ID 不能走普通帖子详情（postdata/detail 会返回 101031 该帖子已被删除），
// 必须走 /reading/ugc/reply/topic/v:version/。
func (s *Service) CommunityCommentDetail(commentID, groupID, bookID, serviceID, sourceType string) (*CommunityPostDetailResult, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, fmt.Errorf("commentId 不能为空")
	}
	cookie := account.GetCookieHeader()
	data, err := s.api.CommunityReplyTopic(cookie, appapi.CommunityReplyTopicReq{
		CommentID:  commentID,
		GroupID:    strings.TrimSpace(groupID),
		BookID:     strings.TrimSpace(bookID),
		ServiceID:  strings.TrimSpace(serviceID),
		SourceType: strings.TrimSpace(sourceType),
		Count:      20,
	})
	if err != nil {
		return nil, fmt.Errorf("加载评论详情失败：%s", safeErrText(err))
	}
	cm := mMap(data["comment"])
	if cm == nil {
		return nil, fmt.Errorf("评论不存在或已被删除")
	}
	post := s.communityPostDetailFromComment(cookie, cm, groupID)
	page := normalizeCommunityReplyPage(data)
	return &CommunityPostDetailResult{Post: post, Comments: page}, nil
}

// ---- 话题详情 / 话题 feed ----

func communityHighlightTags(vals ...any) []CommunityHighlightTag {
	out := []CommunityHighlightTag{}
	seen := map[string]bool{}
	for _, v := range vals {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				m := mMap(it)
				if m == nil {
					continue
				}
				tag := CommunityHighlightTag{
					TagID:      mFirst(mStr(m["tag_id"]), mStr(m["tagId"])),
					TagName:    mFirst(mStr(m["tag_name"]), mStr(m["tagName"]), mStr(m["title"]), mStr(m["name"])),
					TotalCount: mInt(mFirstAny(m["total_count"], m["totalCount"])),
				}
				if tag.TagID == "" && tag.TagName == "" {
					continue
				}
				key := tag.TagID + "|" + tag.TagName
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, tag)
			}
		case map[string]any:
			out = append(out, communityHighlightTags([]any{t})...)
		}
	}
	return out
}

// parseCommunityRichContent 从话题 content JSON 中提取 skeleton.data 与 materials 图片。
// 解析不到时返回 {html:"", images:[]}，绝不把原始 JSON 当作富文本回填。
func parseCommunityRichContent(raw any) CommunityRichContent {
	out := CommunityRichContent{Images: []string{}}
	var cm map[string]any
	switch t := raw.(type) {
	case map[string]any:
		cm = t
	case string:
		cm = mParseJSONMap(t)
	}
	if cm == nil {
		return out
	}
	if sk := mMap(cm["skeleton"]); sk != nil {
		out.HTML = mStr(sk["data"])
	}
	for _, it := range mSlice(cm["materials"]) {
		mm := mMap(it)
		if mm == nil {
			continue
		}
		dm := mMap(mm["data"])
		if dm == nil {
			dm = mm
		}
		u := mHTTPURL(mStr(dm["web_url"]), mStr(dm["expand_web_url"]), mStr(dm["url"]))
		if u != "" {
			out.Images = appendUnique(out.Images, u)
		}
	}
	return out
}

const communityTopicTypeTagTopic int64 = 16

type communityTopicMeta struct {
	Title        string
	TopicType    int64
	CommentCount int64
}

func communityTopicTypeFromData(content, desc map[string]any) int64 {
	topicType := mInt(content["topic_type"])
	if topicType == 0 {
		topicType = mInt(desc["topic_type"])
	}
	return topicType
}

func communityTopicMetaFromData(content, desc map[string]any) communityTopicMeta {
	title := mFirst(
		mStr(content["title"]), mStr(content["topic_title"]),
		mStr(desc["title"]), mStr(desc["topic_title"]),
	)
	count := mInt(content["comment_count"])
	if count == 0 {
		count = mInt(desc["comment_count"])
	}
	return communityTopicMeta{
		Title:        title,
		TopicType:    communityTopicTypeFromData(content, desc),
		CommentCount: count,
	}
}

const communityTopicMetaMax = 128

func (s *Service) rememberCommunityTopicMeta(topicID string, meta communityTopicMeta) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" || (meta.Title == "" && meta.TopicType == 0) {
		return
	}
	s.topicMetaMu.Lock()
	defer s.topicMetaMu.Unlock()
	if s.topicMetaCache == nil {
		s.topicMetaCache = make(map[string]communityTopicMeta)
	}
	if _, ok := s.topicMetaCache[topicID]; !ok && len(s.topicMetaCache) >= communityTopicMetaMax {
		s.topicMetaCache = make(map[string]communityTopicMeta)
	}
	s.topicMetaCache[topicID] = meta
}

func (s *Service) lookupCommunityTopicMeta(topicID string) (communityTopicMeta, bool) {
	s.topicMetaMu.Lock()
	defer s.topicMetaMu.Unlock()
	meta, ok := s.topicMetaCache[strings.TrimSpace(topicID)]
	return meta, ok
}

func (s *Service) resolveCommunityTopicMeta(cookie, topicID string) communityTopicMeta {
	if meta, ok := s.lookupCommunityTopicMeta(topicID); ok {
		return meta
	}
	contentData, cerr := s.api.CommunityTopicContent(cookie, topicID)
	var descData map[string]any
	needDesc := cerr != nil || contentData == nil
	if !needDesc {
		if mInt(contentData["topic_type"]) == 0 || mFirst(mStr(contentData["title"]), mStr(contentData["topic_title"])) == "" {
			needDesc = true
		}
	}
	if needDesc {
		descData, _ = s.api.CommunityTopicDesc(cookie, topicID)
	}
	meta := communityTopicMetaFromData(contentData, descData)
	if meta.Title != "" || meta.TopicType != 0 {
		s.rememberCommunityTopicMeta(topicID, meta)
	}
	return meta
}

func parseCommunityTopicDetail(content, desc map[string]any) (*CommunityTopicDetailTopic, string) {
	primary := content
	fallback := desc
	if primary == nil {
		primary = desc
		fallback = nil
	}
	if primary == nil && fallback == nil {
		return nil, ""
	}
	get := func(keys ...string) any {
		for _, k := range keys {
			if primary != nil {
				if v, ok := primary[k]; ok && v != nil {
					if s, isStr := v.(string); !isStr || strings.TrimSpace(s) != "" {
						return v
					}
				}
			}
			if fallback != nil {
				if v, ok := fallback[k]; ok && v != nil {
					if s, isStr := v.(string); !isStr || strings.TrimSpace(s) != "" {
						return v
					}
				}
			}
		}
		return nil
	}
	getInt := func(keys ...string) int64 {
		for _, k := range keys {
			if primary != nil {
				if v, ok := primary[k]; ok && v != nil && mInt(v) != 0 {
					return mInt(v)
				}
			}
			if fallback != nil {
				if v, ok := fallback[k]; ok && v != nil && mInt(v) != 0 {
					return mInt(v)
				}
			}
		}
		return 0
	}
	id := mFirst(mStr(get("topic_id", "id")))
	title := mFirst(mStr(get("title", "topic_title")))
	if id == "" && title == "" {
		return nil, ""
	}
	rawContent := get("content", "topic_content", "pure_content", "pureContent")
	richContent := parseCommunityRichContent(rawContent)
	contentText := mStr(rawContent)
	// content 可能是 JSON 富文本
	if contentText != "" && mParseJSONMap(contentText) != nil {
		_, ct, _, _ := mContent(contentText)
		if ct != "" {
			contentText = ct
		}
	}
	// 详情封面与列表卡片共用真实封面规则：优先 rectangle_cover_url，过滤
	// img_unlimited_topic* 默认占位图；没有真实封面时返回空，由前端走兜底图标。
	cover := mRealCoverURL(
		mCoverURL(get("rectangle_cover_url")),
		mCoverURL(get("rectangle_cover")),
		mCoverURL(get("topic_cover")),
		mCoverURL(get("cover")),
		mCoverURL(get("cover_url")),
		mCoverURL(get("pic_url")),
	)
	forumID := mFirst(mStr(get("forum_id")), mStr(get("forumId")))
	var forum *CommunityForum
	if fm := mMap(get("forum")); fm != nil {
		forum = communityParseForum(fm)
	}
	if forum != nil && forumID == "" {
		forumID = forum.ID
	}
	tags := communityTagList(get("tags", "topic_tags"), get("category_tags"))
	if tags == nil {
		tags = []string{}
	}
	highlight := communityHighlightTags(get("highlight_tags"), get("highlightTags"))
	if len(highlight) == 0 {
		highlight = []CommunityHighlightTag{
			{TagID: "1", TagName: "全部", TotalCount: 0},
			{TagID: "2", TagName: "最新", TotalCount: 0},
		}
	}
	topicType := getInt("topic_type", "topicType")
	tagName := mFirst(mStr(get("tag_topic_tag", "tagName")), mStr(get("tag_topic_id", "tagTopicId")))
	kind := "topic"
	if topicType == communityTopicTypeTagTopic || tagName != "" {
		kind = "tag"
		if tagName == "" {
			tagName = title
		}
	}
	return &CommunityTopicDetailTopic{
		ID:            id,
		Title:         title,
		Content:       contentText,
		RichContent:   richContent,
		Cover:         cover,
		CommentCount:  getInt("comment_count", "commentCount"),
		DiggCount:     getInt("digg_count", "diggCount"),
		PostCount:     getInt("post_count", "postCount"),
		Forum:         forum,
		Tags:          tags,
		HighlightTags: highlight,
		Kind:          kind,
		TopicType:     topicType,
		TagName:       tagName,
	}, forumID
}

// CommunityTopicDetail 读取话题详情、书友热读榜与首屏话题流。
func (s *Service) CommunityTopicDetail(topicID string) (*CommunityTopicDetailResult, error) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" {
		return nil, fmt.Errorf("topicId 不能为空")
	}
	cookie := account.GetCookieHeader()
	contentData, cerr := s.api.CommunityTopicContent(cookie, topicID)
	var descData map[string]any
	var derr error
	if cerr != nil {
		descData, derr = s.api.CommunityTopicDesc(cookie, topicID)
		if derr != nil {
			return nil, fmt.Errorf("加载话题详情失败：%s", safeErrText(cerr))
		}
	} else {
		descData, _ = s.api.CommunityTopicDesc(cookie, topicID)
	}
	topic, forumID := parseCommunityTopicDetail(contentData, descData)
	if topic == nil {
		return nil, fmt.Errorf("话题不存在或已被删除")
	}
	if topic.ID == "" {
		topic.ID = topicID
	}
	// 话题主体通常只给 forum_id，尽力补一次圈子信息
	if topic.Forum == nil && forumID != "" {
		if fd, ferr := s.api.CircleForumDetail(cookie, forumID); ferr == nil {
			if fm := mMap(fd["forum"]); fm != nil {
				topic.Forum = communityParseForum(fm)
			}
		}
	}
	rank := CommunityRankBooks{Show: false, Books: []CommunityBookCard{}}
	if rd, rerr := s.api.CommunityRankBook(cookie, topicID); rerr == nil && rd != nil {
		rank.Show = mBool(rd["show_rank_book"])
		rank.Books = parseCommunityBooks(rd["book_rank_list"])
	} else if contentData != nil {
		// 兜底：话题主体自带的榜单
		rank.Show = mBool(contentData["show_rank_book"])
		rank.Books = parseCommunityBooks(contentData["book_rank_list"])
	}
	if rank.Books == nil {
		rank.Books = []CommunityBookCard{}
	}
	s.rememberCommunityTopicMeta(topicID, communityTopicMeta{
		Title:        topic.Title,
		TopicType:    communityTopicTypeFromData(contentData, descData),
		CommentCount: topic.CommentCount,
	})
	feed, ferr := s.fetchCommunityTopicFeedHint(cookie, topicID, "1", 0, 20, "", communityTopicFeedHint{
		Kind:      topic.Kind,
		TagName:   topic.TagName,
		TopicType: topic.TopicType,
	})
	if ferr != nil || feed == nil {
		feed = &CommunityTopicFeedResult{
			Items:       []CommunityCard{},
			Cursor:      CommunityTopicCursor{},
			HasMore:     false,
			Total:       0,
			ActiveTagID: "1",
		}
	}
	if feed.Kind == "tag" && feed.Total == 0 && len(feed.Items) == 0 {
		feed.Related = s.relatedTopicCards(topic.TagName, topicID)
	}
	return &CommunityTopicDetailResult{
		Topic:     *topic,
		RankBooks: rank,
		Feed:      *feed,
	}, nil
}

// communityTextExtsText 拼接 text_exts 中的真实文本（评论富文本正文常落在这里，text 为空）。
func communityTextExtsText(v any) string {
	arr := mSlice(v)
	if len(arr) == 0 {
		return ""
	}
	parts := []string{}
	for _, it := range arr {
		var piece string
		switch t := it.(type) {
		case string:
			piece = t
		default:
			m := mMap(it)
			if m == nil {
				continue
			}
			piece = mFirst(mStr(m["text"]), mStr(m["content"]), mStr(m["pure_text"]), mStr(m["title"]))
		}
		piece = strings.TrimSpace(piece)
		if piece != "" {
			parts = append(parts, piece)
		}
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

// communityCommentTextAndImages 从评论字典中提取正文与图片（text/rich_content/content/text_exts）。
func communityCommentTextAndImages(c map[string]any) (title, text string, images []string) {
	images = []string{}
	if c == nil {
		return "", "", images
	}
	t1, x1, _, i1 := mContent(c["text"])
	title, text = t1, x1
	for _, u := range i1 {
		images = appendUnique(images, u)
	}
	if text == "" {
		if x := communityTextExtsText(c["text_exts"]); x != "" {
			text = x
		}
	}
	if text == "" && title == "" {
		t2, x2, _, i2 := mContent(c["rich_content"])
		title = t2
		text = x2
		for _, u := range i2 {
			images = appendUnique(images, u)
		}
	}
	if text == "" && title == "" && c["content"] != nil {
		t3, x3, _, i3 := mContent(c["content"])
		title, text = t3, x3
		for _, u := range i3 {
			images = appendUnique(images, u)
		}
	}
	if text == "" {
		text = strings.TrimSpace(mStr(c["pure_content"]))
	}
	for _, k := range []string{"image_data", "image_url", "expand_image_url", "images"} {
		for _, u := range mStringList(c[k]) {
			images = appendUnique(images, u)
		}
	}
	return title, strings.TrimSpace(text), images
}

func communityCardFromNovelComment(c map[string]any) CommunityCard {
	empty := CommunityCard{Type: "post", Images: []string{}, Tags: []string{}, Books: []CommunityBookCard{}}
	if c == nil {
		return empty
	}
	title, text, cover, images := mContent(c["text"])
	if text == "" && title == "" {
		t2, x2, c2, i2 := mContent(c["rich_content"])
		if x2 != "" || t2 != "" {
			title, text, cover, images = t2, x2, firstNonEmpty(cover, c2), i2
		}
	}
	if text == "" && title == "" && c["content"] != nil {
		t3, x3, c3, i3 := mContent(c["content"])
		title, text, cover, images = t3, x3, firstNonEmpty(cover, c3), i3
	}
	textExts := communityTextExtsText(c["text_exts"])
	if text == "" {
		text = textExts
	}
	ti := mMap(c["topic_info"])
	if title == "" {
		title = mFirst(mStr(c["title"]), mStr(ti["topic_title"]))
	}
	if text == "" {
		text = mStr(c["pure_content"])
	}
	allImages := []string{}
	for _, s := range images {
		allImages = appendUnique(allImages, s)
	}
	for _, k := range []string{"image_data", "image_url", "expand_image_url", "images"} {
		for _, s := range mStringList(c[k]) {
			allImages = appendUnique(allImages, s)
		}
	}
	authorName, authorAvatar := mUserInfo(c, "user_info", "author_info", "author")
	if cover == "" && len(allImages) > 0 {
		cover = allImages[0]
	}
	if cover == "" {
		cover = mHTTPURL(mCoverURL(c["topic_cover"]), mStr(ti["topic_cover"]))
	}
	schema := mFirst(mStr(c["post_schema"]), mStr(c["comment_schema"]), mStr(ti["topic_schema"]))
	forumID := mFirst(mStr(c["forum_id"]), mStr(ti["forum_id"]))
	return CommunityCard{
		Type:         "post",
		Kind:         "comment",
		ID:           mFirst(mStr(c["comment_id"]), mStr(c["commentId"]), mStr(c["id"])),
		GroupID:      mFirst(mStr(c["group_id"]), mStr(c["groupId"]), mStr(ti["topic_id"]), mStr(ti["id"])),
		ServiceID:    mInt(c["service_id"]),
		BookID:       mStr(c["book_id"]),
		Title:        title,
		Text:         text,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Cover:        cover,
		Images:       allImages,
		ReplyCount:   mInt(mFirstAny(c["reply_count"], c["reply_cnt"])),
		DiggCount:    mInt(mFirstAny(c["digg_count"], c["digg_cnt"])),
		CollectCount: mInt(mFirstAny(c["favorite_cnt"], c["favorite_count"], c["collect_count"])),
		Time:         mSeconds(mFirstAny(c["create_timestamp"], c["create_time"])),
		Tags:         communityTagList(c["topic_tags"], ti["server_topic_tags"], c["tags"]),
		Books:        parseCommunityBooks(c["book_info"], c["book_info_list"], c["relate_info_list"]),
		ForumID:      forumID,
		Schema:       schema,
		URL:          schema,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func normalizeCommunityTopicCommentPage(data map[string]any, tagID string, reqOffset int64, inSession string) *CommunityTopicFeedResult {
	out := &CommunityTopicFeedResult{
		Items:       []CommunityCard{},
		ActiveTagID: tagID,
		Cursor:      CommunityTopicCursor{Offset: reqOffset, SessionID: inSession, NextOffset: reqOffset},
	}
	if data == nil {
		return out
	}
	arr := mSlice(data["comment"])
	if arr == nil {
		arr = mSlice(data["comments"])
	}
	for _, it := range arr {
		if m := mMap(it); m != nil {
			out.Items = append(out.Items, communityCardFromNovelComment(m))
		}
	}
	upstreamMore := mBool(data["has_more"])
	next := mInt(data["next_offset"])
	respSession := mFirst(mStr(data["session_id"]), inSession)
	total := mInt(data["comment_cnt"])
	if total == 0 && len(out.Items) > 0 {
		total = int64(len(out.Items))
	}
	out.Total = total
	if len(out.Items) == 0 {
		out.HasMore = false
		out.Cursor = CommunityTopicCursor{Offset: reqOffset, SessionID: respSession, NextOffset: reqOffset}
		return out
	}
	if next == 0 {
		next = reqOffset + int64(len(out.Items))
	}
	if upstreamMore && next != 0 && next != reqOffset {
		out.HasMore = true
	} else {
		out.HasMore = false
	}
	out.Cursor = CommunityTopicCursor{Offset: next, SessionID: respSession, NextOffset: next}
	return out
}

func communityCardFromTopicTagItem(it map[string]any) (CommunityCard, bool) {
	if it == nil {
		return CommunityCard{}, false
	}
	if post := mMap(it["post_data"]); post != nil {
		return communityCardFromPost(post), true
	}
	if comment := mMap(it["comment"]); comment != nil {
		return communityCardFromNovelComment(comment), true
	}
	if topic := mMap(it["topic"]); topic != nil {
		return communityCardFromTopicSearch(topic, ""), true
	}
	if forum := mMap(it["forum"]); forum != nil {
		return communityCardFromForumSearch(forum, ""), true
	}
	return CommunityCard{}, false
}

// normalizeCommunityTopicTagPage 解析 POST /reading/ugc/topic_tag/list 的 TopicMixedData。
// 上游结构：{data: [CompatiableData...], has_more, offset: {offset:N,...}, session_id, topic}。
// 注意不能按封面过滤整条帖子：封面为空/占位的帖子仍照常保留。
func normalizeCommunityTopicTagPage(data map[string]any, tagID string, reqOffset int64, inSession string) *CommunityTopicFeedResult {
	out := &CommunityTopicFeedResult{
		Items:       []CommunityCard{},
		ActiveTagID: tagID,
		Cursor:      CommunityTopicCursor{Offset: reqOffset, SessionID: inSession, NextOffset: reqOffset},
	}
	if data == nil {
		return out
	}
	for _, it := range mSlice(data["data"]) {
		m := mMap(it)
		if m == nil {
			continue
		}
		if card, ok := communityCardFromTopicTagItem(m); ok {
			out.Items = append(out.Items, card)
		}
	}
	out.Total = mInt(data["comment_cnt"])
	if out.Total == 0 {
		out.Total = mInt(data["total"])
	}
	respSession := mFirst(mStr(data["session_id"]), inSession)
	if len(out.Items) == 0 {
		out.HasMore = false
		out.Cursor = CommunityTopicCursor{Offset: reqOffset, SessionID: respSession, NextOffset: reqOffset}
		return out
	}
	next := int64(0)
	if offMap := mMap(data["offset"]); offMap != nil {
		next = mInt(offMap["offset"])
		if next == 0 {
			next = mInt(offMap["post_next_offset"])
		}
	}
	if next == 0 {
		next = reqOffset + int64(len(out.Items))
	}
	if mBool(data["has_more"]) && next > reqOffset {
		out.HasMore = true
	} else {
		out.HasMore = false
	}
	out.Cursor = CommunityTopicCursor{Offset: next, SessionID: respSession, NextOffset: next}
	return out
}

type communityTopicFeedHint struct {
	Kind      string
	TagName   string
	TopicType int64
}

func (s *Service) fetchCommunityTopicFeed(cookie, topicID, tagID string, offset int64, count int, sessionID string) (*CommunityTopicFeedResult, error) {
	return s.fetchCommunityTopicFeedHint(cookie, topicID, tagID, offset, count, sessionID, communityTopicFeedHint{})
}

func (s *Service) fetchCommunityTopicFeedHint(cookie, topicID, tagID string, offset int64, count int, sessionID string, hint communityTopicFeedHint) (*CommunityTopicFeedResult, error) {
	tagID = strings.TrimSpace(tagID)
	if tagID == "" {
		tagID = "1"
	}
	sortOrder := "create_time"
	if tagID == "1" {
		sortOrder = "smart_hot"
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	meta := s.resolveCommunityTopicMeta(cookie, topicID)
	topicType := meta.TopicType
	if hint.TopicType > 0 {
		topicType = hint.TopicType
	}
	tagName := strings.TrimSpace(hint.TagName)
	if tagName == "" && topicType == communityTopicTypeTagTopic {
		tagName = strings.TrimSpace(meta.Title)
	}
	isTag := topicType == communityTopicTypeTagTopic || hint.Kind == "tag"
	if isTag {
		if tagName == "" {
			tagName = strings.TrimSpace(meta.Title)
		}
		data, err := s.api.CommunityTopicTagList(cookie, appapi.CommunityTopicTagListReq{
			TopicID:     topicID,
			TagTopicTag: tagName,
			Sort:        sortOrder,
			Offset:      offset,
			Count:       count,
			SessionID:   strings.TrimSpace(sessionID),
		})
		if err != nil {
			return nil, fmt.Errorf("加载话题内容失败：%s", safeErrText(err))
		}
		out := normalizeCommunityTopicTagPage(data, tagID, offset, strings.TrimSpace(sessionID))
		out.Kind = "tag"
		out.TagName = tagName
		if out.Total == 0 && meta.CommentCount > 0 {
			out.Total = meta.CommentCount
		}
		return out, nil
	}
	data, err := s.api.CommunityTopicComments(cookie, appapi.CommunityTopicCommentReq{
		TopicID:   topicID,
		TagID:     tagID,
		Sort:      sortOrder,
		Offset:    offset,
		Count:     count,
		SessionID: strings.TrimSpace(sessionID),
	})
	if err != nil {
		return nil, fmt.Errorf("加载话题内容失败：%s", safeErrText(err))
	}
	out := normalizeCommunityTopicCommentPage(data, tagID, offset, strings.TrimSpace(sessionID))
	out.Kind = "topic"
	return out, nil
}

// relatedTopicCards 仅在标签话题上游无帖时，返回真实搜索到的相关话题（不伪造帖子/讨论数）。
func (s *Service) relatedTopicCards(tagName, excludeID string) []CommunityCard {
	tagName = strings.TrimSpace(tagName)
	if tagName == "" {
		return nil
	}
	search := s.CommunitySearch(tagName, 0, 12)
	out := []CommunityCard{}
	seen := map[string]bool{}
	for _, it := range search.Items {
		if it.Type != "topic" && it.Kind != "tag" {
			continue
		}
		key := it.ID
		if key == "" {
			key = it.Title
		}
		if key == "" || key == strings.TrimSpace(excludeID) || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, it)
		if len(out) >= 6 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CommunityTopicFeed 读取话题下评论/帖子流（支持 tagId/offset/sessionId 翻页）。
func (s *Service) CommunityTopicFeed(topicID, tagID string, offset int64, count int, sessionID string) (*CommunityTopicFeedResult, error) {
	return s.CommunityTopicFeedWithHints(topicID, tagID, offset, count, sessionID, "", "", 0)
}

// CommunityTopicFeedWithHints 允许调用方显式携带详情类型（topic/tag）与标签词，
// 避免普通讨论帖(topic_type=9)、TagTopic(topic_type=16) 与 hashtag 标签卡走错接口。
func (s *Service) CommunityTopicFeedWithHints(topicID, tagID string, offset int64, count int, sessionID, kind, tagName string, topicType int64) (*CommunityTopicFeedResult, error) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" {
		return nil, fmt.Errorf("topicId 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	out, err := s.fetchCommunityTopicFeedHint(account.GetCookieHeader(), topicID, tagID, offset, count, strings.TrimSpace(sessionID), communityTopicFeedHint{
		Kind:      strings.TrimSpace(kind),
		TagName:   strings.TrimSpace(tagName),
		TopicType: topicType,
	})
	if err != nil {
		return nil, err
	}
	if out != nil && out.Kind == "tag" && offset == 0 && out.Total == 0 && len(out.Items) == 0 {
		out.Related = s.relatedTopicCards(out.TagName, topicID)
	}
	return out, nil
}

// ---- 社区热搜榜（未确认接口，探测失败时明确降级） ----

func communityUnavailableHotSearch() CommunityHotSearchResult {
	return CommunityHotSearchResult{
		Available:  false,
		Items:      []CommunityHotSearchItem{},
		UpdateDate: "",
		Message:    "社区热搜榜接口待确认",
	}
}

func communityHotSearchList(payload map[string]any) []any {
	if payload == nil {
		return nil
	}
	out := []any{}
	addList := func(v any) {
		switch t := v.(type) {
		case []any:
			out = append(out, t...)
		case map[string]any:
			for _, k := range []string{"list", "data", "items", "search_tag_data"} {
				if arr := mSlice(t[k]); len(arr) > 0 {
					out = append(out, arr...)
				}
			}
		}
	}
	addList(payload["data"])
	addList(payload["search_tag_data"])
	addList(payload["searchTagData"])
	return out
}

// CommunityHotSearch 尝试探测社区热搜榜；拿不到真实榜单时返回 available=false。
func (s *Service) CommunityHotSearch() CommunityHotSearchResult {
	payload, err := s.api.CommunityHotSearch(account.GetCookieHeader())
	if err != nil || payload == nil {
		return communityUnavailableHotSearch()
	}
	return normalizeCommunityHotSearch(payload)
}

// normalizeCommunityHotSearch 解析真实社区热搜榜（search/rank_list show_type=164）。
// 仅识别 extra.type=community_hot_query_board 或 show_type=164 且带 topic_data 的真实榜单；
// 泛书热搜或缺失字段保持空/0，不伪造。
func normalizeCommunityHotSearch(payload map[string]any) CommunityHotSearchResult {
	fallback := communityUnavailableHotSearch()
	if payload == nil {
		return fallback
	}
	var board map[string]any
	for _, raw := range mSlice(payload["data"]) {
		cm := mMap(raw)
		if cm == nil {
			continue
		}
		extra := mMap(cm["extra"])
		isCommunity := strings.TrimSpace(mStr(extra["type"])) == "community_hot_query_board"
		if !isCommunity && mInt(cm["show_type"]) == 164 && len(mSlice(cm["topic_data"])) > 0 {
			isCommunity = true
		}
		if isCommunity && len(mSlice(cm["topic_data"])) > 0 {
			board = cm
			break
		}
	}
	if board == nil {
		return fallback
	}
	extra := mMap(board["extra"])
	updateDate := strings.TrimSpace(mStr(extra["update_text"]))
	updateDate = strings.TrimSpace(strings.TrimPrefix(updateDate, "榜单更新于"))
	items := []CommunityHotSearchItem{}
	for i, raw := range mSlice(board["topic_data"]) {
		td := mMap(raw)
		if td == nil {
			continue
		}
		desc := mMap(td["topic_desc"])
		title := mFirst(mStr(td["title"]), mStr(desc["topic_title"]), mStr(desc["title"]))
		if title == "" {
			continue
		}
		isOfficial := mBool(mFirstAny(desc["is_operation_insert"], desc["isOperationInsert"]))
		heat := strings.TrimSpace(mStr(td["heat_text"]))
		if heat == "官方活动" {
			heat = ""
		}
		description := ""
		if isOfficial {
			description = mStr(desc["card_tips"])
		}
		schema := mFirst(mStr(td["url"]), mStr(desc["topic_schema"]), mStr(desc["schema"]))
		cover := mFirst(mStr(td["picture"]), mStr(desc["topic_cover"]))
		hq, htab, hsrc, hsource := parseHotWordSchema(schema)
		items = append(items, CommunityHotSearchItem{
			Rank:         i + 1,
			Title:        title,
			Description:  description,
			HeatValue:    heat,
			DiscussCount: mInt(desc["comment_count"]),
			IsOfficial:   isOfficial,
			IsHot:        mBool(mFirstAny(td["is_hot"], desc["is_hot_topic"])),
			Label:        mStr(td["label"]),
			Schema:       schema,
			URL:          schema,
			TopicID:      mStr(desc["topic_id"]),
			Cover:        cover,
			Query:        hq,
			TabType:      htab,
			SearchSource: hsrc,
			Source:       hsource,
		})
		if len(items) >= 50 {
			break
		}
	}
	if len(items) == 0 {
		return fallback
	}
	return CommunityHotSearchResult{
		Available:  true,
		Kind:       "community",
		Items:      items,
		UpdateDate: updateDate,
		Message:    "",
	}
}

// ---- 搜索框轮播词 ----

func communityCueList(payload map[string]any) []any {
	if payload == nil {
		return nil
	}
	out := []any{}
	add := func(v any) {
		if arr := mSlice(v); len(arr) > 0 {
			out = append(out, arr...)
		}
	}
	add(payload["data_v1"])
	add(payload["dataV1"])
	if data := mMap(payload["data"]); data != nil {
		add(data["data_v1"])
		add(data["dataV1"])
		add(data["words"])
		add(data["list"])
	} else {
		add(payload["data"])
	}
	return out
}

// CommunitySearchCue 拉取社区广场搜索框轮播词；失败返回空数组。
func (s *Service) CommunitySearchCue(login bool) CommunitySearchCueResult {
	out := CommunitySearchCueResult{Cues: []string{}, RotateIntervalMs: 0}
	payload, err := s.api.CommunitySearchCue(account.GetCookieHeader(), login)
	if err != nil || payload == nil {
		return out
	}
	out.RotateIntervalMs = mInt(mFirstAny(payload["rotate_interval_ms"], payload["rotateIntervalMs"]))
	if data := mMap(payload["data"]); data != nil && out.RotateIntervalMs == 0 {
		out.RotateIntervalMs = mInt(mFirstAny(data["rotate_interval_ms"], data["rotateIntervalMs"]))
	}
	seen := map[string]bool{}
	for _, raw := range communityCueList(payload) {
		var text string
		switch t := raw.(type) {
		case string:
			text = strings.TrimSpace(t)
		case map[string]any:
			text = mFirst(
				mStr(t["text"]), mStr(t["display_text"]), mStr(t["display_text_v2"]),
				mStr(t["displayText"]), mStr(t["displayTextV2"]), mStr(t["word"]),
			)
		}
		text = strings.TrimSpace(text)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out.Cues = append(out.Cues, text)
		if len(out.Cues) >= 30 {
			break
		}
	}
	return out
}

// ---- 社区搜索 ----

func communityCardFromForumSearch(forum map[string]any, hlText string) CommunityCard {
	if forum == nil {
		return CommunityCard{}
	}
	id := mFirst(mStr(forum["forum_id"]), mStr(forum["id"]), mStr(forum["relative_id"]))
	title := mFirst(mStr(forum["title"]), mStr(forum["forum_name"]), mStr(forum["name"]), hlText)
	text := mFirst(mStr(forum["desc"]), mStr(forum["description"]), mStr(forum["intro"]), mStr(forum["summary"]))
	cover := mRealCoverURL(mCoverURL(forum["cover"]), mStr(forum["cover"]), mStr(forum["cover_url"]), mStr(forum["icon"]))
	author := mFirst(mStr(forum["author_name"]), mStr(forum["authorName"]))
	schema := mStr(forum["schema"])
	url := mFirst(mStr(forum["url"]), mStr(forum["jump_url"]), schema)
	card := CommunityCard{
		Type:       "forum",
		Kind:       "forum",
		ID:         id,
		Title:      title,
		Text:       text,
		AuthorName: author,
		Cover:      cover,
		ReplyCount: mInt(mFirstAny(forum["post_count"], forum["total_count"])),
		ForumID:    id,
		ForumTitle: title,
		Schema:     schema,
		URL:        url,
	}
	if ui := mMap(forum["user_info"]); ui != nil {
		card.AuthorName = mFirst(card.AuthorName, mStr(ui["nickname"]), mStr(ui["name"]))
		card.AuthorAvatar = mHTTPURL(mCoverURL(ui["avatar"]), mStr(ui["avatar"]), mStr(ui["avatar_url"]))
	}
	return card
}

// communityTopicPlainText 过滤编辑器空 skeleton/原始 JSON 文本，保留真实纯文本。
// 典型脏数据：{"materials":[],"skeleton":{"data":"","type":"html"}}。
func communityTopicPlainText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, `{"materials"`) || strings.HasPrefix(lower, `{"skeleton"`) {
		return ""
	}
	if strings.HasPrefix(s, "{") {
		if m := mParseJSONMap(s); m != nil {
			sk := mMap(m["skeleton"])
			if sk != nil && strings.TrimSpace(mStr(sk["data"])) == "" && len(mSlice(m["materials"])) == 0 {
				return ""
			}
		}
	}
	return s
}

func communityCardFromTopicSearch(topic map[string]any, hlText string) CommunityCard {
	if topic == nil {
		return CommunityCard{}
	}
	id := mFirst(mStr(topic["topic_id"]), mStr(topic["id"]))
	title := mFirst(mStr(topic["title"]), mStr(topic["topic_title"]), hlText)
	text := communityTopicPlainText(mFirst(mStr(topic["desc"]), mStr(topic["description"]), mStr(topic["pure_content"]), mStr(topic["topic_content"]), mStr(topic["summary"])))
	if text == "" && topic["content"] != nil {
		_, ct, _, _ := mContent(topic["content"])
		text = communityTopicPlainText(ct)
	}
	cover := mRealCoverURL(mCoverURL(topic["topic_cover"]), mStr(topic["topic_cover"]), mStr(topic["cover"]), mStr(topic["rectangle_cover_url"]))
	schema := mFirst(mStr(topic["topic_schema"]), mStr(topic["schema"]), mStr(topic["url"]))
	postCount := mFirstInt64(mFirstAny(topic["post_count"], topic["postCount"], topic["topic_post_count"]), communityPostCountFromSuffix(topic["user_suffix_text"]))
	topicType := mInt(topic["topic_type"])
	if topicType == 0 {
		topicType = mInt(topic["topicType"])
	}
	tagName := mStr(topic["tag_topic_tag"])
	kind := "topic"
	if topicType == communityTopicTypeTagTopic || tagName != "" {
		kind = "tag"
		if tagName == "" {
			tagName = title
		}
	}
	card := CommunityCard{
		Type:         "topic",
		Kind:         kind,
		TopicType:    topicType,
		TagName:      tagName,
		ID:           id,
		Title:        title,
		Text:         text,
		AuthorName:   mFirst(mStr(topic["author_name"]), mStr(topic["authorName"])),
		Cover:        cover,
		ReplyCount:   mInt(mFirstAny(topic["comment_count"], topic["post_count"])),
		DiggCount:    mInt(mFirstAny(topic["digg_count"], topic["diggCount"])),
		CollectCount: mInt(mFirstAny(topic["favorite_count"], topic["favoriteCount"])),
		PostCount:    postCount,
		DiscussCount: mInt(mFirstAny(topic["comment_count"], topic["discuss_count"], topic["discussCount"])),
		Time:         mSeconds(mFirstAny(topic["create_time"], topic["createTime"])),
		Tags:         communityTagList(topic["tags"], topic["topic_tags"], topic["tag_topic_tag"], topic["server_topic_tags"], topic["highlight_tags"]),
		Books:        parseCommunityBooks(mFirstAny(topic["book_rank_list"], topic["book_list"], topic["book_card"])),
		Schema:       schema,
		URL:          schema,
	}
	if fm := mMap(topic["forum"]); fm != nil {
		if f := communityParseForum(fm); f != nil {
			card.ForumID = f.ID
			card.ForumTitle = f.Title
		}
	}
	if card.Tags == nil {
		card.Tags = []string{}
	}
	if card.Books == nil {
		card.Books = []CommunityBookCard{}
	}
	return card
}

func communityCardFromSearchItem(item map[string]any) CommunityCard {
	if item == nil {
		return CommunityCard{}
	}
	hl := mMap(item["search_high_light"])
	hlText := mFirst(mStr(hl["text"]), mStr(hl["rich_text"]))
	if post := mMap(item["post"]); post != nil {
		return communityCardFromPost(post)
	}
	if post := mMap(item["post_data"]); post != nil {
		return communityCardFromPost(post)
	}
	if topic := mMap(item["topic"]); topic != nil {
		return communityCardFromTopicSearch(topic, hlText)
	}
	if forum := mMap(item["forum"]); forum != nil {
		return communityCardFromForumSearch(forum, hlText)
	}
	if mStr(item["post_id"]) != "" {
		return communityCardFromPost(item)
	}
	if mStr(item["topic_id"]) != "" {
		return communityCardFromTopicSearch(item, hlText)
	}
	return CommunityCard{}
}

// normalizeCommunitySearch 解析 /reading/ugc/search/v 的 data。
func normalizeCommunitySearch(data map[string]any, query string, offset int64) CommunitySearchResult {
	out := CommunitySearchResult{Query: query, Items: []CommunityCard{}, HasMore: false, NextOffset: 0}
	if data == nil {
		out.Message = "社区搜索暂不可用"
		return out
	}
	collector := &communityFeedCollector{}
	for _, raw := range mSlice(data["data_list"]) {
		if m := mMap(raw); m != nil {
			collector.addCard(communityCardFromSearchItem(m))
		}
	}
	if collector.items != nil {
		out.Items = collector.items
	}
	out.HasMore = mBool(data["has_more"])
	out.NextOffset = mInt(mFirstAny(data["next_offset"], data["nextOffset"]))
	if out.NextOffset < 0 {
		out.NextOffset = 0
	}
	if out.HasMore && out.NextOffset <= offset {
		out.HasMore = false
	}
	return out
}

// CommunitySearch 搜索社区话题/帖子；真实链路无结果时回落旧圈子搜索并注明。
func (s *Service) CommunitySearch(query string, offset int64, limit int) CommunitySearchResult {
	query = strings.TrimSpace(query)
	out := CommunitySearchResult{Query: query, Items: []CommunityCard{}, HasMore: false, NextOffset: 0}
	if query == "" {
		out.Message = "搜索关键词不能为空"
		return out
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	cookie := account.GetCookieHeader()
	// 真实社区话题搜索：POST /reading/ugc/search/v:version/ relative_type=6 source_type=15。
	if data, err := s.api.CommunitySearch(cookie, appapi.CommunitySearchReq{
		Query: query, Offset: offset, Limit: limit, RelativeType: 6, SourceType: 15,
	}); err == nil && data != nil {
		res := normalizeCommunitySearch(data, query, offset)
		if len(res.Items) > 0 {
			return res
		}
	}
	// 兜底：旧圈子搜索（不传 relative_type）。
	if data, err := s.api.CommunitySearch(cookie, appapi.CommunitySearchReq{
		Query: query, Offset: offset, Limit: limit,
	}); err == nil && data != nil {
		res := normalizeCommunitySearch(data, query, offset)
		if len(res.Items) > 0 {
			res.Message = "已回退为圈子搜索结果"
			return res
		}
	}
	out.Message = "社区搜索暂不可用"
	return out
}

// 保证 encoding/json 在仅解析 map 的场景也被引用（UseNumber 兼容）
var _ = json.Number("")

// communityAuthorID 从帖子/评论的作者结构里取真实 userId（base_info/user_id 或 user_id）。
func communityAuthorID(p map[string]any) string {
	if p == nil {
		return ""
	}
	for _, key := range []string{"user_info", "author_info", "author", "user"} {
		u := mMap(p[key])
		if u == nil {
			continue
		}
		if id := mFirst(mStr(u["user_id"]), mStr(u["userId"]), mStr(u["uid"])); id != "" {
			return id
		}
		if base := mMap(u["base_info"]); base != nil {
			if id := mFirst(mStr(base["user_id"]), mStr(base["userId"]), mStr(base["uid"])); id != "" {
				return id
			}
		}
	}
	return mFirst(mStr(p["user_id"]), mStr(p["author_id"]), mStr(p["userId"]))
}

// parseHotWordSchema 从热搜跳转 schema 解析 APP 的搜索词与搜索上下文。
func parseHotWordSchema(schema string) (query string, tabType int, searchSource string, source int) {
	schema = strings.TrimSpace(schema)
	if schema == "" {
		return
	}
	i := strings.Index(schema, "?")
	if i < 0 {
		return
	}
	q, err := url.ParseQuery(schema[i+1:])
	if err != nil {
		return
	}
	query = strings.TrimSpace(q.Get("directQueryWord"))
	if query == "" {
		query = strings.TrimSpace(q.Get("query"))
	}
	if v := strings.TrimSpace(q.Get("directTabType")); v != "" {
		if n, nerr := strconv.Atoi(v); nerr == nil {
			tabType = n
		}
	}
	searchSource = strings.TrimSpace(q.Get("search_source"))
	if v := strings.TrimSpace(q.Get("source")); v != "" {
		if n, nerr := strconv.Atoi(v); nerr == nil {
			source = n
		}
	}
	return
}

// CommunitySearchWithOptions 在社区搜索基础上补充 APP 热搜上下文（source/searchSource/tabType）。
func (s *Service) CommunitySearchWithOptions(query string, offset int64, limit int, source, searchSource string, tabType int) CommunitySearchResult {
	res := s.CommunitySearch(query, offset, limit)
	res.Source = "community"
	res.SearchSource = strings.TrimSpace(searchSource)
	res.TabType = tabType
	return res
}
