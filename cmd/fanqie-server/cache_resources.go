package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/fonts"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/store"
)

type cacheResource struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	BookID    string `json:"bookId"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	Dir       string `json:"dir"`
	Offline   bool   `json:"offline"`
	Deletable bool   `json:"deletable"`

	groupID        string
	paths          []string
	commonDir      string
	unassigned     bool
	videoID        string
	offlineIndex   bool
	fontRegistered bool
}

type cacheDiskFile struct {
	path string
	rel  string
	info os.FileInfo
}

type cacheSelector struct {
	raw   string
	scope string
}

func cacheKindFromParams(p map[string]any) (string, error) {
	kind := strings.TrimSpace(pickS(p, "kind"))
	dir := strings.TrimSpace(pickS(p, "dir"))
	paths := fcutil.Paths()
	byDir := map[string]string{
		paths.Chapters: "chapters",
		paths.Images:   "images",
		paths.Offline:  "offline",
		paths.Audio:    "audio",
		paths.Drama:    "drama",
		paths.Fonts:    "fonts",
	}
	if kind == "" && dir != "" {
		kind = byDir[filepath.Clean(dir)]
		if kind == "" {
			for path, name := range byDir {
				if strings.EqualFold(filepath.Base(filepath.Clean(path)), dir) {
					kind = name
					break
				}
			}
		}
	}
	if kind == "" {
		kind = dir
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "短剧" || kind == "剧集" {
		kind = "drama"
	}
	switch kind {
	case "正文", "章节", "正文缓存":
		kind = "chapters"
	case "图片", "漫画图片":
		kind = "images"
	case "字体":
		kind = "fonts"
	case "有声", "听书", "听书音频":
		kind = "audio"
	case "离线", "离线缓存":
		kind = "offline"
	case "短剧视频":
		kind = "drama"
	}
	switch kind {
	case "chapters", "images", "offline", "audio", "drama", "fonts":
		return kind, nil
	default:
		return "", errors.New("未知缓存类型: " + kind)
	}
}

func cacheKindRoot(kind string) string {
	paths := fcutil.Paths()
	switch kind {
	case "chapters":
		return paths.Chapters
	case "images":
		return paths.Images
	case "offline":
		return paths.Offline
	case "audio":
		return paths.Audio
	case "drama":
		return paths.Drama
	case "fonts":
		return paths.Fonts
	default:
		return ""
	}
}

func listCacheDiskFiles(root string) []cacheDiskFile {
	out := make([]cacheDiskFile, 0)
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry == nil || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || !cacheRelativeSafe(root, path) {
			return nil
		}
		out = append(out, cacheDiskFile{path: path, rel: filepath.ToSlash(rel), info: info})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out
}

func cacheRelativeSafe(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func cachePathPart(rel string, index int) string {
	parts := strings.Split(rel, "/")
	if index < 0 || index >= len(parts)-1 {
		return ""
	}
	return parts[index]
}

func cacheBaseID(name string) string {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".h264.mp4", ".v2.ogg", ".tmp.m4a", ".part.mp4", ".enc.part", ".ogg", ".m4a", ".mp4", ".img", ".meta", ".json", ".part", ".tmp"} {
		if strings.HasSuffix(lower, suffix) {
			return name[:len(name)-len(suffix)]
		}
	}
	return strings.TrimSuffix(name, filepath.Ext(name))
}

func cacheTitleSet() map[string]string {
	titles := map[string]string{}
	for _, item := range offline.List() {
		if item.BookID != "" && item.Title != "" {
			titles[item.BookID] = item.Title
		}
	}
	if shelf, ok := store.GetBookshelf().([]any); ok {
		for _, raw := range shelf {
			item, _ := raw.(map[string]any)
			book, _ := item["book"].(map[string]any)
			if book == nil {
				book = item
			}
			id := fcutil.StrOf(book["id"])
			title := fcutil.StrOf(book["title"])
			if id != "" && title != "" {
				titles[id] = title
			}
		}
	}
	for _, catalog := range offline.CatalogFiles() {
		id := catalog.BookID
		if book, ok := offline.CatalogBook(id); ok {
			if title := fcutil.StrOf(book["title"]); title != "" {
				titles[id] = title
			}
		}
	}
	return titles
}

func cacheChapterBooks(chapterFiles []cacheDiskFile) map[string]string {
	out := map[string]string{}
	addChapters := func(bookID string, chapters []any) {
		for _, raw := range chapters {
			chapter, _ := raw.(map[string]any)
			id := fcutil.StrOf(chapter["id"])
			if bookID != "" && id != "" {
				out[id] = bookID
			}
		}
	}
	for _, item := range offline.List() {
		if item.BookID == "" || item.Drama {
			continue
		}
		addChapters(item.BookID, offline.CatalogChapters(item.BookID))
		addChapters(item.BookID, offline.SyntheticChapters(item.BookID))
	}
	for _, catalog := range offline.CatalogFiles() {
		bookID := catalog.BookID
		addChapters(bookID, offline.CatalogChapters(bookID))
	}
	for _, file := range chapterFiles {
		if !strings.HasSuffix(strings.ToLower(file.rel), ".json") {
			continue
		}
		parts := strings.Split(file.rel, "/")
		if len(parts) < 2 || parts[0] == "_items" || parts[0] == "_unassigned" || !validCacheSegment(parts[0]) {
			continue
		}
		itemID := cacheBaseID(filepath.Base(file.path))
		if _, exists := out[itemID]; !exists {
			out[itemID] = parts[0]
		}
	}
	return out
}

func cacheOfflineBookSet() map[string]bool {
	out := map[string]bool{}
	for _, item := range offline.List() {
		if item.BookID != "" && !item.Drama {
			out[item.BookID] = true
		}
	}
	return out
}

func makeCacheKey(kind, groupID string) string {
	payload := kind + "\x00" + groupID
	return "cr1." + base64.RawURLEncoding.EncodeToString([]byte(payload))
}

func validCacheSegment(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`) && !strings.ContainsRune(id, 0)
}

