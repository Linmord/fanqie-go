package appapi

import (
	"fmt"
	"hash/fnv"
	"math/rand"
	"strconv"
	"strings"
)

type deviceProfile struct {
	ID         string
	Name       string
	Brand      string
	Model      string
	OsVersion  string
	OsAPI      int
	BuildID    string
	Resolution string
	Dpi        string
	Language   string
	CpuAbi     string
}

// 只保留实测能下发书城「漫画」tab、且不是机主手机（Redmi 23054RA19C）的画像。
var deviceProfiles = []deviceProfile{
	{ID: "xiaomi-23127pn0cc", Name: "Xiaomi 14 Pro · 澎湃 1", Brand: "Xiaomi", Model: "23127PN0CC", OsVersion: "14", OsAPI: 34, BuildID: "UKQ1.230804.001", Resolution: "1200*2670", Dpi: "460", Language: "zh-CN", CpuAbi: "arm64-v8a"},
	{ID: "vivo-v2218a", Name: "vivo X90 · OriginOS 4", Brand: "vivo", Model: "V2218A", OsVersion: "14", OsAPI: 34, BuildID: "PD2230F_EX_A_14.2.8.2", Resolution: "1080*2400", Dpi: "480", Language: "zh-CN", CpuAbi: "arm64-v8a"},
	{ID: "oppo-cph2573", Name: "OPPO Find X7 · ColorOS 14", Brand: "OPPO", Model: "CPH2573", OsVersion: "14", OsAPI: 34, BuildID: "CPH2573_14.0.1.20240115", Resolution: "1080*2412", Dpi: "480", Language: "zh-CN", CpuAbi: "arm64-v8a"},
	{ID: "honor-lna-al00", Name: "HONOR Magic7 · MagicOS 9", Brand: "HONOR", Model: "LNA-AL00", OsVersion: "15", OsAPI: 35, BuildID: "LNA-AL00_15.0.0.203", Resolution: "1200*2652", Dpi: "480", Language: "zh-CN", CpuAbi: "arm64-v8a"},
}

// 超过四台设备时，在同一机型下换分辨率/DPI/构建号，避免多个账号共用同一组指纹。
var profileDisplayVariants = [][]struct {
	Resolution string
	Dpi        string
}{
	{{Resolution: "1440*3200", Dpi: "500"}, {Resolution: "1200*2670", Dpi: "440"}},
	{{Resolution: "1260*2800", Dpi: "440"}, {Resolution: "1080*2400", Dpi: "520"}},
	{{Resolution: "1264*2780", Dpi: "450"}, {Resolution: "1080*2412", Dpi: "520"}},
	{{Resolution: "1280*2800", Dpi: "520"}, {Resolution: "1200*2652", Dpi: "440"}},
}

func randomDeviceProfile() deviceProfile {
	return deviceProfiles[rand.Intn(len(deviceProfiles))]
}

func findDeviceProfile(id string) (deviceProfile, bool) {
	for _, profile := range deviceProfiles {
		if profile.ID == id {
			return profile, true
		}
	}
	return deviceProfile{}, false
}

func profileFromDevice(device Device) deviceProfile {
	profile := deviceProfiles[0]
	for _, candidate := range deviceProfiles {
		if candidate.Brand == device.DeviceBrand && candidate.Model == device.DeviceType {
			profile = candidate
			break
		}
	}
	if device.DeviceBrand != "" {
		profile.Brand = device.DeviceBrand
	}
	if device.DeviceType != "" {
		profile.Model = device.DeviceType
	}
	if device.OsVersion != "" {
		profile.OsVersion = device.OsVersion
	}
	if device.OsAPI != 0 {
		profile.OsAPI = device.OsAPI
	}
	if device.BuildID != "" {
		profile.BuildID = device.BuildID
	}
	if device.Resolution != "" {
		profile.Resolution = device.Resolution
	}
	if device.Dpi != "" {
		profile.Dpi = device.Dpi
	}
	if device.Language != "" {
		profile.Language = device.Language
	}
	if device.CpuAbi != "" {
		profile.CpuAbi = device.CpuAbi
	}
	return profile
}

func uaForProfile(code string, profile deviceProfile) string {
	return "com.dragon.read/" + code + " (Linux; U; Android " + profile.OsVersion +
		"; " + profile.Language + "; " + profile.Model + "; Build/" + profile.BuildID +
		"; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)"
}

func profileInputFromProfile(profile deviceProfile) DeviceProfileInput {
	return DeviceProfileInput{
		Brand:      profile.Brand,
		Model:      profile.Model,
		OsVersion:  profile.OsVersion,
		OsAPI:      profile.OsAPI,
		BuildID:    profile.BuildID,
		Resolution: profile.Resolution,
		Dpi:        profile.Dpi,
		Language:   profile.Language,
		CpuAbi:     profile.CpuAbi,
	}
}

