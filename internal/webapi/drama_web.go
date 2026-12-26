package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

// 官网网页播放器的公开回退取址：POST {"item_id":"<视频id>"} → 明文 H.264 MP4 直链。
// 不依赖 App 签名、设备注册和 CENC 解密，2026-12 实测 0.2–0.6s 返回、支持 Range。
// 限制：游客只放开前几集，其余集数返回 HTTP 403 {"error":"public_fallback_unavailable"}。
const (
	hgWebOrigin  = "https://hongguoduanju.com"
	hgWebReferer = "https://hongguoduanju.com/"
	hgWebUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0"
)

// 变量而不是常量：单测用 httptest 替换成假官网接口。
var hgWebPlayURL = "https://hongguoduanju.com/api/video/protected/fallback-play-info"

// webDramaUnavailable 表示官网公开回退明确拒绝这一集（不在游客可播范围）。
type webDramaUnavailable struct {
	status int
	reason string
}

func (e webDramaUnavailable) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("官网公开片源未开放这一集（HTTP %d %s）", e.status, e.reason)
	}
	return fmt.Sprintf("官网公开片源未开放这一集（HTTP %d）", e.status)
}

func isWebDramaUnavailable(err error) bool {
	var target webDramaUnavailable
	return errors.As(err, &target)
}

// IsWebDramaUnavailable 判断错误是不是官网公开回退明确不开放这一集（HTTP 403 等）。
func IsWebDramaUnavailable(err error) bool { return isWebDramaUnavailable(err) }

// fetchDramaWebURL 调官网网页播放器的公开回退接口取当前集的明文播放地址。
func fetchDramaWebURL(videoID string) (dramaURL, error) {
	return fetchDramaWebURLContext(context.Background(), videoID)
}

func fetchDramaWebURLContext(ctx context.Context, videoID string) (dramaURL, error) {
	release, err := dramaFetchGate.acquire(ctx)
	if err != nil {
		return dramaURL{}, classifyDramaTransportError("官网取址", err)
	}
	defer release()
	payload, _ := json.Marshal(map[string]string{"item_id": videoID})
	res, err := fcutil.Get(hgWebPlayURL).
		Header("Accept", "application/json, text/plain, */*").
		Header("Content-Type", "application/json").
		Header("Origin", hgWebOrigin).
		Header("Referer", hgWebReferer).
		Header("User-Agent", hgWebUA).
		Timeout(12).
		Post(payload).
		Send()
	if err != nil {
		return dramaURL{}, classifyDramaTransportError("官网取址请求", err)
	}
	if res.Status != 200 {
		reason := ""
		if v, derr := decodeStrict(res.Body); derr == nil {
			reason = fcutil.StrOf(at(v, "error"))
		}
		return dramaURL{}, classifyDramaStatusError("官网公开取址", res.Status, reason, parseRetryAfterHeader(res.Header))
	}
	return parseDramaWebPlay(res.Body)
}

// parseDramaWebPlay 解析公开回退接口的响应正文，单独拆出来便于单测。
func parseDramaWebPlay(body []byte) (dramaURL, error) {
	v, err := decodeStrict(body)
	if err != nil {
		return dramaURL{}, transientDramaError(fmt.Sprintf("官网取址响应解析失败: %v", err), err)
	}
	if base := at(v, "base_resp"); base != nil {
		if code := fcutil.Num(at(base, "StatusCode")); code != 0 {
			msg := fmt.Sprintf("官网取址失败: code=%d %s", int(code), fcutil.StrOf(at(base, "StatusMessage")))
			return dramaURL{}, classifyDramaMessageError(msg, nil)
		}
	}
	raw := cleanWebMediaURL(fcutil.StrOf(at(v, "main_url")))
	if !validWebMediaURL(raw) {
		return dramaURL{}, permanentDramaError("官网取址没有返回可播放地址", nil)
	}
	out := dramaURL{
		url:      raw,
		codec:    "h264",
		direct:   true,
		expireAt: int64(fcutil.Num(at(v, "url_expire"))),
	}
	if out.expireAt <= 0 {
		// 没给过期时间时按一小时估，让进程内地址缓存仍能按 TTL 工作。
		if st := int64(fcutil.Num(at(v, "server_time"))); st > 0 {
			out.expireAt = st + 3600
		}
	}
	return out, nil
}

// cleanWebMediaURL 去掉官网 JSON 里可能出现的转义斜杠与 HTML 实体。
func cleanWebMediaURL(raw string) string {
	u := strings.TrimSpace(raw)
	u = strings.ReplaceAll(u, `\/`, "/")
	u = strings.ReplaceAll(u, `\u0026`, "&")
	u = strings.ReplaceAll(u, "&amp;", "&")
	return u
}

func validWebMediaURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

// 有一部分剧在官网公开回退接口里只认 v1_… 形式的视频 id，数字 videoId 会 403。
// 官网详情页的 SSR 数据里带一份 vid_list（游客只含前几集，按集数顺序排列），
// 用它把 App 分集表里的数字 videoId 对齐到 v1 id；对齐结果只在内存里缓存。
type webVidListEntry struct {
	vids []string
	at   time.Time
}

var (
	webVidMu    sync.Mutex
	webVidByApp = map[string]string{}
	webVidLists = map[string]webVidListEntry{}
)

const webVidCacheTTL = 30 * time.Minute

// lookupWebVid 查 App 数字 videoId 对应的官网 v1 视频 id；没有映射时返回空串。
func lookupWebVid(videoID string) string {
	webVidMu.Lock()
	defer webVidMu.Unlock()
	return webVidByApp[videoID]
}

// PrimeDramaWebVids 按集数顺序把 App 分集表里的数字 videoId 对到官网详情页的 vid_list。
func PrimeDramaWebVids(seriesID string, episodes []any) error {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return errors.New("series_id 不能为空")
	}
	vids, err := fetchDramaWebVidList(seriesID)
	if err != nil {
		return err
	}
	applyWebVidMapping(vids, episodes)
	return nil
}

// applyWebVidMapping 把官网 vid_list 按集数顺序写进 videoId → v1 id 映射；越界的集数跳过。
func applyWebVidMapping(vids []string, episodes []any) {
	webVidMu.Lock()
	defer webVidMu.Unlock()
	for _, it := range episodes {
		ep, _ := it.(map[string]any)
		if ep == nil {
			continue
		}
		idx, _ := ep["index"].(int)
		vid, _ := ep["videoId"].(string)
		if idx <= 0 || idx > len(vids) || vid == "" {
			continue
		}
		webVidByApp[vid] = vids[idx-1]
	}
}

func fetchDramaWebVidList(seriesID string) ([]string, error) {
	return fetchDramaWebVidListContext(context.Background(), seriesID)
}

func fetchDramaWebVidListContext(ctx context.Context, seriesID string) ([]string, error) {
	webVidMu.Lock()
	if e, ok := webVidLists[seriesID]; ok && time.Since(e.at) < webVidCacheTTL {
		webVidMu.Unlock()
		return e.vids, nil
	}
	webVidMu.Unlock()

	release, err := dramaFetchGate.acquire(ctx)
	if err != nil {
		return nil, classifyDramaTransportError("官网详情页请求", err)
	}
	defer release()
	pageURL := hgWebOrigin + "/detail?series_id=" + neturl.QueryEscape(seriesID)
	res, err := fcutil.Get(pageURL).
		Header("Accept", "text/html,application/xhtml+xml").
		Header("Referer", hgWebReferer).
		Header("User-Agent", hgWebUA).
		Timeout(15).
		Compress().
		Send()
	if err != nil {
		return nil, classifyDramaTransportError("官网详情页请求", err)
	}
	if res.Status != 200 {
		return nil, classifyDramaStatusError("官网详情页", res.Status, "", parseRetryAfterHeader(res.Header))
	}
	vids := extractWebVidList(res.Text())
	if len(vids) == 0 {
		return nil, permanentDramaError("官网详情页没有分集列表", nil)
	}
	webVidMu.Lock()
	webVidLists[seriesID] = webVidListEntry{vids: vids, at: time.Now()}
	webVidMu.Unlock()
	return vids, nil
}

// extractWebVidList 从官网详情页 SSR 的 HTML 里抠出 seriesDetail 下 "vid_list":[…] 的 v1 id。
func extractWebVidList(html string) []string {
	const marker = `"vid_list":[`
	searchFrom := 0
	if sd := strings.Index(html, `"seriesDetail":`); sd >= 0 {
		searchFrom = sd
	}
	rel := strings.Index(html[searchFrom:], marker)
	if rel < 0 {
		if searchFrom == 0 {
			return nil
		}
		rel = strings.Index(html, marker)
		if rel < 0 {
			return nil
		}
	} else {
		rel += searchFrom
	}
	rest := html[rel+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return nil
	}
	var raw []string
	if err := json.Unmarshal([]byte("["+rest[:end]+"]"), &raw); err != nil {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "v1_") {
			out = append(out, s)
		}
	}
	return out
}
