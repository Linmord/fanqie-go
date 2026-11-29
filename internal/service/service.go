// Package service 汇集番茄的业务动作，供 MCP 与 WebSocket 两条适配层共用。
// 这里只做参数归一与结果整形，不感知传输格式；凭据一律不出现在返回值里。
package service

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/store"
	"fanqie-go/internal/webapi"
)

// Service 持有可复用的客户端实例（appapi 内部有节流与设备状态，必须复用同一份）。
type Service struct {
	api *appapi.AppApi
}

// New 创建业务门面。
func New() *Service { return &Service{api: appapi.New()} }

// BookList 兼容两种形状：裸数组，以及 {books:[...]} 包装。
func BookList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		if arr, ok := t["books"].([]any); ok {
			return arr
		}
	}
	return nil
}

// Search 搜索书籍，优先走 App 接口；网页端已不再服务端渲染搜索结果，仅作兜底。
func (s *Service) Search(query string) (any, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("query 不能为空")
	}
	v, err := s.api.SearchBooks(q)
	if err == nil {
		if books := BookList(v); len(books) > 0 {
			return map[string]any{"source": "app", "count": len(books), "books": books}, nil
		}
	}
	web, _ := webapi.Search(q, 0)
	return map[string]any{
		"source": "web",
		"result": web,
		"note":   "APP 搜索未命中，以下是网页端兜底结果",
	}, nil
}

// BookDetail 取书籍详情。
func (s *Service) BookDetail(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	v, err := webapi.GetBookDetail(id)
	if err != nil {
		return nil, fmt.Errorf("取详情失败: %w", err)
	}
	if v == nil {
		return nil, errors.New("未取到该书详情，请确认 book_id")
	}
	return v, nil
}

// 目录分页默认值与上限。
const (
	DefaultChapterLimit = 100
	MaxChapterLimit     = 1000
)

// Chapters 取章节目录并分页：长书可达数百章，整份返回会撑爆客户端上下文。
func (s *Service) Chapters(bookID string, offset, limit int) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	v, err := webapi.GetChapters(id)
	if err != nil {
		return nil, fmt.Errorf("取目录失败: %w", err)
	}
	all := BookList(v)
	if len(all) == 0 {
		return nil, errors.New("目录为空，请确认 book_id")
	}
	if limit <= 0 {
		limit = DefaultChapterLimit
	}
	if limit > MaxChapterLimit {
		limit = MaxChapterLimit
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	out := map[string]any{
		"total":    len(all),
		"offset":   offset,
		"count":    end - offset,
		"chapters": all[offset:end],
	}
	if end < len(all) {
		out["note"] = fmt.Sprintf("还有 %d 章未返回，用 offset=%d 继续", len(all)-end, end)
	}
	return out, nil
}

// ChapterContent 取正文、解密并分段。para_idx 是段评定位用的原始 idx，没有时为 -1。
func (s *Service) ChapterContent(itemID, bookID string) (any, error) {
	iid := strings.TrimSpace(itemID)
	if iid == "" {
		return nil, errors.New("item_id 不能为空")
	}
	m, err := s.api.FetchChapters([]string{iid}, strings.TrimSpace(bookID), 2)
	if err != nil {
		return nil, fmt.Errorf("拉取正文失败: %w", err)
	}
	raw, ok := m[iid]
	if !ok {
		return nil, errors.New("服务器未返回该章节，可能是付费章或需要登录")
	}
	ch := appapi.ParseChapterXhtml(raw)
	if len(ch.Paragraphs) == 0 {
		return nil, errors.New("正文解析为空，章节可能不是正文结构")
	}
	return map[string]any{
		"item_id":    iid,
		"paragraphs": ch.Paragraphs,
		"para_idx":   ch.ParaIdx,
		"count":      len(ch.Paragraphs),
	}, nil
}

// Bookshelf 读取本地书架。
func (s *Service) Bookshelf() any { return store.GetBookshelf() }

// CloudShelf 读取番茄账号的云书架（需登录），只取书籍本身。
func (s *Service) CloudShelf() (any, error) {
	v, err := account.GetCloudShelf()
	if err != nil {
		return nil, err
	}
	items, _ := v.([]any)
	books := make([]any, 0, len(items))
	for _, it := range items {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := item["book"].(map[string]any); ok {
			books = append(books, b)
		}
	}
	// items 保留每本书的云端进度（lastReadChapterId / progress / updatedAt），首页的「继续阅读」要用
	return map[string]any{
		"source": "cloud",
		"count":  len(books),
		"books":  books,
		"items":  items,
	}, nil
}

// History 返回云端阅读历史（云书架 items 按 updatedAt 倒序）。APP 里的「历史书架」用的就是这份数据：
// 网关没有单独的历史接口，云书架 items 自带 progress / updatedAt，按最近阅读排序即可。
func (s *Service) History() (any, error) {
	v, err := account.GetCloudShelf()
	if err != nil {
		return nil, err
	}
	items, _ := v.([]any)
	out := make([]any, 0, len(items))
	for _, it := range items {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := item["book"].(map[string]any); ok {
			item["book"] = b
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return cloudUpdatedAt(out[i]) > cloudUpdatedAt(out[j])
	})
	return map[string]any{
		"source": "cloud",
		"count":  len(out),
		"items":  out,
	}, nil
}

func cloudUpdatedAt(item any) string {
	m, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	if v, ok := m["updatedAt"].(string); ok {
		return v
	}
	return ""
}

// AudioPlay 取某章某音色的音频地址（普通 HTTP 音频流，无需解密）。
func (s *Service) AudioPlay(itemID, toneID string) (any, error) {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(toneID) == "" {
		return nil, errors.New("item_id 与 tone_id 都不能为空")
	}
	v, err := s.api.AudioPlayInfo(strings.TrimSpace(itemID), strings.TrimSpace(toneID))
	if err != nil {
		return nil, fmt.Errorf("取音频地址失败: %w", err)
	}
	return v, nil
}

// AudioTimeline 取逐段朗读时间轴：[{start, end, para}]，单位毫秒，para 对应段落的 idx。
func (s *Service) AudioTimeline(bookID, itemID, toneID string) (any, error) {
	if strings.TrimSpace(itemID) == "" || strings.TrimSpace(toneID) == "" {
		return nil, errors.New("item_id 与 tone_id 都不能为空")
	}
	v, err := s.api.AudioTimepoints(strings.TrimSpace(bookID), strings.TrimSpace(itemID), strings.TrimSpace(toneID))
	if err != nil {
		return nil, fmt.Errorf("取朗读时间轴失败: %w", err)
	}
	return v, nil
}

// AudioTones 取听书音色列表。
func (s *Service) AudioTones(bookID string) (any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	v, err := s.api.AudioTones(id)
	if err != nil {
		return nil, fmt.Errorf("取音色失败: %w", err)
	}
	return v, nil
}
