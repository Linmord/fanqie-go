package appapi

// 真人主播（有声书 abook）链路。
//
// 2026-12-16 实测打通的三组接口，全部走 APP 签名通道（7.0.1 画像）：
//
//  1. 有声目录   /bookapi/directory/all_items/v1/?book_id=<abook_id>
//     实测《谁家的大专毕业证，盖着军区钢印》abook=7699833705317125144 返回 252 集，
//     标题就是 App「播放目录」里的 001/002/003…，与小说 268 章不是一回事。
//
//  2. 主播剧本   /reader/full/v?book_id=<abook_id>&item_id=<集 id>
//     正文是主播改过的口播稿（实测 56 段），<blk> 按朗读停顿切块。
//
//  3. 字幕时间轴 /reader/audio/timepoint/?book_id=<abook_id>&item_id=<集 id>&tone_id=0&req_type=2
//     实测 171 条，带 start_para/start_para_off/end_para_off（段落内字符偏移）与毫秒，
//     偏移全部落在剧本段落长度内，按 rune 切片就是当前念到的那几个字。
//
//  4. 章节对齐   /reader/audio/timepoint/?book_id=<小说 id>&item_id=<小说章 id>&tone_id=0&req_type=3
//     data.para_match_data.text_para_match_data[<abook_id>] 是「正文段 → 有声集/有声段/起点」，
//     item_ids[<abook_id>] 是覆盖本章的有声集列表。实测第 1 章 = 第 001 集 81 段 + 第 002 集 9 段，
//     也就是一章可以跨多集，按标题一对一匹配必然错位——这是旧实现重播第一章的根因。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
)

type NarrationScriptPendingError struct{}

func (NarrationScriptPendingError) Error() string {
	return "narration_script_pending: 章节文稿正在制作中"
}

func IsNarrationScriptPending(err error) bool {
	var pending NarrationScriptPendingError
	return errors.As(err, &pending)
}

type narrationScriptCache struct {
	Paragraphs []string `json:"paragraphs"`
	ParaIdx    []int64  `json:"paraIdx"`
}

type narrationTextCacheState struct {
	Schema       string `json:"schema"`
	ScriptExists bool   `json:"scriptExists"`
	CuesExist    bool   `json:"cuesExist"`
	UpdatedAt    int64  `json:"updatedAt"`
}

