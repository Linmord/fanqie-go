package offline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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

// ValidDramaID 是新接口使用的严格短剧 ID 校验：只允许 ASCII 字母、数字、'-'、'_'，
// 从根源上拒绝路径分隔符、'..' 和任何可能被当成路径语义的字符。
func ValidDramaID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, c := range id {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// dramaSubdirPath 返回 dramaDir 下以 seriesID 命名的绝对路径，并做 containment 校验，
// 保证结果严格落在 dramaDir 内（不允许 '..'、绝对路径或跳出目录）。
func dramaSubdirPath(seriesID string) (string, error) {
	base, err := filepath.Abs(dramaDir())
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, seriesID)
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("seriesId 不合法")
	}
	return dir, nil
}

// DramaSeriesDir 校验 seriesId 并返回该剧在 drama 缓存下的绝对目录（不创建目录）。
func DramaSeriesDir(seriesID string) (string, error) {
	seriesID = strings.TrimSpace(seriesID)
	if !ValidDramaID(seriesID) {
		return "", errors.New("seriesId 不合法")
	}
	return dramaSubdirPath(seriesID)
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

// DramaDeleteResult 是一次短剧本机文件清理的统计结果。部分文件被占用删除失败时
// FailedCount > 0，但仍会返回已成功清理的统计，供前端提示「任务已移除，N 个文件未删净」。
type DramaDeleteResult struct {
	RemovedFiles int   `json:"removedFiles"`
	FreedBytes   int64 `json:"freedBytes"`
	FailedCount  int   `json:"failedCount"`
}

var (
	// 平铺成品/临时文件在 <videoId> 之后允许的后缀，严禁宽泛前缀误伤（如 vid=123 不得命中 1234.mp4）。
	dramaFlatMediaSuffixRe = regexp.MustCompile(`^(_[a-z0-9_-]+)?(\.h264)?(\.part)?(\.invalid-\d+(-\d+)?)?\.mp4(\.replace-\d+\.tmp)?$`)
	dramaFlatTempSuffixRe  = regexp.MustCompile(`^(_[a-z0-9_-]+)?(\.\d+)?(\.part|\.enc\.part)$`)
)

// dramaFlatFileMatchesVideo 判断平铺目录里的文件名是否属于某个 videoId：
// 只接受 `<vid>` 紧跟 '.' 或 '_' 且后缀属于媒体/分片/临时类型的文件。
func dramaFlatFileMatchesVideo(name, videoID string) bool {
	if videoID == "" || !strings.HasPrefix(name, videoID) {
		return false
	}
	rest := name[len(videoID):]
	if rest == "" || (rest[0] != '_' && rest[0] != '.') {
		return false
	}
	lower := strings.ToLower(rest)
	return dramaFlatMediaSuffixRe.MatchString(lower) || dramaFlatTempSuffixRe.MatchString(lower)
}

// dramaFlatDirMatchesVideo 判断 `_items/` 下以 videoId 或 `<videoId>_<quality>` 命名的目录。
func dramaFlatDirMatchesVideo(name, videoID string) bool {
	if videoID == "" {
		return false
	}
	if name == videoID {
		return true
	}
	if !strings.HasPrefix(name, videoID+"_") {
		return false
	}
	rest := name[len(videoID)+1:]
	if rest == "" {
		return false
	}
	for _, c := range rest {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// DramaDeleteVideoIDs 汇总一次清理要覆盖的 videoId：该剧在 manifest/catalog 里的全部分集，
// 加上调用方显式传入的合法 videoId（跳过已明确属于其他剧的 id，避免误删其他剧）。
func DramaDeleteVideoIDs(seriesID string, extraVideoIDs []string) []string {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" || !validDramaFileID(seriesID) {
		return nil
	}
	mapped := mappedDramaEpisodes()
	set := map[string]bool{}
	for videoID, meta := range mapped {
		videoID = strings.TrimSpace(videoID)
		if strings.TrimSpace(meta.SeriesID) == seriesID && validDramaFileID(videoID) {
			set[videoID] = true
		}
	}
	for _, raw := range extraVideoIDs {
		videoID := strings.TrimSpace(raw)
		if !validDramaFileID(videoID) {
			continue
		}
		if meta, ok := mapped[videoID]; ok {
			owner := strings.TrimSpace(meta.SeriesID)
			if owner != "" && owner != seriesID {
				continue
			}
		}
		set[videoID] = true
	}
	out := make([]string, 0, len(set))
	for videoID := range set {
		out = append(out, videoID)
	}
	sort.Strings(out)
	return out
}

// DramaSeriesVideoIDs 返回 manifest/catalog 里属于该剧的全部分集 id。
func DramaSeriesVideoIDs(seriesID string) []string {
	return DramaDeleteVideoIDs(seriesID, nil)
}

type dramaDeleteAccumulator struct {
	removed int
	bytes   int64
	failed  int
}

func (a *dramaDeleteAccumulator) removeFile(path string) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		a.failed++
		return
	}
	if info.IsDir() {
		return
	}
	if err := os.Remove(path); err != nil {
		if !os.IsNotExist(err) {
			a.failed++
		}
		return
	}
	a.removed++
	a.bytes += info.Size()
}

