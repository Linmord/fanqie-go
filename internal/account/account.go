// Package account 番茄账号：扫码登录（用番茄小说 App 扫码）+ 云书架 / 阅读进度同步。
// 从 fanqie-desktop 的 account.rs（Rust）逐函数移植。
//
// 登录走字节 passport 网页扫码流程，拿到 sessionid 等 Cookie；
// 书架与进度走官方 reading/bookapi 接口（fanqienovel.com 域，只认 Cookie，不需要签名）。
// 多账号 Cookie 存在固定配置目录的 accounts.json（仅当前用户可读），当前账号同时镜像到
// account.json 兼容旧版；账号切换、设备绑定均用包级 mutex 串行化。
package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const (
	base        = "https://fanqienovel.com"
	loginPage   = "https://fanqienovel.com/main/writer/login"
	shelfParams = "aid=1967&iid=0&version_code=57700&update_version_code=57700"
)

var sessionKeys = [...]string{"sessionid", "sessionid_ss", "sid_tt"}

// accState 对应 Rust 的 Account struct；jar 的迭代顺序（BTreeMap）在拼 Cookie 头时显式排序还原
type accState struct {
	jar    map[string]string
	user   any
	id     string
	loaded bool
}

type accountProfile struct {
	ID          string                     `json:"id"`
	User        any                        `json:"user"`
	Jar         map[string]string          `json:"jar"`
	DeviceID    string                     `json:"device_id,omitempty"`
	DeviceIDs   []string                   `json:"device_ids,omitempty"`
	Fingerprint *appapi.DeviceProfileInput `json:"fingerprint,omitempty"`
	UpdatedAt   int64                      `json:"updated_at,omitempty"`
}

type accountsDisk struct {
	Current  string           `json:"current"`
	Accounts []accountProfile `json:"accounts"`
}

type AccountInfo struct {
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	Avatar        string                     `json:"avatar"`
	IsVip         bool                       `json:"isVip"`
	DeviceID      string                     `json:"deviceId"`
	DeviceIDs     []string                   `json:"deviceIds,omitempty"`
	Fingerprint   *appapi.DeviceProfileInput `json:"fingerprint,omitempty"`
	Current       bool                       `json:"current"`
	DeviceWarning string                     `json:"deviceWarning,omitempty"`
}

var (
	accMu        sync.Mutex
	acc          = &accState{jar: map[string]string{}}
	profiles     = map[string]accountProfile{}
	currentAccID string
	loginBackup  *accState
)

// at 取对象字段（非对象或缺失返回 nil，对应 serde_json 的 v["k"] → Null）
func at(v any, key string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m[key]
}

// decodeStrict 对应 serde_json::from_slice：整段必须是一个合法 JSON 值，数字保留为 json.Number
func decodeStrict(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("JSON 含尾随数据")
	}
	return v, nil
}

// marshalCompact 对应 serde_json::to_string：紧凑输出且不转义 HTML 字符
func marshalCompact(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimRight(buf.String(), "\n")
}

func withAcc(f func(a *accState)) {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	f(acc)
}

func legacyAccountPath() string { return filepath.Join(fcutil.ConfigDir(), "account.json") }
func accountsPath() string      { return filepath.Join(fcutil.ConfigDir(), "accounts.json") }

func accountIDOf(user any) string {
	if m, ok := user.(map[string]any); ok {
		if id := strings.TrimSpace(fcutil.StrOf(m["id"])); id != "" {
			return id
		}
	}
	return ""
}

func snapshotAccount(a *accState) accountProfile {
	jar := make(map[string]string, len(a.jar))
	for k, v := range a.jar {
		jar[k] = v
	}
	return accountProfile{ID: a.id, User: a.user, Jar: jar, UpdatedAt: time.Now().UnixMilli()}
}

func cloneAccState(a *accState) *accState {
	out := &accState{user: a.user, id: a.id, loaded: true, jar: make(map[string]string, len(a.jar))}
	for k, v := range a.jar {
		out.jar[k] = v
	}
	return out
}

func normalizeProfileDevices(p *accountProfile) {
	seen := make(map[string]bool, len(p.DeviceIDs)+1)
	ids := make([]string, 0, len(p.DeviceIDs)+1)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	add(p.DeviceID)
	for _, id := range p.DeviceIDs {
		add(id)
	}
	p.DeviceIDs = ids
	if p.DeviceID == "" && len(ids) > 0 {
		p.DeviceID = ids[0]
	}
}

func removeProfileDevice(p *accountProfile, deviceID string) bool {
	changed := false
	if p.DeviceID == deviceID {
		p.DeviceID = ""
		changed = true
	}
	ids := p.DeviceIDs[:0]
	for _, id := range p.DeviceIDs {
		if id == deviceID {
			changed = true
			continue
		}
		ids = append(ids, id)
	}
	p.DeviceIDs = ids
	if p.DeviceID == "" && len(p.DeviceIDs) > 0 {
		p.DeviceID = p.DeviceIDs[0]
	}
	return changed
}

func loadStateFromProfile(p accountProfile) {
	acc = &accState{jar: make(map[string]string, len(p.Jar)), user: p.User, id: p.ID, loaded: true}
	for k, v := range p.Jar {
		acc.jar[k] = v
	}
	currentAccID = p.ID
}

// loadAccountFile 首次访问时从 accounts.json 恢复，并兼容旧的 account.json。
func loadAccountFile() {
	if text, err := os.ReadFile(accountsPath()); err == nil {
		var disk accountsDisk
		if json.Unmarshal(text, &disk) == nil && len(disk.Accounts) > 0 {
			profiles = make(map[string]accountProfile, len(disk.Accounts))
			for _, p := range disk.Accounts {
				if strings.TrimSpace(p.ID) == "" {
					continue
				}
				normalizeProfileDevices(&p)
				profiles[p.ID] = p
			}
			if p, ok := profiles[disk.Current]; ok {
				loadStateFromProfile(p)
				return
			}
			for _, p := range disk.Accounts {
				if _, ok := profiles[p.ID]; ok {
					loadStateFromProfile(p)
					return
				}
			}
		}
	}
	text, err := os.ReadFile(legacyAccountPath())
	if err != nil {
		return
	}
	saved, perr := decodeStrict(text)
	if perr != nil {
		return
	}
	if jar, ok := at(saved, "jar").(map[string]any); ok {
		m := make(map[string]string, len(jar))
		for k, v := range jar {
			m[k] = fcutil.StrOf(v)
		}
		acc.jar = m
	}
	if u := at(saved, "user"); fcutil.Truthy(u) {
		acc.user = u
	} else {
		acc.user = nil
	}
	acc.id = accountIDOf(acc.user)
	if acc.id == "" && hasSessionIn(acc) {
		acc.id = fmt.Sprintf("local-%d", time.Now().UnixNano())
	}
	if acc.id != "" {
		p := snapshotAccount(acc)
		normalizeProfileDevices(&p)
		profiles[acc.id] = p
		currentAccID = acc.id
	}
}

