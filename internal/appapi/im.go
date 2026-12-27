package appapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fanqie-go/internal/fcutil"
)

const IMHost = "https://imapi5-oth-lf.zijieapi.com"

// IMGroup 是 imGroups / messageList(groups) 的统一会话项。
type IMGroup struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Avatar       string `json:"avatar"`
	Summary      string `json:"summary"`
	LatestSender string `json:"latestSender"`
	Time         int64  `json:"time"`
	Unread       int64  `json:"unread"`
	MemberCount  int64  `json:"memberCount"`

	ShortID string `json:"-"`
}

// IMConversationListResult 是 imGroups 的返回。
type IMConversationListResult struct {
	Groups  []IMGroup `json:"groups"`
	Cursor  string    `json:"cursor"`
	HasMore bool      `json:"hasMore"`
}

// IMMessage 是 imMessages 的返回项。
type IMMessage struct {
	ID           string `json:"id"`
	SenderID     string `json:"senderId"`
	SenderName   string `json:"senderName"`
	SenderAvatar string `json:"senderAvatar"`
	Text         string `json:"text"`
	Type         string `json:"type"`
	ImageURL     string `json:"imageUrl"`
	Time         int64  `json:"time"`
}

// IMMessagesResult 是 imMessages 的返回。
type IMMessagesResult struct {
	Messages []IMMessage `json:"messages"`
	Cursor   string      `json:"cursor"`
	HasMore  bool        `json:"hasMore"`
}

// ---- 极简 protobuf wire 编解码 ----

type pbField struct {
	num    int
	wire   int
	varint uint64
	data   []byte
}

func pbReadVarint(b []byte) (uint64, int, bool) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * uint(i))
		if c < 0x80 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}

func pbParse(b []byte) ([]pbField, error) {
	var out []pbField
	for i := 0; i < len(b); {
		key, n, ok := pbReadVarint(b[i:])
		if !ok {
			return nil, errors.New("protobuf 字段头损坏")
		}
		i += n
		num := int(key >> 3)
		wire := int(key & 7)
		if num <= 0 {
			return nil, errors.New("protobuf 字段号非法")
		}
		f := pbField{num: num, wire: wire}
		switch wire {
		case 0:
			v, n, ok := pbReadVarint(b[i:])
			if !ok {
				return nil, errors.New("protobuf varint 损坏")
			}
			f.varint = v
			i += n
		case 1:
			if len(b)-i < 8 {
				return nil, errors.New("protobuf fixed64 损坏")
			}
			f.varint = binary.LittleEndian.Uint64(b[i : i+8])
			i += 8
		case 2:
			l, n, ok := pbReadVarint(b[i:])
			if !ok || l > uint64(len(b)-i-n) {
				return nil, errors.New("protobuf length-delimited 损坏")
			}
			i += n
			f.data = b[i : i+int(l)]
			i += int(l)
		case 5:
			if len(b)-i < 4 {
				return nil, errors.New("protobuf fixed32 损坏")
			}
			f.varint = uint64(binary.LittleEndian.Uint32(b[i : i+4]))
			i += 4
		default:
			return nil, fmt.Errorf("不支持的 protobuf wire type %d", wire)
		}
		out = append(out, f)
	}
	return out, nil
}

type pbWriter struct{ b []byte }

func (w *pbWriter) rawVarint(v uint64) {
	for v >= 0x80 {
		w.b = append(w.b, byte(v)|0x80)
		v >>= 7
	}
	w.b = append(w.b, byte(v))
}

func (w *pbWriter) tag(num, wire int) { w.rawVarint(uint64(num<<3 | wire)) }

func (w *pbWriter) varint(num int, v uint64) {
	if v == 0 {
		return
	}
	w.tag(num, 0)
	w.rawVarint(v)
}

func (w *pbWriter) int64(num int, v int64) {
	if v == 0 {
		return
	}
	w.tag(num, 0)
	w.rawVarint(uint64(v))
}

func (w *pbWriter) boolean(num int, v bool) {
	if !v {
		return
	}
	w.tag(num, 0)
	w.rawVarint(1)
}

func (w *pbWriter) str(num int, s string) {
	if s == "" {
		return
	}
	w.tag(num, 2)
	w.rawVarint(uint64(len(s)))
	w.b = append(w.b, s...)
}

