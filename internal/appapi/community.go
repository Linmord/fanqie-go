package appapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// 社区广场（只读）接口，复用书城双列 feed + KMP UGC 系列的签名与解析链路。

func (a *AppApi) plazaGetPayload(path string, extra [][2]string, cookie string) (map[string]any, error) {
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
		return nil, fmt.Errorf("广场接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("广场接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 {
		return nil, fmt.Errorf("广场接口返回空响应")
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
	return payload, nil
}

func plazaPayloadData(payload map[string]any) map[string]any {
	if payload == nil {
		return map[string]any{}
	}
	if data := asMap(payload["data"]); data != nil {
		return data
	}
	return map[string]any{}
}

// communityVersionCandidates 按 /v:version/ → /v1/ → /v 回退（同时兼容去掉末尾斜杠）。
func communityVersionCandidates(template string) []string {
	if !strings.Contains(template, "v:version") {
		return []string{template}
	}
	out := make([]string, 0, 6)
	for _, v := range []string{"v:version", "v1", "v"} {
		p := strings.Replace(template, "v:version", v, 1)
		out = append(out, p)
		if strings.HasSuffix(p, "/") {
			out = append(out, strings.TrimSuffix(p, "/"))
		}
	}
	return out
}

// communityGetVersioned 依次尝试版本路径。ok 为 nil 表示只要请求成功（code=0）即接受。
func (a *AppApi) communityGetVersioned(template string, extra [][2]string, cookie string, ok func(payload map[string]any) bool) (map[string]any, string, error) {
	var firstErr error
	candidates := communityVersionCandidates(template)
	for _, p := range candidates {
		payload, err := a.plazaGetPayload(p, extra, cookie)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ok != nil && !ok(payload) {
			if firstErr == nil {
				firstErr = fmt.Errorf("上游返回空数据")
			}
			continue
		}
		if os.Getenv("FANQIE_COMMUNITY_PATH_LOG") == "1" {
			fmt.Fprintf(os.Stderr, "社区接口版本路径: %s -> %s\n", template, p)
		}
		return payload, p, nil
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("上游返回空数据")
	}
	return nil, "", firstErr
}

// communityJSONNumOrString 大整数用 json.Number 原样输出，避免 float64 精度丢失。
func communityJSONNumOrString(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return json.Number("0")
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return json.Number(s)
	}
	if _, err := strconv.ParseUint(s, 10, 64); err == nil {
		return json.Number(s)
	}
	return s
}

// CommunityCellChangeReq 是社区广场翻页的请求参数。
type CommunityCellChangeReq struct {
	CellID     string
	CellSubID  string
	PlanID     string
	Offset     int64
	Limit      int
	TabType    int
	SessionID  string
	AlgoType   string
	VersionTag string
}

// CommunityTabV 拉取社区广场某个 tab 的首屏（bookmall/tab/v）。
func (a *AppApi) CommunityTabV(cookie string, tabType int) (map[string]any, error) {
	if tabType < 40 || tabType > 43 {
		tabType = 40
	}
	buildExtra := func(refreshType int) [][2]string {
		return [][2]string{
			{"filter_ids", ""},
			{"client_template", "12"},
			{"bottom_tab_type_list", "0,7,2,3,4"},
			{"offset", "0"},
			{"tab_index", "0"},
			{"stream_count", `[{"scene":"1","StreamCount":1,"StreamType":"1"}]`},
			{"client_req_type", "3"},
			{"last_tab_index", "0"},
			{"tab_type", strconv.Itoa(tabType)},
			{"last_tab_type", "0"},
			{"book_id", "0"},
			{"from", "community_square"},
			{"refresh_action_info", fmt.Sprintf(`{"first_screen_impression_gids":[],"has_active_refresh":true,"latest_impression_gids":"","refresh_type":%d}`, refreshType)},
		}
	}
	data, err := a.plazaGetJSON("/reading/bookapi/bookmall/tab/v", buildExtra(3), cookie)
	if err == nil {
		return data, nil
	}
	if !strings.Contains(err.Error(), "protobuf") {
		return nil, err
	}
	// 上游偶发返回 protobuf：换刷新参数重试一次，争取拿到 JSON。
	extra := buildExtra(1)
	for i := range extra {
		if extra[i][0] == "client_req_type" {
			extra[i][1] = "1"
		}
	}
	data, err2 := a.plazaGetJSON("/reading/bookapi/bookmall/tab/v", extra, cookie)
	if err2 == nil {
		return data, nil
	}
	if err2 != nil && strings.Contains(err2.Error(), "protobuf") {
		return nil, fmt.Errorf("社区广场接口返回 protobuf 数据，暂时无法解析，请稍后重试")
	}
	return nil, err2
}

// CommunityCellChange 拉取社区广场下一页：优先 POST JSON，失败/空时 GET 兜底一次。
func (a *AppApi) CommunityCellChange(cookie string, req CommunityCellChangeReq) (map[string]any, error) {
	if req.TabType < 40 || req.TabType > 43 {
		req.TabType = 40
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if strings.TrimSpace(req.CellSubID) == "" {
		req.CellSubID = "0"
	}
	if strings.TrimSpace(req.PlanID) == "" {
		req.PlanID = "0"
	}
	if strings.TrimSpace(req.AlgoType) == "" {
		req.AlgoType = "0"
	}
	bodyMap := map[string]any{
		"cell_id":         communityJSONNumOrString(req.CellID),
		"offset":          req.Offset,
		"limit":           limit,
		"change_type":     0,
		"filter_ids":      nil,
		"cell_sub_id":     communityJSONNumOrString(req.CellSubID),
		"plan_id":         communityJSONNumOrString(req.PlanID),
		"tab_type":        req.TabType,
		"session_id":      req.SessionID,
		"cell_name":       "",
		"algo_type":       communityJSONNumOrString(req.AlgoType),
		"version_tag":     req.VersionTag,
		"client_req_type": 2,
		"client_template": 12,
		"page_entry_time": 0,
	}
	raw, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, err
	}
	data, postErr := a.plazaPostJSON("/reading/bookapi/bookmall/cell/change/v", raw, cookie)
	if postErr == nil && len(data) > 0 {
		return data, nil
	}
	// GET 兜底
	extra := [][2]string{
		{"cell_id", req.CellID},
		{"offset", strconv.FormatInt(req.Offset, 10)},
		{"limit", strconv.Itoa(limit)},
		{"change_type", "0"},
		{"filter_ids", ""},
		{"cell_sub_id", req.CellSubID},
		{"plan_id", req.PlanID},
		{"tab_type", strconv.Itoa(req.TabType)},
		{"session_id", req.SessionID},
		{"cell_name", ""},
		{"algo_type", req.AlgoType},
		{"version_tag", req.VersionTag},
		{"client_req_type", "2"},
		{"client_template", "12"},
		{"page_entry_time", "0"},
	}
	getData, getErr := a.plazaGetJSON("/reading/bookapi/bookmall/cell/change/v", extra, cookie)
	if getErr == nil && len(getData) > 0 {
		return getData, nil
	}
	if postErr != nil {
		return nil, postErr
	}
	if getErr != nil {
		return nil, getErr
	}
	return data, nil
}

// CommunityPostDetailReq 是帖子详情请求参数。
type CommunityPostDetailReq struct {
	PostID       string
	ForumID      string
	ForumBookID  string
	RelativeID   string
	RelativeType int
	SourceType   int
}

func communityPostDetailOK(payload map[string]any) bool {
	data := asMap(payload["data"])
	if data == nil || len(data) == 0 {
		return false
	}
	return data["post_id"] != nil || data["title"] != nil || data["content"] != nil || data["pure_content"] != nil || data["user_info"] != nil
}

// CommunityPostDetail 拉取帖子详情（/reading/ugc/postdata/detail/v:version/）。
func (a *AppApi) CommunityPostDetail(cookie string, req CommunityPostDetailReq) (map[string]any, error) {
	postID := strings.TrimSpace(req.PostID)
	if postID == "" {
		return nil, fmt.Errorf("缺少帖子 ID")
	}
	sourceType := req.SourceType
	if sourceType <= 0 {
		sourceType = 16
	}
	extra := [][2]string{
		{"post_id", postID},
		{"source_type", strconv.Itoa(sourceType)},
	}
	if v := strings.TrimSpace(req.ForumID); v != "" {
		extra = append(extra, [2]string{"forum_id", v})
	}
	if v := strings.TrimSpace(req.ForumBookID); v != "" {
		extra = append(extra, [2]string{"forum_book_id", v})
	}
	if v := strings.TrimSpace(req.RelativeID); v != "" {
		extra = append(extra, [2]string{"relative_id", v})
	}
	if req.RelativeType > 0 {
		extra = append(extra, [2]string{"relative_type", strconv.Itoa(req.RelativeType)})
	}
	payload, _, err := a.communityGetVersioned("/reading/ugc/postdata/detail/v:version/", extra, cookie, communityPostDetailOK)
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

func communityTopicDataOK(key string) func(map[string]any) bool {
	return func(payload map[string]any) bool {
		data := asMap(payload["data"])
		if data == nil || len(data) == 0 {
			return false
		}
		if key == "" {
			return true
		}
		for _, k := range strings.Split(key, ",") {
			if data[k] != nil {
				return true
			}
		}
		return false
	}
}

// CommunityTopicContent 拉取话题主体（/reading/ugc/topic/content/v:version/）。
func (a *AppApi) CommunityTopicContent(cookie, topicID string) (map[string]any, error) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" {
		return nil, fmt.Errorf("缺少话题 ID")
	}
	extra := [][2]string{{"topic_id", topicID}}
	payload, _, err := a.communityGetVersioned("/reading/ugc/topic/content/v:version/", extra, cookie, communityTopicDataOK("topic_id,title"))
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunityTopicDesc 拉取话题详情兜底（/reading/ugc/topic/desc/v:version/）。
func (a *AppApi) CommunityTopicDesc(cookie, topicID string) (map[string]any, error) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" {
		return nil, fmt.Errorf("缺少话题 ID")
	}
	extra := [][2]string{{"topic_id", topicID}}
	payload, _, err := a.communityGetVersioned("/reading/ugc/topic/desc/v:version/", extra, cookie, communityTopicDataOK("topic_id,comment_count,post_count"))
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunityRankBook 拉取书友热读榜（/reading/ugc/rank_book/get/v:version/）。
func (a *AppApi) CommunityRankBook(cookie, topicID string) (map[string]any, error) {
	topicID = strings.TrimSpace(topicID)
	if topicID == "" {
		return nil, fmt.Errorf("缺少话题 ID")
	}
	extra := [][2]string{
		{"group_id", topicID},
		{"scene", "1"},
	}
	payload, _, err := a.communityGetVersioned("/reading/ugc/rank_book/get/v:version/", extra, cookie, communityTopicDataOK("book_rank_list,show_rank_book,booklist_recommend_info"))
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunityTopicCommentReq 是话题下评论/帖子列表的请求参数。
type CommunityTopicCommentReq struct {
	TopicID   string
	TagID     string
	Sort      string
	Offset    int64
	Count     int
	SessionID string
}

// CommunityTopicComments 拉取话题下评论/帖子（/reading/ugc/novel_comment/topic/v:version/）。
func (a *AppApi) CommunityTopicComments(cookie string, req CommunityTopicCommentReq) (map[string]any, error) {
	topicID := strings.TrimSpace(req.TopicID)
	if topicID == "" {
		return nil, fmt.Errorf("缺少话题 ID")
	}
	count := req.Count
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	tagID := strings.TrimSpace(req.TagID)
	if tagID == "" {
		tagID = "1"
	}
	sort := strings.TrimSpace(req.Sort)
	if sort == "" {
		if tagID == "1" {
			sort = "smart_hot"
		} else {
			sort = "create_time"
		}
	}
	extra := [][2]string{
		{"topic_id", topicID},
		{"book_id", ""},
		{"offset", strconv.FormatInt(req.Offset, 10)},
		{"count", strconv.Itoa(count)},
		{"hot_comment_id", ""},
		{"has_book", "false"},
		{"sort", sort},
		{"service_id", "6"},
		{"session_id", strings.TrimSpace(req.SessionID)},
		{"recommend_reason_book_id", ""},
		{"source_type", "20"},
		{"tag_id", tagID},
	}
	payload, _, err := a.communityGetVersioned("/reading/ugc/novel_comment/topic/v:version/", extra, cookie, communityTopicDataOK("comment,comment_cnt,has_more"))
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunityReplyTopicReq 是单条评论详情（评论 + 回复列表）请求参数。
type CommunityReplyTopicReq struct {
	CommentID   string
	GroupID     string
	BookID      string
	ServiceID   string
	ForumID     string
	ForumBookID string
	Source      string
	SourceType  string
	Offset      int64
	Count       int
}

// CommunityReplyTopic 拉取单条评论详情与回复（/reading/ugc/reply/topic/v:version/）。
// 对应 App 话题评论详情页（TopicCommentReplyListView）使用的 GetCommentReplyRequest。
func (a *AppApi) CommunityReplyTopic(cookie string, req CommunityReplyTopicReq) (map[string]any, error) {
	commentID := strings.TrimSpace(req.CommentID)
	if commentID == "" {
		return nil, fmt.Errorf("缺少评论 ID")
	}
	serviceID := strings.TrimSpace(req.ServiceID)
	if serviceID == "" {
		serviceID = "6"
	}
	sourceType := strings.TrimSpace(req.SourceType)
	if sourceType == "" {
		sourceType = "20"
	}
	count := req.Count
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	extra := [][2]string{
		{"comment_id", commentID},
		{"group_id", strings.TrimSpace(req.GroupID)},
		{"book_id", strings.TrimSpace(req.BookID)},
		{"service_id", serviceID},
		{"offset", strconv.FormatInt(offset, 10)},
		{"count", strconv.Itoa(count)},
		{"source_type", sourceType},
	}
	if v := strings.TrimSpace(req.Source); v != "" {
		extra = append(extra, [2]string{"source", v})
	}
	if v := strings.TrimSpace(req.ForumID); v != "" {
		extra = append(extra, [2]string{"forum_id", v})
	}
	if v := strings.TrimSpace(req.ForumBookID); v != "" {
		extra = append(extra, [2]string{"forum_book_id", v})
	}
	payload, _, err := a.communityGetVersioned("/reading/ugc/reply/topic/v:version/", extra, cookie, communityTopicDataOK("comment,reply_list"))
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunityTopicTagListReq 是 TagTopic（topic_type=16，年度书单/话题标签）帖子流请求参数。
// 上游接口为 POST /reading/ugc/topic_tag/list/v:version/，响应 data 为 TopicMixedData。
type CommunityTopicTagListReq struct {
	TopicID     string
	TagTopicTag string
	Sort        string
	Offset      int64
	Count       int
	SessionID   string
}

// CommunityTopicTagList 拉取 TagTopic 话题的混合帖子流（POST /reading/ugc/topic_tag/list/v:version/）。
func (a *AppApi) CommunityTopicTagList(cookie string, req CommunityTopicTagListReq) (map[string]any, error) {
	topicID := strings.TrimSpace(req.TopicID)
	if topicID == "" {
		return nil, fmt.Errorf("缺少话题 ID")
	}
	count := req.Count
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	sortOrder := strings.TrimSpace(req.Sort)
	if sortOrder == "" {
		sortOrder = "smart_hot"
	}
	body := map[string]any{
		"topic_id":    topicID,
		"offset":      map[string]int{"offset": int(offset)},
		"count":       count,
		"sort":        sortOrder,
		"session_id":  strings.TrimSpace(req.SessionID),
		"source_type": 20,
	}
	if tag := strings.TrimSpace(req.TagTopicTag); tag != "" {
		body["tag_topic_tag"] = tag
	}
	reqBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("构造话题列表请求失败: %w", err)
	}
	payload, _, err := a.communityPostVersioned("/reading/ugc/topic_tag/list/v:version/", reqBody, cookie)
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// communityGetVersionedFn 包级钩子便于单测模拟不同上游返回，无网络依赖。
var communityGetVersionedFn = func(a *AppApi, template string, extra [][2]string, cookie string, ok func(payload map[string]any) bool) (map[string]any, string, error) {
	return a.communityGetVersioned(template, extra, cookie, ok)
}

const (
	communityHotSearchRankPath     = "/reading/bookapi/search/rank_list/v:version/"
	communityHotSearchFallbackPath = "/reading/bookapi/search/hot-search/v:version/"
)

// hotSearchHasBoardPayload 判断 search/rank_list payload 是否包含真实社区榜单 cell。
func hotSearchHasBoardPayload(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	data, _ := payload["data"].([]any)
	for _, raw := range data {
		cm := asMap(raw)
		if cm == nil {
			continue
		}
		extra := asMap(cm["extra"])
		topicData, _ := cm["topic_data"].([]any)
		isCommunity := strings.TrimSpace(strOf(extra["type"])) == "community_hot_query_board"
		if !isCommunity && numI64(cm["show_type"]) == 164 && len(topicData) > 0 {
			isCommunity = true
		}
		if isCommunity && len(topicData) > 0 {
			return true
		}
	}
	return false
}

func hotSearchFirstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(strOf(m[k])); s != "" {
			return s
		}
	}
	return ""
}

func hotSearchBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	if s, ok := v.(string); ok {
		s = strings.ToLower(strings.TrimSpace(s))
		return s == "1" || s == "true" || s == "yes"
	}
	return numI64(v) != 0
}

