package fcutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MigrateLayout 把旧版平铺缓存整理到按书、章节、剧集和内容哈希分组的目录。
// 只移动当前已知的旧文件，不递归扫描或搬迁已有子目录；可重复执行。
func MigrateLayout() error {
	chapterBooks := layoutChapterBooks()
	var migrateErrors []error
	record := func(err error) {
		if err != nil {
			migrateErrors = append(migrateErrors, err)
		}
	}

	record(migrateLayoutOffline())
	record(migrateLayoutChapters(chapterBooks))
	record(migrateLayoutAudio())
	record(migrateLayoutDrama())
	record(migrateLayoutImages())
	return errors.Join(migrateErrors...)
}

func validLayoutID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id &&
		!strings.ContainsAny(id, `/\`) && !strings.ContainsRune(id, 0)
}

func isLayoutTemporaryName(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, ".part") || strings.Contains(lower, ".tmp") ||
		strings.HasSuffix(lower, ".enc") || strings.HasSuffix(lower, ".es") ||
		strings.HasSuffix(lower, ".h266") || strings.HasSuffix(lower, ".aac")
}

func layoutReadJSON(path string, target any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func layoutChapterBooks() map[string]string {
	out := map[string]string{}
	offlineRoot := OfflineDir()
	addRecord := func(bookID string, raw []byte) {
		var record struct {
			BookID     string   `json:"bookId"`
			ChapterIDs []string `json:"chapterIds"`
		}
		if json.Unmarshal(raw, &record) != nil {
			return
		}
		if !validLayoutID(bookID) {
			bookID = record.BookID
		}
		if !validLayoutID(bookID) {
			return
		}
		for _, chapterID := range record.ChapterIDs {
			if validLayoutID(chapterID) {
				out[chapterID] = bookID
			}
		}
	}

	if entries, err := os.ReadDir(offlineRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			path := filepath.Join(offlineRoot, entry.Name())
			if raw, err := os.ReadFile(path); err == nil {
				addRecord(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())), raw)
			}
		}
		for _, entry := range entries {
			if !entry.IsDir() || !validLayoutID(entry.Name()) {
				continue
			}
			path := filepath.Join(offlineRoot, entry.Name(), "index.json")
			if raw, err := os.ReadFile(path); err == nil {
				addRecord(entry.Name(), raw)
			}
		}
	}

	addCatalog := func(bookID, path string) {
		var snapshot struct {
			Chapters []struct {
				ID     string `json:"id"`
				BookID string `json:"bookId"`
			} `json:"chapters"`
		}
		if layoutReadJSON(path, &snapshot) != nil || !validLayoutID(bookID) {
			return
		}
		for _, chapter := range snapshot.Chapters {
			chapterID := strings.TrimSpace(chapter.ID)
			if validLayoutID(chapterID) {
				out[chapterID] = bookID
			}
		}
	}

	catalogRoot := filepath.Join(offlineRoot, "catalog")
	if entries, err := os.ReadDir(catalogRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			bookID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			addCatalog(bookID, filepath.Join(catalogRoot, entry.Name()))
		}
	}
	if entries, err := os.ReadDir(offlineRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && validLayoutID(entry.Name()) {
				addCatalog(entry.Name(), filepath.Join(offlineRoot, entry.Name(), "catalog.json"))
			}
		}
	}
	return out
}

func migrateLayoutChapters(chapterBooks map[string]string) error {
	root := ChapterCacheDir()
	var moveErrors []error
	move := func(sourcePath, chapterID string) {
		bookID := chapterBooks[chapterID]
		var destination string
		if validLayoutID(bookID) {
			destination = filepath.Join(root, bookID, chapterID+".json")
		} else {
			destination = filepath.Join(root, "_items", chapterID, chapterID+".json")
		}
		if err := moveLayoutFile(sourcePath, destination); err != nil {
			moveErrors = append(moveErrors, err)
		}
	}

	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			chapterID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if validLayoutID(chapterID) {
				move(filepath.Join(root, entry.Name()), chapterID)
			}
		}
		for _, group := range []string{"_items", "_unassigned"} {
			groupRoot := filepath.Join(root, group)
			groupEntries, err := os.ReadDir(groupRoot)
			if err != nil {
				continue
			}
			for _, entry := range groupEntries {
				if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
					continue
				}
				chapterID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
				if validLayoutID(chapterID) {
					move(filepath.Join(groupRoot, entry.Name()), chapterID)
				}
			}
			removeEmptyLayoutDir(groupRoot)
		}
	}
	return errors.Join(moveErrors...)
}

func migrateLayoutAudio() error {
	root := filepath.Join(DataDir(), "audio")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var moveErrors []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if isLayoutTemporaryName(name) {
			continue
		}
		if !strings.HasSuffix(lower, ".ogg") && !strings.HasSuffix(lower, ".m4a") {
			continue
		}
		itemID, _, ok := strings.Cut(name, "-")
		if !ok || !validLayoutID(itemID) {
			continue
		}
		destination := filepath.Join(root, itemID, name)
		if err := moveLayoutFile(filepath.Join(root, name), destination); err != nil {
			moveErrors = append(moveErrors, err)
		}
	}
	return errors.Join(moveErrors...)
}

func migrateLayoutDrama() error {
	root := filepath.Join(DataDir(), "drama")
	seriesByVideo := map[string]string{}
	var manifest map[string]struct {
		SeriesID string `json:"seriesId"`
	}
	if layoutReadJSON(filepath.Join(root, "_drama-index.json"), &manifest) == nil {
		for videoID, meta := range manifest {
			if validLayoutID(videoID) && validLayoutID(meta.SeriesID) {
				seriesByVideo[videoID] = meta.SeriesID
			}
		}
	}

	var moveErrors []error
	move := func(sourcePath, name string) {
		if isLayoutTemporaryName(name) {
			return
		}
		videoID, _, _ := strings.Cut(name, ".")
		if !validLayoutID(videoID) {
			return
		}
		groupID := seriesByVideo[videoID]
		if groupID == "" {
			groupID = "_items"
		}
		destinationDir := filepath.Join(root, groupID)
		if groupID == "_items" {
			destinationDir = filepath.Join(destinationDir, videoID)
		}
		if err := moveLayoutFile(sourcePath, filepath.Join(destinationDir, name)); err != nil {
			moveErrors = append(moveErrors, err)
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == "_drama-index.json" || strings.HasPrefix(entry.Name(), ".drama-index-") {
			continue
		}
		move(filepath.Join(root, entry.Name()), entry.Name())
	}
	legacyItems := filepath.Join(root, "_items")
	if itemEntries, err := os.ReadDir(legacyItems); err == nil {
		for _, entry := range itemEntries {
			if !entry.IsDir() {
				move(filepath.Join(legacyItems, entry.Name()), entry.Name())
			}
		}
		removeEmptyLayoutDir(legacyItems)
	}
	return errors.Join(moveErrors...)
}

func migrateLayoutOffline() error {
	root := OfflineDir()
	var moveErrors []error
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			bookID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if !validLayoutID(bookID) {
				continue
			}
			source := filepath.Join(root, entry.Name())
			destination := filepath.Join(root, bookID, "index.json")
			if err := moveLayoutFile(source, destination); err != nil {
				moveErrors = append(moveErrors, err)
			}
		}
	}

	catalogRoot := filepath.Join(root, "catalog")
	if entries, err := os.ReadDir(catalogRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				continue
			}
			bookID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if !validLayoutID(bookID) {
				continue
			}
			source := filepath.Join(catalogRoot, entry.Name())
			destination := filepath.Join(root, bookID, "catalog.json")
			if err := moveLayoutFile(source, destination); err != nil {
				moveErrors = append(moveErrors, err)
			}
		}
		removeEmptyLayoutDir(catalogRoot)
	}

	coverRoot := filepath.Join(root, "covers")
	if entries, err := os.ReadDir(coverRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".img") {
				continue
			}
			bookID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if !validLayoutID(bookID) {
				continue
			}
			source := filepath.Join(coverRoot, entry.Name())
			destination := filepath.Join(root, bookID, "cover.img")
			if err := moveLayoutFile(source, destination); err != nil {
				moveErrors = append(moveErrors, err)
			}
		}
		removeEmptyLayoutDir(coverRoot)
	}
	return errors.Join(moveErrors...)
}

func migrateLayoutImages() error {
	root := filepath.Join(OfflineDir(), "images")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var moveErrors []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".img") && !strings.HasSuffix(lower, ".meta") {
			continue
		}
		md5 := strings.TrimSuffix(strings.TrimSuffix(name, filepath.Ext(name)), ".tmp")
		if !validLayoutID(md5) || len(md5) < 2 {
			continue
		}
		destination := filepath.Join(root, strings.ToLower(md5[:2]), name)
		if err := moveLayoutFile(filepath.Join(root, name), destination); err != nil {
			moveErrors = append(moveErrors, err)
		}
	}
	return errors.Join(moveErrors...)
}

func moveLayoutFile(sourcePath, destinationPath string) error {
	if sourcePath == destinationPath {
		return nil
	}
	sourceInfo, err := os.Lstat(sourcePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取缓存 %s: %w", sourcePath, err)
	}
	if !sourceInfo.Mode().IsRegular() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(destinationPath), 0o755); err != nil {
		return fmt.Errorf("创建缓存目录 %s: %w", filepath.Dir(destinationPath), err)
	}
	if destinationInfo, statErr := os.Stat(destinationPath); statErr == nil {
		if destinationInfo.IsDir() || destinationInfo.Size() != sourceInfo.Size() {
			return fmt.Errorf("缓存目标已存在且内容可能不同，保留源文件 %s", sourcePath)
		}
		if err := os.Remove(sourcePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理重复缓存 %s: %w", sourcePath, err)
		}
		return nil
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("检查缓存目标 %s: %w", destinationPath, statErr)
	}
	if err := os.Rename(sourcePath, destinationPath); err != nil {
		return fmt.Errorf("移动缓存 %s → %s: %w", sourcePath, destinationPath, err)
	}
	return nil
}

func removeEmptyLayoutDir(path string) {
	_ = os.Remove(path)
}
