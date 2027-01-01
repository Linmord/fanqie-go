package appapi

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fanqie-go/internal/fcutil"
)

// 7.5.1 真包抓包（2026-01）确认的 APP 版本画像，用于搜索 tab / 书城听书频道等新接口。
var v2Search = v2Ver{Name: "7.5.1.32", Code: "75132"}

const (
	searchTabPath       = "/bookapi/search/tab/v"
	bookmallTabPath     = "/bookapi/bookmall/tab/v"
	bookmallChangeVPath = "/bookapi/bookmall/cell/change/v"
)

// signedGetV75 走 APP 签名通道 GET，使用 7.5.1 版本画像；空响应沿用 withEmptyRecovery。
func (a *AppApi) signedGetV75(path string, extra [][2]string, cookie string) (map[string]any, error) {
	body, err := a.withEmptyRecovery(func() (string, error) {
		rd, err := a.ready()
		if err != nil {
			return "", err
		}
		a.throttle(rd.Device.DeviceID)
		res, err := v2SendAsCookie(APP_BASE, path, &rd.Device, extra, nil, TIMEOUT, v2Search, cookie)
		if err != nil {
			return "", err
		}
		if res.Status != 200 {
			return "", fmt.Errorf("APP 接口返回 HTTP %d", res.Status)
		}
		if len(res.Body) == 0 {
			return "", errEmptyBody
		}
		payload, err := parseJSON(res.Body)
		if err != nil {
			return "", err
		}
		if code := fcutil.Num(at(payload, "code")); code != 0 {
			return "", fmt.Errorf("APP 接口错误 %v：%s", code, fcutil.StrOf(at(payload, "message")))
		}
		a.lastMu.Lock()
		a.lastRequest = time.Now()
		a.lastMu.Unlock()
		return string(res.Body), nil
	})
	if err != nil {
		return nil, err
	}
	payload, err := parseJSON([]byte(body))
	if err != nil {
		return nil, err
	}
	m, _ := payload.(map[string]any)
	if m == nil {
		return nil, errors.New("APP 接口响应不是 JSON 对象")
	}
	return m, nil
}

// SearchTab 搜索分类 tab（短剧/漫剧/漫画/听书/书籍/买书/全文/社区/用户/综合）。
// 7.5.1 抓包确认：必须带 tab_type/tab_name=store/use_correct/request_mode/bookshelf_search_plan 等
// APP 业务参数，否则桌面通道会拿到 HTTP 200 空 body（r2 的失败原因）。
func (a *AppApi) SearchTab(query string, tabType, offset int, passback, cookie string) (map[string]any, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("query 不能为空")
	}
	if tabType <= 0 {
		tabType = 1
	}
	if offset < 0 {
		offset = 0
	}
	if strings.TrimSpace(passback) == "" {
		passback = strconv.Itoa(offset)
	}
	login := "0"
	if strings.TrimSpace(cookie) != "" {
		login = "1"
	}
	extra := [][2]string{
		{"query", q},
		{"offset", strconv.Itoa(offset)},
		{"count", "0"},
		{"passback", passback},
		{"tab_type", strconv.Itoa(tabType)},
		{"tab_name", "store"},
		{"search_source", "1"},
		{"search_source_id", "rank_list#1#1"},
		{"clicked_content", "hot_query_rank"},
		{"use_correct", "true"},
		{"request_mode", "0"},
		{"is_first_enter_search", "false"},
		{"bookshelf_search_plan", "4"},
		{"bookstore_tab", "2"},
		{"user_is_login", login},
		{"use_lynx", "false"},
		{"pad_column_cover", "0"},
		{"only_feed", "false"},
		{"from_rs", "false"},
		{"only_large_card", "false"},
		{"product_id", "0"},
		{"live_room_id", "0"},
		{"seed_product_id", "0"},
		{"from_half_screen", "false"},
		{"last_consume_interval", "0"},
		{"last_book_consume_time", "0"},
		{"line_words_num", "0"},
		{"last_search_page_interval", "0"},
		{"version_code", v2Search.Code},
		{"version_name", v2Search.Name},
	}
	return a.signedGetV75(searchTabPath, extra, cookie)
}

