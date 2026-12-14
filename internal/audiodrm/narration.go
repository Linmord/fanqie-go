package audiodrm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// NarrationEntry 记录正文章和有声章的关系。离线时只要有声文件还在，
// AudioNarration 就能不经过上游直接恢复播放地址。
type NarrationEntry struct {
	BookID      string `json:"bookId"`
	ItemID      string `json:"itemId"`
	ABookID     string `json:"abookId"`
	AudioItemID string `json:"audioItemId"`
	Points      []any  `json:"points,omitempty"`
	UpdatedAt   int64  `json:"updatedAt"`
}

var (
	narrMu     sync.Mutex
	narrLoaded bool
	narrPath   string
	narrations = map[string]NarrationEntry{}
)

func narrationKey(bookID, itemID, abookID string) string {
	return strings.TrimSpace(bookID) + "/" + strings.TrimSpace(itemID) + "/" + strings.TrimSpace(abookID)
}

func narrationFile() string {
	return filepath.Join(Dir(), "narration-map.json")
}

// loadNarrationsLocked 惰性读取；数据目录迁移后按新路径重新加载。
func loadNarrationsLocked() {
	path := narrationFile()
	if narrLoaded && narrPath == path {
		return
	}
	narrLoaded = true
	narrPath = path
	narrations = map[string]NarrationEntry{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = json.Unmarshal(raw, &narrations)
	if narrations == nil {
		narrations = map[string]NarrationEntry{}
	}
}

// RememberNarration 保存正文章到有声章的映射；points 用于断网时继续做逐段定位。
func RememberNarration(bookID, itemID, abookID, audioItemID string, points any) error {
	key := narrationKey(bookID, itemID, abookID)
	if key == "//" || strings.TrimSpace(audioItemID) == "" {
		return nil
	}
	entry := NarrationEntry{
		BookID:      strings.TrimSpace(bookID),
		ItemID:      strings.TrimSpace(itemID),
		ABookID:     strings.TrimSpace(abookID),
		AudioItemID: strings.TrimSpace(audioItemID),
		UpdatedAt:   time.Now().Unix(),
	}
	if points != nil {
		if raw, err := json.Marshal(points); err == nil {
			_ = json.Unmarshal(raw, &entry.Points)
		}
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}

	narrMu.Lock()
	defer narrMu.Unlock()
	loadNarrationsLocked()
	narrations[key] = entry
	raw, err := json.Marshal(narrations)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(Dir(), "narration-map-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, narrationFile()); err != nil {
		_ = os.Remove(narrationFile())
		if err := os.Rename(tmpName, narrationFile()); err != nil {
			return err
		}
	}
	return nil
}

// CachedNarration 只在映射存在且实际音频成品仍有效时命中。
func CachedNarration(bookID, itemID, abookID string) (NarrationEntry, bool) {
	entry, ok := NarrationMapping(bookID, itemID, abookID)
	if !ok || entry.AudioItemID == "" {
		return NarrationEntry{}, false
	}
	if _, hit := Cached(entry.AudioItemID, "0"); !hit {
		return NarrationEntry{}, false
	}
	return entry, true
}

// NarrationMapping 只返回已记录的正文章 → 有声章映射，不要求音频文件仍在。
func NarrationMapping(bookID, itemID, abookID string) (NarrationEntry, bool) {
	narrMu.Lock()
	loadNarrationsLocked()
	entry, ok := narrations[narrationKey(bookID, itemID, abookID)]
	narrMu.Unlock()
	return entry, ok
}