func (w *pbWriter) bytes(num int, data []byte) {
	if len(data) == 0 {
		return
	}
	w.tag(num, 2)
	w.rawVarint(uint64(len(data)))
	w.b = append(w.b, data...)
}

func (w *pbWriter) msg(num int, sub []byte) { w.bytes(num, sub) }

func (w *pbWriter) strMap(num int, pairs [][2]string) {
	for _, p := range pairs {
		if p[0] == "" {
			continue
		}
		var e pbWriter
		e.str(1, p[0])
		e.str(2, p[1])
		w.msg(num, e.b)
	}
}

var imSeq atomic.Int64

func nextIMSequence() int64 { return time.Now().UnixMilli()*1000 + imSeq.Add(1)%1000 }

func buildIMRequest(cmd int, inner []byte, dev Device) []byte {
	prof := profileFromDevice(dev)
	channel := strings.ToLower(prof.Brand) + "_1967_64"
	if strings.TrimSpace(channel) == "_1967_64" {
		channel = V2Channel
	}
	var body pbWriter
	body.msg(cmd, inner)
	var w pbWriter
	w.tag(1, 0)
	w.rawVarint(uint64(cmd))
	w.tag(2, 0)
	w.rawVarint(uint64(nextIMSequence()))
	w.str(3, "5.1.3.15-alpha.17")
	w.str(4, "")
	w.tag(5, 0)
	w.rawVarint(1)
	w.tag(6, 0)
	w.rawVarint(0)
	w.str(7, "501031537")
	w.bytes(8, body.b)
	w.str(9, dev.DeviceID)
	w.str(10, channel)
	w.str(11, "android")
	w.str(12, prof.Model)
	w.str(13, prof.OsVersion)
	w.str(14, "73932")
	w.strMap(15, [][2]string{{"gender", "2"}, {"installId", dev.InstallID}})
	w.tag(18, 0)
	w.rawVarint(1)
	w.tag(20, 0)
	w.rawVarint(0)
	return w.b
}

var (
	imTokenMu      sync.Mutex
	imTokenCookie  string
	imTokenValue   string
	imTokenExpires time.Time
)

const imTokenTTL = 5 * time.Minute

// imTokenFromConfig 读取配置目录下的 im-token.txt（App 会话令牌）。
// 文件不存在、读取失败或内容为空时返回空串；不记录/打印令牌内容。
func imTokenFromConfig() string {
	b, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "im-token.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// imToken 获取 IM 接口所需的 X-Tt-Token。
// 优先级：环境变量 FANQIE_IM_TOKEN > 配置目录 im-token.txt >
// 用当前账号 Cookie 调 passport/token/beat 获取并做短缓存。
func (a *AppApi) imToken(cookie string) (string, error) {
	if tok := strings.TrimSpace(os.Getenv("FANQIE_IM_TOKEN")); tok != "" {
		return tok, nil
	}
	if tok := imTokenFromConfig(); tok != "" {
		return tok, nil
	}
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return "", errors.New("请先登录番茄账号")
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(cookie)))
	now := time.Now()
	imTokenMu.Lock()
	if imTokenCookie == key && imTokenValue != "" && now.Before(imTokenExpires) {
		tok := imTokenValue
		imTokenMu.Unlock()
		return tok, nil
	}
	imTokenMu.Unlock()
	rd, err := a.ready()
	if err != nil {
		return "", err
	}
	res, err := v2SendAsCookieHeaders("https://api5-normal-lf.fqnovel.com", "/passport/token/beat/v2/", &rd.Device, [][2]string{
		{"scene", "boot"},
		{"first_beat", "false"},
		{"account_sdk_source", "app"},
		{"aid", AID},
		{"app_name", "novelapp"},
		{"use_store_region_cookie", "1"},
	}, nil, msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/json"},
		{"sdk-version", "2"},
	})
	if err != nil {
		return "", fmt.Errorf("获取群聊访问令牌失败: %w", err)
	}
	if res == nil {
		return "", errors.New("获取群聊访问令牌失败：无响应")
	}
	if res.Status != http.StatusOK {
		return "", httpStatusError("获取群聊访问令牌", res.Status)
	}
	tok := strings.TrimSpace(res.Header.Get("X-Tt-Token"))
	if tok == "" {
		return "", errors.New("获取群聊访问令牌失败：响应未返回令牌")
	}
	imTokenMu.Lock()
	imTokenCookie, imTokenValue, imTokenExpires = key, tok, now.Add(imTokenTTL)
	imTokenMu.Unlock()
	return tok, nil
}