func hasSessionIn(a *accState) bool {
	for _, k := range sessionKeys {
		if v, ok := a.jar[k]; ok && v != "" {
			return true
		}
	}
	return false
}

func hasSession() bool {
	var ok bool
	withAcc(func(a *accState) { ok = hasSessionIn(a) })
	return ok
}

func persist() {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	persistLocked()
}

func persistLocked() {
	if hasSessionIn(acc) {
		if acc.id == "" {
			acc.id = accountIDOf(acc.user)
		}
		if acc.id == "" {
			acc.id = fmt.Sprintf("local-%d", time.Now().UnixNano())
		}
		next := snapshotAccount(acc)
		if previous, ok := profiles[acc.id]; ok {
			next.DeviceID = previous.DeviceID
			next.DeviceIDs = append([]string(nil), previous.DeviceIDs...)
			if previous.Fingerprint != nil {
				fingerprint := *previous.Fingerprint
				next.Fingerprint = &fingerprint
			}
		}
		profiles[acc.id] = next
		currentAccID = acc.id
	}
	dir := fcutil.ConfigDir()
	_ = os.MkdirAll(dir, 0o755)
	list := make([]accountProfile, 0, len(profiles))
	for _, p := range profiles {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
	if data, err := json.MarshalIndent(accountsDisk{Current: currentAccID, Accounts: list}, "", "  "); err == nil {
		_ = os.WriteFile(accountsPath(), data, 0o600)
	}
	if hasSessionIn(acc) {
		text := marshalCompact(map[string]any{"jar": acc.jar, "user": acc.user})
		if err := os.WriteFile(legacyAccountPath(), []byte(text), 0o644); err == nil && runtime.GOOS != "windows" {
			_ = os.Chmod(legacyAccountPath(), 0o600)
		}
	}
}

func clear() {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	if acc.id != "" {
		delete(profiles, acc.id)
	}
	next := ""
	var latest int64 = -1
	for id, p := range profiles {
		if p.UpdatedAt > latest {
			next = id
			latest = p.UpdatedAt
		}
	}
	if next != "" {
		loadStateFromProfile(profiles[next])
		persistLocked()
		return
	}
	acc = &accState{jar: map[string]string{}, loaded: true}
	currentAccID = ""
	persistLocked()
	_ = os.Remove(legacyAccountPath())
}

// ---------------------------------------------------------------- HTTP

var maxAge0Re = regexp.MustCompile("(?i)^\\s*max-age=0\\s*$")

func mergeCookies(h http.Header) {
	withAcc(func(a *accState) {
		for _, line := range h.Values("Set-Cookie") {
			parts := strings.Split(line, ";")
			pair := parts[0]
			i := strings.Index(pair, "=")
			if i < 0 {
				continue
			}
			name := strings.TrimSpace(pair[:i])
			value := strings.TrimSpace(pair[i+1:])
			expired := false
			for _, attr := range parts[1:] {
				if maxAge0Re.MatchString(attr) {
					expired = true
					break
				}
			}
			if value == "" || expired {
				delete(a.jar, name)
			} else {
				a.jar[name] = value
			}
		}
	})
}

// cookieHeaderRaw 按 jar 键名的字典序拼出 Cookie 头（对应 Rust BTreeMap 的迭代顺序）
func cookieHeaderRaw() string {
	var out string
	withAcc(func(a *accState) {
		out = cookieHeaderFor(a)
	})
	return out
}

func cookieHeaderFor(a *accState) string {
	keys := make([]string, 0, len(a.jar))
	for k := range a.jar {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+a.jar[k])
	}
	return strings.Join(parts, "; ")
}

func sessionFingerprintIn(a *accState) string {
	for _, key := range sessionKeys {
		if value := a.jar[key]; value != "" {
			return key + "=" + value
		}
	}
	return ""
}

func getJarValue(key string) (string, bool) {
	var v string
	var ok bool
	withAcc(func(a *accState) { v, ok = a.jar[key] })
	return v, ok
}

// reqOpts 对应 Rust 的 Opts（referer 缺省为官网首页）
type reqOpts struct {
	body    any
	manual  bool
	referer string
}

func defaultOpts() reqOpts { return reqOpts{referer: "https://fanqienovel.com/"} }

func bodyOpts(body any) reqOpts { return reqOpts{body: body, referer: "https://fanqienovel.com/"} }

func request(rawURL string, opts reqOpts) (*fcutil.Resp, error) {
	req := fcutil.Get(rawURL).
		Header("User-Agent", fcutil.WEB_UA).
		Header("Accept", "application/json, text/plain, */*").
		Header("Accept-Language", "zh-CN,zh;q=0.9").
		Header("Referer", opts.referer).
		Header("Origin", base)
	if cookie := cookieHeaderRaw(); cookie != "" {
		req = req.Header("Cookie", cookie)
	}
	if csrf, ok := getJarValue("passport_csrf_token"); ok {
		req = req.Header("x-tt-passport-csrf-token", csrf)
	}
	if opts.body != nil {
		data := []byte(marshalCompact(opts.body))
		req = req.Header("Content-Type", "application/json;charset=UTF-8").Post(data)
	}
	if opts.manual {
		req = req.ManualRedirect()
	}
	res, err := req.Send()
	if err != nil {
		return nil, err
	}
	mergeCookies(res.Header)
	return res, nil
}

func requestJSON(rawURL string, opts reqOpts) (any, error) {
	res, err := request(rawURL, opts)
	if err != nil {
		return nil, err
	}
	v, perr := decodeStrict(res.Body)
	if perr != nil {
		return nil, fmt.Errorf("接口返回非 JSON（HTTP %d）", res.Status)
	}
	return v, nil
}

func passportQuery(extra [][2]string) string {
	pairs := [][2]string{
		{"passport_jssdk_version", "3.0.16"},
		{"passport_jssdk_type", "normal"},
		{"aid", "2503"},
		{"language", "zh"},
		{"account_sdk_source", "web"},
	}
	pairs = append(pairs, extra...)
	return fcutil.FormEncode(pairs)
}

// ---------------------------------------------------------------- 登录

// GetCookieHeader App 接口也认网页登录的 Cookie（段评点赞、发评论用）；未登录返回空串
func GetCookieHeader() string {
	if hasSession() {
		return cookieHeaderRaw()
	}
	return ""
}