func parseCacheKey(kind, key string) (cacheSelector, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return cacheSelector{}, errors.New("缓存 key 不能为空")
	}
	if !strings.HasPrefix(key, "cr1.") {
		if filepath.IsAbs(key) || strings.ContainsRune(key, ':') {
			return cacheSelector{}, errors.New("缓存 key 不合法")
		}
		if strings.Contains(key, "/") {
			if kind != "audio" {
				return cacheSelector{}, errors.New("缓存 key 不合法")
			}
			parts := strings.SplitN(key, "/", 2)
			if len(parts) != 2 || !validCacheSegment(parts[0]) || !validCacheSegment(parts[1]) {
				return cacheSelector{}, errors.New("缓存 key 不合法")
			}
			return cacheSelector{scope: "audio:" + parts[0] + ":" + parts[1]}, nil
		}
		if !validCacheSegment(key) {
			return cacheSelector{}, errors.New("缓存 key 不合法")
		}
		return cacheSelector{raw: key}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(key, "cr1."))
	if err != nil {
		return cacheSelector{}, errors.New("缓存 key 不合法")
	}
	parts := strings.SplitN(string(raw), "\x00", 2)
	if len(parts) != 2 || parts[0] != kind {
		return cacheSelector{}, errors.New("缓存 key 与类型不匹配")
	}
	scope := parts[1]
	if scope != "unassigned" && scope != "shared" {
		switch {
		case strings.HasPrefix(scope, "book:"), strings.HasPrefix(scope, "video:"):
			if !validCacheSegment(strings.TrimPrefix(scope, strings.SplitN(scope, ":", 2)[0]+":")) {
				return cacheSelector{}, errors.New("缓存 key 不合法")
			}
		case strings.HasPrefix(scope, "audio:"):
			rest := strings.TrimPrefix(scope, "audio:")
			audioParts := strings.SplitN(rest, ":", 2)
			if len(audioParts) != 2 || !validCacheSegment(audioParts[0]) || !validCacheSegment(audioParts[1]) {
				return cacheSelector{}, errors.New("缓存 key 不合法")
			}
		default:
			return cacheSelector{}, errors.New("缓存 key 不合法")
		}
	}
	return cacheSelector{scope: scope}, nil
}

func (s cacheSelector) matches(resource *cacheResource) bool {
	if s.scope != "" {
		return resource.groupID == s.scope
	}
	if s.raw == "_unassigned" {
		return resource.unassigned
	}
	return resource.BookID == s.raw || resource.videoID == s.raw
}

