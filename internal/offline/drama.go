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

// DramaEpisodeMeta 是一集在离线映射里的视频 id 与集号。
type DramaEpisodeMeta struct {
	VideoID string
	Index   int
}

// DramaSeriesData 是一部剧在离线映射里的元信息与全部分集（不保证每集都有本地文件）。
type DramaSeriesData struct {
	SeriesID     string
	Title        string
	Cover        string
	EpisodeCount int
	Episodes     []DramaEpisodeMeta
}

// DramaSeriesEpisodes 按剧聚合离线映射（manifest + catalog 快照）里的全部分集。
// 只读本地映射，不访问网络；断网打开已下载短剧时用它重建分集表。
func DramaSeriesEpisodes(seriesID string) (DramaSeriesData, bool) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return DramaSeriesData{}, false
	}
	mappings := mappedDramaEpisodes()
	out := DramaSeriesData{SeriesID: seriesID}
	for videoID, meta := range mappings {
		if strings.TrimSpace(meta.SeriesID) != seriesID {
			continue
		}
		videoID = strings.TrimSpace(videoID)
		if !validDramaFileID(videoID) {
			continue
		}
		if out.Title == "" {
			out.Title = strings.TrimSpace(meta.Title)
		}
		if out.Cover == "" {
			out.Cover = strings.TrimSpace(meta.Cover)
		}
		if meta.EpisodeCount > out.EpisodeCount {
			out.EpisodeCount = meta.EpisodeCount
		}
		out.Episodes = append(out.Episodes, DramaEpisodeMeta{VideoID: videoID, Index: meta.Index})
	}
	if len(out.Episodes) == 0 {
		return DramaSeriesData{}, false
	}
	sort.SliceStable(out.Episodes, func(i, j int) bool {
		ai, aj := out.Episodes[i].Index, out.Episodes[j].Index
		if ai <= 0 {
			ai = 1 << 30
		}
		if aj <= 0 {
			aj = 1 << 30
		}
		if ai != aj {
			return ai < aj
		}
		return out.Episodes[i].VideoID < out.Episodes[j].VideoID
	})
	// manifest 里个别条目可能还没写集号或重复（书架先占位、后台补全未完成），
	// 补成不与已有集号冲突的顺序号，避免 rails / 进度算乱。
	reserved := make(map[int]bool, len(out.Episodes))
	for _, ep := range out.Episodes {
		if ep.Index > 0 {
			reserved[ep.Index] = true
		}
	}
	assigned := make(map[int]bool, len(out.Episodes))
	next := 1
	maxIndex := 0
	for i := range out.Episodes {
		idx := out.Episodes[i].Index
		if idx <= 0 || assigned[idx] {
			for reserved[next] || assigned[next] {
				next++
			}
			idx = next
			reserved[idx] = true
		}
		assigned[idx] = true
		out.Episodes[i].Index = idx
		if idx > maxIndex {
			maxIndex = idx
		}
	}
	if out.EpisodeCount < maxIndex {
		out.EpisodeCount = maxIndex
	}
	if out.EpisodeCount < len(out.Episodes) {
		out.EpisodeCount = len(out.Episodes)
	}
	return out, true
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

// dramaMappingForFile 把成品文件名（已去 .mp4）对回 manifest。下载成品可能带
// 清晰度后缀（<id>_720p.mp4），H.264 衍生缓存还会多一层 .h264
// （<id>_720p.h264.mp4、<id>.h264.mp4）。这些都属于同一集，不能因为文件名带
// 后缀就在离线书架里漏掉。
func dramaMappingForFile(mappings map[string]DramaMeta, stem string) (string, DramaMeta, bool) {
	stem = strings.TrimSpace(stem)
	if stem == "" {
		return "", DramaMeta{}, false
	}
	if strings.HasSuffix(strings.ToLower(stem), ".h264") {
		stem = stem[:len(stem)-len(".h264")]
	}
	if meta, ok := mappings[stem]; ok {
		return stem, meta, true
	}
	for i := strings.LastIndex(stem, "_"); i > 0; {
		prefix := stem[:i]
		if meta, ok := mappings[prefix]; ok {
			return prefix, meta, true
		}
		i = strings.LastIndex(prefix, "_")
	}
	return "", DramaMeta{}, false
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
		episodes     map[string]struct{}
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
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		// 没有 manifest 归属的 mp4 绝不猜剧名。旧版按父目录纯数字回退，会把
		// 早期 _items/<videoId>/<videoId>.mp4 显示成以 videoId 为标题的无名剧。
		videoID, meta, ok := dramaMappingForFile(mappings, stem)
		if !ok || meta.SeriesID == "" {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() <= 0 {
			return nil
		}
		item := bySeries[meta.SeriesID]
		if item == nil {
			item = &aggregate{episodes: map[string]struct{}{}}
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
		item.episodes[videoID] = struct{}{}
		item.bytes += info.Size()
		if updated := info.ModTime().UnixMilli(); updated > item.updatedAt {
			item.updatedAt = updated
		}
		return nil
	})

	out := make([]DramaItem, 0, len(bySeries))
	for seriesID, item := range bySeries {
		episodes := len(item.episodes)
		episodeCount := item.episodeCount
		if episodeCount < episodes {
			episodeCount = episodes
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
			Cached:       episodes,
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

func removeDramaFlatSeriesFiles(mappings map[string]DramaMeta, seriesID string) error {
	var firstErr error
	dirs := []string{
		dramaDir(),
		filepath.Join(dramaDir(), "_items"),
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".mp4") {
				continue
			}
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			_, meta, ok := dramaMappingForFile(mappings, stem)
			if !ok || meta.SeriesID != seriesID {
				continue
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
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
	// 旧版平铺在 drama/ 或 _items/ 的清晰度成品、.h264 缓存也要一起清掉，
	// 否则删完离线记录后 DramaList 还会把它们重新聚出来。
	if err := removeDramaFlatSeriesFiles(mapped, seriesID); err != nil && firstErr == nil {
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
