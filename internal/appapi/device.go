package appapi

// 设备注册与 device.json 持久化。对应 appapi.rs 的设备部分（L42-L202、L362-L453）。

import (
	"bytes"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fanqie-go/internal/fcrypto"
	"fanqie-go/internal/fcutil"
)

var androidVersions = []struct {
	Version string
	API     int
}{
	{"9", 29}, {"10", 30}, {"11", 31}, {"12", 32}, {"13", 33}, {"14", 34},
}

var deviceModels = [21]string{
	"RMX1931", "MI8", "Honor10", "P30", "V1921A", "Redmi Note 7", "Redmi K20 Pro", "MI 9", "Mi 10 Pro",
	"SM-G9750", "Pixel 6", "HD1910", "M2011K2C", "LIO-AN00", "VOG-TL00", "PCLM10", "GM1900", "Pixel 7 Pro",
	"Pixel 6a", "SM-N9760", "POCO F1",
}

var deviceBrands = [12]string{
	"realme", "Xiaomi", "Huawei", "OPPO", "vivo", "samsung", "OnePlus", "google", "Redmi", "HONOR", "motorola", "POCO",
}

// randHex k 个随机小写十六进制字符（对应 appapi.rs rand_hex）
func randHex(k int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, k)
	for i := range b {
		b[i] = digits[rand.Intn(16)]
	}
	return string(b)
}