// normalizeHotSearchBoardPayload 把 search/hot-search 的扁平条目整形为
// search/rank_list 的 community_hot_query_board cell，供 service 统一解析。
// 该接口实测只有 tag_title/data/is_hot/tag_id 等字段，热度/讨论数缺失时保持空/0。
func normalizeHotSearchBoardPayload(payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	var rawList []any
	for _, key := range []string{"data", "search_tag_data", "searchTagData"} {
		if arr, ok := payload[key].([]any); ok && len(arr) > 0 {
			rawList = arr
			break
		}
		if obj, ok := payload[key].(map[string]any); ok {
			if arr := arrAt(obj, "list"); len(arr) > 0 {
				rawList = arr
				break
			}
		}
	}
	topicData := []any{}
	for _, raw := range rawList {
		m := asMap(raw)
		if m == nil {
			continue
		}
		title := hotSearchFirstStr(m, "tag_title", "title", "display_text", "display_text_v2", "text")
		if title == "" {
			continue
		}
		schema := hotSearchFirstStr(m, "url", "tag_url", "schema", "jump_url")
		if schema == "" {
			schema = hotSearchFirstStr(m, "data")
		}
		if schema == "" {
			if dm := asMap(m["data"]); dm != nil {
				schema = hotSearchFirstStr(dm, "url", "schema", "jump_url")
			}
		}
		cover := hotSearchFirstStr(m, "cover", "picture", "pic_url", "topic_cover")
		heat := hotSearchFirstStr(m, "heat_text", "heat_value", "heat", "hot_score", "hot_value", "score")
		label := hotSearchFirstStr(m, "label", "tag")
		if label == title {
			label = ""
		}
		topicID := hotSearchFirstStr(m, "tag_id", "topic_id", "id")
		commentCount := numI64(m["comment_count"])
		if commentCount == 0 {
			commentCount = numI64(m["discuss_count"])
		}
		desc := map[string]any{
			"topic_id":            topicID,
			"comment_count":       commentCount,
			"is_operation_insert": false,
			"is_hot_topic":        hotSearchBool(m["is_hot"]),
			"topic_title":         title,
		}
		if cover != "" {
			desc["topic_cover"] = cover
		}
		td := map[string]any{
			"title":      title,
			"heat_text":  heat,
			"is_hot":     hotSearchBool(m["is_hot"]),
			"url":        schema,
			"label":      label,
			"topic_desc": desc,
		}
		if cover != "" {
			td["picture"] = cover
		}
		topicData = append(topicData, td)
		if len(topicData) >= 50 {
			break
		}
	}
	if len(topicData) == 0 {
		return nil
	}
	extra := map[string]any{"type": "community_hot_query_board"}
	if u := hotSearchFirstStr(payload, "update_text", "update_date", "updateDate"); u != "" {
		extra["update_text"] = u
	}
	return map[string]any{
		"code": 0,
		"data": []any{map[string]any{
			"show_type":  164,
			"extra":      extra,
			"topic_data": topicData,
		}},
	}
}