func newCacheResource(kind, root, groupID, bookID, title string) *cacheResource {
	unassigned := groupID == "unassigned"
	if unassigned {
		bookID = ""
		if title == "" {
			title = "未归属资源"
		}
	}
	if groupID == "shared" {
		bookID = ""
		if title == "" {
			title = "多书共享资源"
		}
	}
	if title == "" {
		title = bookID
	}
	return &cacheResource{
		Key: makeCacheKey(kind, groupID), Kind: kind, BookID: bookID, Title: title,
		Dir: root, Deletable: true, groupID: groupID, unassigned: unassigned,
	}
}

func (r *cacheResource) add(file cacheDiskFile) {
	r.Files++
	r.Bytes += file.info.Size()
	r.paths = append(r.paths, file.path)
	if r.commonDir == "" {
		r.commonDir = filepath.Dir(file.path)
	} else if r.commonDir != filepath.Dir(file.path) {
		r.commonDir = ""
	}
}

func (r *cacheResource) finish(root, detail string) {
	if r.commonDir != "" {
		r.Dir = r.commonDir
	}
	r.Detail = strings.TrimSpace(detail)
	if r.Detail == "" {
		r.Detail = fmt.Sprintf("%d 个文件", r.Files)
	}
	if r.Kind == "drama" {
		r.Offline = true
	}
}

type cacheResourceGroup struct {
	root      string
	titles    map[string]string
	offline   map[string]bool
	resources map[string]*cacheResource
	order     []string
}

func newCacheResourceGroup(kind string, titles map[string]string) *cacheResourceGroup {
	return &cacheResourceGroup{
		root: cacheKindRoot(kind), titles: titles, offline: cacheOfflineBookSet(),
		resources: map[string]*cacheResource{},
	}
}

func (g *cacheResourceGroup) get(kind, groupID, bookID string) *cacheResource {
	if r := g.resources[groupID]; r != nil {
		return r
	}
	r := newCacheResource(kind, g.root, groupID, bookID, g.titles[bookID])
	if g.offline[bookID] {
		r.Offline = true
	}
	g.resources[groupID] = r
	g.order = append(g.order, groupID)
	return r
}

