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

	"fanqie-go/internal/fcutil"
)

const (
	// MSG_HOST 为番茄消息中心/社区广场使用的 api5 域名。
	MSG_HOST   = COMMENT_HOST
	msgTimeout = 15 // 秒
)

func parseJSONObjectBytes(b []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func numI64(v any) int64 {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(t)
	case float32:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case string:
		s := strings.TrimSpace(t)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	case bool:
		if t {
			return 1
		}
	}
	return 0
}

func httpStatusError(scope string, status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s未授权（HTTP %d），请检查番茄登录状态后重试", scope, status)
	default:
		return fmt.Errorf("%s请求失败（HTTP %d）", scope, status)
	}
}

func apiCodeError(scope string, payload map[string]any) error {
	code := numI64(payload["code"])
	if code == 0 {
		code = numI64(payload["Code"])
	}
	if code == 0 {
		return nil
	}
	msg := strings.TrimSpace(strOf(payload["message"]))
	if msg == "" {
		msg = strings.TrimSpace(strOf(payload["msg"]))
	}
	if code == 103006 {
		return errors.New("番茄登录已失效，请重新登录")
	}
	if code == 101015 {
		return fmt.Errorf("%s失败（code=%d）：内容不可见或未登录，请登录后重试", scope, code)
	}
	if msg == "" {
		msg = "上游返回错误"
	}
	return fmt.Errorf("%s失败（code=%d）：%s", scope, code, msg)
}

func strOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	}
	return ""
}

// msgGetJSON 发起带登录 Cookie 的只读 GET，返回解压、校验后的 JSON 根对象。
func (a *AppApi) msgGetJSON(path string, extra [][2]string, cookie string) (map[string]any, error) {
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
		return nil, errors.New("消息接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("消息接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 {
		return nil, errors.New("消息接口返回空响应")
	}
	if !bodyLooksJSON(body) {
		return nil, errors.New("消息接口返回了非 JSON 响应，请稍后重试")
	}
	payload, err := parseJSONObjectBytes(body)
	if err != nil {
		return nil, fmt.Errorf("消息接口响应解析失败: %w", err)
	}
	if err := apiCodeError("消息接口", payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// MsgNewGroupCount 调用 getnewmsggroupcount，拿未读汇总。
func (a *AppApi) MsgNewGroupCount(cookie string, refresh bool) (map[string]any, error) {
	skip := "false"
	if refresh {
		skip = "true"
	}
	extra := [][2]string{
		{"skip_cache", skip},
		{"im_merchant_msg_count", "0"},
		{"im_conversation_msg_count", "0"},
		{"is_pull_notifications", "false"},
		{"im_show_count", "true"},
		{"msg_group_list_type", "2"},
	}
	return a.msgGetJSON("/reading/msgapi/getnewmsggroupcount/v", extra, cookie)
}

// MsgGroupList 调用 msg_group_list，拿消息分组入口。
func (a *AppApi) MsgGroupList(cookie string, listType int, refresh bool) (map[string]any, error) {
	if listType < 0 {
		listType = 0
	}
	skip := "false"
	if refresh {
		skip = "true"
	}
	extra := [][2]string{
		{"skip_cache", skip},
		{"msg_group_list_type", strconv.Itoa(listType)},
	}
	return a.msgGetJSON("/reading/msgapi/msg_group_list/v:version/", extra, cookie)
}

// MsgUgcMessages 调用 get_ugc_message，拿评论/@、话题回帖、赞和收藏列表。
func (a *AppApi) MsgUgcMessages(cookie string, groupType, count int, cursor string) (map[string]any, error) {
	if count <= 0 {
		count = 20
	}
	if count > 100 {
		count = 100
	}
	extra := [][2]string{
		{"count", strconv.Itoa(count)},
		{"cursor", cursor},
		{"before_session_read_max_msg_id", ""},
		{"fe_version", "1"},
		{"msg_group_type", strconv.Itoa(groupType)},
	}
	return a.msgGetJSON("/reading/msgapi/get_ugc_message/v:version/", extra, cookie)
}

// MsgNotifications 调用 getnotification，拿系统/互动通知列表。
func (a *AppApi) MsgNotifications(cookie string, groupType int, offset, count int, maxMsgID string) (map[string]any, error) {
	if count <= 0 {
		count = 20
	}
	if count > 100 {
		count = 100
	}
	extra := [][2]string{
		{"offset", strconv.Itoa(offset)},
		{"count", strconv.Itoa(count)},
		{"max_msg_id", maxMsgID},
		{"direction", "0"},
		{"msg_group_type", strconv.Itoa(groupType)},
	}
	return a.msgGetJSON("/reading/msgapi/getnotification/v2/", extra, cookie)
}

// ugcConversationInfoSend 发送 UGC 会话信息请求（包级变量便于单测替换传输层）。
var ugcConversationInfoSend = func(host, path string, device *Device, extra [][2]string, cookie string) (*fcutil.Resp, error) {
	return v2SendAsCookieHeaders(host, path, device, extra, nil, msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/json"},
	})
}

// UgcConversationInfo 调用 UGC 会话信息接口补群名/头像/人数（可能失败，由调用方决定降级）。
// 先走 /v:version/，非 200 或业务失败时回退到抓包实测可用的 /v。
func (a *AppApi) UgcConversationInfo(cookie, conID, conShortID string) (map[string]any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	extra := [][2]string{
		{"con_id", conID},
		{"con_short_id", conShortID},
		{"need_all_member", "false"},
	}
	paths := []string{
		"/reading/ugc/im/conversation_info/get/v:version/",
		"/reading/ugc/im/conversation_info/get/v",
	}
	var lastErr error
	for _, path := range paths {
		res, sendErr := ugcConversationInfoSend(MSG_HOST, path, &rd.Device, extra, cookie)
		if sendErr != nil {
			lastErr = sendErr
			continue
		}
		if res == nil || res.Status != http.StatusOK {
			status := 0
			if res != nil {
				status = res.Status
			}
			lastErr = httpStatusError("群聊信息接口", status)
			continue
		}
		body := bytes.TrimSpace(decodeRespBody(res))
		if len(body) == 0 || !bodyLooksJSON(body) {
			lastErr = errors.New("群聊信息接口响应格式异常")
			continue
		}
		payload, parseErr := parseJSONObjectBytes(body)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		if codeErr := apiCodeError("群聊信息接口", payload); codeErr != nil {
			lastErr = codeErr
			continue
		}
		if data, ok := payload["data"].(map[string]any); ok {
			return data, nil
		}
		return map[string]any{}, nil
	}
	if lastErr == nil {
		lastErr = errors.New("群聊信息接口响应格式异常")
	}
	return nil, lastErr
}

// queryEscape 供签名 helper 之外的直接 query 拼装使用。
func queryEscape(s string) string { return url.QueryEscape(s) }