func profileFromInput(input DeviceProfileInput, base deviceProfile) deviceProfile {
	profile := base
	if value := strings.TrimSpace(input.Brand); value != "" {
		profile.Brand = value
	}
	if value := strings.TrimSpace(input.Model); value != "" {
		profile.Model = value
	}
	if value := strings.TrimSpace(input.OsVersion); value != "" {
		profile.OsVersion = value
	}
	if input.OsAPI > 0 {
		profile.OsAPI = input.OsAPI
	}
	if value := strings.TrimSpace(input.BuildID); value != "" {
		profile.BuildID = value
	}
	if value := strings.TrimSpace(input.Resolution); value != "" {
		profile.Resolution = value
	}
	if value := strings.TrimSpace(input.Dpi); value != "" {
		profile.Dpi = value
	}
	if value := strings.TrimSpace(input.Language); value != "" {
		profile.Language = value
	}
	if value := strings.TrimSpace(input.CpuAbi); value != "" {
		profile.CpuAbi = value
	}
	return profile
}

func normalizedProfileInput(input DeviceProfileInput) DeviceProfileInput {
	return DeviceProfileInput{
		Brand:      strings.TrimSpace(input.Brand),
		Model:      strings.TrimSpace(input.Model),
		OsVersion:  strings.TrimSpace(input.OsVersion),
		OsAPI:      input.OsAPI,
		BuildID:    strings.TrimSpace(input.BuildID),
		Resolution: strings.TrimSpace(input.Resolution),
		Dpi:        strings.TrimSpace(input.Dpi),
		Language:   strings.TrimSpace(input.Language),
		CpuAbi:     strings.TrimSpace(input.CpuAbi),
	}
}

// DeviceProfileKey 归一化一组指纹参数，用于账号之间的去重比较。
func DeviceProfileKey(input DeviceProfileInput) string {
	profile := normalizedProfileInput(input)
	if profile.Language == "" {
		profile.Language = "zh-CN"
	}
	if profile.CpuAbi == "" {
		profile.CpuAbi = "arm64-v8a"
	}
	return strings.ToLower(strings.Join([]string{
		profile.Brand, profile.Model, profile.OsVersion,
		strconv.Itoa(profile.OsAPI), profile.BuildID,
		profile.Resolution, profile.Dpi, profile.Language, profile.CpuAbi,
	}, "|"))
}

func validProfileInput(input DeviceProfileInput) bool {
	return input.Brand != "" && input.Model != "" && input.OsVersion != "" &&
		input.OsAPI > 0 && input.OsAPI <= 100 && input.Resolution != "" && input.Dpi != ""
}

// NormalizeDeviceProfileInput 用 fallback 补齐空字段，再按设备注册约束校验。
func NormalizeDeviceProfileInput(input, fallback DeviceProfileInput) (DeviceProfileInput, error) {
	base := profileFromInput(fallback, deviceProfiles[0])
	profile, err := normalizeProfileInput(input, base)
	if err != nil {
		return DeviceProfileInput{}, err
	}
	return profileInputFromProfile(profile), nil
}

// UniqueDeviceProfile 保留可用且不冲突的现有指纹；缺失或冲突时分配一个未占用的指纹。
// 预设画像用完会在同机型下派生不同的分辨率、DPI 与构建号，保证每个账号都不同。
func UniqueDeviceProfile(input *DeviceProfileInput, seed string, used []DeviceProfileInput) DeviceProfileInput {
	usedKeys := make(map[string]bool, len(used))
	for _, item := range used {
		usedKeys[DeviceProfileKey(item)] = true
	}
	if input != nil {
		candidate := normalizedProfileInput(*input)
		if validProfileInput(candidate) {
			if candidate.Language == "" {
				candidate.Language = "zh-CN"
			}
			if candidate.CpuAbi == "" {
				candidate.CpuAbi = "arm64-v8a"
			}
			if !usedKeys[DeviceProfileKey(candidate)] {
				return candidate
			}
		}
	}
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(seed))
	start := int(hasher.Sum32() % uint32(len(deviceProfiles)))
	for offset := range deviceProfiles {
		candidate := profileInputFromProfile(deviceProfiles[(start+offset)%len(deviceProfiles)])
		if !usedKeys[DeviceProfileKey(candidate)] {
			return candidate
		}
	}
	shortSeed := fmt.Sprintf("%04x", hasher.Sum32()&0xffff)
	for variant := 0; ; variant++ {
		index := (start + variant) % len(deviceProfiles)
		base := deviceProfiles[index]
		profile := base
		display := profileDisplayVariants[index][(variant/len(deviceProfiles))%len(profileDisplayVariants[index])]
		profile.Resolution = display.Resolution
		profile.Dpi = display.Dpi
		profile.BuildID = fmt.Sprintf("%s.%s.%d", base.BuildID, shortSeed, variant)
		candidate := profileInputFromProfile(profile)
		if !usedKeys[DeviceProfileKey(candidate)] {
			return candidate
		}
	}
}