func (a *AppApi) imPostJSON(cookie string, cmd int, path string, inner []byte) ([]byte, error) {
	token, err := a.imToken(cookie)
	if err != nil {
		return nil, err
	}
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	body := buildIMRequest(cmd, inner, rd.Device)
	res, err := v2SendAsCookieHeaders(IMHost, path, &rd.Device, nil, body, msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/x-protobuf, application/json"},
		{"Content-Type", "application/x-protobuf"},
		{"sdk-version", "2"},
		{"X-Tt-Token", token},
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("群聊接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("群聊接口", res.Status)
	}
	out := bytes.TrimSpace(decodeRespBody(res))
	if len(out) == 0 {
		return nil, errors.New("群聊接口返回空响应")
	}
	return out, nil
}

func imFieldString(fields []pbField, num int) string {
	for _, f := range fields {
		if f.num == num && f.wire == 2 {
			return string(f.data)
		}
	}
	return ""
}

func imFieldVarint(fields []pbField, num int) int64 {
	for _, f := range fields {
		if f.num == num && f.wire == 0 {
			return int64(f.varint)
		}
	}
	return 0
}

func imFieldBytes(fields []pbField, num int) []byte {
	for _, f := range fields {
		if f.num == num && f.wire == 2 {
			return f.data
		}
	}
	return nil
}

func imBodyKey(cmd int) string {
	switch cmd {
	case 2006:
		return "get_conversation_list_body"
	case 301:
		return "messages_in_conversation_body"
	case 200:
		return "messages_per_user_body"
	}
	return ""
}

// imEnvelope 解析 IM 外层响应（JSON 空响应或 protobuf 响应）。
type imEnvelope struct {
	isJSON bool
	root   map[string]any
	body   []byte
}

func parseIMEnvelope(raw []byte, cmd int) (*imEnvelope, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("群聊接口返回空响应")
	}
	if bodyLooksJSON(trimmed) {
		root, err := parseJSONObjectBytes(trimmed)
		if err != nil {
			return nil, fmt.Errorf("群聊接口 JSON 解析失败: %w", err)
		}
		code := int64(numI64(jget(root, "status_code", "statusCode")))
		if code != 0 {
			desc := strOf(jget(root, "error_desc", "errorDesc", "message"))
			if desc == "" {
				desc = "上游返回错误"
			}
			return nil, fmt.Errorf("群聊接口失败（status=%d）：%s", code, desc)
		}
		return &imEnvelope{isJSON: true, root: root}, nil
	}
	fields, err := pbParse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("群聊接口响应解析失败: %w", err)
	}
	code := imFieldVarint(fields, 3)
	if code != 0 {
		desc := imFieldString(fields, 4)
		if desc == "" {
			desc = "上游返回错误"
		}
		return nil, fmt.Errorf("群聊接口失败（status=%d）：%s", code, desc)
	}
	return &imEnvelope{body: imFieldBytes(fields, 6)}, nil
}

func jget(m map[string]any, keys ...string) any {
	if m == nil {
		return nil
	}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func jsonIntSeconds(v any) int64 {
	n := numI64(v)
	if n <= 0 {
		return 0
	}
	if n > 1e12 {
		return n / 1000
	}
	return n
}

func jsonMapStr(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = strOf(v)
	}
	return out
}

func normalizeIMUnread(n int64) int64 {
	if n < 0 {
		return 0
	}
	if n > 999999999 {
		return 999999999
	}
	return n
}

func pickHTTPURL(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
			return v
		}
	}
	return ""
}

func parseConversationInfoV2(fields []pbField) IMGroup {
	g := IMGroup{}
	g.ID = imFieldString(fields, 1)
	short := imFieldVarint(fields, 2)
	if short > 0 {
		g.ShortID = strconv.FormatInt(short, 10)
	}
	g.Unread = normalizeIMUnread(imFieldVarint(fields, 10))
	g.MemberCount = imFieldVarint(fields, 7)
	if core := imFieldBytes(fields, 50); len(core) > 0 {
		if cf, err := pbParse(core); err == nil {
			g.Name = imFieldString(cf, 5)
			if g.Avatar == "" {
				g.Avatar = imFieldString(cf, 7)
			}
		}
	}
	if setting := imFieldBytes(fields, 51); len(setting) > 0 {
		if sf, err := pbParse(setting); err == nil {
			if g.Unread == 0 {
				g.Unread = normalizeIMUnread(imFieldVarint(sf, 16))
			}
		}
	}
	return g
}

