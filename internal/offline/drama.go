package offline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"fanqie-go/internal/fcutil"
)

const dramaManifestName = "_drama-index.json"

// DramaMeta 是一条短剧分集与剧集的对应关系。分集文件落在
// data/drama/<videoId>.mp4，manifest 只记它属于哪部剧，离线列表按 seriesId 聚合。
type DramaMeta struct {
	SeriesID     string `json:"seriesId"`
	Title        string `json:"title,omitempty"`
	Cover        string `json:"cover,omitempty"`
	EpisodeCount int    `json:"episodeCount,omitempty"`
	Index        int    `json:"index,omitempty"`
}

type dramaManifest map[string]DramaMeta

// DramaItem 是一部短剧的离线聚合结果，只统计磁盘上真实存在的 mp4。
type DramaItem struct {
	SeriesID     string `json:"seriesId"`
	Title        string `json:"title"`
	Cover        string `json:"cover,omitempty"`
	EpisodeCount int    `json:"episodeCount"`
	Cached       int    `json:"cached"`
	Bytes        int64  `json:"bytes"`
	UpdatedAt    int64  `json:"updatedAt"`
}

func (d DramaItem) Item() Item {
	return Item{
		BookID:    d.SeriesID,
		Title:     d.Title,
		Total:     d.EpisodeCount,
		Done:      d.Cached,
		State:     StateDone,
		Cover:     d.Cover,
		Chapters:  d.EpisodeCount,
		Cached:    d.Cached,
		Drama:     true,
		SeriesID:  d.SeriesID,
		Episodes:  d.EpisodeCount,
		Bytes:     d.Bytes,
		UpdatedAt: d.UpdatedAt,
	}
}

var (
	dramaManifestMu     sync.Mutex
	dramaManifestLoaded bool
	dramaManifestCache  = map[string]DramaMeta{}
)

func dramaDir() string {
	return filepath.Join(fcutil.DataDir(), "drama")
}

func dramaManifestPath() string {
	return filepath.Join(dramaDir(), dramaManifestName)
}

