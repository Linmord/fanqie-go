package appapi

// Device registration and key exchange, persisted to device.json.
// Ported from fanqie-desktop appapi.rs (Rust) device section.

import (
	"bytes"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fanqie-go/internal/appsign"
	"fanqie-go/internal/fcrypto"
	"fanqie-go/internal/fcutil"
)

// New-profile device constants; the signature embeds the version, so changing
// them requires updating both sides together (matches upstream appsign/device).
const (
	V2VersionName = "7.3.9.32"
	V2VersionCode = 73932
	V2Channel     = "xiaomi_1967_64"
)

// randHex k random lowercase hex chars (matches appapi.rs rand_hex)
func randHex(k int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, k)
	for i := range b {
		b[i] = digits[rand.Intn(16)]
	}
	return string(b)
}

// uuid random UUID v4 (matches appapi.rs uuid)
func uuid() string {
	var b [16]byte
	_, _ = crand.Read(b[:])
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

type registerOaid struct {
	ReqID          string `json:"req_id"`
	HwIDVersion    string `json:"hw_id_version_code"`
	TakeMs         string `json:"take_ms"`
	IsTrackLimited string `json:"is_track_limited"`
	QueryTimes     string `json:"query_times"`
	ID             string `json:"id"`
	Time           string `json:"time"`
}

type registerHeader struct {
	DisplayName         string       `json:"display_name"`
	Aid                 int          `json:"aid"`
	Channel             string       `json:"channel"`
	Package             string       `json:"package"`
	AppVersion          string       `json:"app_version"`
	VersionCode         int          `json:"version_code"`
	UpdateVersionCode   int          `json:"update_version_code"`
	ManifestVersionCode int          `json:"manifest_version_code"`
	Os                  string       `json:"os"`
	OsVersion           string       `json:"os_version"`
	OsAPI               int          `json:"os_api"`
	DeviceModel         string       `json:"device_model"`
	DeviceBrand         string       `json:"device_brand"`
	DeviceManufacturer  string       `json:"device_manufacturer"`
	CpuAbi              string       `json:"cpu_abi"`
	Language            string       `json:"language"`
	Timezone            int          `json:"timezone"`
	Access              string       `json:"access"`
	Region              string       `json:"region"`
	TzName              string       `json:"tz_name"`
	TzOffset            int          `json:"tz_offset"`
	Cdid                string       `json:"cdid"`
	Openudid            string       `json:"openudid"`
	Clientudid          string       `json:"clientudid"`
	Ipv6List            []any        `json:"ipv6_list"`
	SimSerialNumber     []any        `json:"sim_serial_number"`
	Oaid                registerOaid `json:"oaid"`
	OaidMaySupport      bool         `json:"oaid_may_support"`
	ReqID               string       `json:"req_id"`
	DevicePlatform      string       `json:"device_platform"`
	GuestMode           int          `json:"guest_mode"`
	IsSystemApp         int          `json:"is_system_app"`
	SdkFlavor           string       `json:"sdk_flavor"`
	DeviceID            string       `json:"device_id"`
	InstallID           string       `json:"install_id"`
}

type registerBody struct {
	MagicTag string         `json:"magic_tag"`
	Header   registerHeader `json:"header"`
	GenTime  uint64         `json:"_gen_time"`
}

// buildRegisterBody fixed new-profile anonymous device registration body
func buildRegisterBody(cdid, openudid, reqID string, profile deviceProfile) registerBody {
	genTime := nowMs()
	oaid := uuid()
	return registerBody{
		MagicTag: "ss_app_log",
		Header: registerHeader{
			DisplayName: "番茄免费小说", Aid: 1967, Channel: V2Channel,
			Package: "com.dragon.read", AppVersion: V2VersionName, VersionCode: V2VersionCode,
			UpdateVersionCode: V2VersionCode, ManifestVersionCode: V2VersionCode,
			Os: "Android", OsVersion: profile.OsVersion, OsAPI: profile.OsAPI,
			DeviceModel: profile.Model, DeviceBrand: profile.Brand, DeviceManufacturer: profile.Brand,
			CpuAbi: profile.CpuAbi, Language: "zh", Timezone: 8, Access: "wifi", Region: "CN",
			TzName: "Asia/Shanghai", TzOffset: 28800,
			Cdid: cdid, Openudid: openudid, Clientudid: uuid(),
			Ipv6List: []any{}, SimSerialNumber: []any{},
			Oaid: registerOaid{
				ReqID: oaid, HwIDVersion: "0", TakeMs: "6", IsTrackLimited: "false",
				QueryTimes: "1", ID: oaid, Time: fmt.Sprintf("%d", genTime-200),
			},
			OaidMaySupport: true, ReqID: reqID, DevicePlatform: "android",
			GuestMode: 0, IsSystemApp: 0, SdkFlavor: "china", DeviceID: "0", InstallID: "0",
		},
		GenTime: genTime,
	}
}

type deviceCacheFile struct {
	Device     Device `json:"device"`
	Key        string `json:"key"`
	KeyVersion any    `json:"key_version,omitempty"`
	UpdatedAt  uint64 `json:"updated_at,omitempty"`
}

func cachePath() string { return filepath.Join(fcutil.ConfigDir(), "device.json") }

// loadCache reads device.json; a missing cdid means an old-profile device
// that can't use the new signature, so drop it and re-register.
func loadCache(st *appState) bool {
	text, err := os.ReadFile(cachePath())
	if err != nil {
		return false
	}
	var data deviceCacheFile
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	if data.Device.DeviceID == "" || data.Device.InstallID == "" || data.Device.CdID == "" {
		return false
	}
	st.device = &data.Device
	st.key = nil
	st.keyVersion = nil
	if data.Key != "" {
		if k, err := hex.DecodeString(data.Key); err == nil {
			st.key = k
			st.keyVersion = data.KeyVersion
		}
	}
	if migrateLegacyV5Pauses(st) {
		saveCache(st)
	}
	return true
}

// saveCache writes device.json
func saveCache(st *appState) {
	dev := Device{}
	if st.device != nil {
		dev = *st.device
	}
	payload := deviceCacheFile{
		Device:     dev,
		Key:        hex.EncodeToString(st.key),
		KeyVersion: st.keyVersion,
		UpdatedAt:  nowMs() / 1000,
	}
	path := cachePath()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if text, err := json.MarshalIndent(payload, "", "  "); err == nil {
		_ = os.WriteFile(path, text, 0o644)
	}
}

// reverseHex reverse the device id (matches appapi.rs reverse_hex)
func reverseHex(deviceID string) (string, error) {
	n, ok := new(big.Int).SetString(deviceID, 10)
	if !ok || n.Sign() < 0 || n.BitLen() > 128 {
		return "", fmt.Errorf("设备号不是数字：%s", deviceID)
	}
	be := n.Text(16)
	for len(be) < 32 {
		be = "0" + be
	}
	raw, err := hex.DecodeString(be)
	if err != nil {
		return "", err
	}
	for i, j := 0, len(raw)-1; i < j; i, j = i+1, j-1 {
		raw[i], raw[j] = raw[j], raw[i]
	}
	return hex.EncodeToString(raw), nil
}

func registerDevice() (Device, error) {
	return registerDeviceWithProfile(randomDeviceProfile())
}

func registerDeviceWithProfile(profile deviceProfile) (Device, error) {
	cdid, openudid, reqID := uuid(), randHex(16), uuid()
	body := buildRegisterBody(cdid, openudid, reqID, profile)
	plain, err := json.Marshal(body)
	if err != nil {
		return Device{}, err
	}
	encrypted, err := fcrypto.TTEncrypt(plain)
	if err != nil {
		return Device{}, err
	}
	res, err := fcutil.Get(fmt.Sprintf("%s?req_id=%s&tt_data=a", REGISTER_URL, reqID)).
		Header("User-Agent", uaForProfile(strconv.Itoa(V2VersionCode), profile)).
		Header("Content-Type", "application/octet-stream;tt-data=a").
		Header("log-encode-type", "gzip").
		Header("sdk-version", "2").
		Header("passport-sdk-version", "5051452").
		Header("x-vc-bdturing-sdk-version", "4.0.3.cn").
		Header("x-ss-dp", AID).
		Header("X-SS-STUB", strings.ToUpper(fcrypto.MD5Hex(encrypted))).
		Post(encrypted).
		Timeout(TIMEOUT).
		Send()
	if err != nil {
		return Device{}, err
	}
	payload, err := parseJSON(res.Body)
	if err != nil {
		return Device{}, err
	}
	if !fcutil.Truthy(at(payload, "device_id_str")) || !fcutil.Truthy(at(payload, "install_id_str")) {
		return Device{}, errors.New("匿名设备注册失败：响应缺少 device_id / install_id")
	}
	return Device{
		DeviceID:    fcutil.StrOf(at(payload, "device_id_str")),
		InstallID:   fcutil.StrOf(at(payload, "install_id_str")),
		DeviceType:  profile.Model,
		DeviceBrand: profile.Brand,
		CdID:        cdid,
		OpenUDID:    openudid,
		OsVersion:   profile.OsVersion,
		OsAPI:       profile.OsAPI,
		BuildID:     profile.BuildID,
		Resolution:  profile.Resolution,
		Dpi:         profile.Dpi,
		Language:    profile.Language,
		CpuAbi:      profile.CpuAbi,
	}, nil
}

// registerKey registers the content key via the new-signature channel
func registerKey(st *appState) error {
	if st.device == nil {
		return errors.New("尚未注册设备")
	}
	device := *st.device
	deviceID, ok := new(big.Int).SetString(device.DeviceID, 10)
	if !ok || deviceID.Sign() < 0 {
		return fmt.Errorf("设备号不是数字：%s", device.DeviceID)
	}
	// 上游 rand_hex(16)：iv 是 16 个十六进制字符，不是任意字母数字
	iv := []byte(randHex(16))
	plain := make([]byte, 0, 16)
	// 上游是 device_id.to_le_bytes()：小端，不是大端
	var idLE [8]byte
	binary.LittleEndian.PutUint64(idLE[:], deviceID.Uint64())
	plain = append(plain, idLE[:]...)
	plain = append(plain, make([]byte, 8)...) // user_id = 0
	enc, err := fcrypto.AESCBCEncrypt(sharedKey[:], iv, plain)
	if err != nil {
		return err
	}
	content := append(iv, enc...)
	body, err := json.Marshal(map[string]any{"content": base64.StdEncoding.EncodeToString(content), "keyver": 0})
	if err != nil {
		return err
	}
	res, err := v2Send(APP_BASE, "/crypt/registerkey", &device, nil, body, TIMEOUT)
	if err != nil {
		return err
	}
	payload, err := parseJSON(res.Body)
	if err != nil {
		return err
	}
	dataObj := at(payload, "data")
	if !fcutil.Truthy(at(dataObj, "key")) {
		return errors.New("正文密钥注册失败：响应缺少 key")
	}
	rawKey, err := fcrypto.Base64Decode(fcutil.StrOf(at(dataObj, "key")))
	if err != nil {
		return err
	}
	if len(rawKey) < 16 {
		return errors.New("正文密钥注册失败：key 长度异常")
	}
	key, err := fcrypto.AESCBCDecrypt(sharedKey[:], rawKey[:16], rawKey[16:])
	if err != nil {
		return err
	}
	st.key = key
	st.keyVersion = at(dataObj, "keyver")
	return nil
}

// contentPairs new-signature common query params; order participates in the signature
func contentPairs(device *Device, extra [][2]string) [][2]string {
	profile := profileFromDevice(*device)
	pairs := [][2]string{
		{"iid", device.InstallID},
		{"device_id", device.DeviceID},
		{"ac", "wifi"},
		{"channel", V2Channel},
		{"aid", AID},
		{"app_name", "novelapp"},
		{"cdid", device.CdID},
		{"version_code", strconv.Itoa(V2VersionCode)},
		{"version_name", V2VersionName},
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_type", profile.Model},
		{"device_brand", profile.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(profile.OsAPI)},
		{"os_version", profile.OsVersion},
		{"manifest_version_code", strconv.Itoa(V2VersionCode)},
		{"resolution", profile.Resolution},
		{"dpi", profile.Dpi},
		{"update_version_code", strconv.Itoa(V2VersionCode)},
		{"host_abi", profile.CpuAbi},
		{"dragon_device_type", "phone"},
		{"pv_player", strconv.Itoa(V2VersionCode)},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", "0"},
		{"openudid", device.OpenUDID},
	}
	out := append([][2]string(nil), pairs...)
	for _, e := range extra {
		replaced := false
		for i := range out {
			if out[i][0] == e[0] {
				out[i][1] = e[1]
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, e)
		}
	}
	return out
}

// v2Send new-signature request; body nil means GET
// v2Ver 是"冒充的客户端版本"：签名的版本参数、UA 与查询参数必须一致，
// 服务端按它决定下发什么能力（例如 7.x 才给新版多角色音色）。
type v2Ver struct {
	Name string
	Code string
}

// v2Default 正文/搜索/榜单用的画像（与上游一致）
var v2Default = v2Ver{Name: V2VersionName, Code: strconv.Itoa(V2VersionCode)}

// v2Audio 听书接口用的画像：6.1.7 拿不到升级版多角色音色，7.0.1 起才下发
var v2Audio = v2Ver{Name: "7.0.1.32", Code: "70132"}

func uaFor(code string, profile deviceProfile) string {
	if profile.Model == "" {
		profile = randomDeviceProfile()
	}
	return uaForProfile(code, profile)
}

// patchVersion 把版本号相关的查询参数改成目标画像
func patchVersion(pairs [][2]string, ver v2Ver) [][2]string {
	out := make([][2]string, len(pairs))
	copy(out, pairs)
	for i := range out {
		switch out[i][0] {
		case "version_name", "app_version_minor":
			out[i][1] = ver.Name
		case "version_code", "manifest_version_code", "update_version_code", "pv_player":
			out[i][1] = ver.Code
		}
	}
	return out
}

func v2Send(base, path string, device *Device, extra [][2]string, body []byte, timeout uint64) (*fcutil.Resp, error) {
	return v2SendAs(base, path, device, extra, body, timeout, v2Default)
}

// v2SendAs 同 v2Send，但可以指定客户端画像（默认 v2Default）
func v2SendAs(base, path string, device *Device, extra [][2]string, body []byte, timeout uint64, ver v2Ver) (*fcutil.Resp, error) {
	return v2SendAsCookie(base, path, device, extra, body, timeout, ver, "")
}

// v2SendAsCookie 同 v2SendAs，但允许带登录 Cookie（评论等接口需要）。
func v2SendAsCookie(base, path string, device *Device, extra [][2]string, body []byte, timeout uint64, ver v2Ver, cookie string) (*fcutil.Resp, error) {
	return v2SendAsCookieHeaders(base, path, device, extra, body, timeout, ver, cookie, nil)
}

// v2SendAsCookieHeaders 在 v2SendAsCookie 基础上允许追加/覆盖请求头（如 Accept、Content-Type）。
func v2SendAsCookieHeaders(base, path string, device *Device, extra [][2]string, body []byte, timeout uint64, ver v2Ver, cookie string, headers [][2]string) (*fcutil.Resp, error) {
	pairs := patchVersion(contentPairs(device, extra), ver)
	signed := appsign.Sign(pairs, device.DeviceID, ver.Name, body)
	url := base + path + "?" + signed.Query
	now := nowMs()
	cookieHeader := "store-region=; store-region-src=; install_id=" + device.InstallID + "; ttreq="
	if strings.TrimSpace(cookie) != "" {
		cookieHeader = cookie
	}
	req := fcutil.Get(url).
		Header("User-Agent", uaFor(ver.Code, profileFromDevice(*device))).
		Header("x-ss-dp", AID).
		Header("lc", "101").
		Header("Cookie", cookieHeader).
		Headers(signed.Headers).
		Header("x-reading-request", strconv.FormatInt(int64(now), 10)+"-"+strconv.Itoa(rand.Intn(1<<30))).
		Timeout(timeout)
	for _, h := range headers {
		req = req.Header(h[0], h[1])
	}
	if body != nil {
		req = req.Post(body)
	}
	return req.Send()
}

// buildQuery common query params; extra overrides same-named keys in place
func buildQuery(device Device, extra [][2]string) string {
	deviceType := device.DeviceType
	if deviceType == "" {
		deviceType = "P30"
	}
	deviceBrand := device.DeviceBrand
	if deviceBrand == "" {
		deviceBrand = "realme"
	}
	params := [][2]string{
		{"iid", device.InstallID},
		{"device_id", device.DeviceID},
		{"ac", "wifi"},
		{"channel", "43536163a"},
		{"aid", AID},
		{"app_name", "novelapp"},
		{"version_code", "70132"},
		{"version_name", "7.0.1.32"},
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"os_version", "10"},
		{"device_type", deviceType},
		{"device_brand", deviceBrand},
		{"update_version_code", "70132"},
		{"manifest_version_code", "70132"},
		{"pv_player", "70132"},
	}
	for _, e := range extra {
		replaced := false
		for i := range params {
			if params[i][0] == e[0] {
				params[i][1] = e[1]
				replaced = true
				break
			}
		}
		if !replaced {
			params = append(params, e)
		}
	}
	return fcutil.FormEncode(params)
}
