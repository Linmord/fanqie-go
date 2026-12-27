package appapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var errPlazaProto = errors.New("广场接口返回了 protobuf 响应")

func (a *AppApi) plazaGetJSON(path string, extra [][2]string, cookie string) (map[string]any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	res, err := v2SendAsCookieHeaders(MSG_HOST, path, &rd.Device, extra, nil, msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/json"},
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("广场接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("广场接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 {
		return nil, errors.New("广场接口返回空响应")
	}
	if !bodyLooksJSON(body) {
		return nil, errPlazaProto
	}
	payload, err := parseJSONObjectBytes(body)
	if err != nil {
		return nil, fmt.Errorf("广场接口响应解析失败: %w", err)
	}
	if err := apiCodeError("广场接口", payload); err != nil {
		return nil, err
	}
	if data := asMap(payload["data"]); data != nil {
		return data, nil
	}
	return map[string]any{}, nil
}

func (a *AppApi) plazaPostJSON(path string, reqBody []byte, cookie string) (map[string]any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	res, err := v2SendAsCookieHeaders(MSG_HOST, path, &rd.Device, nil, reqBody, msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/json; charset=utf-8,application/x-protobuf"},
		{"Content-Type", "application/json; charset=utf-8"},
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("广场接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("广场接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 {
		return nil, errors.New("广场接口返回空响应")
	}
	if !bodyLooksJSON(body) {
		return nil, errors.New("广场接口返回了非 JSON 响应，请稍后重试")
	}
	payload, err := parseJSONObjectBytes(body)
	if err != nil {
		return nil, fmt.Errorf("广场接口响应解析失败: %w", err)
	}
	if err := apiCodeError("广场接口", payload); err != nil {
		return nil, err
	}
	if data := asMap(payload["data"]); data != nil {
		return data, nil
	}
	return map[string]any{}, nil
}

// PlazaFeed 调用书城广场 tab 接口（tab_type=33），返回 data 对象。
func (a *AppApi) PlazaFeed(cookie string) (map[string]any, error) {
	extra := [][2]string{
		{"filter_ids", ""},
		{"client_template", "12"},
		{"bottom_tab_type_list", "0,7,2,3,4"},
		{"offset", "0"},
		{"tab_index", "0"},
		{"stream_count", `[{"scene":"1","StreamCount":1,"StreamType":"1"}]`},
		{"client_req_type", "4"},
		{"last_tab_index", "0"},
		{"tab_type", "33"},
		{"last_tab_type", "0"},
		{"book_id", "0"},
		{"refresh_action_info", `{"first_screen_impression_gids":[],"has_active_refresh":true,"latest_impression_gids":"","refresh_type":3}`},
	}
	data, err := a.plazaGetJSON("/reading/bookapi/bookmall/tab/v", extra, cookie)
	if err == nil {
		return data, nil
	}
	if !errors.Is(err, errPlazaProto) {
		return nil, err
	}
	// 少数情况下上游对广场 tab 回 gzip protobuf；换刷新参数重试一次，争取拿到 JSON。
	retry := make([][2]string, 0, len(extra))
	for _, kv := range extra {
		if kv[0] == "client_req_type" {
			kv[1] = "1"
		}
		if kv[0] == "refresh_action_info" {
			kv[1] = `{"first_screen_impression_gids":[],"has_active_refresh":true,"latest_impression_gids":"","refresh_type":1}`
		}
		retry = append(retry, kv)
	}
	data, err2 := a.plazaGetJSON("/reading/bookapi/bookmall/tab/v", retry, cookie)
	if err2 == nil {
		return data, nil
	}
	if errors.Is(err2, errPlazaProto) {
		return nil, errors.New("广场接口返回 protobuf 数据，暂时无法解析，请稍后重试")
	}
	return nil, err2
}

// PlazaCellChange 调用广场翻页接口 cell/change/v。
func (a *AppApi) PlazaCellChange(cookie, sessionID, cellID, cellSubID string, nextOffset, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if strings.TrimSpace(cellSubID) == "" {
		cellSubID = "0"
	}
	extra := [][2]string{
		{"cell_id", cellID},
		{"cell_sub_id", cellSubID},
		{"limit", strconv.Itoa(limit)},
		{"offset", strconv.Itoa(nextOffset)},
		{"source_tab_type", "33"},
		{"post_id", "0"},
		{"page", "0"},
		{"client_req_type", "3"},
		{"tab_type", "33"},
		{"filter_ids", ""},
	}
	if strings.TrimSpace(sessionID) != "" {
		extra = append(extra, [2]string{"session_id", sessionID})
	}
	return a.plazaGetJSON("/reading/bookapi/bookmall/cell/change/v", extra, cookie)
}

// PlazaPostDetail 调用 post_data/multi_get/v1/ 拿帖子详情。
func (a *AppApi) PlazaPostDetail(cookie, postID string) (map[string]any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, errors.New("缺少帖子 ID")
	}
	body, _ := json.Marshal(map[string]any{
		"group_ids":  []string{postID},
		"group_type": 3,
		"source":     0,
	})
	return a.plazaPostJSON("/novel/articleapi/post_data/multi_get/v1/", body, cookie)
}

// PlazaPostComments 调用评论列表接口，返回 data 对象。
func (a *AppApi) PlazaPostComments(cookie, postID, cursor string, count int) (map[string]any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, errors.New("缺少帖子 ID")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	business := map[string]any{
		"author_user_id":                    "",
		"book_id":                           "",
		"comment_sort_debug":                false,
		"end_offset_time":                   0,
		"hit_interaction_data_migration_ab": false,
		"insert_comment_ids":                []string{},
		"is_last_episode":                   false,
		"item_count":                        0,
		"max_item_count":                    0,
		"need_count":                        true,
		"need_danmaku_occlusion_face_data":  false,
		"outflow_comment_count":             0,
		"para_index":                        0,
		"playlet_consume_duration_ms":       0,
		"playlet_item_consume_duration_ms":  0,
		"read_item_count":                   0,
		"req_type":                          0,
		"start_offset_time":                 0,
		"playlet_item_duration":             0,
	}
	body, _ := json.Marshal(map[string]any{
		"business_param": business,
		"comment_source": 5,
		"comment_type":   11,
		"count":          count,
		"cursor":         cursor,
		"group_id":       postID,
		"group_type":     3,
		"server_channel": 35,
	})
	path := "/novel/commentapi/comment/list/" + url.PathEscape(postID) + "/v1"
	return a.plazaPostJSON(path, body, cookie)
}