func validDramaFileID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && id != "." && id != ".." &&
		filepath.Base(id) == id && !strings.ContainsAny(id, `/\`)
}

func loadDramaManifestLocked() {
	if dramaManifestLoaded {
		return
	}
	dramaManifestLoaded = true
	if dramaManifestCache == nil {
		dramaManifestCache = map[string]DramaMeta{}
	}
	text, err := os.ReadFile(dramaManifestPath())
	if err != nil {
		return
	}
	var manifest dramaManifest
	if err := json.Unmarshal(text, &manifest); err != nil || manifest == nil {
		// 兼容早期按 {episodes:{...}} 包一层的文件。
		var wrapped struct {
			Episodes map[string]DramaMeta `json:"episodes"`
		}
		if err := json.Unmarshal(text, &wrapped); err != nil {
			return
		}
		manifest = wrapped.Episodes
	}
	for videoID, meta := range manifest {
		videoID = strings.TrimSpace(videoID)
		meta.SeriesID = strings.TrimSpace(meta.SeriesID)
		if !validDramaFileID(videoID) || meta.SeriesID == "" {
			continue
		}
		dramaManifestCache[videoID] = meta
	}
}

// RecordDramaEpisode 记录一集属于哪部短剧，整份 manifest 原子替换落盘。
func RecordDramaEpisode(videoID string, meta DramaMeta) error {
	videoID = strings.TrimSpace(videoID)
	meta.SeriesID = strings.TrimSpace(meta.SeriesID)
	if !validDramaFileID(videoID) {
		return errors.New("videoId 不合法")
	}
	if !validDramaFileID(meta.SeriesID) {
		return errors.New("seriesId 不合法")
	}
	if meta.EpisodeCount < 0 {
		meta.EpisodeCount = 0
	}
	if meta.Index < 0 {
		meta.Index = 0
	}

	dramaManifestMu.Lock()
	defer dramaManifestMu.Unlock()
	loadDramaManifestLocked()
	if old, ok := dramaManifestCache[videoID]; ok && old == meta {
		return nil
	}
	dramaManifestCache[videoID] = meta
	return writeDramaManifestLocked()
}

// RecordDramaEpisodes 批量记录一部短剧的分集映射，整份 manifest 只原子写一次。
func RecordDramaEpisodes(episodes map[string]DramaMeta) error {
	clean := make(map[string]DramaMeta, len(episodes))
	for videoID, meta := range episodes {
		videoID = strings.TrimSpace(videoID)
		meta.SeriesID = strings.TrimSpace(meta.SeriesID)
		if !validDramaFileID(videoID) {
			return errors.New("videoId 不合法")
		}
		if !validDramaFileID(meta.SeriesID) {
			return errors.New("seriesId 不合法")
		}
		if meta.EpisodeCount < 0 {
			meta.EpisodeCount = 0
		}
		if meta.Index < 0 {
			meta.Index = 0
		}
		clean[videoID] = meta
	}
	if len(clean) == 0 {
		return nil
	}

	dramaManifestMu.Lock()
	defer dramaManifestMu.Unlock()
	loadDramaManifestLocked()
	changed := false
	for videoID, meta := range clean {
		if old, ok := dramaManifestCache[videoID]; ok && old == meta {
			continue
		}
		dramaManifestCache[videoID] = meta
		changed = true
	}
	if !changed {
		return nil
	}
	return writeDramaManifestLocked()
}

func writeDramaManifestLocked() error {
	if err := os.MkdirAll(dramaDir(), 0o755); err != nil {
		return err
	}
	text, err := json.MarshalIndent(dramaManifestCache, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dramaDir(), ".drama-index-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(text); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dramaManifestPath()); err != nil {
		return err
	}
	keep = true
	return nil
}

func mappedDramaEpisodes() map[string]DramaMeta {
	out := catalogDramaEpisodes()
	dramaManifestMu.Lock()
	loadDramaManifestLocked()
	for videoID, meta := range dramaManifestCache {
		out[videoID] = meta
	}
	dramaManifestMu.Unlock()
	return out
}

// DramaSeriesID 返回一集已知的归属短剧，供新缓存按剧分目录。
func DramaSeriesID(videoID string) string {
	videoID = strings.TrimSpace(videoID)
	if !validDramaFileID(videoID) {
		return ""
	}
	meta, ok := mappedDramaEpisodes()[videoID]
	if !ok {
		return ""
	}
	return strings.TrimSpace(meta.SeriesID)
}

func catalogDramaEpisodes() map[string]DramaMeta {
	out := map[string]DramaMeta{}
	for _, catalog := range CatalogFiles() {
		text, err := os.ReadFile(catalog.Path)
		if err != nil {
			continue
		}
		var snapshot catalogSnapshot
		if err := json.Unmarshal(text, &snapshot); err != nil {
			continue
		}
		fallbackID := catalog.BookID
		seriesID, ok := catalogDramaSeries(snapshot.Book, snapshot.Chapters, fallbackID)
		if !ok {
			continue
		}
		meta := catalogDramaMeta(snapshot.Book, snapshot.Chapters, seriesID)
		for i, raw := range snapshot.Chapters {
			chapter, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			videoID := strings.TrimSpace(fcutil.StrOf(chapter["id"]))
			if !validDramaFileID(videoID) {
				continue
			}
			episode := meta
			episode.Index = int(fcutil.Num(chapter["index"])) + 1
			if episode.Index <= 0 {
				episode.Index = i + 1
			}
			out[videoID] = episode
		}
	}
	return out
}

func catalogDramaSeries(book map[string]any, chapters []any, fallbackID string) (string, bool) {
	seriesID := strings.TrimSpace(fcutil.StrOf(book["seriesId"]))
	explicit := fcutil.Truthy(book["drama"]) || seriesID != ""
	if !explicit {
		if fcutil.Num(book["wordCount"]) != 0 {
			return "", false
		}
		latest := strings.TrimSpace(fcutil.StrOf(book["latestChapter"]))
		if !strings.HasSuffix(latest, "集") || !catalogChaptersLookLikeEpisodes(chapters) {
			return "", false
		}
	}
	if seriesID == "" {
		seriesID = strings.TrimSpace(fcutil.StrOf(book["id"]))
	}
	if seriesID == "" {
		seriesID = fallbackID
	}
	if !validDramaFileID(seriesID) {
		return "", false
	}
	return seriesID, true
}

func catalogChaptersLookLikeEpisodes(chapters []any) bool {
	total, hits := 0, 0
	for _, raw := range chapters {
		chapter, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		title := strings.TrimSpace(fcutil.StrOf(chapter["title"]))
		if title == "" {
			continue
		}
		total++
		if strings.Contains(title, "集") && (strings.Contains(title, "第") || strings.HasSuffix(title, "集")) {
			hits++
		}
	}
	return total > 0 && hits*2 >= total
}

func catalogDramaMeta(book map[string]any, chapters []any, seriesID string) DramaMeta {
	meta := DramaMeta{
		SeriesID: seriesID,
		Title:    strings.TrimSpace(fcutil.StrOf(book["title"])),
		Cover:    strings.TrimSpace(fcutil.StrOf(book["cover"])),
	}
	meta.EpisodeCount = int(fcutil.Num(book["episodeCount"]))
	if meta.EpisodeCount <= 0 {
		meta.EpisodeCount = len(chapters)
	}
	return meta
}

// DramaList 按 seriesId 聚合磁盘上的短剧 mp4。只有至少存在一个真实文件时才返回。
func DramaList() []DramaItem {
	mappings := mappedDramaEpisodes()
	if len(mappings) == 0 {
		return []DramaItem{}
	}

	type aggregate struct {
		title        string
		cover        string
		episodeCount int
		episodes     int
		bytes        int64
		updatedAt    int64
	}
	bySeries := map[string]*aggregate{}

	_ = filepath.WalkDir(dramaDir(), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".part.mp4") {
			return nil
		}
		videoID := strings.TrimSuffix(name, filepath.Ext(name))
		if !validDramaFileID(videoID) {
			return nil
		}
		meta, ok := mappings[videoID]
		if !ok || meta.SeriesID == "" {
			parentDir := filepath.Dir(path)
			parent := filepath.Base(parentDir)
			if parentDir != filepath.Clean(dramaDir()) && parent != "_items" && validDramaFileID(parent) {
				meta = DramaMeta{SeriesID: parent}
			} else {
				return nil
			}
		}
		info, err := entry.Info()
		if err != nil || info.Size() <= 0 {
			return nil
		}
		item := bySeries[meta.SeriesID]
		if item == nil {
			item = &aggregate{}
			bySeries[meta.SeriesID] = item
		}
		if item.title == "" && meta.Title != "" {
			item.title = meta.Title
		}
		if item.cover == "" && meta.Cover != "" {
			item.cover = meta.Cover
		}
		if meta.EpisodeCount > item.episodeCount {
			item.episodeCount = meta.EpisodeCount
		}
		item.episodes++
		item.bytes += info.Size()
		if updated := info.ModTime().UnixMilli(); updated > item.updatedAt {
			item.updatedAt = updated
		}
		return nil
	})

	out := make([]DramaItem, 0, len(bySeries))
	for seriesID, item := range bySeries {
		episodeCount := item.episodeCount
		if episodeCount < item.episodes {
			episodeCount = item.episodes
		}
		title := item.title
		if title == "" {
			title = seriesID
		}
		out = append(out, DramaItem{
			SeriesID:     seriesID,
			Title:        title,
			Cover:        item.cover,
			EpisodeCount: episodeCount,
			Cached:       item.episodes,
			Bytes:        item.bytes,
			UpdatedAt:    item.updatedAt,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].SeriesID < out[j].SeriesID
	})
	return out
}

func removeDramaSeries(seriesID string) (bool, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return false, nil
	}
	if !validDramaFileID(seriesID) {
		return false, errors.New("seriesId 不合法")
	}
	mapped := mappedDramaEpisodes()
	videoIDs := make([]string, 0)
	for videoID, meta := range mapped {
		if meta.SeriesID == seriesID {
			videoIDs = append(videoIDs, videoID)
		}
	}
	if len(videoIDs) == 0 {
		return false, removeDramaSeriesDir(seriesID)
	}

	var firstErr error
	for _, videoID := range videoIDs {
		for _, path := range []string{
			filepath.Join(dramaDir(), videoID+".mp4"),
			filepath.Join(dramaDir(), videoID+".part.mp4"),
			filepath.Join(dramaDir(), "_items", videoID+".mp4"),
			filepath.Join(dramaDir(), "_items", videoID+".part.mp4"),
			filepath.Join(dramaDir(), seriesID, videoID+".mp4"),
			filepath.Join(dramaDir(), seriesID, videoID+".part.mp4"),
		} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := removeDramaSeriesDir(seriesID); err != nil && firstErr == nil {
		firstErr = err
	}

	dramaManifestMu.Lock()
	loadDramaManifestLocked()
	changed := false
	for videoID, meta := range dramaManifestCache {
		if meta.SeriesID == seriesID {
			delete(dramaManifestCache, videoID)
			changed = true
		}
	}
	if changed {
		if err := writeDramaManifestLocked(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	dramaManifestMu.Unlock()
	return true, firstErr
}

func removeDramaSeriesDir(seriesID string) error {
	dir := filepath.Join(dramaDir(), seriesID)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
