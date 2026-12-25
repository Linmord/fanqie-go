package webapi

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	dramaSeasonsTTL   = 5 * time.Minute
	dramaSeasonsBatch = 6
)

// dramaSeasonsFetcher 抽象出取合集信息与批量详情两步，便于离线单测注入假实现。
type dramaSeasonsFetcher interface {
	BookPackFieldsSeries(seriesID string, fields []string, cookie string) (map[string]appapi.BookPackAlbumInfo, error)
	VideoSeriesV2Batch(seriesIDs []string, cookie string, concurrency int) map[string]appapi.VideoSeriesV2BatchResult
}

// newDramaSeasonsFetcher 默认直接用 AppApi；单测可替换成 fake。
var newDramaSeasonsFetcher = func(api *appapi.AppApi) dramaSeasonsFetcher { return api }

type dramaSeasonsEntry struct {
	value map[string]any
	at    time.Time
}

var (
	dramaSeasonsMu     sync.Mutex
	dramaSeasonsCache  = make(map[string]dramaSeasonsEntry)
	dramaSeasonsFlight singleflight.Group
)

// GetDramaSeasons 取一部短剧所属合集的多季列表。
// 无原著的短剧（如《算死仙》）靠 book_pack_fields 的 album_series_ids 拿全季 series_id，
// 再批量拉各季详情组装成季列表；结果按 seriesID 缓存 5 分钟。
func GetDramaSeasons(api *appapi.AppApi, seriesID, cookie string) (map[string]any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("series_id 不能为空")
	}
	if api == nil {
		return nil, fmt.Errorf("短剧需要 APP 通道，客户端未初始化")
	}
	if cached, ok := cachedDramaSeasons(seriesID, time.Now()); ok {
		return cached, nil
	}
	v, err, _ := dramaSeasonsFlight.Do(seriesID, func() (any, error) {
		if cached, ok := cachedDramaSeasons(seriesID, time.Now()); ok {
			return cached, nil
		}
		fetcher := newDramaSeasonsFetcher(api)
		out, err := buildDramaSeasons(fetcher, seriesID, cookie)
		if err != nil {
			return nil, err
		}
		// 部分季拉取失败/缺失时不写 5 分钟缓存，避免长时间展示缺季列表。
		if partial, _ := out["partial"].(bool); !partial {
			storeDramaSeasons(seriesID, out)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func cachedDramaSeasons(seriesID string, now time.Time) (map[string]any, bool) {
	dramaSeasonsMu.Lock()
	defer dramaSeasonsMu.Unlock()
	e, ok := dramaSeasonsCache[seriesID]
	if !ok || now.Sub(e.at) >= dramaSeasonsTTL {
		return nil, false
	}
	return e.value, true
}

func storeDramaSeasons(seriesID string, value map[string]any) {
	dramaSeasonsMu.Lock()
	dramaSeasonsCache[seriesID] = dramaSeasonsEntry{value: value, at: time.Now()}
	for k, e := range dramaSeasonsCache {
		if time.Since(e.at) > 2*dramaSeasonsTTL {
			delete(dramaSeasonsCache, k)
		}
	}
	dramaSeasonsMu.Unlock()
}

func clearDramaSeasonsCache() {
	dramaSeasonsMu.Lock()
	dramaSeasonsCache = make(map[string]dramaSeasonsEntry)
	dramaSeasonsMu.Unlock()
}

// buildDramaSeasons 是 GetDramaSeasons 的纯组装逻辑（不读写全局缓存），
// 输入 book_pack_fields 的合集信息与批量详情，输出前端季列表结构。
func buildDramaSeasons(fetcher dramaSeasonsFetcher, seriesID, cookie string) (map[string]any, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("series_id 不能为空")
	}
	pack, err := fetcher.BookPackFieldsSeries(seriesID, appapi.DefaultDramaAlbumFields, cookie)
	if err != nil {
		return nil, fmt.Errorf("查询短剧合集失败: %w", err)
	}
	// 严格按请求的 seriesID 取，不在 map 里随机挑一个兜底（Go map 遍历序不稳定）。
	info, ok := pack[seriesID]
	if !ok {
		return nil, fmt.Errorf("短剧合集接口没有返回 %s 的信息", seriesID)
	}

	// 保序去重；数组顺序就是第 1..N 季的顺序，且包含当前季自己。
	ids := make([]string, 0, len(info.AlbumSeriesIDs)+1)
	seen := make(map[string]bool, len(info.AlbumSeriesIDs)+1)
	for _, raw := range info.AlbumSeriesIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if !seen[seriesID] {
		seen[seriesID] = true
		ids = append(ids, seriesID)
	}

	albumID := info.AlbumID
	if albumID == "" || albumID == "0" {
		if cached, ok := cachedDramaDetail(seriesID, time.Now()); ok {
			albumID = relatedAlbumIDOf(cached.info)
		}
	}

	orderByID := make(map[string]int, len(ids))
	for i, id := range ids {
		orderByID[id] = i
	}
	currentOrder := info.SeriesInAlbumOrder
	if currentOrder <= 0 {
		if idx, ok := orderByID[seriesID]; ok {
			currentOrder = idx + 1
		}
	}

	failedIDs := make([]string, 0)
	out := map[string]any{
		"albumId":          albumID,
		"albumSerialCount": info.AlbumSerialCount,
		"currentOrder":     currentOrder,
		"seriesIds":        []string{},
		"seasons":          []any{},
		"partial":          false,
		"failedSeasonIds":  failedIDs,
	}
	if len(ids) == 0 {
		return out, nil
	}

	api, _ := fetcher.(*appapi.AppApi)
	results := fetcher.VideoSeriesV2Batch(ids, cookie, dramaSeasonsBatch)
	seasons := make([]any, 0, len(ids))
	finalIDs := make([]string, 0, len(ids))
	lastSeasonOrder := 0
	for _, id := range ids {
		result, ok := results[id]
		if !ok || result.Err != nil || strings.TrimSpace(result.Raw) == "" {
			failedIDs = append(failedIDs, id)
			continue
		}
		detail, err := parseDramaDetail(id, result.Raw)
		if err != nil {
			failedIDs = append(failedIDs, id)
			continue
		}
		// 按成功收集后的顺序连续编号；当前季若服务端给出 series_in_album_order，优先用真实季号。
		order := len(seasons)
		seasonOrder := order + 1
		if id == seriesID && info.SeriesInAlbumOrder > 0 {
			seasonOrder = info.SeriesInAlbumOrder
		}
		if seasonOrder <= lastSeasonOrder {
			seasonOrder = lastSeasonOrder + 1
		}
		lastSeasonOrder = seasonOrder
		rawInfo := detail.info
		title := fcutil.StrOf(at(rawInfo, "series_title"))
		cover := firstNonEmpty(fcutil.StrOf(at(rawInfo, "series_cover")), fcutil.StrOf(at(rawInfo, "cover")))
		count := int(fcutil.Num(at(rawInfo, "episode_cnt")))
		if count == 0 {
			count = len(detail.episodes)
		}
		relatedAlbum := relatedAlbumIDOf(rawInfo)
		if relatedAlbum == "" {
			relatedAlbum = albumID
		}
		if id == seriesID && (albumID == "" || albumID == "0") && relatedAlbum != "" {
			albumID = relatedAlbum
		}
		label := seasonLabelFromTitle(title)
		if label == "" {
			label = chineseSeasonLabel(seasonOrder)
		}
		season := map[string]any{
			"seriesId":       id,
			"title":          title,
			"label":          label,
			"episodeCount":   count,
			"cover":          cover,
			"contentType":    int(fcutil.Num(at(rawInfo, "content_type"))),
			"dramaType":      classifyDramaFromInfo(api, id, rawInfo),
			"videoPlatform":  int(fcutil.Num(at(rawInfo, "video_platform"))),
			"videoCategory":  fcutil.StrOf(at(rawInfo, "video_category_type")),
			"relatedAlbumId": relatedAlbum,
			"playable":       len(detail.episodes) > 0,
			"order":          order,
			"seasonOrder":    seasonOrder,
		}
		seasons = append(seasons, season)
		finalIDs = append(finalIDs, id)
	}
	out["albumId"] = albumID
	out["seasons"] = seasons
	out["seriesIds"] = finalIDs
	out["failedSeasonIds"] = failedIDs
	out["partial"] = len(failedIDs) > 0
	return out, nil
}

var seasonTitleRe = regexp.MustCompile(`第\s*([0-9一二三四五六七八九十百零〇两]+)\s*[季部]`)

// seasonLabelFromTitle 从标题里抽「第N季/部」并统一成中文数字标签（第一季、第二季…）。
func seasonLabelFromTitle(title string) string {
	m := seasonTitleRe.FindStringSubmatch(title)
	if len(m) < 2 {
		return ""
	}
	n := parseSeasonNumber(m[1])
	if n <= 0 {
		return ""
	}
	return chineseSeasonLabel(n)
}

func parseSeasonNumber(s string) int {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	digits := map[rune]int{
		'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	total, cur := 0, 0
	for _, r := range s {
		if d, ok := digits[r]; ok {
			cur = d
			continue
		}
		switch r {
		case '十':
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
		case '百':
			if cur == 0 {
				cur = 1
			}
			total += cur * 100
			cur = 0
		}
	}
	return total + cur
}

func chineseSeasonLabel(n int) string {
	if n <= 0 {
		return ""
	}
	return "第" + intToChinese(n) + "季"
}

func intToChinese(n int) string {
	digits := []string{"零", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	if n < 10 {
		return digits[n]
	}
	if n < 20 {
		if n == 10 {
			return "十"
		}
		return "十" + digits[n%10]
	}
	if n < 100 {
		s := digits[n/10] + "十"
		if n%10 != 0 {
			s += digits[n%10]
		}
		return s
	}
	if n < 1000 {
		s := digits[n/100] + "百"
		r := n % 100
		if r == 0 {
			return s
		}
		if r < 10 {
			return s + "零" + digits[r]
		}
		return s + intToChinese(r)
	}
	return strconv.Itoa(n)
}