func decodeConversationListJSON(env *imEnvelope) ([]IMGroup, int64, bool, error) {
	body := asMap(jget(env.root, "body"))
	if body == nil {
		return nil, 0, false, nil
	}
	sub := asMap(jget(body, "get_conversation_list_body"))
	if sub == nil {
		for _, v := range body {
			if m := asMap(v); m != nil {
				sub = m
				break
			}
		}
	}
	if sub == nil {
		return nil, 0, false, nil
	}
	next := numI64(jget(sub, "next_cursor", "nextCursor"))
	hasMore := numI64(jget(sub, "has_more", "hasMore")) != 0
	var groups []IMGroup
	for _, it := range asSlice(jget(sub, "list", "conversations")) {
		m := asMap(it)
		if m == nil {
			continue
		}
		g := IMGroup{
			ID:          strOf(jget(m, "conversation_id", "conversationId")),
			Unread:      normalizeIMUnread(numI64(jget(m, "badge_count", "badgeCount"))),
			MemberCount: numI64(jget(m, "participants_count", "participantsCount", "member_count")),
		}
		short := numI64(jget(m, "conversation_short_id", "conversationShortId"))
		if short > 0 {
			g.ShortID = strconv.FormatInt(short, 10)
		}
		if core := asMap(jget(m, "conversation_core_info", "conversationCoreInfo")); core != nil {
			g.Name = strOf(jget(core, "name"))
			g.Avatar = strOf(jget(core, "icon"))
		}
		if g.Name == "" {
			g.Name = strOf(jget(m, "name"))
		}
		if g.Avatar == "" {
			g.Avatar = strOf(jget(m, "icon", "avatar"))
		}
		if setting := asMap(jget(m, "conversation_setting_info", "conversationSettingInfo")); setting != nil {
			if g.Unread == 0 {
				g.Unread = normalizeIMUnread(numI64(jget(setting, "read_badge_count", "readBadgeCount", "unread_count")))
			}
		}
		if g.MemberCount < 0 {
			g.MemberCount = 0
		}
		groups = append(groups, g)
	}
	return groups, next, hasMore, nil
}

func decodeConversationList(raw []byte, cmd int) ([]IMGroup, string, bool, error) {
	env, err := parseIMEnvelope(raw, cmd)
	if err != nil {
		return nil, "", false, err
	}
	if env.isJSON {
		groups, next, hasMore, err := decodeConversationListJSON(env)
		if err != nil {
			return nil, "", false, err
		}
		cursor := ""
		if next > 0 {
			cursor = strconv.FormatInt(next, 10)
		}
		if len(groups) == 0 {
			return []IMGroup{}, "", false, nil
		}
		return groups, cursor, hasMore, nil
	}
	respFields, err := pbParse(env.body)
	if err != nil {
		return nil, "", false, fmt.Errorf("群聊列表响应解析失败: %w", err)
	}
	sub := imFieldBytes(respFields, cmd)
	if len(sub) == 0 {
		return []IMGroup{}, "", false, nil
	}
	sf, err := pbParse(sub)
	if err != nil {
		return nil, "", false, fmt.Errorf("群聊列表响应解析失败: %w", err)
	}
	var groups []IMGroup
	for _, f := range sf {
		if f.num == 1 && f.wire == 2 {
			if cf, perr := pbParse(f.data); perr == nil {
				groups = append(groups, parseConversationInfoV2(cf))
			}
		}
	}
	next := imFieldVarint(sf, 3)
	hasMore := imFieldVarint(sf, 2) != 0
	cursor := ""
	if next > 0 {
		cursor = strconv.FormatInt(next, 10)
	}
	if groups == nil {
		groups = []IMGroup{}
	}
	if len(groups) == 0 {
		return []IMGroup{}, "", false, nil
	}
	return groups, cursor, hasMore, nil
}

