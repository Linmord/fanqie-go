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

// plazaFallbackCellID 是公开广场「猜你喜欢」cell 的 ID。
// 当 bookmall/tab/v 未下发 tab_type=33（或 tab 内无可用 cell）时，只读改用
// bookmall/cell/change/v 拉取同一广场 cell 的首屏内容，并正常支持后续翻页。
const plazaFallbackCellID = "7571453529408159806"

func plazaTab33Usable(data map[string]any) bool {
	if data == nil {
		return false
	}
	usable := func(m map[string]any) bool {
		if m == nil || numI64(m["tab_type"]) != 33 {
			return false
		}
		switch cd := m["cell_data"].(type) {
		case map[string]any:
			return len(cd) > 0
		case []any:
			return len(cd) > 0
		}
		return false
	}
	switch tv := data["tab_item"].(type) {
	case map[string]any:
		return usable(tv)
	case []any:
		for _, it := range tv {
			if m, ok := it.(map[string]any); ok && usable(m) {
				return true
			}
		}
	}
	return false
}

func (a *AppApi) plazaFeedWithFallback(cookie string, data map[string]any) (map[string]any, error) {
	if plazaTab33Usable(data) {
		return data, nil
	}
	change, err := a.PlazaCellChange(cookie, "", plazaFallbackCellID, "0", 0, 10)
	if err != nil {
		return nil, fmt.Errorf("广场无可用内容，只读兜底加载失败: %w", err)
	}
	if change == nil || change["cell_view"] == nil {
		return data, nil
	}
	return map[string]any{
		"cell_view":   change["cell_view"],
		"session_id":  change["session_id"],
		"next_offset": change["next_offset"],
		"has_more":    change["has_more"],
	}, nil
}

func (a *AppApi) plazaGetJSON(path string, extra [][2]string, cookie string) (map[string]any, error) {
	payload, err := a.plazaGetPayload(path, extra, cookie)
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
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
		return a.plazaFeedWithFallback(cookie, data)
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
		return a.plazaFeedWithFallback(cookie, data)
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
		"aid":        1967,
		"group_ids":  []string{postID},
		"group_type": 3,
		"source":     8,
	})
	return a.plazaPostJSON("/novel/articleapi/post_data/multi_get/v1/", body, cookie)
}

// PlazaPostComments 调用评论列表接口，返回 data 对象。
func (a *AppApi) PlazaPostComments(cookie, postID, cursor string, count int) (map[string]any, error) {
	return a.PlazaPostCommentsWithBook(cookie, postID, "", cursor, count)
}

// communityBusinessParam 构造社区/圈子帖子评论相关的 business_param（与 APP 抓包字段一致）。
func communityBusinessParam(bookID string, paraIndex int64) map[string]any {
	return map[string]any{
		"author_user_id":                    "",
		"book_id":                           bookID,
		"comment_sort_debug":                false,
		"end_offset_time":                   0,
		"hit_interaction_data_migration_ab": false,
		"is_last_episode":                   false,
		"item_count":                        0,
		"max_item_count":                    0,
		"need_count":                        true,
		"need_danmaku_occlusion_face_data":  false,
		"outflow_comment_count":             0,
		"para_index":                        paraIndex,
		"playlet_consume_duration_ms":       0,
		"playlet_item_consume_duration_ms":  0,
		"read_item_count":                   0,
		"req_type":                          0,
		"start_offset_time":                 0,
		"playlet_item_duration":             0,
		"related_album_id":                  0,
	}
}

// PlazaPostCommentsWithBook 调用评论列表接口（可带 book_id），返回 data 对象。
func (a *AppApi) PlazaPostCommentsWithBook(cookie, postID, bookID, cursor string, count int) (map[string]any, error) {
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
	business := communityBusinessParam(strings.TrimSpace(bookID), 0)
	delete(business, "related_album_id")
	business["insert_comment_ids"] = []string{}
	body, _ := json.Marshal(map[string]any{
		"aid":               1967,
		"business_param":    business,
		"comment_source":    5,
		"comment_type":      11,
		"compliance_status": 0,
		"count":             count,
		"cursor":            cursor,
		"group_id":          postID,
		"group_type":        3,
		"server_channel":    35,
	})
	path := "/novel/commentapi/comment/list/" + url.PathEscape(postID) + "/v1/"
	return a.plazaPostJSON(path, body, cookie)
}

// PlazaCommentReplies 调用回复列表接口（/novel/commentapi/reply/list/{commentID}/v1/），返回 data 对象。
func (a *AppApi) PlazaCommentReplies(cookie, postID, commentID, bookID, cursor string, count int) (map[string]any, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, errors.New("缺少评论 ID")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	business := communityBusinessParam(strings.TrimSpace(bookID), 0)
	delete(business, "related_album_id")
	business["insert_comment_ids"] = []string{}
	body, _ := json.Marshal(map[string]any{
		"aid":               1967,
		"business_param":    business,
		"comment_id":        commentID,
		"comment_source":    5,
		"comment_type":      11,
		"compliance_status": 0,
		"count":             count,
		"cursor":            cursor,
		"group_id":          strings.TrimSpace(postID),
		"group_type":        3,
		"server_channel":    35,
	})
	path := "/novel/commentapi/reply/list/" + url.PathEscape(commentID) + "/v1/"
	return a.plazaPostJSON(path, body, cookie)
}