// uuid 随机 UUID v4（对应 appapi.rs uuid）
func uuid() string {
	var b [16]byte
	_, _ = crand.Read(b[:])
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// ipv6UniqueLocal fd 开头的唯一本地 IPv6（对应 appapi.rs ipv6_unique_local）
func ipv6UniqueLocal() string {
	addr := "fd" + randHex(2)
	for i := 0; i < 7; i++ {
		addr += ":" + randHex(4)
	}
	return addr
}

func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

type registerCustom struct {
	HostBit          int `json:"host_bit"`
	DragonDeviceType int `json:"dragon_device_type"`
}

type registerIPv6 struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// registerHeader 字段顺序与 Rust json! 字面量（serde_json preserve_order）一致
type registerHeader struct {
	DisplayName         string         `json:"display_name"`
	Aid                 int            `json:"aid"`
	Channel             string         `json:"channel"`
	Package             string         `json:"package"`
	SdkVersion          string         `json:"sdk_version"`
	SdkTargetVersion    int            `json:"sdk_target_version"`
	GitHash             string         `json:"git_hash"`
	DensityDpi          int            `json:"density_dpi"`
	DisplayDensity      string         `json:"display_density"`
	Resolution          string         `json:"resolution"`
	Language            string         `json:"language"`
	Timezone            int            `json:"timezone"`
	Access              string         `json:"access"`
	NotRequestSender    int            `json:"not_request_sender"`
	Carrier             string         `json:"carrier"`
	MccMnc              string         `json:"mcc_mnc"`
	Region              string         `json:"region"`
	TzName              string         `json:"tz_name"`
	TzOffset            int            `json:"tz_offset"`
	SimRegion           string         `json:"sim_region"`
	SimSerialNumber     []any          `json:"sim_serial_number"`
	OaidMaySupport      bool           `json:"oaid_may_support"`
	DevicePlatform      string         `json:"device_platform"`
	Custom              registerCustom `json:"custom"`
	PreInstalledChannel string         `json:"pre_installed_channel"`
	IsSystemApp         int            `json:"is_system_app"`
	SdkFlavor           string         `json:"sdk_flavor"`
	GuestMode           int            `json:"guest_mode"`
	Os                  string         `json:"os"`
	OsVersion           string         `json:"os_version"`
	OsAPI               int            `json:"os_api"`
	DeviceModel         string         `json:"device_model"`
	DeviceBrand         string         `json:"device_brand"`
	DeviceManufacturer  string         `json:"device_manufacturer"`
	CpuAbi              string         `json:"cpu_abi"`
	ReleaseBuild        string         `json:"release_build"`
	Cdid                string         `json:"cdid"`
	SigHash             string         `json:"sig_hash"`
	Openudid            string         `json:"openudid"`
	Clientudid          string         `json:"clientudid"`
	ReqID               string         `json:"req_id"`
	Rom                 string         `json:"rom"`
	RomVersion          string         `json:"rom_version"`
	ApkFirstInstallTime uint64         `json:"apk_first_install_time"`
	Ipv6List            []registerIPv6 `json:"ipv6_list"`
}

type registerBody struct {
	MagicTag string         `json:"magic_tag"`
	Header   registerHeader `json:"header"`
	GenTime  uint64         `json:"_gen_time"`
}

// buildRegisterBody 组装匿名设备注册请求体（对应 appapi.rs build_register_body）
func buildRegisterBody() registerBody {
	pickOS := androidVersions[rand.Intn(len(androidVersions))]
	brand := deviceBrands[rand.Intn(len(deviceBrands))]
	model := deviceModels[rand.Intn(len(deviceModels))]
	genTime := nowMs()
	romVersion := fmt.Sprintf(
		"coloros__%s.%06d.%08d release-keys",
		strings.ToUpper(randHex(4)),
		rand.Intn(1_000_000),
		rand.Intn(100_000_000),
	)
	return registerBody{
		MagicTag: "ss_app_log",
		Header: registerHeader{
			DisplayName: "番茄免费小说", Aid: 1967, Channel: "43536163a",
			Package: "com.dragon.read", SdkVersion: "3.7.0-rc.25-fanqie-xiaoshuo",
			SdkTargetVersion: 29, GitHash: "711d1a7", DensityDpi: 240,
			DisplayDensity: "hdpi", Resolution: "720x1280", Language: "zh",
			Timezone: 8, Access: "wifi", NotRequestSender: 0,
			Carrier: "CHINA MOBILE", MccMnc: "46000", Region: "CN",
			TzName: "Asia/Shanghai", TzOffset: 28800, SimRegion: "cn",
			SimSerialNumber: []any{}, OaidMaySupport: false,
			DevicePlatform:      "android",
			Custom:              registerCustom{HostBit: 32, DragonDeviceType: 0},
			PreInstalledChannel: "", IsSystemApp: 0, SdkFlavor: "china",
			GuestMode: 0, Os: "Android", OsVersion: pickOS.Version, OsAPI: pickOS.API,
			DeviceModel: model,
			DeviceBrand: brand, DeviceManufacturer: brand, CpuAbi: "arm64-v8a",
			ReleaseBuild: randHex(7), Cdid: uuid(),
			SigHash: "a4a27c2633195374c15651ffc3c4a497", Openudid: randHex(20),
			Clientudid: uuid(), ReqID: uuid(),
			Rom: strings.ToUpper(randHex(14)), RomVersion: romVersion,
			ApkFirstInstallTime: genTime - uint64(rand.Intn(365))*86_400_000,
			Ipv6List: []registerIPv6{
				{Type: "client_anpi", Value: "::1"},
				{Type: "client_anpi", Value: ipv6UniqueLocal()},
				{Type: "client_anpi", Value: ipv6UniqueLocal()},
			},
		},
		GenTime: genTime,
	}
}

// buildQuery 公共查询参数；extra 里与默认同名的键原位覆盖（与原 JS 对象展开顺序一致）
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

// reverseHex 设备号转 16 字节大端十六进制后按字节反转（对应 appapi.rs reverse_hex）
func reverseHex(deviceID string) (string, error) {
	n, ok := new(big.Int).SetString(deviceID, 10)
	if !ok || n.Sign() < 0 || n.BitLen() > 128 { // 对齐 Rust u128 解析的溢出/负数拒绝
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

// deviceCacheFile device.json 的落盘结构（字段顺序与 Rust DeviceCache 一致）
type deviceCacheFile struct {
	Device     Device `json:"device"`
	Key        string `json:"key"`
	KeyVersion any    `json:"key_version"`
	UpdatedAt  uint64 `json:"updated_at"`
}

func cachePath() string { return filepath.Join(fcutil.DataDir(), "device.json") }

// loadCache 读 device.json；设备号或安装号为空视为无缓存（对应 appapi.rs load_cache）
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
	if _, err := dec.Token(); err != io.EOF { // 与 serde from_str 一致：拒绝尾随内容
		return false
	}
	if data.Device.DeviceID == "" || data.Device.InstallID == "" {
		return false
	}
	st.device = &data.Device
	if data.Key != "" {
		if k, err := hex.DecodeString(data.Key); err == nil {
			st.key = k
			st.keyVersion = data.KeyVersion
		}
	}
	return true
}

// saveCache 写 device.json（对应 appapi.rs save_cache）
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

// registerDevice 匿名设备注册（对应 appapi.rs register_device）
func registerDevice(st *appState) (Device, error) {
	body := buildRegisterBody()
	plain, err := json.Marshal(body)
	if err != nil {
		return Device{}, err
	}
	encrypted, err := fcrypto.TTEncrypt(plain)
	if err != nil {
		return Device{}, err
	}
	res, err := fcutil.Get(REGISTER_URL).
		Header("User-Agent", "okhttp/4.10.0").
		Header("Content-Type", "application/octet-stream; tt-data=a").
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
	st.devicesMade++
	return Device{
		DeviceID:    fcutil.StrOf(at(payload, "device_id_str")),
		InstallID:   fcutil.StrOf(at(payload, "install_id_str")),
		DeviceType:  body.Header.DeviceModel,
		DeviceBrand: body.Header.DeviceBrand,
	}, nil
}

// registerKey 注册正文密钥（对应 appapi.rs register_key）
func registerKey(st *appState) error {
	if st.device == nil {
		return errors.New("尚未注册设备")
	}
	device := *st.device
	u := fmt.Sprintf("%s/crypt/registerkey?%s", APP_BASE, buildQuery(device, nil))
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = chars[rand.Intn(len(chars))]
	}
	rh, err := reverseHex(device.DeviceID)
	if err != nil {
		return err
	}
	raw, err := hex.DecodeString(rh)
	if err != nil {
		return err
	}
	enc, err := fcrypto.AESCBCEncrypt(sharedKey[:], iv, raw[:8])
	if err != nil {
		return err
	}
	content := make([]byte, 0, 16+len(enc))
	content = append(content, iv...)
	content = append(content, enc...)
	body, err := json.Marshal(map[string]any{"content": base64.StdEncoding.EncodeToString(content)})
	if err != nil {
		return err
	}
	res, err := fcutil.Get(u).
		Headers(signHeaders(u, body)).
		Header("User-Agent", APP_UA).
		Header("Accept", "*/*").
		Header("Content-Type", "application/json; charset=utf-8").
		Post(body).
		Timeout(TIMEOUT).
		Send()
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