func validNarrationCacheID(id string) bool {
	if id == "" || len(id) > 40 {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func narrationScriptCachePath(abookID, itemID string) (string, bool) {
	if !validNarrationCacheID(abookID) || !validNarrationCacheID(itemID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "scripts", abookID, itemID+".json"), true
}

func loadNarrationScriptCache(abookID, itemID string) (Chapter, bool) {
	path, ok := narrationScriptCachePath(abookID, itemID)
	if !ok {
		return Chapter{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Chapter{}, false
	}
	var cached narrationScriptCache
	if json.Unmarshal(raw, &cached) != nil || len(cached.Paragraphs) == 0 {
		return Chapter{}, false
	}
	return Chapter{Paragraphs: cached.Paragraphs, ParaIdx: cached.ParaIdx}, true
}

func saveNarrationScriptCache(abookID, itemID string, ch Chapter) {
	path, ok := narrationScriptCachePath(abookID, itemID)
	if !ok {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(narrationScriptCache{Paragraphs: ch.Paragraphs, ParaIdx: ch.ParaIdx})
	if err == nil {
		_ = os.WriteFile(path, raw, 0o644)
	}
}

func narrationCuesCachePath(abookID, itemID string) (string, bool) {
	if !validNarrationCacheID(abookID) || !validNarrationCacheID(itemID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "cues", abookID, itemID+".json"), true
}

func narrationTextStatePath(abookID, itemID string) (string, bool) {
	if !validNarrationCacheID(abookID) || !validNarrationCacheID(itemID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "state", abookID, itemID+".json"), true
}

func loadNarrationTextState(abookID, itemID string) (narrationTextCacheState, bool) {
	path, ok := narrationTextStatePath(abookID, itemID)
	if !ok {
		return narrationTextCacheState{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return narrationTextCacheState{}, false
	}
	var state narrationTextCacheState
	if json.Unmarshal(raw, &state) != nil || state.Schema != "fanqie-narration-text-v1" {
		return narrationTextCacheState{}, false
	}
	return state, true
}

func saveNarrationTextState(abookID, itemID string, scriptExists, cuesExist bool) {
	path, ok := narrationTextStatePath(abookID, itemID)
	if !ok {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(narrationTextCacheState{
		Schema:       "fanqie-narration-text-v1",
		ScriptExists: scriptExists,
		CuesExist:    cuesExist,
		UpdatedAt:    time.Now().Unix(),
	})
	if err == nil {
		_ = os.WriteFile(path, raw, 0o644)
	}
}

// RememberNarrationText 持久保存一次下载得到的口播稿与字幕时间轴。
// 任一项为空只记另一项，避免制作中的文稿反复覆盖已有缓存。
func RememberNarrationText(abookID, itemID string, script Chapter, cues []NarrationCue) {
	if len(script.Paragraphs) > 0 {
		saveNarrationScriptCache(abookID, itemID, script)
	}
	if len(cues) > 0 {
		saveNarrationCuesCache(abookID, itemID, cues)
	}
	scriptExists, cuesExist, _ := NarrationTextState(abookID, itemID)
	saveNarrationTextState(abookID, itemID, scriptExists, cuesExist)
}

func loadNarrationCuesCache(abookID, itemID string) ([]NarrationCue, bool) {
	path, ok := narrationCuesCachePath(abookID, itemID)
	if !ok {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var cues []NarrationCue
	if json.Unmarshal(raw, &cues) != nil || len(cues) == 0 {
		return nil, false
	}
	return cues, true
}

func saveNarrationCuesCache(abookID, itemID string, cues []NarrationCue) {
	if len(cues) == 0 {
		return
	}
	path, ok := narrationCuesCachePath(abookID, itemID)
	if !ok {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(cues)
	if err == nil {
		_ = os.WriteFile(path, raw, 0o644)
	}
}

func NarrationTextState(abookID, itemID string) (scriptExists, cuesExist bool, updatedAt int64) {
	_, scriptExists = loadNarrationScriptCache(abookID, itemID)
	_, cuesExist = loadNarrationCuesCache(abookID, itemID)
	if state, ok := loadNarrationTextState(abookID, itemID); ok {
		updatedAt = state.UpdatedAt
	}
	return scriptExists, cuesExist, updatedAt
}

// NarrationEpisode 有声书目录里的一集。
type NarrationEpisode struct {
	ID    string
	Title string
	Index int
}

// NarrationEpisodeChapterMark 一集有声内容在某个时间点对应的小说章节。
// 一集可能跨多章，所以按 episode 内的毫秒起点保留一条章边界。
type NarrationEpisodeChapterMark struct {
	StartMs      int64  `json:"startMs"`
	ChapterID    string `json:"chapterId"`
	ChapterTitle string `json:"chapterTitle"`
	Para         int    `json:"para"`
}

type NarrationEpisodeLocation struct {
	Marks []NarrationEpisodeChapterMark `json:"marks"`
}

type narrationEpisodeLocationCache struct {
	Schema string                        `json:"schema"`
	Marks  []NarrationEpisodeChapterMark `json:"marks"`
}

func narrationEpisodeLocationCachePath(abookID, itemID string) (string, bool) {
	if !validNarrationCacheID(abookID) || !validNarrationCacheID(itemID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "locations", abookID, itemID+".json"), true
}

func loadNarrationEpisodeLocation(abookID, itemID string) (NarrationEpisodeLocation, bool) {
	path, ok := narrationEpisodeLocationCachePath(abookID, itemID)
	if !ok {
		return NarrationEpisodeLocation{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return NarrationEpisodeLocation{}, false
	}
	var cached narrationEpisodeLocationCache
	if json.Unmarshal(raw, &cached) != nil || cached.Schema != "fanqie-narration-location-v1" || len(cached.Marks) == 0 {
		return NarrationEpisodeLocation{}, false
	}
	return NarrationEpisodeLocation{Marks: cached.Marks}, true
}

func saveNarrationEpisodeLocation(abookID, itemID string, loc NarrationEpisodeLocation) {
	path, ok := narrationEpisodeLocationCachePath(abookID, itemID)
	if !ok || len(loc.Marks) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(narrationEpisodeLocationCache{
		Schema: "fanqie-narration-location-v1",
		Marks:  loc.Marks,
	})
	if err == nil {
		_ = os.WriteFile(path, raw, 0o644)
	}
}

// NarrationEpisodeLocation 反查一集有声内容覆盖哪些小说章节（req_type=3）。
//
// 有声集和小说章不是一一对应：目录里点第 8 集后，如果还沿用起播时的第 1 章，
// 正文高亮和“回到正文”都会一直停在旧章。这里把 audio_para_match_data 里的
// 章边界翻成按播放时间递增的列表，前端据此在跨章时更新 chapterId。
func (a *AppApi) NarrationEpisodeLocation(abookID, itemID string) (NarrationEpisodeLocation, error) {
	abook := strings.TrimSpace(abookID)
	item := strings.TrimSpace(itemID)
	if abook == "" || item == "" {
		return NarrationEpisodeLocation{}, errors.New("abook_id 与 item_id 都不能为空")
	}
	if cached, ok := loadNarrationEpisodeLocation(abook, item); ok {
		return cached, nil
	}
	if netstate.Offline() {
		return NarrationEpisodeLocation{}, errors.New("离线状态下还没有这一集的章节映射")
	}
	payload, err := a.audioCall("/reader/audio/timepoint/", [][2]string{
		{"book_id", abook}, {"item_id", item}, {"tone_id", "0"}, {"req_type", "3"},
	})
	if err != nil {
		return NarrationEpisodeLocation{}, err
	}
	pm := narrationParaMatch(payload)
	if pm == nil {
		return NarrationEpisodeLocation{}, errors.New("章节反向对齐表为空")
	}
	byBook, _ := at(pm, "audio_para_match_data").(map[string]any)
	if len(byBook) == 0 {
		return NarrationEpisodeLocation{}, errors.New("章节反向对齐表没有数据")
	}
	marks := make([]NarrationEpisodeChapterMark, 0)
	seen := map[string]bool{}
	for _, rawRows := range byBook {
		rows, _ := rawRows.([]any)
		for _, rawRow := range rows {
			row, _ := rawRow.(map[string]any)
			if row == nil {
				continue
			}
			idValue := at(row, "item_id")
			if idValue == nil {
				idValue = at(row, "itemId")
			}
			chapterID := strings.TrimSpace(fcutil.StrOf(idValue))
			if chapterID == "" {
				continue
			}
			titleValue := at(row, "item_title")
			if titleValue == nil {
				titleValue = at(row, "itemTitle")
			}
			mark := NarrationEpisodeChapterMark{
				StartMs:      int64(fcutil.Num(at(row, "start_time"))),
				ChapterID:    chapterID,
				ChapterTitle: strings.TrimSpace(fcutil.StrOf(titleValue)),
				Para:         int(fcutil.Num(at(row, "start_para"))),
			}
			key := fmt.Sprintf("%d|%s|%d", mark.StartMs, mark.ChapterID, mark.Para)
			if seen[key] {
				continue
			}
			seen[key] = true
			marks = append(marks, mark)
		}
	}
	if len(marks) == 0 {
		return NarrationEpisodeLocation{}, errors.New("这一集没有章节映射")
	}
	sort.SliceStable(marks, func(i, j int) bool { return marks[i].StartMs < marks[j].StartMs })
	loc := NarrationEpisodeLocation{Marks: marks}
	saveNarrationEpisodeLocation(abook, item, loc)
	return loc, nil
}

// NarrationRow 正文段落到有声音频的映射行。
type NarrationRow struct {
	Container int    // 正文段落序号
	Element   int    // 段内块序号
	Order     int    // 全局朗读顺序
	AudioItem string // 有声集 id
	Para      int    // 该集里的段落序号
	Start     int64  // 该段在这一集音频里的起点（毫秒）
}

// NarrationCue 主播剧本字幕块：段落 + 毫秒。
// start_para_off/end_para_off 实测与口播稿切段不一致，不再参与前端对时。
type NarrationCue struct {
	Para     int
	StartOff int
	EndPara  int
	EndOff   int
	Start    int64
	End      int64
}

// NarrationCatalog 取真人主播的播放目录（abook 自己的目录，不是小说目录）。
func (a *AppApi) NarrationCatalog(abookID string) ([]NarrationEpisode, error) {
	id := strings.TrimSpace(abookID)
	if id == "" {
		return nil, errors.New("abook_id 不能为空")
	}
	raw, err := a.cachedNarrationCatalog(id)
	if err != nil {
		return nil, err
	}
	out := make([]NarrationEpisode, 0, len(raw))
	for i, it := range raw {
		item := strings.TrimSpace(it.id)
		if item == "" {
			continue
		}
		title := strings.TrimSpace(it.title)
		if title == "" {
			title = fmt.Sprintf("第%d集", i+1)
		}
		out = append(out, NarrationEpisode{ID: item, Title: title, Index: it.index})
	}
	return out, nil
}

type narrationCatalogCache struct {
	Schema string                      `json:"schema"`
	Items  []narrationCatalogCacheItem `json:"items"`
}

type narrationCatalogCacheItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Index int    `json:"index"`
}

func narrationCatalogCachePath(abookID string) (string, bool) {
	if !validNarrationCacheID(abookID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "catalogs", abookID+".json"), true
}

func loadNarrationCatalogCache(abookID string) ([]narrationChapter, bool) {
	path, ok := narrationCatalogCachePath(abookID)
	if !ok {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var cached narrationCatalogCache
	if json.Unmarshal(raw, &cached) != nil || cached.Schema != "fanqie-narration-catalog-v1" || len(cached.Items) == 0 {
		return nil, false
	}
	out := make([]narrationChapter, 0, len(cached.Items))
	for i, it := range cached.Items {
		if strings.TrimSpace(it.ID) == "" {
			continue
		}
		index := it.Index
		if index < 0 {
			index = i
		}
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = fmt.Sprintf("第%d集", index+1)
		}
		out = append(out, narrationChapter{id: it.ID, title: title, index: index})
	}
	return out, len(out) > 0
}

func saveNarrationCatalogCache(abookID string, items []narrationChapter) {
	path, ok := narrationCatalogCachePath(abookID)
	if !ok || len(items) == 0 {
		return
	}
	cached := narrationCatalogCache{Schema: "fanqie-narration-catalog-v1", Items: make([]narrationCatalogCacheItem, 0, len(items))}
	for i, it := range items {
		index := it.index
		if index < 0 {
			index = i
		}
		cached.Items = append(cached.Items, narrationCatalogCacheItem{ID: it.id, Title: it.title, Index: index})
	}
	raw, err := json.Marshal(cached)
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o644)
}

// NarrationLink 把正文章节对齐到有声集：返回覆盖本章的集列表与逐段映射。
// 表为空说明这本书没有做逐段对齐（例如主播只录了前几章），调用方再退回标题匹配。
func (a *AppApi) NarrationLink(bookID, itemID, abookID string) ([]NarrationEpisode, []NarrationRow, error) {
	book := strings.TrimSpace(bookID)
	item := strings.TrimSpace(itemID)
	abook := strings.TrimSpace(abookID)
	if book == "" || item == "" || abook == "" {
		return nil, nil, errors.New("book_id、item_id、abook_id 都不能为空")
	}
	payload, err := a.audioCall("/reader/audio/timepoint/", [][2]string{
		{"book_id", book}, {"item_id", item}, {"tone_id", "0"}, {"req_type", "3"},
	})
	if err != nil {
		return nil, nil, err
	}
	pm := narrationParaMatch(payload)
	if pm == nil {
		return nil, nil, errors.New("章节对齐表为空")
	}
	episodes := parseNarrationEpisodes(at(pm, "item_ids"), abook)
	rows := parseNarrationRows(at(pm, "text_para_match_data"), abook)
	if len(rows) == 0 {
		return episodes, nil, errors.New("主播还没录到这一章，可以换 AI 音色")
	}
	// 章节可能跨集：按朗读顺序排，保证同一集的起点单调递增。
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Order != rows[j].Order {
			return rows[i].Order < rows[j].Order
		}
		if rows[i].Container != rows[j].Container {
			return rows[i].Container < rows[j].Container
		}
		return rows[i].Element < rows[j].Element
	})
	return episodes, rows, nil
}

func narrationParaMatch(payload any) map[string]any {
	if pm, ok := at(payload, "para_match_data").(map[string]any); ok {
		return pm
	}
	pm, _ := at(payload, "data", "para_match_data").(map[string]any)
	return pm
}

// NarrationScript 取一集主播剧本（口播稿）的段落。
func (a *AppApi) NarrationScript(abookID, itemID string) (Chapter, error) {
	abook := strings.TrimSpace(abookID)
	item := strings.TrimSpace(itemID)
	if abook == "" || item == "" {
		return Chapter{}, errors.New("abook_id 与 item_id 都不能为空")
	}
	if cached, ok := loadNarrationScriptCache(abook, item); ok {
		return cached, nil
	}
	if netstate.Offline() {
		return Chapter{}, errors.New("离线状态下这一集没有缓存口播稿")
	}
	raw, err := a.FetchChapters([]string{item}, abook, 3)
	if err != nil {
		return Chapter{}, err
	}
	text := raw[item]
	if strings.TrimSpace(text) == "" {
		return Chapter{}, errors.New("这一集没有剧本正文")
	}
	ch := ParseChapterXhtml(text)
	if len(ch.Paragraphs) == 0 {
		return Chapter{}, errors.New("剧本正文解析为空")
	}
	saveNarrationScriptCache(abook, item, ch)
	state, _ := loadNarrationTextState(abook, item)
	saveNarrationTextState(abook, item, true, state.CuesExist)
	return ch, nil
}

// NarrationCues 取一集字幕时间轴（段落 + 字符偏移 + 毫秒）。
func (a *AppApi) NarrationCues(abookID, itemID string) ([]NarrationCue, error) {
	abook := strings.TrimSpace(abookID)
	item := strings.TrimSpace(itemID)
	if abook == "" || item == "" {
		return nil, errors.New("abook_id 与 item_id 都不能为空")
	}
	if cached, ok := loadNarrationCuesCache(abook, item); ok {
		return cached, nil
	}
	if netstate.Offline() {
		return nil, errors.New("离线状态下这一集没有缓存字幕")
	}
	payload, err := a.audioCall("/reader/audio/timepoint/", [][2]string{
		{"book_id", abook}, {"item_id", item}, {"tone_id", "0"}, {"req_type", "2"},
	})
	if err != nil {
		return nil, err
	}
	out := []NarrationCue{}
	for _, p := range arrAt(at(payload, "data"), "time_points") {
		out = append(out, NarrationCue{
			Para:     int(fcutil.Num(at(p, "start_para"))),
			StartOff: int(fcutil.Num(at(p, "start_para_off"))),
			EndPara:  int(fcutil.Num(at(p, "end_para"))),
			EndOff:   int(fcutil.Num(at(p, "end_para_off"))),
			Start:    int64(fcutil.Num(at(p, "start_time"))),
			End:      int64(fcutil.Num(at(p, "end_time"))),
		})
	}
	saveNarrationCuesCache(abook, item, out)
	state, _ := loadNarrationTextState(abook, item)
	saveNarrationTextState(abook, item, state.ScriptExists, true)
	return out, nil
}

func parseNarrationEpisodes(v any, abookID string) []NarrationEpisode {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	list, _ := m[abookID].(map[string]any)
	if list == nil {
		if arr, ok := m[abookID].([]any); ok {
			out := make([]NarrationEpisode, 0, len(arr))
			for i, id := range arr {
				ep := narrationEpisodeValue(id, i)
				if ep.ID != "" {
					out = append(out, ep)
				}
			}
			return out
		}
		return nil
	}
	keys := make([]int, 0, len(list))
	for k := range list {
		if n, err := strconv.Atoi(k); err == nil {
			keys = append(keys, n)
		}
	}
	sort.Ints(keys)
	out := make([]NarrationEpisode, 0, len(keys))
	for _, k := range keys {
		ep := narrationEpisodeValue(list[strconv.Itoa(k)], k)
		if ep.ID != "" {
			out = append(out, ep)
		}
	}
	return out
}

func narrationEpisodeValue(value any, index int) NarrationEpisode {
	if id := strings.TrimSpace(fcutil.StrOf(value)); id != "" {
		return NarrationEpisode{ID: id, Index: index}
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return NarrationEpisode{Index: index}
	}
	id := fcutil.StrOf(at(raw, "item_id"))
	if id == "" {
		id = fcutil.StrOf(at(raw, "itemId"))
	}
	if id == "" {
		id = fcutil.StrOf(at(raw, "id"))
	}
	title := fcutil.StrOf(at(raw, "title"))
	if title == "" {
		title = fcutil.StrOf(at(raw, "item_title"))
	}
	if rawIndex := at(raw, "index"); rawIndex != nil {
		index = int(fcutil.Num(rawIndex))
	}
	return NarrationEpisode{ID: id, Title: title, Index: index}
}

func parseNarrationRows(v any, abookID string) []NarrationRow {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	rows, _ := m[abookID].([]any)
	out := make([]NarrationRow, 0, len(rows))
	for _, r := range rows {
		id := fcutil.StrOf(at(r, "item_id"))
		if id == "" {
			continue
		}
		out = append(out, NarrationRow{
			Container: int(fcutil.Num(at(r, "container_index"))),
			Element:   int(fcutil.Num(at(r, "element_index"))),
			Order:     int(fcutil.Num(at(r, "element_order"))),
			AudioItem: id,
			Para:      int(fcutil.Num(at(r, "para"))),
			Start:     int64(fcutil.Num(at(r, "start_time"))),
		})
	}
	return out
}

// narrationSegment 一章里的一段可播放音频：一章跨集时按顺序排成多段。
type narrationSegment struct {
	itemID    string
	title     string
	index     int
	url       string
	backupURL string
	encrypted bool
	key       string
	duration  float64
	points    []narrationStart
}

// narrationFromLink 用逐段对齐表构出整章的分段音频与正文段落时间轴。
func (a *AppApi) narrationFromLink(bookID, itemID, abookID string) (map[string]any, error) {
	episodes, rows, err := a.NarrationLink(bookID, itemID, abookID)
	if err != nil {
		return nil, err
	}
	var catalog []narrationChapter
	if cat, cerr := a.cachedNarrationCatalog(strings.TrimSpace(abookID)); cerr == nil {
		catalog = cat
	}
	return buildNarrationFromLink(episodes, rows, catalog, func(itemID string) (any, error) {
		return a.AudioPlayInfo(itemID, "0")
	})
}

func buildNarrationFromLink(episodes []NarrationEpisode, rows []NarrationRow, catalog []narrationChapter, playInfo func(string) (any, error)) (map[string]any, error) {
	titleOf := map[string]string{}
	indexOf := map[string]int{}
	knownIndex := map[string]bool{}
	for _, ep := range episodes {
		titleOf[ep.ID] = ep.Title
		indexOf[ep.ID] = ep.Index
		knownIndex[ep.ID] = true
	}
	// item_ids 只给 id 和序号，标题要回有声目录补；目录本身 15 分钟缓存，代价是一次请求
	for _, c := range catalog {
		titleOf[c.id] = c.title
		indexOf[c.id] = c.index
		knownIndex[c.id] = true
	}
	// 按出现顺序切段；同一集内的起点做单调修正，末尾用下一段起点收口。
	var segs []narrationSegment
	seen := map[string]int{}
	for _, r := range rows {
		idx, ok := seen[r.AudioItem]
		if !ok {
			idx = len(segs)
			seen[r.AudioItem] = idx
			index := idx
			if knownIndex[r.AudioItem] {
				index = indexOf[r.AudioItem]
			}
			segs = append(segs, narrationSegment{
				itemID: r.AudioItem, title: titleOf[r.AudioItem], index: index,
			})
		}
		seg := &segs[idx]
		if n := len(seg.points); n > 0 && r.Start < int64(seg.points[n-1].start) {
			continue // 服务端偶发回退行，丢掉保时间轴单调
		}
		seg.points = append(seg.points, narrationStart{para: float64(r.Container), start: float64(r.Start)})
	}
	if len(segs) == 0 {
		return nil, errors.New("章节对齐表没有可用分段")
	}
	for i := range segs {
		if strings.TrimSpace(segs[i].title) == "" {
			segs[i].title = fmt.Sprintf("第%d集", segs[i].index+1)
		}
		infoAny, err := playInfo(segs[i].itemID)
		if err != nil {
			return nil, err
		}
		info, _ := infoAny.(map[string]any)
		segs[i].url = fcutil.StrOf(at(info, "url"))
		segs[i].backupURL = fcutil.StrOf(at(info, "backupUrl"))
		segs[i].encrypted = fcutil.Truthy(at(info, "encrypted"))
		segs[i].key = fcutil.StrOf(at(info, "encryptionKey"))
		segs[i].duration = fcutil.Num(at(info, "duration"))
		if d := playInfoDuration(info); d > 0 {
			segs[i].duration = d
		}
		// 末段已知时长时用它收口，前端判断「本章读完」才有依据。
		n := len(segs[i].points)
		if n > 0 {
			if last := segs[i].points[n-1]; segs[i].duration > 0 && last.start < segs[i].duration*1000 {
				segs[i].points[n-1].end = segs[i].duration * 1000
			}
		}
	}
	outSegments := make([]any, 0, len(segs))
	allPoints := []any{}
	for i, seg := range segs {
		points := pointsToAny(seg.points)
		for _, p := range points {
			point := p.(map[string]any)
			enriched := make(map[string]any, len(point)+2)
			for key, value := range point {
				enriched[key] = value
			}
			enriched["segment"] = i
			enriched["audioItemId"] = seg.itemID
			allPoints = append(allPoints, enriched)
		}
		outSegments = append(outSegments, map[string]any{
			"itemId": seg.itemID, "title": seg.title, "index": fcutil.NumJSON(float64(seg.index)),
			"url": seg.url, "backupUrl": seg.backupURL, "encrypted": seg.encrypted,
			"encryptionKey": seg.key, "duration": fcutil.NumJSON(seg.duration),
			"points": points,
		})
	}
	first := segs[0]
	info := map[string]any{
		"url":           first.url,
		"backupUrl":     first.backupURL,
		"encrypted":     first.encrypted,
		"encryptionKey": first.key,
		"audioItemId":   first.itemID,
		"duration":      fcutil.NumJSON(first.duration),
		"points":        pointsToAny(first.points),
		"segments":      outSegments,
		"allPoints":     allPoints,
		"sync":          "para",
	}
	return info, nil
}

func pointsToAny(starts []narrationStart) []any {
	sort.SliceStable(starts, func(i, j int) bool { return starts[i].start < starts[j].start })
	points := make([]any, 0, len(starts))
	for i, s := range starts {
		var end any = int64(9007199254740991)
		if i+1 < len(starts) {
			end = fcutil.NumJSON(starts[i+1].start)
		} else if s.end > 0 {
			end = fcutil.NumJSON(s.end)
		}
		points = append(points, map[string]any{
			"para": fcutil.NumJSON(s.para), "start": fcutil.NumJSON(s.start), "end": end,
		})
	}
	return points
}

// playInfoDuration 从 playinfo 的 video_model 里取真实时长（秒）。
func playInfoDuration(info map[string]any) float64 {
	raw := fcutil.StrOf(at(info, "videoModel"))
	if raw == "" {
		// AudioPlayInfo 只透出驼峰字段；原始字段名兜底
		raw = fcutil.StrOf(at(info, "video_model"))
	}
	if raw == "" {
		return 0
	}
	v, err := fcutil.DecodeJSON([]byte(raw))
	if err != nil {
		return 0
	}
	return fcutil.Num(at(v, "video_duration"))
}