// GetQRCode 申请登录二维码：返回 { token, image(dataURL), expireTime(秒) }
func GetQRCode() (any, error) {
	accMu.Lock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	if hasSessionIn(acc) {
		loginBackup = cloneAccState(acc)
	}
	acc = &accState{jar: map[string]string{}, loaded: true}
	accMu.Unlock()
	if _, err := request(loginPage, reqOpts{referer: loginPage}); err != nil {
		return nil, err
	}
	js, err := requestJSON(
		base+"/passport/web/get_qrcode/?"+passportQuery([][2]string{{"need_logo", "true"}, {"next", base + "/"}}),
		reqOpts{referer: loginPage},
	)
	if err != nil {
		return nil, err
	}
	d := at(js, "data")
	if fcutil.StrOf(at(js, "message")) != "success" || !fcutil.Truthy(at(d, "token")) || !fcutil.Truthy(at(d, "qrcode")) {
		why := "未知错误"
		if v := at(d, "description"); fcutil.Truthy(v) {
			why = fcutil.StrOf(v)
		} else if v := at(js, "message"); fcutil.Truthy(v) {
			why = fcutil.StrOf(v)
		}
		return nil, fmt.Errorf("获取二维码失败：%s", why)
	}
	return map[string]any{
		"token":      at(d, "token"),
		"image":      "data:image/png;base64," + fcutil.StrOf(at(d, "qrcode")),
		"expireTime": fcutil.NumJSON(fcutil.Num(at(d, "expire_time"))),
	}, nil
}

// followRedirects 手动跟随重定向，保留每一跳的 Set-Cookie（sessionid 可能在任意一跳下发）
func followRedirects(first string) {
	u := first
	for i := 0; i < 6; i++ {
		if u == "" {
			return
		}
		res, err := request(u, reqOpts{manual: true, referer: loginPage})
		if err != nil {
			return
		}
		if hasSession() {
			return
		}
		next := ""
		if locs := res.Header.Values("Location"); len(locs) > 0 {
			if b, perr := url.Parse(u); perr == nil {
				if ref, jerr := b.Parse(locs[0]); jerr == nil {
					next = ref.String()
				}
			}
		}
		u = next
	}
}

// CheckQRCode 轮询扫码状态：
//
//	new 等待扫码 / scanned 已扫码待确认 / expired 已过期 / success 登录成功（附带 user）
func CheckQRCode(token string) (any, error) {
	res, err := request(
		base+"/passport/web/check_qrconnect/?"+passportQuery([][2]string{{"token", token}, {"next", base + "/"}}),
		reqOpts{manual: true, referer: loginPage},
	)
	if err != nil {
		return nil, err
	}
	// 302 时没有 body
	var data any
	if v, perr := decodeStrict(res.Body); perr == nil {
		data = at(v, "data")
	}
	status := fcutil.StrOf(at(data, "status"))

	if !hasSession() && (status == "confirmed" || status == "success") && fcutil.Truthy(at(data, "redirect_url")) {
		followRedirects(fcutil.StrOf(at(data, "redirect_url")))
	}
	if hasSession() {
		user := GetUser()
		accMu.Lock()
		loginBackup = nil
		accMu.Unlock()
		persist()
		return map[string]any{"status": "success", "user": user}, nil
	}
	if status == "expired" {
		return map[string]any{"status": "expired"}, nil
	}
	if status == "scanned" {
		return map[string]any{"status": "scanned"}, nil
	}
	if fcutil.Truthy(at(data, "error_code")) && status != "new" {
		msg := fmt.Sprintf("登录失败（%s）", fcutil.StrOf(at(data, "error_code")))
		if v := at(data, "description"); fcutil.Truthy(v) {
			msg = fcutil.StrOf(v)
		}
		return map[string]any{"status": "error", "message": msg}, nil
	}
	return map[string]any{"status": "new"}, nil
}

// GetUser 当前登录用户：{ id, name, avatar }，未登录返回 nil
func GetUser() any {
	if !hasSession() {
		return nil
	}
	var session string
	withAcc(func(a *accState) { session = sessionFingerprintIn(a) })
	// 番茄自己的资料（App 里的昵称和头像），passport 账号信息里只有字节默认昵称
	if js, err := requestJSON(base+"/api/user/info/v2", defaultOpts()); err == nil {
		d := at(js, "data")
		if fcutil.Num(at(js, "code")) == 0 && fcutil.Truthy(at(d, "id")) {
			name := "番茄用户"
			if v := at(d, "name"); fcutil.Truthy(v) {
				name = fcutil.StrOf(v)
			}
			user := map[string]any{
				"id":     fcutil.StrOf(at(d, "id")),
				"name":   name,
				"avatar": fcutil.StrOf(at(d, "avatar")),
				"isVip":  fcutil.Truthy(at(d, "isVip")),
			}
			accMu.Lock()
			if sessionFingerprintIn(acc) == session {
				acc.user = user
				persistLocked()
			}
			accMu.Unlock()
		} else if strings.Contains(fcutil.StrOf(at(js, "message")), "登录") {
			// 登录态已失效
			var stillCurrent bool
			withAcc(func(a *accState) { stillCurrent = sessionFingerprintIn(a) == session })
			if stillCurrent {
				Logout()
			}
			return nil
		}
	}
	// 网络失败时沿用本地缓存的用户信息
	var u any
	withAcc(func(a *accState) { u = a.user })
	return u
}

func Logout() {
	if hasSession() {
		_, _ = request(base+"/passport/web/logout/?"+passportQuery(nil), defaultOpts())
	}
	clear()
}

func CancelLogin() {
	accMu.Lock()
	defer accMu.Unlock()
	if loginBackup != nil {
		if !hasSessionIn(acc) {
			acc = loginBackup
		} else {
			persistLocked()
		}
		loginBackup = nil
	}
}

func infoOfProfile(p accountProfile, current bool) AccountInfo {
	info := AccountInfo{
		ID:        p.ID,
		DeviceID:  p.DeviceID,
		DeviceIDs: append([]string(nil), p.DeviceIDs...),
		Current:   current,
	}
	if p.Fingerprint != nil {
		fingerprint := *p.Fingerprint
		info.Fingerprint = &fingerprint
	}
	if m, ok := p.User.(map[string]any); ok {
		info.Name = fcutil.StrOf(m["name"])
		info.Avatar = fcutil.StrOf(m["avatar"])
		info.IsVip = fcutil.Truthy(m["isVip"])
	}
	if info.Name == "" {
		info.Name = "番茄账号"
	}
	return info
}