// IMConversationList 调用 IM cmd 2006 conversation/list。
func (a *AppApi) IMConversationList(cookie, cursor string, limit int) (*IMConversationListResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var cursorNum int64
	if strings.TrimSpace(cursor) != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(cursor), 10, 64); err == nil && n > 0 {
			cursorNum = n
		}
	}
	var inner pbWriter
	inner.int64(1, 1) // sort_type=JOIN_TIME
	inner.int64(2, cursorNum)
	inner.int64(3, 2) // con_type=GROUP_CHAT
	inner.int64(4, int64(limit))
	raw, err := a.imPostJSON(cookie, 2006, "/v1/conversation/list", inner.b)
	if err != nil {
		return nil, err
	}
	groups, next, hasMore, err := decodeConversationList(raw, 2006)
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		hasMore = false
		next = ""
	}
	return &IMConversationListResult{Groups: groups, Cursor: next, HasMore: hasMore}, nil
}

// ---- 消息内容归一化 ----

func extractImageURL(m map[string]any) string {
	if m == nil {
		return ""
	}
	// 优先展开地址，其次动态地址/web_uri
	return pickHTTPURL(
		strOf(jget(m, "expand_web_url", "expandWebUrl")),
		strOf(jget(m, "dynamic_url", "dynamicUrl")),
		strOf(jget(m, "web_uri", "webUri")),
		strOf(jget(m, "url", "image_url", "imageUrl")),
	)
}

func rawImageURI(m map[string]any) string {
	if m == nil {
		return ""
	}
	return strOf(jget(m, "expand_web_url", "expandWebUrl", "dynamic_url", "dynamicUrl", "web_uri", "webUri", "uri"))
}

func normalizeIMContent(msgType int64, content string, ext map[string]string) (text, imageURL, typ string) {
	raw := strings.TrimSpace(content)
	if raw == "" {
		if msgType == 50002 {
			return "", "", "system"
		}
		if msgType == 2005 {
			return "", "", "image"
		}
		return "", "", "unknown"
	}
	var root map[string]any
	if err := json.NewDecoder(strings.NewReader(raw)).Decode(&root); err != nil || root == nil {
		if msgType == 50002 {
			return raw, "", "system"
		}
		if msgType == 2001 || msgType == 2002 || msgType == 2003 {
			return raw, "", "text"
		}
		return raw, "", "text"
	}
	var textParts []string
	var fallbackURIs []string
	typ = ""
	// 根节点本身可能是图片/贴纸结构
	candidates := []map[string]any{root}
	for _, it := range asSlice(jget(root, "content", "contents", "elements", "items")) {
		if m := asMap(it); m != nil {
			candidates = append(candidates, m)
		}
	}
	for _, entry := range candidates {
		img := asMap(jget(entry, "image_data", "imageData"))
		if img == nil {
			img = asMap(jget(entry, "image"))
		}
		if img == nil && jget(entry, "image_url", "imageUrl", "expand_web_url", "dynamic_url", "web_uri") != nil {
			img = entry
		}
		if img != nil {
			if u := extractImageURL(img); u != "" && imageURL == "" {
				imageURL = u
				if typ == "" {
					typ = "image"
				}
			} else if imageURL == "" {
				if r := rawImageURI(img); r != "" {
					fallbackURIs = append(fallbackURIs, r)
				}
			}
		}
		if jget(entry, "sticker_id", "stickerId", "sticker_data", "stickerData", "sticker") != nil {
			if typ == "" {
				typ = "sticker"
			}
			if imageURL == "" {
				if sm := asMap(jget(entry, "sticker", "sticker_data", "stickerData")); sm != nil {
					if u := extractImageURL(sm); u != "" {
						imageURL = u
					}
				}
				if u := pickHTTPURL(strOf(jget(entry, "sticker_url", "stickerUrl", "url"))); u != "" && imageURL == "" {
					imageURL = u
				}
			}
		}
		if t := strOf(jget(entry, "text", "content_text", "pure_text")); t != "" {
			textParts = append(textParts, t)
		}
	}
	text = strings.Join(textParts, "")
	if text == "" && len(fallbackURIs) > 0 && imageURL == "" {
		// 图片地址不是完整 http(s)，无法转换时把原文放回 text，避免丢消息
		text = strings.Join(fallbackURIs, " ")
	}
	if typ == "" {
		switch {
		case imageURL != "":
			typ = "image"
		case msgType == 50002:
			typ = "system"
		case msgType == 2005:
			typ = "image"
		case strings.Contains(raw, `"sticker"`) || strings.Contains(raw, `"sticker_id"`) || strings.Contains(raw, `"sticker_data"`):
			typ = "sticker"
		case text != "":
			typ = "text"
		default:
			typ = "unknown"
		}
	}
	if msgType == 50002 {
		typ = "system"
	}
	if text == "" && imageURL == "" && typ == "unknown" {
		text = raw
	}
	return text, imageURL, typ
}