func (g *cacheResourceGroup) list() []cacheResource {
	out := make([]cacheResource, 0, len(g.order))
	for _, id := range g.order {
		r := g.resources[id]
		out = append(out, *r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].BookID != out[j].BookID {
			return out[i].BookID < out[j].BookID
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func collectChapterImageBooks(files []cacheDiskFile, itemBooks map[string]string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, file := range files {
		if !strings.HasSuffix(strings.ToLower(file.rel), ".json") {
			continue
		}
		itemID := cacheBaseID(filepath.Base(file.path))
		bookID := itemBooks[itemID]
		if bookID == "" && len(strings.Split(file.rel, "/")) > 1 {
			top := cachePathPart(file.rel, 0)
			if top != "_unassigned" && top != "_items" && validCacheSegment(top) {
				bookID = top
			}
		}
		if bookID == "" {
			continue
		}
		raw, err := os.ReadFile(file.path)
		if err != nil {
			continue
		}
		var chapter struct {
			Images []struct {
				MD5 string `json:"md5"`
			} `json:"images"`
		}
		if json.Unmarshal(raw, &chapter) != nil {
			continue
		}
		for _, image := range chapter.Images {
			if image.MD5 == "" {
				continue
			}
			if out[image.MD5] == nil {
				out[image.MD5] = map[string]bool{}
			}
			out[image.MD5][bookID] = true
		}
	}
	return out
}

func listChapterResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("chapters", titles)
	files := listCacheDiskFiles(group.root)
	itemBooks := cacheChapterBooks(files)
	for _, file := range files {
		if !strings.HasSuffix(strings.ToLower(file.rel), ".json") {
			continue
		}
		itemID := cacheBaseID(filepath.Base(file.path))
		bookID := itemBooks[itemID]
		if bookID == "" && len(strings.Split(file.rel, "/")) > 1 {
			top := cachePathPart(file.rel, 0)
			if top != "_unassigned" && top != "_items" && validCacheSegment(top) {
				bookID = top
			}
		}
		groupID := "unassigned"
		if bookID != "" {
			groupID = "book:" + bookID
		}
		group.get("chapters", groupID, bookID).add(file)
	}
	for _, id := range group.order {
		group.resources[id].finish(group.root, "正文缓存")
	}
	return group.list()
}

func listImageResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("images", titles)
	chapterFiles := listCacheDiskFiles(fcutil.ChapterCacheDir())
	imageBooks := collectChapterImageBooks(chapterFiles, cacheChapterBooks(chapterFiles))
	for _, file := range listCacheDiskFiles(group.root) {
		md5 := strings.ToLower(cacheBaseID(filepath.Base(file.path)))
		books := imageBooks[md5]
		bookIDs := make([]string, 0, len(books))
		for bookID := range books {
			bookIDs = append(bookIDs, bookID)
		}
		sort.Strings(bookIDs)
		groupID := "unassigned"
		bookID := ""
		if len(bookIDs) == 1 {
			bookID = bookIDs[0]
			groupID = "book:" + bookID
		} else if len(bookIDs) > 1 {
			groupID = "shared"
		}
		group.get("images", groupID, bookID).add(file)
	}
	for _, id := range group.order {
		group.resources[id].finish(group.root, "漫画图片与取图信息")
	}
	return group.list()
}

type cacheNarrationEntry struct {
	BookID      string `json:"bookId"`
	AudioItemID string `json:"audioItemId"`
}

func cacheAudioBooks() map[string][]string {
	out := map[string][]string{}
	seen := map[string]bool{}
	for _, file := range listCacheDiskFiles(cacheKindRoot("audio")) {
		if filepath.Base(file.path) != "narration-map-v2.json" {
			continue
		}
		raw, err := os.ReadFile(file.path)
		if err != nil {
			continue
		}
		var entries map[string]cacheNarrationEntry
		if json.Unmarshal(raw, &entries) != nil {
			continue
		}
		for _, entry := range entries {
			if entry.BookID == "" || entry.AudioItemID == "" {
				continue
			}
			key := entry.AudioItemID + "\x00" + entry.BookID
			if !seen[key] {
				seen[key] = true
				out[entry.AudioItemID] = append(out[entry.AudioItemID], entry.BookID)
			}
		}
	}
	for itemID := range out {
		sort.Strings(out[itemID])
	}
	return out
}

func parseCacheAudioName(name string) (string, string) {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".v2.ogg", ".tmp.m4a", ".ogg", ".m4a", ".tmp", ".part"} {
		if strings.HasSuffix(lower, suffix) {
			name = name[:len(name)-len(suffix)]
			lower = strings.ToLower(name)
		}
	}
	index := strings.LastIndex(name, "-")
	if index <= 0 || index == len(name)-1 {
		return name, "unknown"
	}
	return name[:index], name[index+1:]
}

func listAudioResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("audio", titles)
	narrations := cacheAudioBooks()
	itemBooks := cacheChapterBooks(listCacheDiskFiles(fcutil.ChapterCacheDir()))
	for _, file := range listCacheDiskFiles(group.root) {
		if filepath.Base(file.path) == "narration-map-v2.json" || strings.HasPrefix(filepath.Base(file.path), "narration-map-") {
			continue
		}
		itemID, toneID := parseCacheAudioName(filepath.Base(file.path))
		bookID := itemBooks[itemID]
		if books := narrations[itemID]; len(books) > 0 {
			bookID = books[0]
		}
		groupID := "unassigned"
		if bookID != "" {
			groupID = "audio:" + bookID + ":" + toneID
		} else {
			groupID = "audio:_unassigned:" + toneID
		}
		r := group.get("audio", groupID, bookID)
		if bookID == "" {
			r.unassigned = true
		}
		r.add(file)
	}
	for _, id := range group.order {
		r := group.resources[id]
		tone := "未知"
		if strings.HasPrefix(id, "audio:") {
			parts := strings.SplitN(strings.TrimPrefix(id, "audio:"), ":", 2)
			if len(parts) == 2 {
				tone = parts[1]
			}
		}
		r.finish(group.root, "音色 "+tone+" · 音频成品与临时文件")
	}
	return group.list()
}

type cacheDramaMeta struct {
	SeriesID string `json:"seriesId"`
	Title    string `json:"title"`
}