func ListAccounts() []AccountInfo {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	out := make([]AccountInfo, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, infoOfProfile(p, p.ID == currentAccID))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func CurrentAccountID() string {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	return currentAccID
}

func AccountByID(id string) (AccountInfo, bool) {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	p, ok := profiles[id]
	if !ok {
		return AccountInfo{}, false
	}
	return infoOfProfile(p, id == currentAccID), true
}

func normalizeFingerprint(input appapi.DeviceProfileInput) appapi.DeviceProfileInput {
	input.Brand = strings.TrimSpace(input.Brand)
	input.Model = strings.TrimSpace(input.Model)
	input.OsVersion = strings.TrimSpace(input.OsVersion)
	input.BuildID = strings.TrimSpace(input.BuildID)
	input.Resolution = strings.TrimSpace(input.Resolution)
	input.Dpi = strings.TrimSpace(input.Dpi)
	input.Language = strings.TrimSpace(input.Language)
	if input.Language == "" {
		input.Language = "zh-CN"
	}
	input.CpuAbi = strings.TrimSpace(input.CpuAbi)
	if input.CpuAbi == "" {
		input.CpuAbi = "arm64-v8a"
	}
	return input
}

func SaveAccountFingerprint(accountID string, input appapi.DeviceProfileInput) error {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil
	}
	fingerprint := normalizeFingerprint(input)
	if fingerprint.Brand == "" || fingerprint.Model == "" {
		return errors.New("设备指纹缺少品牌或型号")
	}
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	p, ok := profiles[accountID]
	if !ok {
		return errors.New("账号不存在")
	}
	if p.Fingerprint != nil && appapi.DeviceProfileKey(*p.Fingerprint) == appapi.DeviceProfileKey(fingerprint) {
		return nil
	}
	copyValue := fingerprint
	p.Fingerprint = &copyValue
	p.UpdatedAt = time.Now().UnixMilli()
	profiles[accountID] = p
	persistLocked()
	return nil
}

func AccountFingerprint(accountID string) (appapi.DeviceProfileInput, bool) {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	p, ok := profiles[strings.TrimSpace(accountID)]
	if !ok || p.Fingerprint == nil {
		return appapi.DeviceProfileInput{}, false
	}
	return normalizeFingerprint(*p.Fingerprint), true
}

func OtherAccountFingerprints(exceptAccountID string) []appapi.DeviceProfileInput {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	out := make([]appapi.DeviceProfileInput, 0, len(profiles))
	for id, p := range profiles {
		if id == exceptAccountID || p.Fingerprint == nil {
			continue
		}
		out = append(out, normalizeFingerprint(*p.Fingerprint))
	}
	return out
}

func UsedDeviceIDs(exceptAccountID string) map[string]bool {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	used := map[string]bool{}
	for id, p := range profiles {
		if id == exceptAccountID {
			continue
		}
		if p.DeviceID != "" {
			used[p.DeviceID] = true
		}
		for _, deviceID := range p.DeviceIDs {
			if deviceID != "" {
				used[deviceID] = true
			}
		}
	}
	return used
}

func BindDevice(accountID, deviceID string) error {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	p, ok := profiles[accountID]
	if !ok {
		return errors.New("账号不存在")
	}
	deviceID = strings.TrimSpace(deviceID)
	for id, other := range profiles {
		if id != accountID && removeProfileDevice(&other, deviceID) {
			other.UpdatedAt = time.Now().UnixMilli()
			profiles[id] = other
		}
	}
	p.DeviceID = deviceID
	found := false
	for _, id := range p.DeviceIDs {
		if id == deviceID {
			found = true
			break
		}
	}
	if !found && deviceID != "" {
		p.DeviceIDs = append(p.DeviceIDs, deviceID)
	}
	p.UpdatedAt = time.Now().UnixMilli()
	profiles[accountID] = p
	if accountID == currentAccID {
		acc.id = accountID
	}
	persistLocked()
	return nil
}

func AccountsUsingDevice(deviceID string) []string {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	deviceID = strings.TrimSpace(deviceID)
	out := make([]string, 0, 1)
	if deviceID == "" {
		return out
	}
	for id, p := range profiles {
		if p.DeviceID == deviceID {
			out = append(out, id)
			continue
		}
		for _, ownedID := range p.DeviceIDs {
			if ownedID != deviceID {
				continue
			}
			out = append(out, id)
			break
		}
	}
	sort.Strings(out)
	return out
}

func UnbindDevice(deviceID string) []string {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	deviceID = strings.TrimSpace(deviceID)
	changed := make([]string, 0, 1)
	if deviceID == "" {
		return changed
	}
	for id, p := range profiles {
		if removeProfileDevice(&p, deviceID) {
			p.UpdatedAt = time.Now().UnixMilli()
			profiles[id] = p
			changed = append(changed, id)
		}
	}
	if len(changed) > 0 {
		persistLocked()
	}
	sort.Strings(changed)
	return changed
}

func SwitchAccount(accountID string) (AccountInfo, error) {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	p, ok := profiles[accountID]
	if !ok {
		return AccountInfo{}, errors.New("账号不存在")
	}
	loginBackup = nil
	loadStateFromProfile(p)
	persistLocked()
	p = profiles[accountID]
	return infoOfProfile(p, true), nil
}

func RemoveAccount(accountID string) error {
	accMu.Lock()
	defer accMu.Unlock()
	if !acc.loaded {
		acc.loaded = true
		loadAccountFile()
	}
	if _, ok := profiles[accountID]; !ok {
		return errors.New("账号不存在")
	}
	delete(profiles, accountID)
	if currentAccID == accountID {
		next := ""
		var latest int64 = -1
		for id, p := range profiles {
			if p.UpdatedAt > latest {
				next = id
				latest = p.UpdatedAt
			}
		}
		if next != "" {
			loadStateFromProfile(profiles[next])
		} else {
			acc = &accState{jar: map[string]string{}, loaded: true}
			currentAccID = ""
		}
	}
	persistLocked()
	if currentAccID == "" {
		_ = os.Remove(legacyAccountPath())
	}
	return nil
}

// ---------------------------------------------------------------- 云书架

func ensureLogin() error {
	if hasSession() {
		return nil
	}
	return errors.New("未登录番茄账号")
}

func checkCode(js any, action string) error {
	code := fcutil.Num(at(js, "code"))
	if code == 0 {
		return nil
	}
	// 101108 无用户信息 / 101119 获取书架失败（未登录）
	if code == 101108 || code == 101119 {
		return errors.New("番茄登录已失效，请重新登录")
	}
	why := fcutil.StrOf(at(js, "code"))
	if m := at(js, "message"); fcutil.Truthy(m) {
		why = fcutil.StrOf(m)
	}
	return fmt.Errorf("%s失败：%s", action, why)
}

var coverRe = regexp.MustCompile("(novel-(?:pic|static)/[^~?#]+)")

func normalizeCover(u string) string {
	// 带签名的封面次日过期，换成无签名 CDN 地址
	if m := coverRe.FindStringSubmatch(u); m != nil {
		return "https://p6-novel.byteimg.com/" + m[1] + "~tplv-shrink:320:0.image"
	}
	return u
}