// UserAuthorBooks 作者主页作品列表。
// GET /reading/user/author_book/get/v?user_id=&offset=&count=，data={data:[book],has_more,total}。
func (a *AppApi) UserAuthorBooks(userID string, offset, count int64, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	if count <= 0 {
		count = 10
	}
	if count > 50 {
		count = 50
	}
	return a.plazaGetJSON("/reading/user/author_book/get/v", [][2]string{
		{"user_id", userID},
		{"offset", fmt.Sprint(offset)},
		{"count", fmt.Sprint(count)},
	}, cookie)
}

// UserProfileTab 用户主页各 tab（点评=18 / 创作=17 / 讨论=19 / 作者有话说=2）。
// POST /novel/commentapi/user/profile/{user_id}/v1/，data={common_list_info,data_list,hightlight,tabs}。
func (a *AppApi) UserProfileTab(userID string, tabType int, cursor string, count int64, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	switch tabType {
	case 18, 17, 19, 2:
	default:
		return nil, fmt.Errorf("不支持的 tab_type: %d", tabType)
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	body := marshalBody(map[string]any{
		"aid":               AID,
		"comment_source":    1505,
		"target_user_id":    userID,
		"tab_type":          tabType,
		"count":             count,
		"cursor":            strings.TrimSpace(cursor),
		"profile_user_type": 0,
	})
	var lastErr error
	for _, p := range []string{
		fmt.Sprintf("/user/profile/%s/v1/", userID),
		fmt.Sprintf("/user/profile/%s/v1", userID),
	} {
		data, err := a.commentCall(p, body, false, COMMENT_BASE, cookie)
		if err == nil {
			m, _ := data.(map[string]any)
			if m == nil {
				m = map[string]any{}
			}
			return m, nil
		}
		lastErr = err
		if strings.Contains(err.Error(), "登录已失效") {
			return nil, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("用户主页接口返回空响应")
	}
	return nil, lastErr
}

// AudioChannelFirst 书城「听书」频道首屏（cell/change 之前的 tab/v）。
// 抓包参数：tab_type=5, tab_index=0, extra=4, client_req_type=4, classic_tab_style=v3。
func (a *AppApi) AudioChannelFirst(cookie string) (map[string]any, error) {
	extra := [][2]string{
		{"tab_type", "5"},
		{"tab_index", "0"},
		{"offset", "0"},
		{"stream_count", `[{"scene":"1","StreamCount":1,"StreamType":"1"}]`},
		{"client_req_type", "4"},
		{"extra", "4"},
		{"client_template", "12"},
		{"bottom_tab_type_list", "0,7,2,3,4"},
		{"classic_tab_style", "v3"},
		{"ecom_page_name", "bookmall"},
		{"version_code", v2Search.Code},
		{"version_name", v2Search.Name},
		{"os_version", "15"},
		{"language", "zh"},
		{"region", "CN"},
	}
	payload, err := a.signedGetV75(bookmallTabPath, extra, cookie)
	if err != nil {
		return nil, err
	}
	data, _ := at(payload, "data").(map[string]any)
	if data == nil {
		return nil, errors.New("听书频道首屏返回空数据")
	}
	return data, nil
}

// AudioChannelMore 书城听书频道翻页：GET /reading/bookapi/bookmall/cell/change/v。
// 关键参数：cell_id/plan_id(bookstore_id)/session_id/offset/algo_type=167/tab_type=5。
func (a *AppApi) AudioChannelMore(cellID, planID, sessionID string, offset, algoType int, cookie string) (map[string]any, error) {
	cellID = strings.TrimSpace(cellID)
	if cellID == "" {
		return nil, errors.New("cell_id 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	if algoType <= 0 {
		algoType = 167
	}
	extra := [][2]string{
		{"cell_id", cellID},
		{"tab_type", "5"},
		{"algo_type", strconv.Itoa(algoType)},
		{"offset", strconv.Itoa(offset)},
		{"client_req_type", "2"},
		{"limit", "0"},
		{"gender", "2"},
		{"client_template", "12"},
		{"version_code", v2Search.Code},
		{"version_name", v2Search.Name},
	}
	if p := strings.TrimSpace(planID); p != "" {
		extra = append(extra, [2]string{"plan_id", p})
	}
	if s := strings.TrimSpace(sessionID); s != "" {
		extra = append(extra, [2]string{"session_id", s})
	}
	payload, err := a.signedGetV75(bookmallChangeVPath, extra, cookie)
	if err != nil {
		return nil, err
	}
	data, _ := at(payload, "data").(map[string]any)
	if data == nil {
		return nil, errors.New("听书频道翻页返回空数据")
	}
	return data, nil
}