// CommunityHotSearch 探测社区热搜榜：先试 search/rank_list show_type=164（对应 Lynx
// 热议话题 cell_url 模板），失败或无真实榜单时回退到已实测可用的 search/hot-search。
func (a *AppApi) CommunityHotSearch(cookie string) (map[string]any, error) {
	extra := [][2]string{
		{"show_type", "164"},
		{"from_page", "ugc_plaza"},
		{"from_search_ranking_type", "hot_topic_query_board"},
		{"search_source", "55"},
		{"from", "community_square"},
	}
	payload, _, err := communityGetVersionedFn(a, communityHotSearchRankPath, extra, cookie, nil)
	if err == nil && hotSearchHasBoardPayload(payload) {
		return payload, nil
	}
	fallbackExtra := [][2]string{
		{"search_source", "59"},
		{"from", "community_square"},
		{"limit", "20"},
	}
	fbPayload, _, fbErr := communityGetVersionedFn(a, communityHotSearchFallbackPath, fallbackExtra, cookie, nil)
	if fbErr == nil {
		if normalized := normalizeHotSearchBoardPayload(fbPayload); normalized != nil {
			return normalized, nil
		}
		if err == nil && payload != nil {
			return payload, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if fbErr != nil {
		return nil, fbErr
	}
	return payload, nil
}

// plazaPostPayload POST JSON 并返回完整响应对象（兼容 br/gzip 与 protobuf 检测）。
func (a *AppApi) plazaPostPayload(path string, reqBody []byte, cookie string) (map[string]any, error) {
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
		return nil, fmt.Errorf("广场接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("广场接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 {
		return nil, fmt.Errorf("广场接口返回空响应")
	}
	if !bodyLooksJSON(body) {
		return nil, fmt.Errorf("广场接口返回了非 JSON 响应，请稍后重试")
	}
	payload, err := parseJSONObjectBytes(body)
	if err != nil {
		return nil, fmt.Errorf("广场接口响应解析失败: %w", err)
	}
	if err := apiCodeError("广场接口", payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// communityPostVersioned 按 /v:version/ → /v1/ → /v 回退 POST（仅 JSON）。
func (a *AppApi) communityPostVersioned(template string, reqBody []byte, cookie string) (map[string]any, string, error) {
	var firstErr error
	candidates := communityVersionCandidates(template)
	for _, p := range candidates {
		payload, err := a.plazaPostPayload(p, reqBody, cookie)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if asMap(payload["data"]) == nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("上游返回空数据")
			}
			continue
		}
		if os.Getenv("FANQIE_COMMUNITY_PATH_LOG") == "1" {
			fmt.Fprintf(os.Stderr, "社区接口版本路径: %s -> %s\n", template, p)
		}
		return payload, p, nil
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("上游返回空数据")
	}
	return nil, "", firstErr
}

// CommunitySearchReq 是社区搜索请求参数。
type CommunitySearchReq struct {
	Query        string
	Offset       int64
	Limit        int
	RelativeType int
	SourceType   int
}

// CommunitySearch 调用 UGC 社区搜索（/reading/ugc/search/v:version/），返回 data 对象。
func (a *AppApi) CommunitySearch(cookie string, req CommunitySearchReq) (map[string]any, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	bodyMap := map[string]any{
		"query":  strings.TrimSpace(req.Query),
		"count":  limit,
		"offset": offset,
	}
	if req.RelativeType > 0 {
		bodyMap["relative_type"] = req.RelativeType
	}
	if req.SourceType > 0 {
		bodyMap["source_type"] = req.SourceType
	}
	raw, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, err
	}
	payload, _, err := a.communityPostVersioned("/reading/ugc/search/v:version/", raw, cookie)
	if err != nil {
		return nil, err
	}
	return plazaPayloadData(payload), nil
}

// CommunitySearchCue 拉取社区广场搜索框轮播词（/reading/bookapi/search/cue/v:version/）。
func (a *AppApi) CommunitySearchCue(cookie string, login bool) (map[string]any, error) {
	loginFlag := "0"
	if login {
		loginFlag = "1"
	}
	extra := [][2]string{
		{"search_source", "55"},
		{"user_is_login", loginFlag},
		{"limit", "10"},
	}
	payload, _, err := a.communityGetVersioned("/reading/bookapi/search/cue/v:version/", extra, cookie, nil)
	if err != nil {
		return nil, err
	}
	return payload, nil
}
