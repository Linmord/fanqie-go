package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"fanqie-go/internal/audiodrm"
	"fanqie-go/internal/service"
)

type audioCacheQuery struct {
	BookID     string
	ChapterIDs []string
	ToneID     string
	KeepItemID string
	Direct     bool
}

type audioCacheKey struct {
	ChapterID string
	ItemID    string
}

func parseAudioCacheTone(tone string) (narrator bool, abookID string, cacheTone string, err error) {
	tone = strings.TrimSpace(tone)
	if rest, ok := strings.CutPrefix(tone, "abook:"); ok {
		if !audiodrm.ValidID(rest) {
			return false, "", "", errors.New("主播音色 id 不合法")
		}
		return true, rest, "0", nil
	}
	if !audiodrm.ValidID(tone) {
		return false, "", "", errors.New("音色 id 不合法")
	}
	return false, "", tone, nil
}

func audioCacheStrings(p map[string]any, keys ...string) []string {
	for _, key := range keys {
		v, ok := p[key]
		if !ok || v == nil {
			continue
		}
		switch value := v.(type) {
		case []string:
			return value
		case []any:
			out := make([]string, 0, len(value))
			for _, item := range value {
				out = append(out, strings.TrimSpace(fmt.Sprint(item)))
			}
			return out
		case string:
			return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' })
		}
	}
	return nil
}

func readAudioCacheQuery(svc *service.Service, p map[string]any) (audioCacheQuery, error) {
	q := audioCacheQuery{
		BookID:     pickS(p, "bookId", "book_id"),
		ChapterIDs: audioCacheStrings(p, "chapterIds", "chapter_ids", "chapters"),
		ToneID:     pickS(p, "toneId", "tone_id", "tone"),
		KeepItemID: pickS(p, "keepItemId", "keep_item_id", "keep"),
		Direct:     pickB(p, "direct") || strings.EqualFold(pickS(p, "scope"), "episodes"),
	}
	if _, _, _, err := parseAudioCacheTone(q.ToneID); err != nil {
		return q, err
	}
	if len(q.ChapterIDs) == 0 && q.BookID != "" {
		ids, err := chapterIDs(svc, q.BookID)
		if err != nil {
			return q, err
		}
		q.ChapterIDs = ids
	}
	seen := make(map[string]bool, len(q.ChapterIDs))
	ids := make([]string, 0, len(q.ChapterIDs))
	for _, id := range q.ChapterIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if !audiodrm.ValidID(id) {
			return q, errors.New("章节 id 不合法")
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return q, errors.New("缺少章节 id")
	}
	if q.KeepItemID != "" && !audiodrm.ValidID(q.KeepItemID) {
		return q, errors.New("当前播放章节 id 不合法")
	}
	q.ChapterIDs = ids
	return q, nil
}

func resolveAudioCacheKeys(svc *service.Service, q audioCacheQuery) ([]audioCacheKey, string, error) {
	narrator, abookID, cacheTone, err := parseAudioCacheTone(q.ToneID)
	if err != nil {
		return nil, "", err
	}
	if !narrator {
		keys := make([]audioCacheKey, 0, len(q.ChapterIDs))
		for _, chapterID := range q.ChapterIDs {
			keys = append(keys, audioCacheKey{ChapterID: chapterID, ItemID: chapterID})
		}
		return keys, cacheTone, nil
	}
	if q.Direct {
		keys := make([]audioCacheKey, 0, len(q.ChapterIDs))
		for _, itemID := range q.ChapterIDs {
			keys = append(keys, audioCacheKey{ChapterID: itemID, ItemID: itemID})
		}
		return keys, cacheTone, nil
	}
	mapping := make(map[string]string, len(q.ChapterIDs))
	var missing []string
	for _, chapterID := range q.ChapterIDs {
		if entry, ok := audiodrm.NarrationMapping(q.BookID, chapterID, abookID); ok && entry.AudioItemID != "" {
			mapping[chapterID] = entry.AudioItemID
		} else {
			missing = append(missing, chapterID)
		}
	}
	if len(missing) > 0 {
		resolved, err := svc.NarrationAudioItemIDs(q.BookID, missing, abookID)
		if err != nil && len(mapping) == 0 {
			return nil, "", err
		}
		for chapterID, audioItemID := range resolved {
			mapping[chapterID] = audioItemID
		}
	}
	keys := make([]audioCacheKey, 0, len(q.ChapterIDs))
	for _, chapterID := range q.ChapterIDs {
		keys = append(keys, audioCacheKey{ChapterID: chapterID, ItemID: mapping[chapterID]})
	}
	return keys, cacheTone, nil
}