func cacheDramaMappings() (map[string]cacheDramaMeta, map[string]string) {
	byVideo := map[string]cacheDramaMeta{}
	titles := map[string]string{}
	manifestPath := filepath.Join(cacheKindRoot("drama"), "_drama-index.json")
	if raw, err := os.ReadFile(manifestPath); err == nil {
		var manifest map[string]cacheDramaMeta
		if json.Unmarshal(raw, &manifest) == nil {
			for videoID, meta := range manifest {
				if validCacheSegment(videoID) && validCacheSegment(meta.SeriesID) {
					byVideo[videoID] = meta
					if meta.Title != "" {
						titles[meta.SeriesID] = meta.Title
					}
				}
			}
		}
	}
	for _, item := range offline.DramaList() {
		titles[item.SeriesID] = item.Title
	}
	catalogSeries := map[string]string{}
	for _, catalog := range offline.CatalogFiles() {
		seriesID, ok := offline.CatalogDramaSeries(catalog.BookID)
		if !ok {
			continue
		}
		if !validCacheSegment(seriesID) {
			continue
		}
		if book, _ := offline.CatalogBook(catalog.BookID); book != nil {
			if title := fcutil.StrOf(book["title"]); title != "" {
				titles[seriesID] = title
			}
		}
		for _, chapter := range offline.CatalogChapters(catalog.BookID) {
			chapterMap, _ := chapter.(map[string]any)
			videoID := fcutil.StrOf(chapterMap["id"])
			if validCacheSegment(videoID) {
				catalogSeries[videoID] = seriesID
			}
		}
	}
	return byVideo, catalogSeries
}

func listDramaResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("drama", titles)
	manifest, catalog := cacheDramaMappings()
	for _, file := range listCacheDiskFiles(group.root) {
		if filepath.Base(file.path) == "_drama-index.json" || strings.HasPrefix(filepath.Base(file.path), ".drama-index-") {
			continue
		}
		videoID := cacheBaseID(filepath.Base(file.path))
		videoID = strings.TrimSuffix(videoID, ".part")
		seriesID := manifest[videoID].SeriesID
		if seriesID == "" {
			seriesID = catalog[videoID]
		}
		top := cachePathPart(file.rel, 0)
		if seriesID == "" && len(strings.Split(file.rel, "/")) > 1 && top != "_unassigned" && top != "_items" && validCacheSegment(top) {
			seriesID = top
		}
		groupID := "video:" + videoID
		bookID := videoID
		if seriesID != "" {
			groupID = "book:" + seriesID
			bookID = seriesID
		}
		r := group.get("drama", groupID, bookID)
		if seriesID == "" {
			r.videoID = videoID
			r.Title = "未归属 · " + videoID
		}
		r.add(file)
	}
	for _, id := range group.order {
		group.resources[id].finish(group.root, "短剧分集与临时文件")
	}
	return group.list()
}

func listOfflineResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("offline", titles)
	attach := func(bookID string, file cacheDiskFile, index bool) {
		if !validCacheSegment(bookID) {
			return
		}
		r := group.get("offline", "book:"+bookID, bookID)
		r.add(file)
		if index {
			r.offlineIndex = true
		}
	}
	for _, file := range listCacheDiskFiles(group.root) {
		parts := strings.Split(file.rel, "/")
		if len(parts) == 1 {
			if strings.HasSuffix(strings.ToLower(file.rel), ".json") {
				attach(cacheBaseID(filepath.Base(file.path)), file, true)
			}
			continue
		}
		switch parts[0] {
		case "catalog":
			if len(parts) == 2 && strings.HasSuffix(strings.ToLower(file.rel), ".json") {
				attach(cacheBaseID(filepath.Base(file.path)), file, false)
			}
		case "covers":
			if len(parts) == 2 {
				attach(cacheBaseID(filepath.Base(file.path)), file, false)
			}
		case "images":
			continue
		default:
			if top := parts[0]; top != "" && top != "_unassigned" && top != "_items" {
				attach(top, file, len(parts) == 2 && parts[1] == "index.json")
			}
		}
	}
	for _, id := range group.order {
		group.resources[id].finish(group.root, "离线记录、目录快照与封面；删除会复用 offlineRemove 清理已下载正文和图片")
	}
	return group.list()
}