func messageTypeFromJSON(m map[string]any) int64 {
	return numI64(jget(m, "message_type", "messageType", "type"))
}

func normalizeIMMessageJSON(m map[string]any) IMMessage {
	msgType := messageTypeFromJSON(m)
	ext := jsonMapStr(asMap(jget(m, "ext")))
	content := strOf(jget(m, "content"))
	if c, ok := jget(m, "content").(map[string]any); ok {
		if b, err := json.Marshal(c); err == nil {
			content = string(b)
		}
	}
	text, imageURL, typ := normalizeIMContent(msgType, content, ext)
	profile := asMap(jget(m, "user_profile", "userProfile"))
	senderID := strOf(jget(m, "sender", "sender_id", "senderId"))
	senderName := ""
	senderAvatar := ""
	if profile != nil {
		senderName = strOf(jget(profile, "user_name", "userName", "name", "nickname"))
		senderAvatar = pickHTTPURL(strOf(jget(profile, "user_avatar", "userAvatar", "avatar", "head_url")))
	}
	if senderName == "" {
		senderName = strOf(jget(m, "sender_name", "senderName", "name"))
	}
	if senderAvatar == "" {
		senderAvatar = pickHTTPURL(strOf(jget(m, "sender_avatar", "senderAvatar", "avatar")))
	}
	return IMMessage{
		ID:           strOf(jget(m, "server_message_id", "serverMessageId", "message_id", "id")),
		SenderID:     senderID,
		SenderName:   senderName,
		SenderAvatar: senderAvatar,
		Text:         text,
		Type:         typ,
		ImageURL:     imageURL,
		Time:         jsonIntSeconds(jget(m, "create_time", "createTime", "time")),
	}
}

func parsePBMapString(fields []pbField, num int) map[string]string {
	out := map[string]string{}
	for _, f := range fields {
		if f.num != num || f.wire != 2 {
			continue
		}
		if ef, err := pbParse(f.data); err == nil {
			k := imFieldString(ef, 1)
			if k != "" {
				out[k] = imFieldString(ef, 2)
			}
		}
	}
	return out
}

func normalizeIMMessagePB(fields []pbField) IMMessage {
	msgType := imFieldVarint(fields, 6)
	content := imFieldString(fields, 8)
	ext := parsePBMapString(fields, 9)
	profile := parsePBMapString(fields, 16)
	text, imageURL, typ := normalizeIMContent(msgType, content, ext)
	senderID := ""
	if s := imFieldVarint(fields, 7); s != 0 {
		senderID = strconv.FormatInt(s, 10)
	}
	senderName := profile["user_name"]
	if senderName == "" {
		senderName = profile["name"]
	}
	if senderName == "" {
		senderName = profile["nickname"]
	}
	senderAvatar := pickHTTPURL(profile["user_avatar"], profile["avatar"], profile["head_url"])
	ts := imFieldVarint(fields, 10)
	if ts > 1e12 {
		ts /= 1000
	}
	if ts < 0 {
		ts = 0
	}
	id := ""
	if sid := imFieldVarint(fields, 3); sid != 0 {
		id = strconv.FormatInt(sid, 10)
	}
	return IMMessage{
		ID:           id,
		SenderID:     senderID,
		SenderName:   senderName,
		SenderAvatar: senderAvatar,
		Text:         text,
		Type:         typ,
		ImageURL:     imageURL,
		Time:         ts,
	}
}

