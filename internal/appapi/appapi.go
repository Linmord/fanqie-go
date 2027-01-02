// Package appapi 番茄 APP 接口（reading.snssdk.com）客户端：设备注册 → 密钥交换 → 签名请求 → 解密正文，
// 以及段评、搜索、听书。逐函数移植自 fanqie-desktop 的 appapi.rs（Rust），默认值/控制流/重试语义保持一致。
package appapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fanqie-go/internal/fcrypto"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
)

const (
	AID      = "1967"
	APP_BASE = "https://reading.snssdk.com/reading"
	// 段评接口在这个域名上明显更快（约 0.5s，reading.snssdk.com 要 3s+）
	COMMENT_HOST = "https://api5-normal-sinfonlinec.fqnovel.com"
	COMMENT_BASE = COMMENT_HOST + "/novel/commentapi"
	APP_UA       = "com.dragon.read"
	REGISTER_URL = "https://log5-applog-lq.fqnovel.com/service/2/device_register/"

	TIMEOUT     = 30 // 秒
	BATCH_SIZE  = 30
	MAX_DEVICES = 3

	// 2026-12 起正文接口只认新版签名（appsign），设备也要按新版画像注册，旧画像注册的设备拿到的是空包。
	CONTENT_HOST = "https://api5-normal-sinfonlinea.fqnovel.com"
)

// INTERVAL 两次 APP 请求之间的最小间隔（对应 Rust 的 throttle）。上游写死 6 秒：
// 打开一部短剧要「取分集 + 取播放地址」两步，光排队就白等 12 秒。这里默认压到 1 秒，
// 想回到保守值设 FANQIE_INTERVAL_MS=6000。
var INTERVAL = intervalFromEnv()

