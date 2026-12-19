package appapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

const (
	// VIDEO_SHELF_HOST 视频书架（短剧收藏）与小说书架不在同一个域：
	// 小说走 fanqienovel.com 的签名接口，短剧走 App 侧 api5-normal-lq。
	VIDEO_SHELF_HOST = "https://api5-normal-lq.fqnovel.com"
	// VideoShelfInfoPath 返回短剧收藏的完整书目信息（标题、封面、简介、首集 vid、总集数）。
	VideoShelfInfoPath = "/reading/bookapi/bookshelf/video/info/v1/"
	// VideoShelfListPath 是 App「追剧」页当前使用的列表接口；info 接口在部分账号上
	// 收藏成功后仍返回空，作为旧号兜底。
	VideoShelfListPath = "/reading/bookapi/bookshelf/video/list/v1/"
	// VideoShelfUpdatePath 收藏/取消收藏短剧。body 必须 gzip，video_shelf_operate_type 0 收藏 1 取消。
	VideoShelfUpdatePath = "/reading/bookapi/bookshelf/video/update/v1/"
)

const (
	videoShelfPageSize      = 100
	videoShelfMaxPages      = 5
	videoShelfMaxEntries    = videoShelfPageSize * videoShelfMaxPages
	videoShelfEnrichWorkers = 4
	videoShelfTimeout       = 8
)

// VideoShelfEntry 是视频书架里的一条短剧收藏。
type VideoShelfEntry struct {
	SeriesID     string
	Title        string
	Cover        string
	Intro        string
	Vid          string
	EpisodeCount int
	Status       int
	CollectMs    int64
	UpdateMs     int64
	Category     string
}

func videoShelfHeaders(req *fcutil.Req, cookie string) *fcutil.Req {
	req = req.
		Header("User-Agent", APP_UA).
		Header("Accept", "application/json").
		Header("x-ss-dp", AID).
		Header("lc", "101").
		Header("x-reading-request", fmt.Sprintf("%d-%d", time.Now().UnixMilli(), rand.Int31())).
		Timeout(videoShelfTimeout)
	if cookie != "" {
		req = req.Header("Cookie", cookie)
	}
	return req
}

// VideoShelf 拉取当前账号的全部短剧收藏。
// 这条通道只用轻签名头（UA/x-ss-dp/lc/x-reading-request）+ Cookie，不能复用正文的 appsign。
func (a *AppApi) VideoShelf(cookie, uid string) ([]VideoShelfEntry, error) {
	cookie = strings.TrimSpace(cookie)
	uid = strings.TrimSpace(uid)
	if cookie == "" {
		return nil, errors.New("请先登录番茄账号")
	}
	if uid == "" {
		return nil, errors.New("登录信息里没有用户 id，请重新登录")
	}
	// info 接口一次返回标题/封面/简介/集数，优先用它；部分新号收藏后 info 仍为空，
	// 这时退回 App「追剧」页的 list 接口，只拿 series_id 再逐部补详情。
	out, ierr := a.videoShelfPage(cookie, uid, VideoShelfInfoPath)
	if ierr == nil && len(out) > 0 {
		return out, nil
	}
	if ierr != nil {
		return nil, ierr
	}
	fallback, ferr := a.videoShelfPage(cookie, uid, VideoShelfListPath)
	if ferr != nil {
		return nil, ferr
	}
	a.enrichVideoShelfEntries(fallback, cookie)
	return fallback, nil
}

func (a *AppApi) enrichVideoShelfEntries(entries []VideoShelfEntry, cookie string) {
	jobs := make(chan int, len(entries))
	for i := range entries {
		if entries[i].Title == "" {
			jobs <- i
		}
	}
	close(jobs)

	var wg sync.WaitGroup
	for worker := 0; worker < videoShelfEnrichWorkers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				a.enrichVideoShelfEntry(&entries[i], cookie)
			}
		}()
	}
	wg.Wait()
}

