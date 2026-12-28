package appapi

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// CircleOffset 是圈子混合 feed 的分页偏移对象（与上游 CompatiableOffset 对齐）。
type CircleOffset struct {
	SelfOffset        int64 `json:"self_offset"`
	BookNextOffset    int64 `json:"book_next_offset"`
	PostNextOffset    int64 `json:"post_next_offset"`
	TopicNextOffset   int64 `json:"topic_next_offset"`
	CommentNextOffset int64 `json:"comment_next_offset"`
}

// CircleForumSquare 读取圈子发现页（全部圈子）。
func (a *AppApi) CircleForumSquare(cookie string) (map[string]any, error) {
	return a.plazaGetJSON("/reading/ugc/forum/square/v:version/", nil, cookie)
}

// CircleForumSquareCell 读取圈子发现页某个分类 cell 的更多圈子。
func (a *AppApi) CircleForumSquareCell(cookie string, tabType int, cellID int64, cellName, sessionID string, offset, limit int64) (map[string]any, error) {
	if tabType <= 0 {
		tabType = 1 // HForumTabType.AllForum
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	body := map[string]any{
		"tab_type": tabType,
		"cell_name": map[string]any{
			"cell_id": cellID,
			"name":    cellName,
		},
		"offset": offset,
		"limit":  limit,
	}
	if sessionID != "" {
		body["session_id"] = sessionID
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return a.plazaPostJSON("/reading/ugc/forum/square_cell/v:version/", raw, cookie)
}

// CircleForumDetail 读取圈子信息。
func (a *AppApi) CircleForumDetail(cookie, forumID string) (map[string]any, error) {
	forumID = strings.TrimSpace(forumID)
	if forumID == "" {
		return nil, fmt.Errorf("缺少圈子 ID")
	}
	return a.plazaGetJSON("/reading/ugc/forum/detail/v:version/", [][2]string{
		{"forum_id", forumID},
		{"source_type", strconv.Itoa(21)}, // SourcePageType.CategoryForumPage
		{"last_enter_time", "0"},
		{"query_gender", "0"},
	}, cookie)
}

// CircleForumMixed 读取圈子内的混合内容 feed（支持推荐/最热/最新与翻页）。
func (a *AppApi) CircleForumMixed(cookie, forumID string, tabType int, offset CircleOffset, sessionID string, limit int) (map[string]any, error) {
	forumID = strings.TrimSpace(forumID)
	if forumID == "" {
		return nil, fmt.Errorf("缺少圈子 ID")
	}
	if tabType <= 0 {
		tabType = 8 // TabType.Recommend
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	body := map[string]any{
		"forum_id":    forumID,
		"count":       limit,
		"tab_type":    tabType,
		"source_type": 1,
		"offset":      offset,
	}
	if strings.TrimSpace(sessionID) != "" {
		body["session_id"] = strings.TrimSpace(sessionID)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return a.plazaPostJSON("/reading/ugc/forum/get_mixed/v:version/", raw, cookie)
}