// iso 毫秒时间戳 → RFC3339 毫秒精度 UTC（对应 chrono to_rfc3339_opts(SecondsFormat::Millis, true)）
func iso(ms float64) string {
	if ms != ms { // NaN
		ms = 0
	}
	if ms > 9.223372036854775e18 { // 对应 Rust f64 as i64 的饱和语义
		ms = 9.223372036854775e18
	} else if ms < -9.223372036854775e18 {
		ms = -9.223372036854775e18
	}
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

// GetCloudShelf 拉取云书架（按加入顺序），附带每本书的云端阅读进度。
// 返回 [{ book, lastReadChapterId, lastReadChapterTitle, lastReadIndex, chapterCount,
// lastChapterAt, progress, addedAt, updatedAt }]
func GetCloudShelf() (any, error) {
	if err := ensureLogin(); err != nil {
		return nil, err
	}
	info, err := requestJSON(base+"/reading/bookapi/bookshelf/info/v:version/?"+shelfParams, defaultOpts())
	if err != nil {
		return nil, err
	}
	if err := checkCode(info, "获取书架"); err != nil {
		return nil, err
	}
	d := at(info, "data")
	list := d
	if _, ok := d.([]any); !ok {
		list = at(d, "book_shelf_info")
	}
	arr, _ := list.([]any)
	shelf := []any{}
	shelfTypes := make(map[string]string, len(arr))
	for _, b := range arr {
		id, btStr, ok := cloudShelfBookIdentity(b)
		if !ok {
			continue
		}
		shelf = append(shelf, b)
		shelfTypes[id] = btStr
	}
	if len(shelf) == 0 {
		return []any{}, nil
	}

	progressMap, _ := readProgressArr()

	ids := make([]string, 0, len(shelf))
	for _, s := range shelf {
		ids = append(ids, fcutil.StrOf(at(s, "book_id")))
	}
	details, err := fetchMultiDetail(ids, progressMap)
	if err != nil {
		return nil, err
	}

	out := make([]any, 0, len(shelf))
	for _, s := range shelf {
		id := fcutil.StrOf(at(s, "book_id"))
		var progress any
		if v, ok := progressMap[id]; ok {
			progress = v
		}
		added := fcutil.Num(at(s, "add_shelf_time")) * 1000
		detail := details[id]
		if btStr := shelfTypes[id]; btStr != "" {
			if dm, ok := detail.(map[string]any); ok {
				dm["book_type"] = btStr
			}
		}
		out = append(out, buildShelfItem(id, detail, progress, added))
	}
	return out, nil
}

// cloudShelfBookIdentity 返回书架条目的 id 与类型：0 小说、1 有声书。
// 新版 App 书架会同时混杂两类，旧逻辑只收 0 会把有声书全过滤掉。
func cloudShelfBookIdentity(raw any) (id, bookType string, ok bool) {
	if !fcutil.Truthy(at(raw, "book_id")) {
		return "", "", false
	}
	bt := at(raw, "book_type")
	bookType = "0"
	if bt != nil {
		if value := strings.TrimSpace(fcutil.StrOf(bt)); value != "" {
			bookType = value
		}
	}
	if bookType != "0" && bookType != "1" {
		return "", "", false
	}
	return fcutil.StrOf(at(raw, "book_id")), bookType, true
}

// GetReadHistory 拉取阅读历史。
//
// 数据源是 /reading/bookapi/read_history/list：番茄 App「历史」页用的就是这个接口。
// 一次 500 条，带 next_offset / has_more 可以真翻页，而且**收录只点开过书封、
// 没读正文的书**（App 里这类条目的章节行显示「书封页」）。
//
// /api/reader/book/progress 只覆盖最近十来天、硬上限 200 条、翻页参数全是假的，
// 也不含书封页记录，因此它在这里仅用于补「读到第几章」，不再当书目来源。
func GetReadHistory() (any, error) {
	if err := ensureLogin(); err != nil {
		return nil, err
	}

	type histEntry struct {
		id       string
		readMs   float64
		progress any
		lastRead any
	}

	// 1) read_history/list 翻页拉全量书目（按 book_id 去重，保留最近一次的阅读时间）
	latest := map[string]*histEntry{}
	order := make([]string, 0, 512)
	offset := 0
	for page := 0; page < readHistoryMaxPages; page++ {
		u := base + "/reading/bookapi/read_history/list/v:version/?" + shelfParams
		if offset > 0 {
			u += "&offset=" + strconv.Itoa(offset)
		}
		js, err := requestJSON(u, defaultOpts())
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		data := at(js, "data")
		arr, _ := at(data, "data_list").([]any)
		for _, it := range arr {
			if fcutil.Truthy(at(it, "is_delete")) {
				continue
			}
			id := fcutil.StrOf(at(it, "book_id_str"))
			if id == "" || id == "0" {
				id = fcutil.StrOf(at(it, "book_id"))
			}
			if id == "" || id == "0" {
				continue
			}
			ms := fcutil.Num(at(it, "read_timestamp_ms"))
			e, ok := latest[id]
			if !ok {
				e = &histEntry{id: id, readMs: ms, lastRead: it}
				latest[id] = e
				order = append(order, id)
				continue
			}
			if ms > e.readMs {
				e.readMs = ms
				e.lastRead = it
			}
		}
		next := fcutil.Num(at(data, "next_offset"))
		if !fcutil.Truthy(at(data, "has_more")) || len(arr) == 0 || next <= float64(offset) {
			break
		}
		offset = int(next)
	}

	// 2) progress 只用来补「读到第几章」；拉不到不影响书目
	progMap, _ := readProgressArr()
	for id, e := range latest {
		if p, ok := progMap[id]; ok {
			e.progress = p
		}
	}

	// 短剧历史是同一接口的 book_type=2 分栏，单独拉一次再并入；
	// 拉不到不影响小说历史。
	videos, _ := GetVideoWatchHistory()
	if len(order) == 0 {
		sortHistoryItems(videos)
		return videos, nil
	}

	// 3) 批量补详情
	details, err := fetchMultiDetail(order, progMap)
	if err != nil {
		return nil, err
	}

	out := make([]any, 0, len(order)+len(videos))
	seen := make(map[string]bool, len(order))
	for _, id := range order {
		item := buildShelfItem(id, details[id], latest[id].progress, 0)
		// 阅读时间以 read_history 为准：书封页书压根没有 progress 记录，
		// buildShelfItem 算出来的 updatedAt 会是 1970，必须用这里的时间覆盖。
		if latest[id].readMs > 0 {
			item["updatedAt"] = iso(latest[id].readMs)
			item["readAt"] = iso(latest[id].readMs)
			item["addedAt"] = iso(latest[id].readMs)
		}
		if s := fcutil.StrOf(at(latest[id].lastRead, "read_source")); s != "" {
			item["readSource"] = s
		}
		out = append(out, item)
		seen[id] = true
	}
	for _, item := range videos {
		if id := shelfItemBookID(item); id != "" && !seen[id] {
			out = append(out, item)
			seen[id] = true
		}
	}
	// 最近读的排最前
	sortHistoryItems(out)
	return out, nil
}

// sortHistoryItems 按 readAt 倒序（没有 readAt 的条目保持相对顺序）。
func sortHistoryItems(items []any) {
	sort.SliceStable(items, func(a, b int) bool {
		return fcutil.StrOf(at(items[a], "readAt")) > fcutil.StrOf(at(items[b], "readAt"))
	})
}

// shelfItemBookID 取 BookshelfItem["book"]["id"]。
func shelfItemBookID(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	b, ok := m["book"].(map[string]any)
	if !ok {
		return ""
	}
	return fcutil.StrOf(b["id"])
}

// readHistoryMaxPages 是 read_history/list 翻页的保险上限（每页 500 条，20 页 = 1 万本）
const readHistoryMaxPages = 20

// readProgressArr 取 /api/reader/book/progress 的原始数组并转成 map，key 为 book_id。
// 该接口硬上限 200 条、翻页参数无效，只能当「最近读过正文」的增量信息用。
func readProgressArr() (map[string]any, error) {
	out := map[string]any{}
	js, err := requestJSON(base+"/api/reader/book/progress", defaultOpts())
	if err != nil {
		return out, err
	}
	arr, _ := at(js, "data").([]any)
	for _, p := range arr {
		id := fcutil.StrOf(at(p, "book_id"))
		if id == "" || id == "0" {
			continue
		}
		out[id] = p
	}
	return out, nil
}

// fetchMultiDetail 批量取书目详情（书名/封面/简介/连载状态/最新章节）。
// /api/bookshelf/multidetail 对不在书架里的书同样有效，一次最多 50 本。
func fetchMultiDetail(ids []string, progressMap map[string]any) (map[string]any, error) {
	// 历史动辄五六百本，50 本一批就是十来个请求。串行跑一遍要十秒上下，
	// 分四路并发能压到三秒出头；结果按 book_id 入 map，本来就是无序的。
	type batch struct {
		books []any
	}
	batches := make([]batch, 0, (len(ids)+49)/50)
	for i := 0; i < len(ids); i += 50 {
		end := i + 50
		if end > len(ids) {
			end = len(ids)
		}
		books := make([]any, 0, end-i)
		for _, id := range ids[i:end] {
			itemID := "0"
			if p, ok := progressMap[id]; ok {
				if s := fcutil.StrOf(at(p, "item_id")); s != "" {
					itemID = s
				}
			}
			books = append(books, map[string]any{"book_id": id, "item_id": itemID})
		}
		batches = append(batches, batch{books: books})
	}

	var mu sync.Mutex
	details := map[string]any{}
	var firstErr error
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, b := range batches {
		wg.Add(1)
		go func(books []any) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			js, err := requestJSON(base+"/api/bookshelf/multidetail", bodyOpts(map[string]any{"books": books}))
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			darr, _ := at(at(js, "data"), "detail_list").([]any)
			mu.Lock()
			for _, item := range darr {
				details[fcutil.StrOf(at(item, "book_id"))] = item
			}
			mu.Unlock()
		}(b.books)
	}
	wg.Wait()
	if len(details) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return details, nil
}