func decodeMessagesJSON(env *imEnvelope) (*IMMessagesResult, error) {
	body := asMap(jget(env.root, "body"))
	sub := asMap(nil)
	if body != nil {
		sub = asMap(jget(body, "messages_in_conversation_body"))
		if sub == nil {
			for _, v := range body {
				if m := asMap(v); m != nil {
					sub = m
					break
				}
			}
		}
	}
	if sub == nil {
		return &IMMessagesResult{Messages: []IMMessage{}, Cursor: "", HasMore: false}, nil
	}
	var msgs []IMMessage
	for _, it := range asSlice(jget(sub, "messages")) {
		if m := asMap(it); m != nil {
			msgs = append(msgs, normalizeIMMessageJSON(m))
		}
	}
	next := numI64(jget(sub, "next_cursor", "nextCursor"))
	hasMore := numI64(jget(sub, "has_more", "hasMore")) != 0
	cursor := ""
	if next > 0 {
		cursor = strconv.FormatInt(next, 10)
	}
	if len(msgs) == 0 {
		return &IMMessagesResult{Messages: []IMMessage{}, Cursor: "", HasMore: false}, nil
	}
	if msgs == nil {
		msgs = []IMMessage{}
	}
	return &IMMessagesResult{Messages: msgs, Cursor: cursor, HasMore: hasMore}, nil
}

func decodeIMResponse(raw []byte, cmd int) (*IMMessagesResult, error) {
	env, err := parseIMEnvelope(raw, cmd)
	if err != nil {
		return nil, err
	}
	if env.isJSON {
		return decodeMessagesJSON(env)
	}
	respFields, err := pbParse(env.body)
	if err != nil {
		return nil, fmt.Errorf("群聊消息响应解析失败: %w", err)
	}
	sub := imFieldBytes(respFields, cmd)
	if len(sub) == 0 {
		return &IMMessagesResult{Messages: []IMMessage{}, Cursor: "", HasMore: false}, nil
	}
	sf, err := pbParse(sub)
	if err != nil {
		return nil, fmt.Errorf("群聊消息响应解析失败: %w", err)
	}
	msgs := []IMMessage{}
	for _, f := range sf {
		if f.num == 1 && f.wire == 2 {
			if mf, perr := pbParse(f.data); perr == nil {
				msgs = append(msgs, normalizeIMMessagePB(mf))
			}
		}
	}
	next := imFieldVarint(sf, 2)
	hasMore := imFieldVarint(sf, 3) != 0
	cursor := ""
	if next > 0 {
		cursor = strconv.FormatInt(next, 10)
	}
	if len(msgs) == 0 {
		return &IMMessagesResult{Messages: []IMMessage{}, Cursor: "", HasMore: false}, nil
	}
	return &IMMessagesResult{Messages: msgs, Cursor: cursor, HasMore: hasMore}, nil
}

// IMMessages 调用 IM cmd 301 message/get_by_conversation。
func (a *AppApi) IMMessages(cookie, conversationID, conversationShortID string, conversationType int, direction int, anchorIndex int64, limit int, cursor string) (*IMMessagesResult, error) {
	if strings.TrimSpace(conversationID) == "" {
		return nil, errors.New("缺少群聊会话 ID")
	}
	if conversationType <= 0 {
		conversationType = 2
	}
	if direction < 1 || direction > 3 {
		direction = 3
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var shortID int64
	shortRaw := strings.TrimSpace(conversationShortID)
	if shortRaw == "" {
		// 群聊会话的 conversation_short_id 通常与 conversation_id 数值相同；
		// 上游缺省时用会话 ID 兜底，避免 301 因缺少 short_id 返回空/错误。
		shortRaw = strings.TrimSpace(conversationID)
	}
	if n, err := strconv.ParseInt(shortRaw, 10, 64); err == nil && n > 0 {
		shortID = n
	}
	if anchorIndex <= 0 && strings.TrimSpace(cursor) != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(cursor), 10, 64); err == nil && n > 0 {
			anchorIndex = n
		}
	}
	var inner pbWriter
	inner.str(1, strings.TrimSpace(conversationID))
	inner.int64(2, int64(conversationType))
	inner.int64(3, shortID)
	inner.int64(4, int64(direction))
	inner.int64(5, anchorIndex)
	inner.int64(6, int64(limit))
	raw, err := a.imPostJSON(cookie, 301, "/v1/message/get_by_conversation", inner.b)
	if err != nil {
		return nil, err
	}
	res, err := decodeIMResponse(raw, 301)
	if err != nil {
		return nil, err
	}
	if len(res.Messages) == 0 {
		res.HasMore = false
		res.Cursor = ""
	}
	return res, nil
}