func audioCacheStats(svc *service.Service, p map[string]any) (any, error) {
	q, err := readAudioCacheQuery(svc, p)
	if err != nil {
		return nil, err
	}
	keys, cacheTone, err := resolveAudioCacheKeys(svc, q)
	if err != nil {
		return nil, err
	}
	itemIDs := make([]string, 0, len(keys))
	for _, key := range keys {
		if key.ItemID != "" {
			itemIDs = append(itemIDs, key.ItemID)
		}
	}
	files := audiodrm.CacheStats(itemIDs, cacheTone)
	byID := make(map[string]audiodrm.CacheFile, len(files))
	for _, file := range files {
		byID[file.ItemID] = file
	}
	items := make([]map[string]any, 0, len(keys))
	cached := 0
	var bytes int64
	for _, key := range keys {
		file, ok := byID[key.ItemID]
		exists := ok && file.Exists
		if exists {
			cached++
		}
		if ok {
			bytes += file.Bytes
		}
		items = append(items, map[string]any{
			"chapterId": key.ChapterID,
			"exists":    exists,
			"bytes":     file.Bytes,
		})
	}
	return map[string]any{
		"bookId": q.BookID,
		"toneId": q.ToneID,
		"total":  len(items),
		"cached": cached,
		"bytes":  bytes,
		"items":  items,
	}, nil
}

func audioCacheClear(svc *service.Service, p map[string]any) (any, error) {
	q, err := readAudioCacheQuery(svc, p)
	if err != nil {
		return nil, err
	}
	keys, cacheTone, err := resolveAudioCacheKeys(svc, q)
	if err != nil {
		return nil, err
	}
	itemIDs := make([]string, 0, len(keys))
	skippedToChapters := make(map[string][]string, len(keys))
	keepItemID := ""
	for _, key := range keys {
		if key.ItemID == "" {
			continue
		}
		itemIDs = append(itemIDs, key.ItemID)
		skippedToChapters[key.ItemID] = append(skippedToChapters[key.ItemID], key.ChapterID)
		if key.ChapterID == q.KeepItemID {
			keepItemID = key.ItemID
		}
	}
	removed, bytes, skipped, err := audiodrm.ClearCache(itemIDs, cacheTone, keepItemID)
	if err != nil {
		return nil, err
	}
	skippedChapters := make([]string, 0, len(skipped))
	for _, itemID := range skipped {
		skippedChapters = append(skippedChapters, skippedToChapters[itemID]...)
	}
	return map[string]any{
		"bookId":  q.BookID,
		"toneId":  q.ToneID,
		"removed": removed,
		"bytes":   bytes,
		"skipped": skippedChapters,
	}, nil
}

func audioCacheParams(r *http.Request) (map[string]any, error) {
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		return map[string]any{
			"bookId":     q.Get("bookId"),
			"chapterIds": q.Get("chapters"),
			"toneId":     q.Get("tone"),
			"keepItemId": q.Get("keep"),
			"direct":     q.Get("direct"),
			"scope":      q.Get("scope"),
		}, nil
	}
	if r.Method != http.MethodPost {
		return nil, errors.New("只支持 GET 或 POST")
	}
	defer r.Body.Close()
	var p map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&p); err != nil {
		return nil, errors.New("请求体不是合法 JSON")
	}
	return p, nil
}

func writeAudioCacheJSON(w http.ResponseWriter, status int, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(value)
}

func (g *gateway) handleAudioCacheStats() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := audioCacheParams(r)
		if err != nil {
			writeAudioCacheJSON(w, http.StatusBadRequest, nil, err)
			return
		}
		value, err := audioCacheStats(g.svc, p)
		if err != nil {
			writeAudioCacheJSON(w, http.StatusBadRequest, nil, err)
			return
		}
		writeAudioCacheJSON(w, http.StatusOK, value, nil)
	}
}

func (g *gateway) handleAudioCacheClear(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requestTokenValid(r, token) {
			writeAudioCacheJSON(w, http.StatusForbidden, nil, errors.New("token 无效"))
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeAudioCacheJSON(w, http.StatusMethodNotAllowed, nil, errors.New("只支持 POST"))
			return
		}
		p, err := audioCacheParams(r)
		if err != nil {
			writeAudioCacheJSON(w, http.StatusBadRequest, nil, err)
			return
		}
		value, err := audioCacheClear(g.svc, p)
		if err != nil {
			writeAudioCacheJSON(w, http.StatusInternalServerError, nil, err)
			return
		}
		writeAudioCacheJSON(w, http.StatusOK, value, nil)
	}
}