func listFontResources(titles map[string]string) []cacheResource {
	group := newCacheResourceGroup("fonts", titles)
	registered := map[string]bool{}
	for _, font := range fonts.List() {
		id := fcutil.StrOf(font["id"])
		if id != "" {
			registered[id] = true
			if name := fcutil.StrOf(font["name"]); name != "" {
				titles[id] = name
			}
		}
	}
	for _, file := range listCacheDiskFiles(group.root) {
		id := cacheBaseID(filepath.Base(file.path))
		parts := strings.Split(file.rel, "/")
		if len(parts) > 2 && validCacheSegment(parts[0]) {
			id = parts[0]
		}
		if !validCacheSegment(id) {
			continue
		}
		r := group.get("fonts", "book:"+id, id)
		r.fontRegistered = registered[id]
		r.add(file)
	}
	for _, id := range group.order {
		group.resources[id].finish(group.root, "导入字体；删除会同步字体清单")
	}
	return group.list()
}

func listCacheResources(kind string) []cacheResource {
	titles := cacheTitleSet()
	switch kind {
	case "chapters":
		return listChapterResources(titles)
	case "images":
		return listImageResources(titles)
	case "audio":
		return listAudioResources(titles)
	case "drama":
		return listDramaResources(titles)
	case "offline":
		return listOfflineResources(titles)
	case "fonts":
		return listFontResources(titles)
	default:
		return []cacheResource{}
	}
}

func (g *gateway) mCacheResources(p map[string]any) (any, error) {
	kind, err := cacheKindFromParams(p)
	if err != nil {
		return nil, err
	}
	return listCacheResources(kind), nil
}

func removeCacheEmptyDirs(root, dir string) {
	for dir != root && cacheRelativeSafe(root, dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}

func deleteCacheResourceFiles(root string, r *cacheResource) (int, int64, error) {
	removed := 0
	var bytes int64
	for _, path := range r.paths {
		if !cacheRelativeSafe(root, path) {
			return removed, bytes, errors.New("缓存路径越界，已拒绝删除")
		}
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, bytes, err
		}
		if info.IsDir() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return removed, bytes, err
		}
		removed++
		bytes += info.Size()
		removeCacheEmptyDirs(root, filepath.Dir(path))
	}
	return removed, bytes, nil
}

func deleteCacheResource(kind, root string, r *cacheResource) (int, int64, error) {
	before := map[string]int64{}
	for _, path := range r.paths {
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			before[path] = info.Size()
		}
	}
	if kind == "fonts" && r.fontRegistered && validCacheSegment(r.BookID) {
		if _, err := fonts.Remove(r.BookID); err != nil {
			return 0, 0, err
		}
	}
	if (kind == "offline" && r.offlineIndex) || (kind == "drama" && strings.HasPrefix(r.groupID, "book:")) {
		if err := offline.Remove(r.BookID); err != nil {
			return 0, 0, err
		}
	}
	removed := 0
	var bytes int64
	for path, size := range before {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			removed++
			bytes += size
			delete(before, path)
		}
	}
	r.paths = r.paths[:0]
	for path := range before {
		r.paths = append(r.paths, path)
	}
	n, freed, err := deleteCacheResourceFiles(root, r)
	return removed + n, bytes + freed, err
}

func (g *gateway) mClearCacheEntries(p map[string]any) (any, error) {
	kind, err := cacheKindFromParams(p)
	if err != nil {
		return nil, err
	}
	keys := pickStrings(p, "keys", "entryKeys", "entry_keys")
	if len(keys) == 0 {
		if key := pickS(p, "key"); key != "" {
			keys = []string{key}
		}
	}
	if len(keys) == 0 {
		return map[string]any{"removed": 0, "bytes": 0}, nil
	}
	selectors := make([]cacheSelector, 0, len(keys))
	for _, key := range keys {
		selector, err := parseCacheKey(kind, key)
		if err != nil {
			return nil, err
		}
		selectors = append(selectors, selector)
	}
	root := cacheKindRoot(kind)
	resources := listCacheResources(kind)
	removed := 0
	var bytes int64
	for i := range resources {
		r := &resources[i]
		matched := false
		for _, selector := range selectors {
			if selector.matches(r) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		n, freed, err := deleteCacheResource(kind, root, r)
		removed += n
		bytes += freed
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"removed": removed, "bytes": bytes}, nil
}