// buildShelfItem 把一条书架/历史记录拼成前端条目形状。addedMs 为 0 表示这条记录
// 没有「加入书架时间」（历史记录都是这种），此时用最近阅读时间兜底。
func buildShelfItem(id string, item, progress any, addedMs float64) map[string]any {
	readMs := fcutil.Num(at(progress, "read_timestamp")) * 1000
	if !(readMs > 0) {
		readMs = addedMs
	}
	if !(addedMs > 0) {
		addedMs = readMs
	}
	itemID := ""
	if pv := at(progress, "item_id"); fcutil.Truthy(pv) && fcutil.StrOf(pv) != "0" {
		itemID = fcutil.StrOf(pv)
	}
	rp := fcutil.Num(at(progress, "read_progress"))
	div := 1.0
	if rp > 1 {
		div = 10000
	}
	ratio := rp / div
	if ratio > 1 {
		ratio = 1
	}
	status := "连载中"
	if fcutil.StrOf(at(item, "creation_status")) == "0" {
		status = "已完结"
	}
	lastTitle := ""
	if itemID != "" {
		lastTitle = fcutil.StrOf(at(item, "item_show_title"))
	}
	readOrder := fcutil.Num(at(item, "real_chapter_order"))
	chapterCount := fcutil.Num(at(item, "serial_count"))
	lastUpdateValue := fcutil.Num(at(item, "last_chapter_update_time"))
	lastUpdateMs := lastUpdateValue * 1000
	if lastUpdateValue > 1e12 {
		lastUpdateMs = lastUpdateValue
	}
	desc := fcutil.StrOf(at(item, "abstract"))
	if desc == "" {
		desc = fcutil.StrOf(at(item, "book_abstract_v2"))
	}
	book := map[string]any{
		"id":            id,
		"title":         fcutil.StrOf(at(item, "book_name")),
		"author":        fcutil.StrOf(at(item, "author")),
		"cover":         normalizeCover(fcutil.StrOf(at(item, "thumb_url"))),
		"description":   desc,
		"category":      fcutil.StrOf(at(item, "category")),
		"wordCount":     fcutil.NumJSON(fcutil.Num(at(item, "word_number"))),
		"status":        status,
		"latestChapter": fcutil.StrOf(at(item, "last_chapter_title")),
	}
	// 书架/历史与搜索、详情共用同一套书目字段：有声书 book_type=1，
	// 漫画只认 comic_book_type=1/2，不能把带插图的图文读物误标成漫画。
	if raw, ok := item.(map[string]any); ok {
		if bookType := strings.TrimSpace(fcutil.StrOf(at(raw, "book_type"))); bookType != "" {
			book["bookType"] = bookType
			if bookType == "1" {
				book["audio"] = true
			}
		}
		// 旧版把短剧 series_id 加进了小说书架：multidetail 仍返回 genre=205、
		// serial_count=集数。标成 drama 后书架/历史会直接进播放器，不再把
		// 正文接口里的视频 JSON 当文章展示。
		if appapi.IsDramaInfo(raw) {
			book["drama"] = true
			book["seriesId"] = id
			if n := fcutil.Num(at(raw, "serial_count")); n > 0 {
				book["episodeCount"] = fcutil.NumJSON(n)
			}
		}
		if appapi.IsComicInfo(raw) {
			book["comic"] = true
			if layout := appapi.ComicLayout(raw); layout != "" {
				book["comicLayout"] = layout
			}
		} else {
			// multidetail 不返回 comic_book_type，只给 genre。genre=1 是可靠的
			// 漫画候选（实测书架里 genre=1 全是漫画、genre=6 全是图文读物），
			// 交给 service 用 App 详情复核；其余一律先置 false，避免旧缓存里的
			// 误判 comic=true 在云端合并时继续保留。
			book["comic"] = false
			if strings.TrimSpace(fcutil.StrOf(at(raw, "book_type"))) != "1" &&
				strings.TrimSpace(fcutil.StrOf(at(raw, "genre"))) == "1" {
				book["comicCandidate"] = true
			}
		}
	}
	out := map[string]any{
		"book":                 book,
		"lastReadChapterId":    itemID,
		"lastReadChapterTitle": lastTitle,
		"progress":             fcutil.NumJSON(ratio),
		"addedAt":              iso(addedMs),
		"updatedAt":            iso(readMs),
	}
	// 没有进度时 multidetail 会拿第 1 章填 real_chapter_order，不能当成已经读到第 1 章。
	if itemID != "" && readOrder >= 1 {
		out["lastReadIndex"] = fcutil.NumJSON(readOrder - 1)
	}
	if chapterCount > 0 {
		out["chapterCount"] = fcutil.NumJSON(chapterCount)
	}
	if lastUpdateMs > 0 {
		out["lastChapterAt"] = iso(lastUpdateMs)
	}
	return out
}