func (a *dramaDeleteAccumulator) removeTree(root string) {
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		a.failed++
		return
	}
	if !info.IsDir() {
		a.removeFile(root)
		return
	}
	type fileEntry struct {
		path string
		size int64
	}
	var files []fileEntry
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if !os.IsNotExist(walkErr) {
				a.failed++
			}
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		size := int64(0)
		if fi, ierr := entry.Info(); ierr == nil {
			size = fi.Size()
		}
		files = append(files, fileEntry{path: path, size: size})
		return nil
	})
	allFilesRemoved := true
	for _, f := range files {
		if err := os.Remove(f.path); err != nil {
			if !os.IsNotExist(err) {
				a.failed++
				allFilesRemoved = false
			}
			continue
		}
		a.removed++
		a.bytes += f.size
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil && !os.IsNotExist(err) {
			msg := strings.ToLower(err.Error())
			if allFilesRemoved && !strings.Contains(msg, "not empty") && !strings.Contains(msg, "非空") {
				a.failed++
			}
		}
	}
}

func (a *dramaDeleteAccumulator) removeFlatVideoFiles(dirs, videoIDs []string) {
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				a.failed++
			}
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			for _, videoID := range videoIDs {
				if dramaFlatFileMatchesVideo(name, videoID) {
					a.removeFile(filepath.Join(dir, name))
					break
				}
			}
		}
	}
}

// DeleteDramaSeriesFiles 删除一部短剧在本机的全部文件：系列子目录、平铺/`_items`
// 下的画质变体与临时文件、`_qualities` 元数据以及 manifest 映射条目。
// 其他短剧的文件和 manifest 条目不受影响；删除失败的文件计入 FailedCount 而不是假报成功。
func DeleteDramaSeriesFiles(seriesID string, extraVideoIDs []string) (DramaDeleteResult, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" || !validDramaFileID(seriesID) {
		return DramaDeleteResult{}, errors.New("seriesId 不合法")
	}
	seriesDir, err := dramaSubdirPath(seriesID)
	if err != nil {
		return DramaDeleteResult{}, err
	}
	videoIDs := DramaDeleteVideoIDs(seriesID, extraVideoIDs)
	var acc dramaDeleteAccumulator

	// 1. 整部剧的系列子目录（含所有画质变体、.h264.mp4、.part.mp4、.enc.part 等）。
	acc.removeTree(seriesDir)
	itemsDir := filepath.Join(dramaDir(), "_items")
	if seriesID != "_items" {
		// 兼容历史/异常残留：_items/<seriesId> 目录。
		acc.removeTree(filepath.Join(itemsDir, seriesID))
	}

	// 2. drama/ 根目录与 _items/ 下平铺的媒体/临时文件。
	acc.removeFlatVideoFiles([]string{dramaDir(), itemsDir}, videoIDs)

	// 3. _items/<videoId> 与 _items/<videoId>_<quality> 目录。
	if entries, err := os.ReadDir(itemsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			for _, videoID := range videoIDs {
				if dramaFlatDirMatchesVideo(entry.Name(), videoID) {
					acc.removeTree(filepath.Join(itemsDir, entry.Name()))
					break
				}
			}
		}
	}

	// 4. 清晰度元数据 _qualities/<videoId>.json。
	for _, videoID := range videoIDs {
		acc.removeFile(filepath.Join(dramaDir(), "_qualities", videoID+".json"))
	}

	// 5. manifest：只移除该剧的映射条目，整份原子重写，保留其他剧映射。
	dramaManifestMu.Lock()
	loadDramaManifestLocked()
	changed := false
	for videoID, meta := range dramaManifestCache {
		if strings.TrimSpace(meta.SeriesID) == seriesID {
			delete(dramaManifestCache, videoID)
			changed = true
		}
	}
	if changed {
		if err := writeDramaManifestLocked(); err != nil {
			acc.failed++
		}
	}
	dramaManifestMu.Unlock()

	return DramaDeleteResult{
		RemovedFiles: acc.removed,
		FreedBytes:   acc.bytes,
		FailedCount:  acc.failed,
	}, nil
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
	hasMapping := false
	for _, meta := range mapped {
		if strings.TrimSpace(meta.SeriesID) == seriesID {
			hasMapping = true
			break
		}
	}
	res, err := DeleteDramaSeriesFiles(seriesID, nil)
	if err != nil {
		return false, err
	}
	return hasMapping || res.RemovedFiles > 0, nil
}