func intervalFromEnv() time.Duration {
	if v := strings.TrimSpace(os.Getenv("FANQIE_INTERVAL_MS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return time.Second
}

// sharedKey 正文密钥交换用的共享密钥（与 Rust crypto::SHARED_KEY 同值；
// fcrypto 里的同名变量未导出且边界禁止改动 fcrypto，故按原值在此复刻）
var sharedKey = [16]byte{172, 37, 198, 125, 221, 143, 56, 193, 179, 122, 35, 72, 130, 142, 34, 46}

// Device 匿名设备（字段名与 Rust serde 一致，device.json 持久化）
type Device struct {
	DeviceID    string `json:"device_id"`
	InstallID   string `json:"install_id"`
	DeviceType  string `json:"device_type"`
	DeviceBrand string `json:"device_brand"`
	CdID        string `json:"cdid"`
	OpenUDID    string `json:"openudid"`
	OsVersion   string `json:"os_version,omitempty"`
	OsAPI       int    `json:"os_api,omitempty"`
	BuildID     string `json:"build_id,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
	Dpi         string `json:"dpi,omitempty"`
	Language    string `json:"language,omitempty"`
	CpuAbi      string `json:"cpu_abi,omitempty"`
	// PausedAt/PausedReason：被判为失效（接口连续空响应）后暂停使用，持久化在 device.json，
	// 轮换/初始化会跳过；手动「使用」该设备时清空。
	PausedAt     int64  `json:"paused_at,omitempty"`
	PausedReason string `json:"paused_reason,omitempty"`
	// v5 取流门的独立额度账本。取流空包只停这一条接口，不影响详情、推荐等其它请求。
	V5Used           int    `json:"v5_used,omitempty"`
	V5Total          int    `json:"v5_total,omitempty"`
	V5PausedUntil    int64  `json:"v5_paused_until,omitempty"`
	V5PausedReason   string `json:"v5_paused_reason,omitempty"`
	V5DisabledAt     int64  `json:"v5_disabled_at,omitempty"`
	V5LastSuccessAt  int64  `json:"v5_last_success_at,omitempty"`
	V5LastEmptyAt    int64  `json:"v5_last_empty_at,omitempty"`
	V5EmptyStreak    int    `json:"v5_empty_streak,omitempty"`
	RegisteredAt     int64  `json:"registered_at,omitempty"`
	ManualIdentity   bool   `json:"manual_identity,omitempty"`
	ReplacedAt       int64  `json:"replaced_at,omitempty"`
	PreviousDeviceID string `json:"previous_device_id,omitempty"`
	ReplaceReason    string `json:"replace_reason,omitempty"`
}

func (d Device) paused() bool { return d.PausedAt > 0 }

// Ready 就绪后的设备与正文密钥快照
type Ready struct {
	Device Device
	Key    []byte
}

type appState struct {
	device     *Device
	key        []byte
	keyVersion any
}

// AppApi 番茄 APP 接口客户端（并发安全）
type AppApi struct {
	mu               sync.Mutex
	regenMu          sync.Mutex
	st               appState
	deviceBound      func(Device)
	preferredProfile *deviceProfile
	pendingReplace   bool
	devicesMade      int
	lastMu           sync.Mutex
	lastRequest      time.Time
	nextByDevice     map[string]time.Time
	narrationMu      sync.Mutex
	narration        map[string]narrationCatalog
	imUserMu         sync.Mutex
	imUserCache      map[string]imUserCacheEntry
}

// New 构造客户端
func New() *AppApi { return &AppApi{} }

func (a *AppApi) SetDeviceChangeHandler(handler func(Device)) {
	a.mu.Lock()
	a.deviceBound = handler
	a.mu.Unlock()
}

// reBig 听书接口响应里超过 2^53 的裸数字先转成字符串再解析，免得前端丢精度；
// 只认未转义的 "key": 形式，嵌在字符串里的 JSON（\"key\":）不动
var reBig = regexp.MustCompile(`"(\w+)":(\d{16,})([,}\]])`)

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// signHeaders 对请求签名并把 []fcrypto.Header 转成 fcutil.Headers 的形态；body 为 nil 表示不参与 X-SS-STUB
func signHeaders(rawURL string, body []byte) [][2]string {
	hs, err := fcrypto.SignRequest(rawURL, body)
	if err != nil {
		// 签名失败不应 panic 进程；返回空表让请求自然失败
		return nil
	}
	out := make([][2]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, [2]string{h.Name, h.Value})
	}
	return out
}

func (a *AppApi) readySnapshotLocked() (Ready, bool) {
	if a.st.device == nil || len(a.st.key) == 0 || a.st.device.paused() {
		return Ready{}, false
	}
	return Ready{
		Device: *a.st.device,
		Key:    append([]byte(nil), a.st.key...),
	}, true
}

// ready 确保当前设备与正文密钥可用；没有设备或旧设备被标记暂停时自动注册一台。
func (a *AppApi) ready() (Ready, error) {
	a.mu.Lock()
	if !a.pendingReplace {
		if ready, ok := a.readySnapshotLocked(); ok {
			a.mu.Unlock()
			return ready, nil
		}
	}
	expectedID := ""
	if a.st.device != nil {
		expectedID = a.st.device.DeviceID
	}
	a.mu.Unlock()
	if err := a.replaceDevice(expectedID, false); err != nil {
		return Ready{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ready, ok := a.readySnapshotLocked(); ok {
		return ready, nil
	}
	return Ready{}, errors.New("设备初始化失败")
}

// Warm 启动时预热：提前注册设备和正文密钥，避免用户第一次读书时才等这两次请求
func (a *AppApi) Warm() {
	if _, err := a.ready(); err != nil {
		fmt.Fprintf(os.Stderr, "预热设备注册失败，留待首次使用时重试: %v\n", err)
	}
}

func (a *AppApi) replaceDevice(expectedID string, force bool) error {
	return a.replaceDeviceWithProfile(nil, expectedID, force)
}

func (a *AppApi) replaceDeviceWithProfile(override *deviceProfile, expectedID string, force bool) error {
	a.regenMu.Lock()
	defer a.regenMu.Unlock()
	return a.replaceDeviceLocked(override, expectedID, force)
}

func (a *AppApi) replaceDeviceLocked(override *deviceProfile, expectedID string, force bool) error {
	a.mu.Lock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	pendingSwitch := a.pendingReplace
	if pendingSwitch {
		force = true
	}
	if !force {
		if _, ok := a.readySnapshotLocked(); ok {
			if expectedID == "" || a.st.device.DeviceID != expectedID {
				a.mu.Unlock()
				return nil
			}
		}
		if a.devicesMade >= MAX_DEVICES {
			a.mu.Unlock()
			return fmt.Errorf("自动注册设备已达本轮上限（%d 台），稍后再试", MAX_DEVICES)
		}
	}
	profile := randomDeviceProfile()
	prevID := ""
	if a.st.device != nil {
		prevID = a.st.device.DeviceID
		profile = profileFromDevice(*a.st.device)
	}
	if a.preferredProfile != nil {
		profile = *a.preferredProfile
	}
	if override != nil {
		profile = *override
	}
	if force {
		a.devicesMade = 0
	}
	a.mu.Unlock()

	device, err := registerDeviceWithProfile(profile)
	if err != nil {
		return fmt.Errorf("注册新设备失败: %w", err)
	}
	temp := appState{device: &device}
	if err := registerKey(&temp); err != nil {
		return fmt.Errorf("新设备注册成功但获取正文密钥失败: %w", err)
	}
	registeredAt := int64(nowMs() / 1000)
	device.RegisteredAt = registeredAt
	device.ManualIdentity = false
	if prevID != "" {
		device.PreviousDeviceID = prevID
		device.ReplacedAt = registeredAt
		if pendingSwitch {
			device.ReplaceReason = "切换账号，按账号专属指纹重新注册"
		} else if force {
			device.ReplaceReason = "手动重新注册"
		} else {
			device.ReplaceReason = "接口空响应，自动更换"
		}
	}

	a.mu.Lock()
	a.st.device = &device
	a.st.key = temp.key
	a.st.keyVersion = temp.keyVersion
	if pendingSwitch {
		a.pendingReplace = false
	}
	if !force {
		a.devicesMade++
	}
	saveCache(&a.st)
	handler := a.deviceBound
	a.mu.Unlock()
	if handler != nil {
		handler(device)
	}
	return nil
}

func (a *AppApi) RenewDevice() error {
	return a.replaceDevice("", true)
}

func (a *AppApi) recoverDevice() error {
	a.mu.Lock()
	expectedID := ""
	if a.st.device != nil {
		expectedID = a.st.device.DeviceID
	}
	a.mu.Unlock()
	return a.replaceDevice(expectedID, false)
}

// resetKey 密钥失效后重新注册密钥（对应 appapi.rs reset_key）
func (a *AppApi) resetKey() error {
	a.regenMu.Lock()
	defer a.regenMu.Unlock()
	a.mu.Lock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	if a.st.device == nil {
		a.mu.Unlock()
		return errors.New("尚未注册设备")
	}
	device := *a.st.device
	a.mu.Unlock()
	temp := appState{device: &device}
	if err := registerKey(&temp); err != nil {
		return err
	}
	a.mu.Lock()
	if a.st.device != nil && a.st.device.DeviceID == device.DeviceID {
		a.st.key = temp.key
		a.st.keyVersion = temp.keyVersion
	}
	saveCache(&a.st)
	a.mu.Unlock()
	return nil
}

// throttle 同一台设备两次请求之间至少隔 INTERVAL；不同设备可以并行，互不排队。
func (a *AppApi) throttle(deviceID string) {
	if INTERVAL <= 0 {
		return
	}
	a.lastMu.Lock()
	now := time.Now()
	at := now
	if a.nextByDevice == nil {
		a.nextByDevice = make(map[string]time.Time)
	}
	if next := a.nextByDevice[deviceID]; next.After(at) {
		at = next
	}
	a.nextByDevice[deviceID] = at.Add(INTERVAL)
	a.lastRequest = at
	a.lastMu.Unlock()
	if wait := time.Until(at); wait > 0 {
		time.Sleep(wait)
	}
}

// fetchOne takes one chapter and decrypts it (matches upstream fetch_one).
// Returns (nil, nil) for a chapter with no content, (nil, Err) for a fatal
// device problem (empty response / device invalidated), and (Some(Err), nil)
// when the key no longer decrypts this chapter.
func (a *AppApi) fetchOne(rd Ready, itemID, bookID string) (any, error) {
	a.throttle(rd.Device.DeviceID)
	if bookID == "" {
		bookID = "0"
	}
	extra := [][2]string{
		{"book_id", bookID},
		{"item_id", itemID},
	}
	res, err := v2Send(CONTENT_HOST+"/reading", "/reader/full/v", &rd.Device, extra, nil, TIMEOUT)
	if err != nil {
		return nil, err
	}
	a.lastMu.Lock()
	a.lastRequest = time.Now()
	a.lastMu.Unlock()
	if res.Status != 200 {
		return nil, fmt.Errorf("章节接口返回 HTTP %d", res.Status)
	}
	if len(res.Body) == 0 {
		// 必须包住 errEmptyBody：恢复流程靠 errors.Is 认这个信号，
		// 以前这里另造一个同义错误串，导致正文通道从来没走过恢复。
		return nil, fmt.Errorf("章节接口%w", errEmptyBody)
	}
	payload, err := parseJSON(res.Body)
	if err != nil {
		return nil, err
	}
	switch code := fcutil.Num(at(payload, "code")); code {
	case 0:
	case 110:
		return nil, errDeviceRejected
	case 101041:
		return nil, NarrationScriptPendingError{}
	default:
		return nil, nil
	}
	item := at(payload, "data")
	content := fcutil.StrOf(at(item, "content"))
	if content == "" {
		return nil, nil
	}
	if content == "Invalid" {
		return invalidKeyResult, nil
	}
	raw, err := fcrypto.Base64Decode(content)
	if err != nil {
		return nil, err
	}
	if len(raw) < 16 {
		return nil, nil
	}
	plain, err := fcrypto.AESCBCDecrypt(rd.Key, raw[:16], raw[16:])
	if err != nil {
		return invalidKeyResult, nil
	}
	if v, ok := asI64(at(item, "compress_status")); ok && v == 1 {
		gz, gzErr := gzip.NewReader(bytes.NewReader(plain))
		if gzErr != nil {
			return invalidKeyResult, nil
		}
		out, err := io.ReadAll(gz)
		if err != nil {
			return invalidKeyResult, nil
		}
		plain = out
	}
	if !utf8.Valid(plain) {
		return invalidKeyResult, nil
	}
	if LooksTruncated(string(plain)) {
		return invalidKeyResult, nil
	}
	return string(plain), nil
}

var errDeviceRejected = errors.New("章节接口拒绝了这台设备（code 110，设备可能被作废）")

var invalidKeyResult = any(errors.New("正文密钥失效"))

// FetchChapters 章取章节正文 xhtml：{ 章节 id → xhtml }，拿不到的章节不在结果里。
// 空响应换设备重试，密钥失效重注册密钥（对应 appapi.rs fetch_chapters）。
func (a *AppApi) FetchChapters(itemIDs []string, bookID string, maxRounds int) (map[string]string, error) {
	pending := make([]string, 0, len(itemIDs))
	for _, s := range itemIDs {
		if s != "" {
			pending = append(pending, s)
		}
	}
	result := map[string]string{}
	if len(pending) == 0 {
		return result, nil
	}
	rounds := maxRounds
	if rounds < 1 {
		rounds = 1
	}
	for rnd := 0; rnd < rounds; rnd++ {
		if len(pending) == 0 {
			break
		}
		if rnd > 0 {
			time.Sleep(maxDuration(INTERVAL, 8*time.Second))
		}
		var stillMissing []string
		for _, itemID := range pending {
			rd, err := a.ready()
			if err != nil {
				return nil, err
			}
			got, err := a.fetchChapterOne(itemID, bookID)
			if err != nil {
				if errors.Is(err, errEmptyBody) {
					// 设备被作废：已经拿到的先带回去，没拿到的下一轮再取
					if len(result) > 0 {
						break
					}
				}
				return nil, err
			}
			if got == nil {
				stillMissing = append(stillMissing, itemID)
				continue
			}
			if _, isErr := got.(error); isErr {
				// 密钥失效：重注册密钥后继续
				if err2 := a.resetKey(); err2 != nil {
					return nil, err2
				}
				rd, err = a.ready()
				if err != nil {
					return nil, err
				}
				got, err = a.fetchOne(rd, itemID, bookID)
				if err != nil {
					return nil, err
				}
				if got == nil {
					stillMissing = append(stillMissing, itemID)
					continue
				}
				if _, isErr := got.(error); isErr {
					stillMissing = append(stillMissing, itemID)
					continue
				}
			}
			result[itemID] = got.(string)
		}
		pending = stillMissing
	}
	return result, nil
}

// FetchChaptersProgress 以有限并发读取章节，并在每章落定时回调。
// 每个并发槽保留独立的节流计时，失败章节最后回到统一恢复流程。
func (a *AppApi) FetchChaptersProgress(
	itemIDs []string,
	bookID string,
	concurrency int,
	onEach func(itemID, xhtml string),
) (map[string]string, error) {
	ids := make([]string, 0, len(itemIDs))
	seen := make(map[string]bool, len(itemIDs))
	for _, raw := range itemIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	result := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rd, err := a.ready()
	if err != nil {
		return result, err
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > 6 {
		concurrency = 6
	}
	if concurrency > len(ids) {
		concurrency = len(ids)
	}

	clones := make([]*AppApi, concurrency)
	step := time.Duration(0)
	if INTERVAL > 0 {
		step = INTERVAL / time.Duration(concurrency)
	}
	start := time.Now()
	for i := range clones {
		device := rd.Device
		clone := &AppApi{st: appState{device: &device, key: append([]byte(nil), rd.Key...)}}
		if INTERVAL > 0 && i > 0 {
			clone.nextByDevice = map[string]time.Time{
				device.DeviceID: start.Add(time.Duration(i) * step),
			}
		}
		clones[i] = clone
	}

	jobs := make(chan string)
	var mu sync.Mutex
	var callbackMu sync.Mutex
	report := func(id, xhtml string) {
		if onEach == nil {
			return
		}
		callbackMu.Lock()
		onEach(id, xhtml)
		callbackMu.Unlock()
	}
	retry := make([]string, 0)
	var wg sync.WaitGroup
	for _, clone := range clones {
		wg.Add(1)
		go func(worker *AppApi) {
			defer wg.Done()
			for id := range jobs {
				got, fetchErr := worker.fetchOne(rd, id, bookID)
				xhtml, ok := got.(string)
				if fetchErr != nil || !ok {
					mu.Lock()
					retry = append(retry, id)
					mu.Unlock()
					continue
				}
				mu.Lock()
				result[id] = xhtml
				mu.Unlock()
				report(id, xhtml)
			}
		}(clone)
	}
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	wg.Wait()

	if len(retry) > 0 {
		sort.Strings(retry)
		more, retryErr := a.FetchChapters(retry, bookID, 2)
		for id, xhtml := range more {
			result[id] = xhtml
			report(id, xhtml)
		}
		if retryErr != nil && len(result) == 0 {
			return result, retryErr
		}
	}
	return result, nil
}

// fetchChapterOne 取一章，空响应按「先退避、再换设备」恢复。
// 以前这里一遇空响应就换设备、换不出东西就直接把错误抛给用户，
// 结果一次限流就能把正文、短剧、漫画全带崩。
func (a *AppApi) fetchChapterOne(itemID, bookID string) (any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	got, err := a.fetchOne(rd, itemID, bookID)
	if err == nil {
		a.markSuccess()
		return got, nil
	}
	if !errors.Is(err, errEmptyBody) && !errors.Is(err, errDeviceRejected) {
		return got, err
	}
	if rerr := a.recoverDevice(); rerr != nil {
		return nil, rerr
	}
	if rd, err = a.ready(); err != nil {
		return nil, err
	}
	if got, err = a.fetchOne(rd, itemID, bookID); err == nil {
		a.markSuccess()
		return got, nil
	}
	return nil, err
}

// marshalBody 序列化请求体（值均为 JSON 安全类型，不会失败）
func marshalBody(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// searchBooksPath 搜索书接口路径。历史抓包与实测均为无尾斜杠的 /v；
// 带尾斜杠的 /v/ 会返回 404。
const searchBooksPath = "/bookapi/search/page/v"

func searchBooksExtra(query string, page int64) [][2]string {
	if page < 0 {
		page = 0
	}
	offset := strconv.FormatInt(page*10, 10)
	extra := [][2]string{
		{"query", query},
		{"offset", offset},
		{"count", "10"},
	}
	// 服务端分页依赖 passback 游标：第 2 页起需携带上一页响应里的 passback
	// （实测与下一页 offset 相同），否则即使 offset 递增也返回第一页结果。
	if page > 0 {
		extra = append(extra, [2]string{"passback", offset})
	}
	return extra
}

// SearchBooks 分页搜索书（对应 appapi.rs search_books）。page 从 0 开始，
// 每页 10 条；page < 0 归零。
//
// 设备被作废时接口照常回 HTTP 200 但 body 为空，这里换一次设备再试，
// 否则用户会以为「搜什么都是空的」。
func (a *AppApi) SearchBooks(query string, page int64) (any, error) {
	if page < 0 {
		page = 0
	}
	v, err := a.searchBooksOnce(query, page)
	if err == nil {
		a.markSuccess()
		return v, nil
	}
	if strings.Contains(err.Error(), "空响应") {
		if rerr := a.recoverDevice(); rerr != nil {
			return nil, fmt.Errorf("注册新设备失败：%w", rerr)
		}
		v, err = a.searchBooksOnce(query, page)
		if err == nil {
			a.markSuccess()
		}
		return v, err
	}
	return nil, err
}

func (a *AppApi) searchBooksOnce(query string, page int64) (any, error) {
	if page < 0 {
		page = 0
	}
	text, err := a.cellChangeOnce(searchBooksPath, searchBooksExtra(query, page), "")
	if err != nil {
		if errors.Is(err, errEmptyBody) {
			return nil, fmt.Errorf("搜索接口%w", errEmptyBody)
		}
		return nil, err
	}
	return parseSearchBooksPayload(text, page)
}

func parseSearchBooksPayload(text string, page int64) (any, error) {
	if page < 0 {
		page = 0
	}
	payload, err := parseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	books := []any{}
	for _, cell := range arrAt(payload, "data") {
		bd := arrAt(cell, "book_data")
		if len(bd) == 0 {
			continue
		}
		if entry := normalizeSearchBook(bd[0]); entry != nil {
			books = append(books, entry)
		}
	}
	// 上游未给 has_more 字段时，用本页是否凑满 10 条判断能否继续加载；
	// 若上游明确给了 has_more（包括 false），以上游为准。
	hasMore := len(books) >= 10
	if raw := at(payload, "has_more"); raw != nil {
		hasMore = fcutil.Truthy(raw)
	}
	return map[string]any{
		"books":   books,
		"total":   len(books),
		"hasMore": hasMore,
		"page":    page,
	}, nil
}

func normalizeSearchBook(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok || !fcutil.Truthy(at(m, "book_id")) {
		return nil
	}
	status := "连载中"
	if fcutil.StrOf(at(m, "creation_status")) == "0" {
		status = "已完结"
	}
	entry := map[string]any{
		"id":            fcutil.StrOf(at(m, "book_id")),
		"title":         fcutil.StrOf(at(m, "book_name")),
		"author":        fcutil.StrOf(at(m, "author")),
		"cover":         fcutil.StrOf(at(m, "thumb_url")),
		"description":   fcutil.StrOf(at(m, "abstract")),
		"category":      fcutil.StrOf(at(m, "category")),
		"wordCount":     fcutil.NumJSON(fcutil.Num(at(m, "word_number"))),
		"status":        status,
		"latestChapter": fcutil.StrOf(at(m, "last_chapter_title")),
	}
	if bookType := fcutil.StrOf(at(m, "book_type")); bookType != "" {
		entry["bookType"] = bookType
		if bookType == "1" {
			entry["audio"] = true
		}
	}
	if IsComicInfoStrict(m) {
		entry["comic"] = true
		if layout := ComicLayout(m); layout != "" {
			entry["comicLayout"] = layout
		}
	} else if isSearchComicCandidate(m) {
		// 搜索列表只有 genre 能提示漫画，但 genre 本身不可靠：
		// 交给 service 用详情严格复核后再回填 comic/comicLayout。
		entry["comicCandidate"] = true
	}
	return entry
}

// isSearchComicCandidate 搜索条目里的漫画候选：只认 genre="1"。
// genre="6" 实测可能是小说（《丰乳肥臀》），不能当候选；有声书也排除。
func isSearchComicCandidate(m map[string]any) bool {
	if fcutil.StrOf(at(m, "book_type")) == "1" {
		return false
	}
	return strings.TrimSpace(fcutil.StrOf(at(m, "genre"))) == "1"
}

// CellChange 走 App 签名通道取一个书城 cell（榜单等）：path 以 /bookapi/ 开头，
// 公共参数由 buildQuery 补全。返回原始 JSON 文本，整形交给调用方（webapi）。
//
// 这条通道与网页通道拿到的榜数据不同批次：网页通道是公共兜底榜，
// 只有 App 签名通道才和 App 里看到的一致。
// CellChange 走 App 签名通道取一个书城 cell（榜单等）：path 以 /bookapi/ 开头，
// 公共参数由 buildQuery 补全。cookie 非空时一并带上，榜单会按账号个性化。
// 返回原始 JSON 文本，整形交给调用方（webapi）。
//
// 这条通道与网页通道拿到的榜数据不同批次：网页通道是公共兜底榜，
// 只有 App 签名通道才和 App 里看到的一致。
func (a *AppApi) CellChange(path string, extra [][2]string, cookie string) (string, error) {
	return a.withEmptyRecovery(func() (string, error) { return a.cellChangeOnce(path, extra, cookie) })
}

// 空响应（HTTP 200 + 空 body）的统一恢复节奏。
//
// 服务端有两种完全不同的成因都长这样：设备被悄悄作废，以及短时间内请求太密
// 被限流。以前一律「睡 3 秒换设备」，遇到限流时等于一口气把 3 台设备全烧光，
// 之后这个进程就再也恢复不了，用户只能重启客户端。
// 现在先原地退避重试同一台设备（限流几秒就散），仍然空才换设备，
// 换完再退避一次；两次换设备之间还有冷却，避免一轮突发把配额吃干净。
// withEmptyRecovery 空响应时直接注册一台新设备并重试一次。
func (a *AppApi) withEmptyRecovery(fn func() (string, error)) (string, error) {
	body, err := fn()
	if err == nil {
		a.markSuccess()
		return body, nil
	}
	if !errors.Is(err, errEmptyBody) {
		return body, err
	}
	if rerr := a.recoverDevice(); rerr != nil {
		return "", fmt.Errorf("APP 接口返回空响应，自动注册新设备失败: %w", rerr)
	}
	if body, err = fn(); err == nil {
		a.markSuccess()
		return body, nil
	}
	return "", fmt.Errorf("APP 接口更换新设备后仍返回空响应: %w", err)
}

func (a *AppApi) markSuccess() {
	a.mu.Lock()
	a.devicesMade = 0
	a.mu.Unlock()
}

// errEmptyBody HTTP 200 但 body 为空，可能是接口额度耗尽或瞬时限流。
var errEmptyBody = errors.New("APP 接口返回空响应")

// cellChangeOnce 用新版 appsign 发一次请求，不做恢复重试。
func (a *AppApi) cellChangeOnce(path string, extra [][2]string, cookie string) (string, error) {
	rd, err := a.ready()
	if err != nil {
		return "", err
	}
	a.throttle(rd.Device.DeviceID)
	res, err := v2SendAsCookie(APP_BASE, path, &rd.Device, extra, nil, TIMEOUT, v2Default, cookie)
	if err != nil {
		return "", err
	}
	a.lastMu.Lock()
	a.lastRequest = time.Now()
	a.lastMu.Unlock()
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
	return string(res.Body), nil
}

// legacyCellChangeOnce 保留给只接受旧签名的 video_model 通道。
func (a *AppApi) legacyCellChangeOnce(path string, extra [][2]string, cookie string) (string, error) {
	rd, err := a.ready()
	if err != nil {
		return "", err
	}
	a.throttle(rd.Device.DeviceID)
	u := APP_BASE + path + "?" + buildQuery(rd.Device, extra)
	req := fcutil.Get(u).
		Headers(signHeaders(u, nil)).
		Header("User-Agent", APP_UA).
		Header("Accept", "*/*").
		Timeout(TIMEOUT)
	if cookie != "" {
		req = req.Header("Cookie", cookie)
	}
	res, err := req.Send()
	if err != nil {
		return "", err
	}
	a.lastMu.Lock()
	a.lastRequest = time.Now()
	a.lastMu.Unlock()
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
	return string(res.Body), nil
}

// PostAPP 走 App 签名通道发 JSON POST。正文接口（如新版短剧详情）用 POST，
// 签名覆盖 URL 和 body，公共参数仍放在 query 里。
func (a *AppApi) PostAPP(path string, extra [][2]string, body []byte, cookie string) (string, error) {
	return a.PostAPPBase(APP_BASE, path, extra, body, cookie)
}

// PostAPPBase 同 PostAPP，但允许指定 host（部分 RPC 在 fqnovel 域）。
func (a *AppApi) PostAPPBase(base, path string, extra [][2]string, body []byte, cookie string) (string, error) {
	return a.withEmptyRecovery(func() (string, error) {
		return a.postAPPOnce(base, path, extra, body, cookie)
	})
}

// postAPPOnce 发一次 POST，不做空响应恢复
func (a *AppApi) postAPPOnce(base, path string, extra [][2]string, body []byte, cookie string) (string, error) {
	return a.postAPPOnceMode(base, path, extra, body, cookie, true)
}

func (a *AppApi) postAPPOnceMode(base, path string, extra [][2]string, body []byte, cookie string, useThrottle bool) (string, error) {
	rd, err := a.ready()
	if err != nil {
		return "", err
	}
	if useThrottle {
		a.throttle(rd.Device.DeviceID)
	}
	u := strings.TrimRight(base, "/") + path + "?" + buildQuery(rd.Device, extra)
	req := fcutil.Get(u).
		Headers(signHeaders(u, body)).
		Header("User-Agent", APP_UA).
		Header("Accept", "*/*").
		Header("Content-Type", "application/json; charset=utf-8").
		Timeout(TIMEOUT).
		Post(body)
	if cookie != "" {
		req = req.Header("Cookie", cookie)
	}
	res, err := req.Send()
	if err != nil {
		return "", err
	}
	a.lastMu.Lock()
	a.lastRequest = time.Now()
	a.lastMu.Unlock()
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
	return string(res.Body), nil
}

// commentCall 段评统一请求（对应 appapi.rs comment_call）：
// 读接口签名只覆盖 URL；写接口把 body 一起签且必须带 Cookie
// GetAPPBase is GET-with-host: same query/signature path as PostAPPBase but no body.
func (a *AppApi) GetAPPBase(base, path string, extra [][2]string, cookie string) (string, error) {
	return a.withEmptyRecovery(func() (string, error) {
		return a.getAPPOnce(base, path, extra, cookie)
	})
}

// getAPPOnce 发一次 GET，不做空响应恢复
func (a *AppApi) getAPPOnce(base, path string, extra [][2]string, cookie string) (string, error) {
	rd, err := a.ready()
	if err != nil {
		return "", err
	}
	a.throttle(rd.Device.DeviceID)
	u := strings.TrimRight(base, "/") + path + "?" + buildQuery(rd.Device, extra)
	req := fcutil.Get(u).
		Headers(signHeaders(u, nil)).
		Header("User-Agent", APP_UA).
		Header("Accept", "*/*").
		Timeout(TIMEOUT)
	if cookie != "" {
		req = req.Header("Cookie", cookie)
	}
	res, err := req.Send()
	if err != nil {
		return "", err
	}
	if res.Status != 200 {
		return "", fmt.Errorf("APP http %d", res.Status)
	}
	if len(res.Body) == 0 {
		return "", errEmptyBody
	}
	return string(res.Body), nil
}

// v2CommentVer 评论接口（fqnovel 域）2026-12 起必须走新版 appsign 签名；
// 旧签名会返回 {"Code":110001,"Message":"未知异常"}（注意是大写 Code）。
var v2CommentVer = v2Ver{Name: "7.3.9.32", Code: "73932"}

// commentAPIError 保留评论接口的业务错误码：展示文案不变，但调用方可以按 code
// 精确识别幂等错误（如重复点赞 103010）。
type commentAPIError struct {
	Code    float64
	Message string
}

func (e *commentAPIError) Error() string { return e.Message }

func commentCodeError(code float64, msg, rawCode string) error {
	if code == 103006 {
		return errors.New("番茄登录已失效，请重新登录")
	}
	if code == 101015 {
		return &commentAPIError{Code: code, Message: "内容不可见或未登录（101015）"}
	}
	if msg != "" {
		return &commentAPIError{Code: code, Message: msg}
	}
	return &commentAPIError{Code: code, Message: fmt.Sprintf("评论接口错误 %s", rawCode)}
}

func (a *AppApi) commentCall(path string, body []byte, write bool, host, cookie string) (any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	if write && cookie == "" {
		return nil, errors.New("请先登录番茄账号")
	}
	res, err := v2SendAsCookie(host, path, &rd.Device, [][2]string{{"compliance_status", "0"}}, body, 15, v2CommentVer, cookie)
	if err != nil {
		return nil, err
	}
	if len(res.Body) == 0 {
		return nil, errors.New("评论接口返回空响应")
	}
	payload, err := parseJSON(res.Body)
	if err != nil {
		return nil, err
	}
	code := fcutil.Num(at(payload, "code"))
	if code == 0 {
		if upper := fcutil.Num(at(payload, "Code")); upper != 0 {
			code = upper
		}
	}
	msg := fcutil.StrOf(at(payload, "message"))
	if msg == "" {
		msg = fcutil.StrOf(at(payload, "Message"))
	}
	if code != 0 {
		return nil, commentCodeError(code, msg, fcutil.StrOf(at(payload, "code")))
	}
	data := at(payload, "data")
	if !fcutil.Truthy(data) {
		data = map[string]any{}
	}
	return data, nil
}

// CommentStats { 段落idx: 评论数 }（对应 appapi.rs comment_stats）
func (a *AppApi) CommentStats(itemID, cookie string) (any, error) {
	data, err := a.commentCall(fmt.Sprintf("/idea/list/%s/v1/", itemID), nil, false, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	stats := map[string]any{}
	if m, ok := at(data, "data").(map[string]any); ok {
		for idx, v := range m {
			if n := fcutil.Num(at(v, "count")); n > 0 {
				stats[idx] = fcutil.NumJSON(n)
			}
		}
	}
	return stats, nil
}

// CommentList 段评列表，sort：1 热门，3 最新（对应 appapi.rs comment_list）
func (a *AppApi) CommentList(itemID, bookID string, paraIndex int64, cursor string, sort int64, cookie string) (any, error) {
	body := marshalBody(map[string]any{
		"chapter_id": itemID, "comment_source": 2, "comment_type": 1, "group_type": 15,
		"count": 20, "sort": sort, "cursor": cursor,
		"business_param": map[string]any{"book_id": bookID, "item_version": "0", "para_index": paraIndex},
	})
	data, err := a.commentCall(fmt.Sprintf("/comment/list/%s/v1/", itemID), body, false, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	info := at(data, "common_list_info")
	comments := []any{}
	for _, x := range arrAt(data, "data_list") {
		if c := at(x, "comment"); fcutil.Truthy(c) {
			comments = append(comments, flattenComment(c, false))
		}
	}
	return map[string]any{
		"comments": comments,
		"cursor":   fcutil.StrOf(at(info, "cursor")),
		"hasMore":  fcutil.Truthy(at(info, "has_more")),
		"total":    fcutil.NumJSON(fcutil.Num(at(info, "total"))),
	}, nil
}

// CommentReplies 楼中楼回复列表（对应 appapi.rs comment_replies）
func (a *AppApi) CommentReplies(commentID, cursor, cookie string) (any, error) {
	body := marshalBody(map[string]any{
		"comment_id": commentID, "comment_source": 5, "comment_type": 1, "group_type": 15,
		"count": 20, "cursor": cursor,
	})
	data, err := a.commentCall(fmt.Sprintf("/reply/list/%s/v1/", commentID), body, false, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	info := at(data, "common_list_info")
	replies := []any{}
	for _, r := range arrAt(data, "reply_list") {
		replies = append(replies, flattenComment(r, true))
	}
	cursorOut := fcutil.StrOf(at(data, "cursor"))
	if fcutil.Truthy(at(info, "cursor")) {
		cursorOut = fcutil.StrOf(at(info, "cursor"))
	}
	hasMore := at(info, "has_more")
	if hasMore == nil {
		hasMore = at(data, "has_more")
	}
	return map[string]any{
		"replies": replies,
		"cursor":  cursorOut,
		"hasMore": fcutil.Truthy(hasMore),
	}, nil
}

// CommentAdd 发段评（对应 appapi.rs comment_add）
func (a *AppApi) CommentAdd(itemID, bookID string, paraIndex int64, paraText, text, cookie string) (any, error) {
	body := marshalBody(map[string]any{
		"text": text, "group_id": itemID, "group_type": 15, "data_type": 1, "comment_type": 0, "commit_source": 2,
		"business_param": paraBusiness(bookID, paraIndex, paraText),
	})
	data, err := a.commentCall("/comment/add/v1/", body, true, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	c := at(data, "comment_info")
	if !fcutil.Truthy(c) {
		c = at(data, "comment")
	}
	if !fcutil.Truthy(c) {
		return nil, errors.New("番茄没有确认段评发送结果，请稍后刷新查看")
	}
	return flattenComment(c, false), nil
}

// ReplyAdd 回复评论；toReplyID 是被回复的那条回复（回复楼中楼时才有）（对应 appapi.rs reply_add）
func (a *AppApi) ReplyAdd(itemID, bookID string, paraIndex int64, paraText, rootID, toUserID, text, toReplyID, cookie string) (any, error) {
	m := map[string]any{
		"text": text, "group_id": itemID, "group_type": 15, "data_type": 1, "commit_source": 8,
		"reply_to_comment_id": rootID,
		"reply_to_userid":     toUserID,
		"business_param":      paraBusiness(bookID, paraIndex, paraText),
	}
	if toReplyID != "" {
		m["reply_to_replyid"] = toReplyID
	}
	data, err := a.commentCall("/reply/add/v1/", marshalBody(m), true, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	r := at(data, "reply")
	if !fcutil.Truthy(r) {
		r = at(data, "reply_info")
	}
	if !fcutil.Truthy(r) {
		return nil, errors.New("番茄没有确认回复发送结果，请稍后刷新查看")
	}
	return flattenComment(r, true), nil
}

// CommentDigg 点赞/取消；like：true 点赞 / false 取消；isReply：目标是不是回复（对应 appapi.rs comment_digg）
func (a *AppApi) CommentDigg(bookID, id string, like, isReply bool, serviceID int64, cookie string) error {
	diggType := int64(3)
	if like {
		diggType = 1
	}
	targetType := int64(1)
	if isReply {
		targetType = 2
	}
	if serviceID == 0 {
		serviceID = 1
	}
	body := marshalBody(map[string]any{
		"book_id": bookID, "comment_id": id,
		"digg_type": diggType, "target_type": targetType, "service_id": serviceID,
	})
	_, err := a.commentCall("/reading/ugc/novel_comment/digg/v", body, true, COMMENT_HOST, cookie)
	return err
}

// audioCall 听书统一请求：番茄服务端合成的 AI 朗读，只需匿名设备签名（对应 appapi.rs audio_call）
func (a *AppApi) audioCall(path string, extra [][2]string) (any, error) {
	rd, err := a.ready()
	if err != nil {
		return nil, err
	}
	var payload any
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			// 空响应多为设备被服务端作废：sleep 后再换设备重试一次，与正文兜底一致
			time.Sleep(15 * time.Second)
			if err2 := a.recoverDevice(); err2 != nil {
				return nil, err2
			}
			rd, err = a.ready()
			if err != nil {
				return nil, err
			}
		}
		// 听书接口用 7.0.1 画像：6.1.7 拿不到升级版多角色音色
		res, err := v2SendAs(APP_BASE, path, &rd.Device, extra, nil, 15, v2Audio)
		if err != nil {
			return nil, err
		}
		text := reBig.ReplaceAllString(string(res.Body), `"$1":"$2"$3`)
		if strings.TrimSpace(text) == "" {
			if attempt == 0 {
				continue
			}
			return nil, errors.New("听书接口返回空响应")
		}
		payload, err = fcutil.DecodeJSON([]byte(text))
		if err != nil {
			return nil, fmt.Errorf("听书接口响应无效：%v", err)
		}
		break
	}
	code := fcutil.Num(at(payload, "code"))
	if code == 101019 {
		return nil, errors.New("这个音色暂不支持本章，换一个试试")
	}
	if code != 0 {
		if fcutil.Truthy(at(payload, "message")) {
			return nil, errors.New(fcutil.StrOf(at(payload, "message")))
		}
		return nil, fmt.Errorf("听书接口错误 %s", fcutil.StrOf(at(payload, "code")))
	}
	a.markSuccess()
	return payload, nil
}

// AudioTones 本书可用的音色。bookID 是正文版 id。
//
// toneinfo 按 book_id 分侧返回：正文版只给 AI 朗读，有声版只给真人主播。
// 只查一边就会缺一半——只查有声版时 AI 音色全空，被迫落进 defaultTTSTones，
// 而那张硬编码表里的音色多数被上游按章拒绝（101019）。
func (a *AppApi) AudioTones(bookID string) (any, error) {
	return a.AudioTonesFor(bookID, "")
}

// AudioTonesFor 同时查正文版与有声版，真人主播排在 AI 朗读前面。
func (a *AppApi) AudioTonesFor(bookID, abookID string) (any, error) {
	var payloads []any
	var firstErr error
	probed := map[string]bool{}
	for _, id := range []string{strings.TrimSpace(bookID), strings.TrimSpace(abookID)} {
		if id == "" || probed[id] {
			continue
		}
		probed[id] = true
		payload, err := a.audioCall("/bookapi/audio/toneinfo/", [][2]string{{"book_id", id}})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		payloads = append(payloads, payload)
	}
	out := collectAudioTones(payloads...)
	if len(out) == 0 {
		return nil, firstErr
	}
	return out, nil
}

// collectAudioTones 合并多份 toneinfo 响应：主播在前、AI 在后，按 key 去重。
func collectAudioTones(payloads ...any) []any {
	var narrators, tts []any
	for _, payload := range payloads {
		data := at(payload, "data")
		narrators = append(narrators, narratorTones(data)...)
		tts = append(tts, ttsTones(data)...)
	}
	out := dedupeTones(append(narrators, tts...))
	// 有些书只返回真人主播、不带 tts_tones，但同一章的 AI 音色其实可用。
	// 补一套官方常用音色，主播缺章时前端才能自动切过去。
	if !hasKind(out, "tts") {
		out = append(out, defaultTTSTones()...)
	}
	return out
}

func narratorTones(data any) []any {
	out := []any{}
	for _, t := range arrAt(data, "audio_tones") {
		if !fcutil.Truthy(at(t, "abook_id")) {
			continue
		}
		title := "真人主播"
		if fcutil.Truthy(at(t, "title")) {
			title = fcutil.StrOf(at(t, "title"))
		}
		if rest, ok := strings.CutPrefix(title, "主播："); ok {
			title = rest
		} else if rest, ok := strings.CutPrefix(title, "主播:"); ok {
			title = rest
		}
		out = append(out, map[string]any{
			"key":  "abook:" + fcutil.StrOf(at(t, "abook_id")),
			"kind": "narrator", "title": title, "description": "",
		})
	}
	return out
}

func ttsTones(data any) []any {
	out := []any{}
	for _, t := range arrAt(data, "tts_tones") {
		if !fcutil.Truthy(at(t, "id")) {
			continue
		}
		// 多角色音色官方只叫"升级版"之类，单独看不出是什么，按 App 的写法拼全：
		// badge=多角色、title=升级版、description=自然流畅 → 「升级版（自然流畅）多角色」
		var title string
		if fcutil.Truthy(at(t, "is_multi_tone")) {
			base := fcutil.StrOf(at(t, "title"))
			if desc := fcutil.StrOf(at(t, "description")); desc != "" {
				title = fmt.Sprintf("%s（%s）多角色", base, desc)
			} else {
				title = base + "（多角色）"
			}
		} else if fcutil.Truthy(at(t, "title")) {
			title = fcutil.StrOf(at(t, "title"))
		} else {
			title = fmt.Sprintf("音色 %s", fcutil.StrOf(at(t, "id")))
		}
		out = append(out, map[string]any{
			"key": fcutil.StrOf(at(t, "id")), "kind": "tts", "title": title,
			"description": fcutil.StrOf(at(t, "description")),
		})
	}
	return out
}

// dedupeTones 按 key 去掉重复音色，保持原有顺序（上游偶尔两边都返回同一主播）。
func dedupeTones(list []any) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(list))
	for _, raw := range list {
		key := fcutil.StrOf(at(raw, "key"))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, raw)
	}
	return out
}

func hasKind(list []any, kind string) bool {
	for _, item := range list {
		if fcutil.StrOf(at(item, "kind")) == kind {
			return true
		}
	}
	return false
}

func defaultTTSTones() []any {
	type tone struct {
		id, title, desc string
	}
	// 只保留逐章实测可用的音色。硬编码表里其余音色上游按书拒绝（101019），
	// 列出来只会让自动切 AI 也失败。
	list := []tone{
		{"74", "成熟大叔音升级版", "超自然"},
		{"4", "成熟大叔音", "经典"},
		{"1", "甜美少女音", "感染力"},
		{"5", "开朗青年音", "轻快"},
		{"2", "清亮青叔音", "活力"},
		{"6", "温柔淑女音", "温暖"},
	}
	out := make([]any, 0, len(list))
	for _, t := range list {
		out = append(out, map[string]any{
			"key": t.id, "kind": "tts", "title": t.title, "description": t.desc,
		})
	}
	return out
}

// AudioPlayInfo 一章的音频地址（mp3，24 小时有效）（对应 appapi.rs audio_play_info）
func (a *AppApi) AudioPlayInfo(itemID, toneID string) (any, error) {
	payload, err := a.audioCall("/reader/audio/playinfo/", [][2]string{
		{"item_ids", itemID}, {"tone_id", toneID}, {"pv_player", "-1"},
	})
	if err != nil {
		return nil, err
	}
	info := atIdx(at(payload, "data"), 0)
	if !fcutil.Truthy(at(info, "main_url")) {
		return nil, errors.New("这一章暂时没有音频")
	}
	// is_encrypt 只是标记，CDN 上那份文件就是标准 MP4（实测前 4KB 是
	// ftypisom / moov / mvhd 头），WebView 的 <audio> 能直接放。
	// 早先按这个标记直接拒绝，结果所有听书都报「已加密」。
	return map[string]any{
		"url":       fcutil.StrOf(at(info, "main_url")),
		"backupUrl": fcutil.StrOf(at(info, "backup_url")),
		"encrypted": fcutil.Truthy(at(info, "is_encrypt")),
		// CENC 密钥材料，只在网关内部用于解密；service 层返回给前端前会剥掉
		"encryptionKey": fcutil.StrOf(at(info, "encryption_key")),
		// 时长取自 video_model.video_duration（秒），跨集拼接时用来收口最后一段
		"duration": playInfoDuration(map[string]any{"video_model": fcutil.StrOf(at(info, "video_model"))}),
	}, nil
}

// AudioTimepoints 音频时间轴：每句对应的段落（段评同款 idx，10000 是标题）和起止毫秒
// （对应 appapi.rs audio_timepoints）
func (a *AppApi) AudioTimepoints(bookID, itemID, toneID string) (any, error) {
	payload, err := a.audioCall("/reader/audio/timepoint/", [][2]string{
		{"book_id", bookID}, {"item_id", itemID}, {"tone_id", toneID}, {"req_type", "1"},
	})
	if err != nil {
		return nil, err
	}
	points := []any{}
	for _, t := range arrAt(at(payload, "data"), "time_points") {
		points = append(points, map[string]any{
			"start": fcutil.NumJSON(fcutil.Num(at(t, "start_time"))),
			"end":   fcutil.NumJSON(fcutil.Num(at(t, "end_time"))),
			"para":  fcutil.NumJSON(fcutil.Num(at(t, "start_para"))),
		})
	}
	return points, nil
}

// narrationChapter 是一条有声书目录项；标题用于把正文目录映射到有声目录。
type narrationChapter struct {
	id    string
	title string
	index int
}

type narrationCatalog struct {
	at    time.Time
	items []narrationChapter
}

type narrationStart struct {
	para  float64
	start float64
	end   float64
}

// AudioNarration 真人主播：小说章节对应到有声书里的哪几集，以及每段从第几毫秒开始。
//
// 2026-12-16 起主路径是 req_type=3 的逐段对齐表（见 narration.go）：
// text_para_match_data[abook] 直接给出「正文段 → 有声集/有声段/起点」，
// 一章跨多集也能拼出来，不再依赖标题。表缺失时才退回：
//   - 旧 para_match_data 行（narrationFromLegacy）
//   - 有声目录标题匹配（narrationFromCatalog；一个正文章节拆成多集时按标题主体分组）
func (a *AppApi) AudioNarration(bookID, itemID, abookID string) (any, error) {
	linkInfo, linkErr := a.narrationFromLink(bookID, itemID, abookID)
	if linkErr == nil {
		return linkInfo, nil
	}
	payload, legacyErr := a.audioCall("/reader/audio/timepoint/", [][2]string{
		{"book_id", bookID}, {"item_id", itemID}, {"tone_id", "0"}, {"req_type", "3"},
	})
	var legacyRows []any
	if legacyErr == nil {
		legacyRows, _ = at(at(at(payload, "para_match_data"), "text_para_match_data"), abookID).([]any)
		if len(legacyRows) == 0 {
			legacyRows, _ = at(at(at(payload, "data", "para_match_data"), "text_para_match_data"), abookID).([]any)
		}
	}
	if len(legacyRows) > 0 {
		if narrationRowsSpanMultipleItems(legacyRows) {
			if linkErr != nil {
				return nil, linkErr
			}
			return nil, errors.New("本章跨多集，但完整播放信息构建失败")
		}
		if info, err := a.narrationFromLegacy(legacyRows, abookID); err == nil {
			info["sync"] = "legacy"
			return info, nil
		}
	}
	info, err := a.narrationFromCatalog(bookID, itemID, abookID)
	if err == nil {
		if _, ok := info["sync"]; !ok {
			info["sync"] = "title"
		}
		return info, nil
	}
	if linkErr != nil {
		return nil, linkErr
	}
	if legacyErr != nil {
		return nil, legacyErr
	}
	return nil, err
}

func narrationRowsSpanMultipleItems(rows []any) bool {
	seen := map[string]struct{}{}
	for _, row := range rows {
		id := fcutil.StrOf(at(row, "item_id"))
		if id == "" {
			continue
		}
		seen[id] = struct{}{}
		if len(seen) > 1 {
			return true
		}
	}
	return false
}

// AudioNarrationItemIDs 批量把正文目录映射到有声目录，只读目录缓存，
// 不逐章请求时间轴和播放地址，供离线缓存统计/清理使用。
func (a *AppApi) AudioNarrationItemIDs(bookID string, itemIDs []string, abookID string) (map[string]string, error) {
	body, err := a.cachedNarrationCatalog(strings.TrimSpace(bookID))
	if err != nil {
		return nil, err
	}
	audio, err := a.cachedNarrationCatalog(strings.TrimSpace(abookID))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || len(audio) == 0 {
		return nil, errors.New("有声目录为空，主播还没录到这本书")
	}
	out := make(map[string]string, len(itemIDs))
	for _, itemID := range itemIDs {
		itemID = strings.TrimSpace(itemID)
		bodyItem, ok := findNarrationChapter(body, itemID)
		if !ok {
			continue
		}
		audioItem, ok := matchNarrationChapter(bodyItem, body, audio)
		if ok {
			out[itemID] = audioItem.id
		}
	}
	if len(out) == 0 {
		return nil, errors.New("主播还没录到这些章节")
	}
	return out, nil
}

func (a *AppApi) narrationFromLegacy(rows []any, abookID string) (map[string]any, error) {
	type countEntry struct {
		id string
		n  int
	}
	count := []countEntry{}
	for _, r := range rows {
		k := fcutil.StrOf(at(r, "item_id"))
		if k == "" {
			continue
		}
		found := false
		for i := range count {
			if count[i].id == k {
				count[i].n++
				found = true
				break
			}
		}
		if !found {
			count = append(count, countEntry{id: k, n: 1})
		}
	}
	best := -1
	for i := range count {
		if best < 0 || count[i].n > count[best].n {
			best = i
		}
	}
	if best < 0 {
		return nil, errors.New("主播还没录到这一章，可以换 AI 音色")
	}
	audioID := count[best].id
	starts := []narrationStart{}
	for _, r := range rows {
		if fcutil.StrOf(at(r, "item_id")) == audioID {
			starts = append(starts, narrationStart{para: fcutil.Num(at(r, "para")), start: fcutil.Num(at(r, "start_time"))})
		}
	}
	return narrationInfo(a, audioID, starts)
}

func narrationInfo(a *AppApi, audioID string, starts []narrationStart) (map[string]any, error) {
	sort.SliceStable(starts, func(i, j int) bool { return starts[i].start < starts[j].start })
	points := make([]any, 0, len(starts))
	for i, s := range starts {
		var end any = int64(9007199254740991)
		if i+1 < len(starts) {
			end = fcutil.NumJSON(starts[i+1].start)
		}
		points = append(points, map[string]any{
			"para": fcutil.NumJSON(s.para), "start": fcutil.NumJSON(s.start), "end": end,
		})
	}
	infoAny, err := a.AudioPlayInfo(audioID, "0")
	if err != nil {
		return nil, err
	}
	info, _ := infoAny.(map[string]any)
	if info == nil {
		return nil, errors.New("主播还没录到这一章，可以换 AI 音色")
	}
	info["points"] = points
	info["audioItemId"] = audioID
	return info, nil
}

func (a *AppApi) narrationFromCatalog(bookID, itemID, abookID string) (map[string]any, error) {
	body, err := a.cachedNarrationCatalog(bookID)
	if err != nil {
		return nil, err
	}
	bodyItem, foundBody := findNarrationChapter(body, itemID)
	if !foundBody {
		return nil, errors.New("正文目录中找不到这一章")
	}
	audio, err := a.cachedNarrationCatalog(abookID)
	if err != nil {
		return nil, err
	}
	if len(audio) == 0 {
		return nil, errors.New("有声目录为空，主播还没录到这一章")
	}
	if cached, ok := loadNarrationAlignment(bookID, itemID, abookID); ok && narrationAlignmentMatchesCatalog(cached, audio) {
		if clips, clipsOK := narrationClipsFromAlignment(cached, audio); clipsOK {
			if info, infoErr := narrationFromCatalogClips(clips); infoErr == nil {
				info["sync"] = "content"
				return info, nil
			}
		}
	}
	if audioItem, ok := matchNarrationChapter(bodyItem, body, audio); ok {
		clips := a.applyNeighborAlignmentClips(bookID, abookID, body, bodyItem, []narrationChapter{audioItem})
		if len(clips) == 1 && clips[0].startMs == 0 && clips[0].endMs == 0 {
			starts := []narrationStart{}
			if payload, err := a.audioCall("/reader/audio/timepoint/", [][2]string{
				{"book_id", abookID}, {"item_id", audioItem.id}, {"tone_id", "0"}, {"req_type", "2"},
			}); err == nil {
				for _, r := range arrAt(at(payload, "data"), "time_points") {
					starts = append(starts, narrationStart{para: fcutil.Num(at(r, "start_para")), start: fcutil.Num(at(r, "start_time"))})
				}
			}
			info, infoErr := narrationInfo(a, audioItem.id, starts)
			if infoErr != nil {
				return nil, infoErr
			}
			info["title"] = audioItem.title
			info["index"] = fcutil.NumJSON(float64(audioItem.index))
			return info, nil
		}
		if info, infoErr := narrationFromCatalogClips(clips); infoErr == nil {
			info["sync"] = "title"
			return info, nil
		} else {
			return nil, infoErr
		}
	}
	if parts, ok := matchNarrationParts(bodyItem, body, audio); ok {
		clips := a.applyNeighborAlignmentClips(bookID, abookID, body, bodyItem, parts)
		if info, infoErr := narrationFromCatalogClips(clips); infoErr == nil {
			info["sync"] = "title"
			return info, nil
		} else {
			return nil, infoErr
		}
	}
	if entry, ok := a.resolveNarrationContentAlignment(bookID, itemID, abookID, bodyItem, body, audio); ok {
		if clips, clipsOK := narrationClipsFromAlignment(entry, audio); clipsOK {
			if info, infoErr := narrationFromCatalogClips(clips); infoErr == nil {
				info["sync"] = "content"
				return info, nil
			}
		}
	}
	return nil, errors.New("本章真人主播音频与正文不一致或缺失，暂未支持听读同步，可以换 AI 音色")
}

func (a *AppApi) cachedNarrationCatalog(bookID string) ([]narrationChapter, error) {
	return a.cachedNarrationCatalogWithFetcher(bookID, func() ([]narrationChapter, error) {
		raw, err := a.Catalog(bookID)
		if err != nil {
			return nil, err
		}
		items := make([]narrationChapter, 0, len(raw))
		for i, r := range raw {
			m, ok := r.(map[string]any)
			if !ok {
				continue
			}
			id := fcutil.StrOf(at(m, "item_id"))
			if id == "" {
				continue
			}
			title := fcutil.StrOf(at(m, "title"))
			if title == "" {
				title = fmt.Sprintf("第%d章", i+1)
			}
			items = append(items, narrationChapter{id: id, title: title, index: i})
		}
		return items, nil
	})
}

// cachedNarrationCatalogWithFetcher 先尝试刷新在线目录，只有离线或上游失败才回退落盘快照。
// 内存 15 分钟缓存只保存最近一次在线成功结果；从磁盘兜底的数据不写回内存，
// 否则网络恢复后会继续把旧目录当成新鲜的，平台新增分集要等过期才看得到。
func (a *AppApi) cachedNarrationCatalogWithFetcher(bookID string, fetch func() ([]narrationChapter, error)) ([]narrationChapter, error) {
	now := time.Now()
	a.narrationMu.Lock()
	if ent, ok := a.narration[bookID]; ok && now.Sub(ent.at) < 15*time.Minute {
		items := append([]narrationChapter(nil), ent.items...)
		a.narrationMu.Unlock()
		return items, nil
	}
	a.narrationMu.Unlock()

	if netstate.Offline() {
		if cached, ok := loadNarrationCatalogCache(bookID); ok {
			return cached, nil
		}
		return nil, errors.New("离线状态下没有缓存的主播目录")
	}

	items, err := fetch()
	if err != nil {
		netstate.Note(err)
		if cached, ok := loadNarrationCatalogCache(bookID); ok {
			return cached, nil
		}
		return nil, err
	}

	a.narrationMu.Lock()
	if a.narration == nil {
		a.narration = make(map[string]narrationCatalog)
	}
	if len(a.narration) >= 8 {
		oldestKey := ""
		var oldest time.Time
		for k, v := range a.narration {
			if oldestKey == "" || v.at.Before(oldest) {
				oldestKey, oldest = k, v.at
			}
		}
		delete(a.narration, oldestKey)
	}
	a.narration[bookID] = narrationCatalog{at: now, items: items}
	a.narrationMu.Unlock()
	saveNarrationCatalogCache(bookID, items)
	return items, nil
}

func findNarrationChapter(items []narrationChapter, id string) (narrationChapter, bool) {
	for _, it := range items {
		if it.id == strings.TrimSpace(id) {
			return it, true
		}
	}
	return narrationChapter{}, false
}

var (
	narrationLeading = regexp.MustCompile(`^(?:第[0-9一二三四五六七八九十百千零两]+[章节回卷集部篇]?|[0-9]{1,4}|[一二三四五六七八九十百千零两]{1,4}[、.．])\s*[:：、.．\-—]*\s*`)
	narrationPart    = regexp.MustCompile(`[（(][一二三四五六七八九十百千零两0-9]{1,4}[）)]$`)
	narrationPunct   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

func narrationTitleKey(title string, stripPart bool) string {
	s := strings.TrimSpace(title)
	for {
		before := s
		t := strings.TrimSpace(narrationLeading.ReplaceAllString(s, ""))
		if t != "" {
			s = t
		}
		t = narrationStripSpecialTitle(s)
		if t != "" {
			s = t
		}
		if s == before {
			break
		}
	}
	if stripPart {
		for {
			t := strings.TrimSpace(narrationPart.ReplaceAllString(s, ""))
			if t == s {
				break
			}
			s = t
		}
	}
	return narrationPunct.ReplaceAllString(strings.ToLower(s), "")
}

func matchNarrationChapter(body narrationChapter, bodyAll, audio []narrationChapter) (narrationChapter, bool) {
	if narrationBodyTitleConflict(body, bodyAll) {
		return narrationChapter{}, false
	}
	hit, ok := exactNarrationMatch(body, audio)
	if !ok {
		return narrationChapter{}, false
	}
	// 同一集主播音频只能对应一个正文章节。若更早的正文章节已经精确命中
	// 同一集，说明有声版做过删减/改编、标题不足以区分，宁可判为不支持，
	// 也不能把后面的章节播成前面的内容。
	for _, other := range bodyAll {
		if other.id == body.id || (body.index >= 0 && other.index >= body.index) {
			continue
		}
		if narrationBodyTitleConflict(other, bodyAll) {
			continue
		}
		if h, ok := exactNarrationMatch(other, audio); ok && h.id == hit.id {
			return narrationChapter{}, false
		}
	}
	return hit, true
}

// exactNarrationMatch 只认标题精确匹配：先比完整标题，再去掉「（一）」这类
// 分节后缀比标题主体。候选不唯一时一律放弃，绝不按位置比例或公共前缀兜底。
func exactNarrationMatch(body narrationChapter, audio []narrationChapter) (narrationChapter, bool) {
	full := narrationTitleKey(body.title, false)
	base := narrationTitleKey(body.title, true)
	if full != "" {
		if hit, ok := uniqueNarrationTitle(audio, full, false); ok {
			return hit, true
		}
	}
	if base != "" && base != full {
		if hit, ok := uniqueNarrationTitle(audio, base, true); ok {
			return hit, true
		}
	}
	return narrationChapter{}, false
}

func uniqueNarrationTitle(audio []narrationChapter, key string, stripPart bool) (narrationChapter, bool) {
	var hit narrationChapter
	n := 0
	for _, it := range audio {
		if narrationTitleKey(it.title, stripPart) != key {
			continue
		}
		hit = it
		n++
	}
	if n != 1 {
		return narrationChapter{}, false
	}
	return hit, true
}