func AddToCloudShelf(bookID string) error {
	if err := ensureLogin(); err != nil {
		return err
	}
	body := map[string]any{
		"identify_data": []any{map[string]any{
			"asterisked":  false,
			"modify_time": json.Number(strconv.FormatInt(time.Now().UnixMilli(), 10)),
			"book_type":   json.Number("0"),
			"book_id":     bookID,
		}},
		"add_book_source": json.Number("0"),
	}
	js, err := requestJSON(base+"/reading/bookapi/bookshelf/add/v:version?"+shelfParams, bodyOpts(body))
	if err != nil {
		return err
	}
	return checkCode(js, "加入书架")
}

func RemoveFromCloudShelf(bookID string, bookTypes ...string) error {
	if err := ensureLogin(); err != nil {
		return err
	}
	bookType := "0"
	if len(bookTypes) > 0 {
		switch strings.TrimSpace(bookTypes[0]) {
		case "0", "1":
			bookType = strings.TrimSpace(bookTypes[0])
		}
	}
	body := map[string]any{"identify_data": []any{map[string]any{
		"book_id":   bookID,
		"book_type": json.Number(bookType),
	}}}
	js, err := requestJSON(base+"/reading/bookapi/bookshelf/delete/v:version?"+shelfParams, bodyOpts(body))
	if err != nil {
		return err
	}
	return checkCode(js, "移出书架")
}

// UpdateCloudProgress 上报阅读进度：itemID 为章节 id，progress 为整书进度（0~1）
func UpdateCloudProgress(bookID, itemID string, index int64, progress float64) error {
	if err := ensureLogin(); err != nil {
		return err
	}
	rp := progress * 10000 // 服务端用万分比存整书进度
	if rp != rp {          // NaN 按 Rust as 语义记 0
		rp = 0
	}
	if rp > 9.223372036854775e18 {
		rp = 9.223372036854775e18
	} else if rp < -9.223372036854775e18 {
		rp = -9.223372036854775e18
	}
	body := map[string]any{
		"book_id":        bookID,
		"item_id":        itemID,
		"read_progress":  json.Number(strconv.FormatInt(int64(math.Round(rp)), 10)),
		"index":          json.Number(strconv.FormatInt(index, 10)),
		"read_timestamp": strconv.FormatInt(time.Now().Unix(), 10),
		"genre_type":     json.Number("0"),
	}
	js, err := requestJSON(base+"/api/reader/book/update_progress", bodyOpts(body))
	if err != nil {
		return err
	}
	return checkCode(js, "同步进度")
}

const (
	videoHistoryPageSize = 50
	videoHistoryMaxPages = 4
)

// GetVideoWatchHistory 拉短剧观看历史。App 的「历史」接口用 book_type=2 分出短剧，
// 返回结构与小说历史一致，但字段换成 vid / vid_index / current_play_position。
func GetVideoWatchHistory() ([]any, error) {
	if err := ensureLogin(); err != nil {
		return nil, err
	}
	out := make([]any, 0, videoHistoryPageSize)
	seen := map[string]bool{}
	offset := 0
	for page := 0; page < videoHistoryMaxPages; page++ {
		u := base + "/reading/bookapi/read_history/list/v:version/?" + shelfParams +
			"&book_type=2&limit=" + strconv.Itoa(videoHistoryPageSize) +
			"&is_first_load=true&full_field=true"
		if offset > 0 {
			u += "&offset=" + strconv.Itoa(offset)
		}
		js, err := requestJSON(u, defaultOpts())
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		if err := checkCode(js, "获取短剧历史"); err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		data := at(js, "data")
		arr, _ := at(data, "data_list").([]any)
		for _, raw := range arr {
			if fcutil.Truthy(at(raw, "is_delete")) {
				continue
			}
			item, ok := buildVideoHistoryItem(raw)
			if !ok {
				continue
			}
			id := shelfItemBookID(item)
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, item)
		}
		next := fcutil.Num(at(data, "next_offset"))
		if !fcutil.Truthy(at(data, "has_more")) || len(arr) == 0 || next <= float64(offset) {
			break
		}
		offset = int(next)
	}
	return out, nil
}

// buildVideoHistoryItem 把一条短剧历史整形成前端 BookshelfItem。
// vid 和 seriesId 都是 int64 级数字，必须保留 json.Number 的字符串形式，
// 走 float64 会丢精度。
func buildVideoHistoryItem(raw any) (map[string]any, bool) {
	seriesID := fcutil.StrOf(at(raw, "book_id_str"))
	if seriesID == "" || seriesID == "0" {
		seriesID = fcutil.StrOf(at(raw, "book_id"))
	}
	vid := fcutil.StrOf(at(raw, "vid"))
	if vid == "" || vid == "0" {
		vid = fcutil.StrOf(at(raw, "item_id"))
	}
	if seriesID == "" || seriesID == "0" || vid == "" || vid == "0" {
		return nil, false
	}

	index := int64(fcutil.Num(at(raw, "vid_index")))
	if index < 1 {
		index = 1
	}
	count := int64(fcutil.Num(at(raw, "episode_cnt")))
	progress := 0.0
	if count > 0 {
		progress = math.Min(1, float64(index)/float64(count))
	}
	readMs := iso(fcutil.Num(at(raw, "read_timestamp_ms")))
	episodeCount := json.Number("0")
	if count > 0 {
		episodeCount = json.Number(strconv.FormatInt(count, 10))
	}
	book := map[string]any{
		"id":            seriesID,
		"title":         fcutil.StrOf(at(raw, "book_name")),
		"author":        "",
		"cover":         normalizeCover(fcutil.StrOf(at(raw, "thumb_url"))),
		"description":   "",
		"category":      "短剧",
		"wordCount":     json.Number("0"),
		"status":        "连载中",
		"latestChapter": "",
		"drama":         true,
		"seriesId":      seriesID,
		"vid":           vid,
		"episodeCount":  episodeCount,
	}
	item := map[string]any{
		"book":                 book,
		"lastReadChapterId":    vid,
		"lastReadChapterTitle": "第" + strconv.FormatInt(index, 10) + "集",
		"progress":             progress,
		"addedAt":              readMs,
		"updatedAt":            readMs,
		"readAt":               readMs,
		"videoIndex":           json.Number(strconv.FormatInt(index, 10)),
		"videoPositionMs":      json.Number(strconv.FormatInt(msInt(fcutil.Num(at(raw, "current_play_position"))), 10)),
		"videoDurationMs":      json.Number(strconv.FormatInt(msInt(fcutil.Num(at(raw, "duration"))), 10)),
		"videoCumulativeMs":    json.Number(strconv.FormatInt(msInt(fcutil.Num(at(raw, "player_accumulate_total_time"))), 10)),
	}
	return item, true
}

