package appapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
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

// IMShare 是书卡/分享消息的结构化信息。
type IMShare struct {
	Title        string `json:"title"`
	Abstract     string `json:"abstract"`
	Author       string `json:"author"`
	BookName     string `json:"bookName"`
	BookID       string `json:"bookId"`
	ItemID       string `json:"itemId"`
	ChapterTitle string `json:"chapterTitle,omitempty"`
	CoverURL     string `json:"coverUrl"`
	URL          string `json:"url"`
}

// IMMessage 是 imMessages 的返回项。
type IMMessage struct {
	ID           string   `json:"id"`
	SenderID     string   `json:"senderId"`
	SenderName   string   `json:"senderName"`
	SenderAvatar string   `json:"senderAvatar"`
	Text         string   `json:"text"`
	Type         string   `json:"type"`
	ImageURL     string   `json:"imageUrl"`
	Time         int64    `json:"time"`
	Share        *IMShare `json:"share,omitempty"`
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

var imURLUnescaper = strings.NewReplacer(
	`\\/`, `/`,
	`\/`, `/`,
	`\\`, `\`,
	`\u002f`, `/`,
	`\u002F`, `/`,
)

// cleanURLString 去掉首尾空白、反引号/引号包裹，并还原 JSON 里常见的转义斜杠。
func cleanURLString(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var decoded string
		if err := json.Unmarshal([]byte(s), &decoded); err == nil {
			s = decoded
		}
	}
	for i := 0; i < 3; i++ {
		next := imURLUnescaper.Replace(s)
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(s)
}

func cleanMediaURL(s string) string {
	s = cleanURLString(s)
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	return ""
}

func pickHTTPURL(vals ...string) string {
	for _, v := range vals {
		if u := cleanMediaURL(v); u != "" {
			return u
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
	return pickHTTPURL(
		strOf(jget(m, "remoteURL", "remoteUrl", "remote_url")),
		strOf(jget(m, "expand_web_url", "expandWebUrl")),
		strOf(jget(m, "dynamic_url", "dynamicUrl")),
		strOf(jget(m, "web_uri", "webUri")),
		strOf(jget(m, "url", "image_url", "imageUrl")),
		strOf(jget(m, "preview_url", "previewUrl")),
		strOf(jget(m, "thumb_url", "thumbUrl")),
		strOf(jget(m, "uri")),
	)
}

func imFileKeyRank(k string) int {
	switch strings.ToLower(k) {
	case "media":
		return 0
	case "image":
		return 1
	case "sticker":
		return 2
	default:
		return 3
	}
}

// extractIMFileImageURLs 解析消息里的 _files / __files 附件表。
// 抓包与 IM 插件里附件可能是 _files（也有版本写作 __files），每个子键对应一个媒体对象。
func extractIMFileImageURLs(entry map[string]any) ([]string, bool) {
	if entry == nil {
		return nil, false
	}
	var urls []string
	seen := map[string]bool{}
	sticker := false
	for _, fk := range []string{"_files", "__files"} {
		files := asMap(jget(entry, fk))
		if len(files) == 0 {
			continue
		}
		keys := make([]string, 0, len(files))
		for k := range files {
			keys = append(keys, k)
		}
		sort.SliceStable(keys, func(i, j int) bool {
			ri, rj := imFileKeyRank(keys[i]), imFileKeyRank(keys[j])
			if ri != rj {
				return ri < rj
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			if strings.Contains(strings.ToLower(k), "sticker") {
				sticker = true
			}
			media := asMap(files[k])
			if media == nil {
				continue
			}
			if jget(media, "sticker_id", "stickerId", "sticker") != nil {
				sticker = true
			}
			u := pickHTTPURL(
				strOf(jget(media, "remoteURL", "remoteUrl", "remote_url")),
				strOf(jget(media, "url")),
				strOf(jget(media, "preview_url", "previewUrl")),
				strOf(jget(media, "thumb_url", "thumbUrl")),
				strOf(jget(media, "uri")),
			)
			if u != "" && !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	return urls, sticker
}

func imLooksLikeShare(m map[string]any) bool {
	if m == nil {
		return false
	}
	for _, k := range []string{"book_name", "bookName", "book_id", "bookId", "book_title", "bookTitle", "book_info", "bookInfo", "item_info", "itemInfo"} {
		if jget(m, k) != nil {
			return true
		}
	}
	return false
}

func cleanShareURL(s string) string {
	s = cleanURLString(s)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, " \t\r\n{}<>\"'\\") {
		return ""
	}
	i := strings.Index(s, "://")
	if i <= 0 {
		return ""
	}
	for j, r := range s[:i] {
		if j == 0 {
			if r < 'a' || r > 'z' {
				return ""
			}
			continue
		}
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.') {
			return ""
		}
	}
	return s
}

func imShareFromInfo(info map[string]any) *IMShare {
	if info == nil {
		return nil
	}
	maps := []map[string]any{info}
	for _, k := range []string{"book", "book_info", "bookInfo", "item", "item_info", "itemInfo", "share", "share_info", "shareInfo"} {
		if m := asMap(info[k]); m != nil {
			maps = append(maps, m)
		}
	}
	get := func(keys ...string) string {
		for _, m := range maps {
			if s := strings.TrimSpace(strOf(jget(m, keys...))); s != "" {
				return s
			}
		}
		return ""
	}
	getFirst := func(keys ...string) string {
		for _, m := range maps {
			for _, k := range keys {
				if v, ok := m[k]; ok && v != nil {
					if s := strings.TrimSpace(strOf(v)); s != "" {
						return s
					}
				}
			}
		}
		return ""
	}
	getClean := func(clean func(string) string, keys ...string) string {
		for _, m := range maps {
			for _, k := range keys {
				if v, ok := m[k]; ok && v != nil {
					if u := clean(strOf(v)); u != "" {
						return u
					}
				}
			}
		}
		return ""
	}
	bookName := get("book_name", "bookName", "title", "book_title", "bookTitle")
	share := &IMShare{
		Title:        bookName,
		BookName:     bookName,
		Abstract:     strings.TrimSpace(get("abstract", "content", "summary", "desc", "description")),
		Author:       get("author", "author_name", "authorName"),
		BookID:       get("book_id", "bookId"),
		ItemID:       getFirst("chapter_id", "chapterId", "item_id", "itemId"),
		ChapterTitle: getFirst("chapter_title", "chapterTitle"),
		CoverURL:     getClean(cleanMediaURL, "thumb_url", "thumbUrl", "cover_url", "coverUrl", "cover"),
		URL:          getClean(cleanShareURL, "url", "share_url", "shareUrl", "jump_url", "jumpUrl", "schema", "link"),
	}
	if share.Title == "" && share.Abstract == "" && share.Author == "" && share.BookID == "" &&
		share.ItemID == "" && share.ChapterTitle == "" && share.CoverURL == "" && share.URL == "" {
		return nil
	}
	return share
}

func imShareSummary(s *IMShare) string {
	if s == nil {
		return "[分享]"
	}
	name := strings.TrimSpace(s.BookName)
	if name == "" {
		name = strings.TrimSpace(s.Title)
	}
	author := strings.TrimSpace(s.Author)
	if name != "" {
		name = strings.Trim(name, "《》")
		out := "《" + name + "》"
		if author != "" {
			out += " " + author
		}
		return out
	}
	if abstract := strings.TrimSpace(s.Abstract); abstract != "" {
		return abstract
	}
	if author != "" {
		return author
	}
	return "[分享]"
}

func normalizeIMContent(msgType int64, content string, ext map[string]string) (text, imageURL, typ string, share *IMShare) {
	raw := strings.TrimSpace(content)
	if raw == "" {
		switch msgType {
		case 50002:
			return "", "", "system", nil
		case 2005:
			return "[图片]", "", "image", nil
		default:
			return "", "", "unknown", nil
		}
	}
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") {
		var root map[string]any
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil || root == nil {
			if msgType == 2005 {
				if u := cleanMediaURL(raw); u != "" {
					return "", u, "image", nil
				}
				return "[图片]", "", "image", nil
			}
			if msgType == 50002 {
				return "[系统消息]", "", "system", nil
			}
			return "[暂不支持的消息]", "", "unknown", nil
		}
		return normalizeIMContentObject(msgType, root, ext)
	}
	if msgType == 2005 {
		if u := cleanMediaURL(raw); u != "" {
			return "", u, "image", nil
		}
		return "[图片]", "", "image", nil
	}
	if msgType == 50002 {
		return raw, "", "system", nil
	}
	return raw, "", "text", nil
}

func normalizeIMContentObject(msgType int64, root map[string]any, ext map[string]string) (text, imageURL, typ string, share *IMShare) {
	var textParts []string
	hasImage := false
	sticker := false
	for k := range ext {
		if strings.Contains(strings.ToLower(k), "sticker") {
			sticker = true
		}
	}

	entries := []map[string]any{root}
	for _, it := range asSlice(jget(root, "content", "contents", "elements", "items")) {
		if m := asMap(it); m != nil {
			entries = append(entries, m)
		}
	}
	for i, entry := range entries {
		isRoot := i == 0
		entryIsShare := false
		entryHasImage := false

		tp := numI64(jget(entry, "tp"))
		if tp == 0 && !isRoot {
			tp = numI64(jget(entry, "type"))
		}

		info := asMap(jget(entry, "item_info", "itemInfo", "book_info", "bookInfo", "share_info", "shareInfo", "card_info", "cardInfo"))
		if info == nil && (tp == 8 || imLooksLikeShare(entry)) {
			info = entry
		}
		if info != nil {
			if s := imShareFromInfo(info); s != nil {
				if share == nil {
					share = s
				}
				entryIsShare = true
			}
		}
		if tp == 8 {
			entryIsShare = true
			if share == nil {
				share = &IMShare{}
			}
		}

		if files := asMap(jget(entry, "_files", "__files")); len(files) > 0 {
			entryHasImage = true
		}
		if urls, st := extractIMFileImageURLs(entry); len(urls) > 0 || st {
			entryHasImage = true
			if len(urls) > 0 && imageURL == "" {
				imageURL = urls[0]
			}
			if st {
				sticker = true
			}
		}

		img := asMap(jget(entry, "image_data", "imageData"))
		if img == nil {
			img = asMap(jget(entry, "image"))
		}
		if img == nil && jget(entry, "image_url", "imageUrl", "expand_web_url", "dynamic_url", "web_uri") != nil {
			img = entry
		}
		if img != nil {
			entryHasImage = true
			if u := extractImageURL(img); u != "" && imageURL == "" {
				imageURL = u
			}
		}

		if jget(entry, "sticker_id", "stickerId", "sticker_data", "stickerData", "sticker", "sticker_url", "stickerUrl") != nil {
			entryHasImage = true
			sticker = true
			if sm := asMap(jget(entry, "sticker", "sticker_data", "stickerData")); sm != nil {
				if u := extractImageURL(sm); u != "" && imageURL == "" {
					imageURL = u
				}
			}
			if u := pickHTTPURL(strOf(jget(entry, "sticker_url", "stickerUrl", "url"))); u != "" && imageURL == "" {
				imageURL = u
			}
		}
		if entryHasImage {
			hasImage = true
		}

		if !entryIsShare && !entryHasImage {
			if t := strOf(jget(entry, "text", "content_text", "pure_text", "content")); strings.TrimSpace(t) != "" {
				textParts = append(textParts, t)
			}
		}
	}
	text = strings.Join(textParts, "")

	switch {
	case msgType == 50002:
		typ = "system"
		if text == "" {
			text = "[系统消息]"
		}
	case share != nil:
		typ = "share"
		text = imShareSummary(share)
	case hasImage || imageURL != "":
		if sticker {
			typ = "sticker"
		} else {
			typ = "image"
		}
		if imageURL != "" {
			text = ""
		} else if sticker {
			text = "[贴纸]"
		} else {
			text = "[图片]"
		}
	case msgType == 2005:
		typ = "image"
		if imageURL != "" {
			text = ""
		} else {
			text = "[图片]"
		}
	case text != "":
		typ = "text"
	default:
		typ = "unknown"
		text = "[暂不支持的消息]"
	}
	return text, imageURL, typ, share
}

func messageTypeFromJSON(m map[string]any) int64 {
	return numI64(jget(m, "message_type", "messageType", "type"))
}

// fallbackIMSenderName 在协议未带昵称或批量查询失败时给出稳定但非伪造的展示名。
func fallbackIMSenderName(senderID string) string {
	id := strings.TrimSpace(senderID)
	if id == "" || id == "0" {
		return ""
	}
	if len(id) > 4 {
		id = id[len(id)-4:]
	}
	return "用户" + id
}

func normalizeIMMessageJSON(m map[string]any) IMMessage {
	msgType := messageTypeFromJSON(m)
	ext := jsonMapStr(asMap(jget(m, "ext")))
	content := ""
	if raw, ok := jget(m, "content").(string); ok {
		content = raw
	} else if cv := jget(m, "content"); cv != nil {
		if b, err := json.Marshal(cv); err == nil {
			content = string(b)
		}
	}
	text, imageURL, typ, share := normalizeIMContent(msgType, content, ext)
	profile := asMap(jget(m, "user_profile", "userProfile"))
	senderID := strOf(jget(m, "sender", "sender_id", "senderId"))
	if sm := asMap(jget(m, "sender")); sm != nil {
		senderID = strOf(jget(sm, "user_id", "userId", "id"))
	}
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
	if senderName == "" {
		senderName = fallbackIMSenderName(senderID)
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
		Share:        share,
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

func imProfileLookup(profile map[string]string, keys ...string) string {
	if len(profile) == 0 {
		return ""
	}
	for _, k := range keys {
		if v := strings.TrimSpace(profile[k]); v != "" {
			return v
		}
	}
	for pk, pv := range profile {
		lk := strings.ToLower(pk)
		for _, k := range keys {
			if lk == strings.ToLower(k) && strings.TrimSpace(pv) != "" {
				return strings.TrimSpace(pv)
			}
		}
	}
	return ""
}

func normalizeIMMessagePB(fields []pbField) IMMessage {
	msgType := imFieldVarint(fields, 6)
	content := imFieldString(fields, 8)
	ext := parsePBMapString(fields, 9)
	profile := parsePBMapString(fields, 16)
	text, imageURL, typ, share := normalizeIMContent(msgType, content, ext)
	senderID := ""
	if s := imFieldVarint(fields, 7); s != 0 {
		senderID = strconv.FormatInt(s, 10)
	}
	senderName := imProfileLookup(profile, "user_name", "userName", "name", "nickname")
	senderAvatar := pickHTTPURL(imProfileLookup(profile, "user_avatar", "userAvatar", "avatar", "head_url"))
	if senderName == "" {
		senderName = fallbackIMSenderName(senderID)
	}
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
		Share:        share,
	}
}

// sortIMMessagesAscending 统一返回旧→新（时间升序）的消息顺序，便于前端按时间展示。
func sortIMMessagesAscending(msgs []IMMessage) {
	sort.SliceStable(msgs, func(i, j int) bool {
		return msgs[i].Time < msgs[j].Time
	})
}

// resolveIMDirection 在未显式指定方向时：带 cursor 视为加载更早消息（OLDER=1），否则取最新（FROM_LATEST=3）。
func resolveIMDirection(direction int, cursor string) int {
	if direction >= 1 && direction <= 3 {
		return direction
	}
	if strings.TrimSpace(cursor) != "" {
		return 1
	}
	return 3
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
	sortIMMessagesAscending(msgs)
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
	sortIMMessagesAscending(msgs)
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
	direction = resolveIMDirection(direction, cursor)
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
		return res, nil
	}
	a.enrichIMSenders(cookie, strings.TrimSpace(conversationID), shortRaw, res.Messages)
	return res, nil
}

// ---- 群聊发送者昵称/头像（只在协议未带 profile 时按 user_id 批量补查） ----

const (
	imProfileCacheTTL    = 30 * time.Minute
	imProfileNegTTL      = time.Minute
	imProfileCacheMax    = 4096
	imProfileLookupBatch = 50
)

type imUserProfile struct {
	name   string
	avatar string
}

type imUserCacheEntry struct {
	profile imUserProfile
	ok      bool
	at      time.Time
}

func parseIMUserInfo(root map[string]any) map[string]imUserProfile {
	out := map[string]imUserProfile{}
	add := func(m map[string]any) {
		if m == nil {
			return
		}
		id := strings.TrimSpace(strOf(jget(m, "user_id", "userId", "uid")))
		if id == "" {
			return
		}
		name := strings.TrimSpace(strOf(jget(m, "name", "nickname", "user_name", "userName")))
		avatar := pickHTTPURL(strOf(jget(m, "avatar_uri", "avatarUri", "avatar_url", "avatarUrl", "avatar", "head_url")))
		if name == "" && avatar == "" {
			return
		}
		out[id] = imUserProfile{name: name, avatar: avatar}
	}
	data := jget(root, "data", "Data")
	switch d := data.(type) {
	case []any:
		for _, it := range d {
			add(asMap(it))
		}
	case map[string]any:
		if arr := asSlice(jget(d, "list", "users", "user_list", "user_info_list", "items")); arr != nil {
			for _, it := range arr {
				add(asMap(it))
			}
		} else if jget(d, "user_id", "userId", "uid") != nil {
			add(d)
		} else {
			for k, v := range d {
				m := asMap(v)
				if m == nil {
					continue
				}
				if strings.TrimSpace(strOf(jget(m, "user_id", "userId", "uid"))) == "" {
					name := strings.TrimSpace(strOf(jget(m, "name", "nickname", "user_name", "userName")))
					avatar := pickHTTPURL(strOf(jget(m, "avatar_uri", "avatarUri", "avatar_url", "avatarUrl", "avatar", "head_url")))
					if name != "" || avatar != "" {
						out[strings.TrimSpace(k)] = imUserProfile{name: name, avatar: avatar}
					}
					continue
				}
				add(m)
			}
		}
	}
	return out
}

// ugcIMUserInfo 调 /reading/ugc/im/user_info/get/v 批量查询群成员资料。
// 请求体为 gzip JSON，带 X-Tt-Token；返回 data 数组（user_id/name/avatar_uri 等）。
func (a *AppApi) ugcIMUserInfo(cookie, conID, conShortID string, userIDs []string) (map[string]imUserProfile, error) {
	if len(userIDs) == 0 {
		return map[string]imUserProfile{}, nil
	}
	token, err := a.imToken(cookie)
	if err != nil {
		return nil, err
	}
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	conID = strings.TrimSpace(conID)
	conShortID = strings.TrimSpace(conShortID)
	if conShortID == "" {
		conShortID = conID
	}
	payload, err := json.Marshal(map[string]any{
		"con_id":       conID,
		"con_short_id": conShortID,
		"user_id":      userIDs,
	})
	if err != nil {
		return nil, err
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(payload); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	res, err := v2SendAsCookieHeaders(MSG_HOST, "/reading/ugc/im/user_info/get/v", &rd.Device, nil, gz.Bytes(), msgTimeout, v2CommentVer, cookie, [][2]string{
		{"Accept", "application/json"},
		{"Content-Type", "application/json; charset=utf-8"},
		{"Content-Encoding", "gzip"},
		{"sdk-version", "2"},
		{"X-Tt-Token", token},
	})
	if err != nil {
		return nil, fmt.Errorf("查询群聊用户信息失败: %w", err)
	}
	if res == nil {
		return nil, errors.New("群聊用户信息接口无响应")
	}
	if res.Status != http.StatusOK {
		return nil, httpStatusError("群聊用户信息接口", res.Status)
	}
	body := bytes.TrimSpace(decodeRespBody(res))
	if len(body) == 0 || !bodyLooksJSON(body) {
		return nil, errors.New("群聊用户信息接口响应格式异常")
	}
	root, err := parseJSONObjectBytes(body)
	if err != nil {
		return nil, fmt.Errorf("群聊用户信息接口响应解析失败: %w", err)
	}
	if err := apiCodeError("群聊用户信息接口", root); err != nil {
		return nil, err
	}
	out := parseIMUserInfo(root)
	return out, nil
}

func (a *AppApi) lookupIMUserProfiles(cookie, conID, conShortID string, userIDs []string) map[string]imUserProfile {
	result := map[string]imUserProfile{}
	seen := map[string]bool{}
	var uniq []string
	for _, id := range userIDs {
		id = strings.TrimSpace(id)
		if id == "" || id == "0" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return result
	}
	now := time.Now()
	var misses []string
	a.imUserMu.Lock()
	for _, id := range uniq {
		if e, ok := a.imUserCache[id]; ok {
			ttl := imProfileCacheTTL
			if !e.ok {
				ttl = imProfileNegTTL
			}
			if now.Sub(e.at) < ttl {
				if e.ok {
					result[id] = e.profile
				}
				continue
			}
		}
		misses = append(misses, id)
	}
	a.imUserMu.Unlock()
	if len(misses) == 0 {
		return result
	}
	for start := 0; start < len(misses); start += imProfileLookupBatch {
		end := start + imProfileLookupBatch
		if end > len(misses) {
			end = len(misses)
		}
		batch := misses[start:end]
		profiles, err := a.ugcIMUserInfo(cookie, conID, conShortID, batch)
		a.imUserMu.Lock()
		if a.imUserCache == nil {
			a.imUserCache = map[string]imUserCacheEntry{}
		}
		if err != nil {
			for _, id := range batch {
				a.imUserCache[id] = imUserCacheEntry{at: now}
			}
		} else {
			for _, id := range batch {
				if p, ok := profiles[id]; ok && (p.name != "" || p.avatar != "") {
					a.imUserCache[id] = imUserCacheEntry{profile: p, ok: true, at: now}
					result[id] = p
				} else {
					a.imUserCache[id] = imUserCacheEntry{at: now}
				}
			}
		}
		if len(a.imUserCache) > imProfileCacheMax {
			for k, e := range a.imUserCache {
				ttl := imProfileCacheTTL
				if !e.ok {
					ttl = imProfileNegTTL
				}
				if now.Sub(e.at) >= ttl {
					delete(a.imUserCache, k)
				}
			}
			if len(a.imUserCache) > imProfileCacheMax {
				a.imUserCache = map[string]imUserCacheEntry{}
			}
		}
		a.imUserMu.Unlock()
	}
	return result
}

func (a *AppApi) enrichIMSenders(cookie, conID, conShortID string, msgs []IMMessage) {
	if len(msgs) == 0 {
		return
	}
	need := map[string]bool{}
	for i := range msgs {
		m := &msgs[i]
		id := strings.TrimSpace(m.SenderID)
		if id == "" || id == "0" {
			continue
		}
		fallback := fallbackIMSenderName(id)
		if m.SenderName == "" || m.SenderName == fallback || m.SenderAvatar == "" {
			need[id] = true
		}
	}
	var ids []string
	for id := range need {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	profiles := map[string]imUserProfile{}
	if len(ids) > 0 {
		profiles = a.lookupIMUserProfiles(cookie, conID, conShortID, ids)
	}
	for i := range msgs {
		m := &msgs[i]
		fallback := fallbackIMSenderName(m.SenderID)
		if p, ok := profiles[m.SenderID]; ok {
			if p.name != "" && (m.SenderName == "" || m.SenderName == fallback) {
				m.SenderName = p.name
			}
			if p.avatar != "" && m.SenderAvatar == "" {
				m.SenderAvatar = p.avatar
			}
		}
		if m.SenderName == "" {
			m.SenderName = fallback
		}
	}
}
