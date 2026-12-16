package audiodrm

import (
	"fmt"
	"os"
	"path/filepath"
)

// CacheFile 是一章对应音频成品的真实落盘情况。
type CacheFile struct {
	ItemID string `json:"chapterId"`
	Exists bool   `json:"exists"`
	Bytes  int64  `json:"bytes"`
}

// CacheStats 逐章检查 Ogg/M4A 成品。它不改动文件，避免统计动作顺手删缓存。
func CacheStats(itemIDs []string, toneID string) []CacheFile {
	out := make([]CacheFile, 0, len(itemIDs))
	seen := make(map[string]bool, len(itemIDs))
	for _, itemID := range itemIDs {
		if seen[itemID] {
			continue
		}
		seen[itemID] = true
		entry := CacheFile{ItemID: itemID}
		for _, path := range cachePaths(itemID, toneID) {
			st, err := os.Stat(path)
			if err != nil || st.IsDir() {
				continue
			}
			entry.Bytes += st.Size()
			if st.Size() >= audioMinBytes {
				entry.Exists = true
			}
		}
		out = append(out, entry)
	}
	return out
}

// ClearCache 只删除给定章节在指定音色下的 v2 Ogg/M4A 成品。
// keepItemID 是正在播放的章；正在准备中的文件也会跳过。
func ClearCache(itemIDs []string, toneID, keepItemID string) (int, int64, []string, error) {
	seen := make(map[string]bool, len(itemIDs))
	skipped := make([]string, 0)
	removed := 0
	var freed int64
	for _, itemID := range itemIDs {
		if seen[itemID] {
			continue
		}
		seen[itemID] = true
		if itemID == keepItemID {
			skipped = append(skipped, itemID)
			continue
		}
		mu.Lock()
		_, busy := calls[itemID+"/"+toneID]
		if busy {
			mu.Unlock()
			skipped = append(skipped, itemID)
			continue
		}
		itemRemoved, itemFreed, err := removeCacheFiles(itemID, toneID)
		mu.Unlock()
		removed += itemRemoved
		freed += itemFreed
		if err != nil {
			return removed, freed, skipped, err
		}
	}
	return removed, freed, skipped, nil
}

func removeCacheFiles(itemID, toneID string) (int, int64, error) {
	removed := 0
	var freed int64
	for _, path := range cachePaths(itemID, toneID) {
		st, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, freed, fmt.Errorf("检查音频缓存 %s 失败: %w", path, err)
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return removed, freed, fmt.Errorf("删除音频缓存 %s 失败: %w", path, err)
		}
		if !st.IsDir() {
			removed++
			freed += st.Size()
		}
	}
	_ = os.Remove(filepath.Dir(PathOf(itemID, toneID)))
	return removed, freed, nil
}