// msInt 把毫秒数收敛到非负 int64；NaN 记为 0。
func msInt(v float64) int64 {
	if v != v || v < 0 {
		return 0
	}
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

// UpdateVideoProgress 上报短剧播放进度。positionMs 是当前集进度，
// cumulativeMs 是当前集之前各集时长 + 当前集进度，totalMs 是整部总时长。
// 先走 read_progress/upload（App 的播放进度），再用 read_history/update
// 兜底建历史行——新剧第一次播放时 upload 不一定能把条目写进历史列表。
func UpdateVideoProgress(seriesID, videoID string, index, positionMs, cumulativeMs, totalMs, episodeCount int64) error {
	seriesID = strings.TrimSpace(seriesID)
	videoID = strings.TrimSpace(videoID)
	if seriesID == "" || videoID == "" {
		return errors.New("短剧 id 与剧集 id 不能为空")
	}
	if err := ensureLogin(); err != nil {
		return err
	}
	if index < 1 {
		index = 1
	}
	if positionMs < 0 {
		positionMs = 0
	}
	if cumulativeMs < 0 {
		cumulativeMs = 0
	}
	if totalMs < 0 {
		totalMs = 0
	}
	if episodeCount < 0 {
		episodeCount = 0
	}
	nowMs := time.Now().UnixMilli()
	body := videoProgressUploadBody(seriesID, videoID, index, positionMs, cumulativeMs, nowMs)
	js, err := requestJSON(base+"/reading/bookapi/read_progress/upload/v:version/?"+shelfParams, bodyOpts(body))
	if err == nil {
		err = checkCode(js, "同步短剧进度")
	}
	// 兜底接口只认数字 id；非数字 id 直接跳过，不把错误放大。
	_ = updateVideoHistoryRow(seriesID, videoID, index, positionMs, cumulativeMs, totalMs, episodeCount, nowMs)
	return err
}

// videoProgressUploadBody 是 read_progress/upload 的单条上报体。
// 所有数字都用 json.Number，字符串会被服务端判参数错误。
func videoProgressUploadBody(seriesID, videoID string, index, positionMs, cumulativeMs, nowMs int64) map[string]any {
	row := map[string]any{
		"book_id":                          seriesID,
		"item_id":                          videoID,
		"book_type":                        json.Number("2"),
		"read_timestamp_ms":                json.Number(strconv.FormatInt(nowMs, 10)),
		"current_play_time":                json.Number(strconv.FormatInt(positionMs, 10)),
		"player_cumulative_total_duration": json.Number(strconv.FormatInt(cumulativeMs, 10)),
		"vid_index":                        json.Number(strconv.FormatInt(index, 10)),
		"page_progress_rate":               json.Number("0"),
		"paragraph_offset":                 json.Number("0"),
		"tone_id":                          json.Number("0"),
		"check_timestamp":                  false,
		"channel_id":                       json.Number("0"),
		"cur_channel_id":                   json.Number("0"),
		"progress_type":                    json.Number("0"),
		"is_local_book":                    false,
		"page_index":                       json.Number("0"),
		"is_listen_mode":                   false,
		"listen_and_read":                  false,
	}
	return map[string]any{
		"books":      []any{row},
		"write_mode": json.Number("1"),
	}
}

// updateVideoHistoryRow 调 read_history/update 补一条（或幂等刷新）短剧历史。
func updateVideoHistoryRow(seriesID, videoID string, index, positionMs, cumulativeMs, totalMs, episodeCount, nowMs int64) error {
	seriesNum, err := strconv.ParseInt(seriesID, 10, 64)
	if err != nil {
		return nil
	}
	vidNum, err := strconv.ParseInt(videoID, 10, 64)
	if err != nil {
		return nil
	}
	body := videoHistoryUpdateBody(seriesNum, vidNum, index, positionMs, cumulativeMs, totalMs, episodeCount, nowMs)
	js, err := requestJSON(base+"/reading/bookapi/read_history/update/v:version/?"+shelfParams, bodyOpts(body))
	if err != nil {
		return err
	}
	return checkCode(js, "补短剧历史")
}

// videoHistoryUpdateBody 是 read_history/update 的单条历史兜底体。
func videoHistoryUpdateBody(seriesNum, vidNum, index, positionMs, cumulativeMs, totalMs, episodeCount, nowMs int64) map[string]any {
	row := map[string]any{
		"book_id":                      json.Number(strconv.FormatInt(seriesNum, 10)),
		"book_type":                    json.Number("2"),
		"is_delete":                    false,
		"read_timestamp_ms":            json.Number(strconv.FormatInt(nowMs, 10)),
		"update_timestamp_ms":          json.Number("0"),
		"recent_reads":                 json.Number("0"),
		"tone_id":                      json.Number("0"),
		"current_play_position":        json.Number(strconv.FormatInt(positionMs, 10)),
		"player_accumulate_total_time": json.Number(strconv.FormatInt(cumulativeMs, 10)),
		"vid_index":                    json.Number(strconv.FormatInt(index, 10)),
		"vid":                          json.Number(strconv.FormatInt(vidNum, 10)),
		"content_type":                 json.Number("1"),
		"episode_cnt":                  json.Number(strconv.FormatInt(episodeCount, 10)),
		"duration":                     json.Number(strconv.FormatInt(totalMs, 10)),
		"series_play_cnt":              json.Number("0"),
		"retain_video_play_time":       json.Number("0"),
		"digged_count":                 json.Number("0"),
		"user_digg":                    false,
		"is_listen_mode":               false,
		"is_multi_season":              json.Number("0"),
		"season_index":                 json.Number("0"),
		"chapter_index":                json.Number("0"),
		"is_interactive_game":          false,
		"origin_novel_book_id":         json.Number("0"),
		"meet_guide_comment_tag":       false,
		"user_playlet_comment_flag":    false,
		"use_soft_delete":              false,
	}
	return map[string]any{"update_datas": []any{row}}
}