func (a *AppApi) videoShelfPage(cookie, uid, path string) ([]VideoShelfEntry, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	out := make([]VideoShelfEntry, 0, videoShelfPageSize)
	offset := 0
	for page := 0; page < videoShelfMaxPages && len(out) < videoShelfMaxEntries; page++ {
		extra := [][2]string{
			{"target_user_id", uid},
			{"offset", strconv.Itoa(offset)},
			{"count", strconv.Itoa(videoShelfPageSize)},
		}
		u := VIDEO_SHELF_HOST + path + "?" + buildQuery(rd.Device, extra)
		res, err := videoShelfHeaders(fcutil.Get(u), cookie).Send()
		if err != nil {
			return nil, err
		}
		if res.Status != 200 {
			return nil, fmt.Errorf("短剧书架接口返回 HTTP %d", res.Status)
		}
		payload, err := parseJSON(res.Body)
		if err != nil {
			return nil, err
		}
		if code := fcutil.Num(at(payload, "code")); code != 0 {
			return nil, fmt.Errorf("短剧书架接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
		}
		data := at(payload, "data")
		arr, _ := at(data, "video_shelf_info").([]any)
		for _, raw := range arr {
			if len(out) >= videoShelfMaxEntries {
				break
			}
			if e, ok := normalizeVideoShelfEntry(raw); ok {
				out = append(out, e)
			}
		}
		if len(arr) < videoShelfPageSize || !fcutil.Truthy(at(data, "has_more")) || len(out) >= videoShelfMaxEntries {
			break
		}
		next := int(fcutil.Num(at(data, "next_offset")))
		if next <= offset {
			break
		}
		offset = next
	}
	return out, nil
}

func normalizeVideoShelfEntry(raw any) (VideoShelfEntry, bool) {
	video := at(raw, "video_data")
	id := strings.TrimSpace(fcutil.StrOf(at(raw, "series_id")))
	if id == "" {
		id = strings.TrimSpace(fcutil.StrOf(at(video, "series_id")))
	}
	if id == "" {
		return VideoShelfEntry{}, false
	}
	collectMs := int64(fcutil.Num(at(raw, "collect_time")))
	if collectMs < 1e12 {
		collectMs *= 1000
	}
	updateMs := int64(fcutil.Num(at(raw, "last_operate_time")))
	if updateMs < 1e12 {
		updateMs *= 1000
	}
	if collectMs <= 0 {
		collectMs = updateMs
	}
	if updateMs <= 0 {
		updateMs = collectMs
	}
	category := ""
	if rawCat := fcutil.StrOf(at(raw, "category_schema")); rawCat != "" {
		var cats []struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(rawCat), &cats) == nil {
			names := make([]string, 0, 2)
			for _, c := range cats {
				if strings.TrimSpace(c.Name) != "" {
					names = append(names, strings.TrimSpace(c.Name))
				}
				if len(names) >= 2 {
					break
				}
			}
			category = strings.Join(names, " / ")
		}
	}
	return VideoShelfEntry{
		SeriesID:     id,
		Title:        fcutil.StrOf(at(raw, "series_title")),
		Cover:        fcutil.StrOf(at(raw, "series_cover_url")),
		Intro:        fcutil.StrOf(at(raw, "series_intro")),
		Vid:          fcutil.StrOf(at(video, "vid")),
		EpisodeCount: int(fcutil.Num(at(video, "episode_cnt"))),
		Status:       int(fcutil.Num(at(raw, "series_status"))),
		CollectMs:    collectMs,
		UpdateMs:     updateMs,
		Category:     category,
	}, true
}

// enrichVideoShelfEntry 给 list 接口的稀疏条目补详情（标题/封面/首集/集数）。
func (a *AppApi) enrichVideoShelfEntry(e *VideoShelfEntry, cookie string) {
	raw, err := a.VideoSeries(e.SeriesID, "", cookie)
	if err != nil {
		return
	}
	payload, err := parseJSON([]byte(raw))
	if err != nil {
		return
	}
	info := at(at(payload, "data"), "video_data")
	if info == nil {
		return
	}
	if e.Title == "" {
		e.Title = fcutil.StrOf(at(info, "series_title"))
	}
	if e.Intro == "" {
		e.Intro = fcutil.StrOf(at(info, "series_intro"))
	}
	if e.EpisodeCount == 0 {
		e.EpisodeCount = int(fcutil.Num(at(info, "episode_cnt")))
	}
	if list, _ := at(info, "video_list").([]any); len(list) > 0 {
		first := list[0]
		if e.Vid == "" {
			e.Vid = fcutil.StrOf(at(first, "vid"))
		}
		if e.Cover == "" {
			e.Cover = fcutil.StrOf(at(first, "cover"))
		}
	}
}

// VideoShelfUpdate 收藏或取消收藏一部短剧。cancelled=false 收藏，true 取消。
func (a *AppApi) VideoShelfUpdate(cookie, uid, seriesID string, cancelled bool) error {
	cookie = strings.TrimSpace(cookie)
	uid = strings.TrimSpace(uid)
	seriesID = strings.TrimSpace(seriesID)
	if cookie == "" {
		return errors.New("请先登录番茄账号")
	}
	if uid == "" {
		return errors.New("登录信息里没有用户 id，请重新登录")
	}
	if seriesID == "" {
		return errors.New("series_id 不能为空")
	}
	rd, err := a.ready()
	if err != nil {
		return err
	}
	op := 0
	if cancelled {
		op = 1
	}
	body, err := json.Marshal(map[string]any{
		"is_cancelled": cancelled,
		"update_bookshelf_video_list": []any{map[string]any{
			"book_id":                  seriesID,
			"book_type":                2,
			"modify_time":              time.Now().UnixMilli(),
			"video_shelf_operate_type": op,
		}},
	})
	if err != nil {
		return err
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(body); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	extra := [][2]string{{"target_user_id", uid}}
	u := VIDEO_SHELF_HOST + VideoShelfUpdatePath + "?" + buildQuery(rd.Device, extra)
	req := videoShelfHeaders(fcutil.Get(u), cookie).
		Header("Content-Type", "application/json; charset=UTF-8").
		Header("Content-Encoding", "gzip").
		Post(gz.Bytes())
	res, err := req.Send()
	if err != nil {
		return err
	}
	if res.Status != 200 {
		return fmt.Errorf("短剧书架接口返回 HTTP %d", res.Status)
	}
	payload, err := parseJSON(res.Body)
	if err != nil {
		return err
	}
	if code := fcutil.Num(at(payload, "code")); code != 0 {
		return fmt.Errorf("短剧书架接口返回 code=%d %s", int(code), fcutil.StrOf(at(payload, "message")))
	}
	return nil
}
