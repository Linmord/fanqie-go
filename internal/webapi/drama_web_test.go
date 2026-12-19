package webapi

import (
	"errors"
	"strings"
	"testing"
)

func TestParseDramaWebPlay(t *testing.T) {
	raw := `{"main_url":"https://v11-hgweb.qznovelvod.com/abc/video.mp4?a=1\u0026b=2","url_expire":1797635829,"server_time":1797632040,"base_resp":{"StatusCode":0,"StatusMessage":""}}`
	u, err := parseDramaWebPlay([]byte(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if u.url != "https://v11-hgweb.qznovelvod.com/abc/video.mp4?a=1&b=2" {
		t.Errorf("url = %q", u.url)
	}
	if !u.direct {
		t.Error("官网回退的明文片源必须标记 direct")
	}
	if u.codec != "h264" {
		t.Errorf("codec = %q，想要 h264", u.codec)
	}
	if u.expireAt != 1797635829 {
		t.Errorf("expireAt = %d", u.expireAt)
	}
	if u.spadeA != "" || len(u.resolutions) != 0 {
		t.Errorf("明文源不应带密钥或多档清晰度: spadeA=%q resolutions=%d", u.spadeA, len(u.resolutions))
	}
}

func TestParseDramaWebPlayCleansEscapedURL(t *testing.T) {
	raw := `{"main_url":"https:\/\/cdn.example.com\/v.mp4?a=1&amp;b=2","url_expire":0,"server_time":1797632040}`
	u, err := parseDramaWebPlay([]byte(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if u.url != "https://cdn.example.com/v.mp4?a=1&b=2" {
		t.Errorf("url = %q", u.url)
	}
	// 没给 url_expire 时按 server_time + 1h 估算，保证进程内缓存还能按 TTL 生效。
	if u.expireAt != 1797632040+3600 {
		t.Errorf("expireAt = %d，想要 %d", u.expireAt, 1797632040+3600)
	}
}

func TestParseDramaWebPlayRejectsMissingURL(t *testing.T) {
	_, err := parseDramaWebPlay([]byte(`{"main_url":"","base_resp":{"StatusCode":0}}`))
	if err == nil {
		t.Fatal("空 main_url 应当报错")
	}
	_, err = parseDramaWebPlay([]byte(`{"main_url":"ftp://cdn.example.com/v.mp4"}`))
	if err == nil {
		t.Fatal("非 http(s) 直链应当报错")
	}
}

func TestWebDramaUnavailableMatches(t *testing.T) {
	var err error = webDramaUnavailable{status: 403, reason: "public_fallback_unavailable"}
	if !isWebDramaUnavailable(err) {
		t.Fatal("isWebDramaUnavailable 没认出官网 403")
	}
	if !strings.Contains(err.Error(), "public_fallback_unavailable") {
		t.Errorf("错误文案丢了上游原因: %v", err)
	}
	if isWebDramaUnavailable(errors.New("timeout")) {
		t.Fatal("普通网络错误不应被当成官网明确拒绝")
	}
}

func TestExtractWebVidListPrefersSeriesDetail(t *testing.T) {
	html := `<script>window.__X__={"recommendations":{"items":[{"vid_list":["v1_recommendedshouldnotwin"]}]},"seriesDetail":{"series_id":"1","vid_list":["v1_aaaaaaaaaaaaaaaaaaaaaaaaaaa","v1_bbbbbbbbbbbbbbbbbbbbbbbbbbb"],"accessible_episode_cnt":2}}</script>`
	got := extractWebVidList(html)
	if len(got) != 2 || got[0] != "v1_aaaaaaaaaaaaaaaaaaaaaaaaaaa" || got[1] != "v1_bbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("extractWebVidList = %v", got)
	}
}

func TestExtractWebVidListEmptyWhenMissing(t *testing.T) {
	if got := extractWebVidList(`<html><body>no data</body></html>`); len(got) != 0 {
		t.Fatalf("没有 vid_list 时应返回空，实际 %v", got)
	}
}

func TestApplyWebVidMappingByEpisodeIndex(t *testing.T) {
	episodes := []any{
		map[string]any{"index": 1, "videoId": "9000000000000000001"},
		map[string]any{"index": 2, "videoId": "9000000000000000002"},
		map[string]any{"index": 9, "videoId": "9000000000000000009"},
	}
	defer func() {
		webVidMu.Lock()
		delete(webVidByApp, "9000000000000000001")
		delete(webVidByApp, "9000000000000000002")
		delete(webVidByApp, "9000000000000000009")
		webVidMu.Unlock()
	}()
	applyWebVidMapping([]string{"v1_aaaaaaaaaaaaaaaaaaaaaaaaaaa", "v1_bbbbbbbbbbbbbbbbbbbbbbbbbbb"}, episodes)
	if got := lookupWebVid("9000000000000000001"); got != "v1_aaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("第 1 集映射 = %q", got)
	}
	if got := lookupWebVid("9000000000000000002"); got != "v1_bbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Errorf("第 2 集映射 = %q", got)
	}
	if got := lookupWebVid("9000000000000000009"); got != "" {
		t.Errorf("超出 vid_list 范围的集数不应有映射，实际 %q", got)
	}
}
