package service

import (
	"fmt"

	"fanqie-go/internal/account"
)

// CircleSyncResult 是 circleSync 的返回结构：当前账号已加入/同步的圈子。
type CircleSyncResult struct {
	Items   []CircleInfo `json:"items"`
	Cursor  string       `json:"cursor"`
	HasMore bool         `json:"hasMore"`
	Total   int64        `json:"total"`
}

// parseSubscribedCircles 从 forum/square 的 cell_data["2"]（我订阅的）提取已加入圈子。
func parseSubscribedCircles(data map[string]any) []CircleInfo {
	if data == nil {
		return []CircleInfo{}
	}
	cellData := mMap(data["cell_data"])
	if cellData == nil {
		return []CircleInfo{}
	}
	cells := mSlice(cellData["2"])
	entries := make([]any, 0)
	for _, raw := range cells {
		cm := mMap(raw)
		if cm == nil {
			continue
		}
		entries = append(entries, mSlice(cm["data"])...)
	}
	if len(entries) == 0 && len(cells) > 0 {
		// 少数返回形态直接把圈子对象放在 cell_data["2"] 里。
		if first := mMap(cells[0]); first != nil && first["forum"] != nil {
			entries = cells
		}
	}
	return normalizeCircleEntries(entries)
}

func circleSubscribedPage(square map[string]any, cursor string, limit int64) (circles []CircleInfo, nextCursor string, hasMore bool, total int64) {
	all := parseSubscribedCircles(square)
	total = int64(len(all))
	var cur circleListCursor
	if cursor != "" && !decodeCircleCursor(cursor, &cur) {
		cur = circleListCursor{}
	}
	if cur.Offset < 0 {
		cur.Offset = 0
	}
	start := cur.Offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	circles = all[start:end]
	hasMore = end < total
	if hasMore {
		nextCursor = encodeCircleCursor(circleListCursor{Offset: end})
	}
	return
}

// CircleSync 拉取当前账号已订阅/同步的圈子列表（APP 书架-圈子 tab 数据源）。
func (s *Service) CircleSync(cursor string, limit int) (*CircleSyncResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	square, err := s.api.CircleForumSquare(account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("加载已同步圈子失败: %w", err)
	}
	circles, next, hasMore, total := circleSubscribedPage(square, cursor, int64(limit))
	return &CircleSyncResult{Items: circles, Cursor: next, HasMore: hasMore, Total: total}, nil
}
