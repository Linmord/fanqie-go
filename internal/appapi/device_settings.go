package appapi

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

type DeviceProfileInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Brand      string `json:"brand"`
	Model      string `json:"model"`
	OsVersion  string `json:"osVersion"`
	OsAPI      int    `json:"osApi"`
	BuildID    string `json:"buildId"`
	Resolution string `json:"resolution"`
	Dpi        string `json:"dpi"`
	Language   string `json:"language"`
	CpuAbi     string `json:"cpuAbi"`
}

type DeviceProfileInput struct {
	Brand      string `json:"brand"`
	Model      string `json:"model"`
	OsVersion  string `json:"osVersion"`
	OsAPI      int    `json:"osApi"`
	BuildID    string `json:"buildId"`
	Resolution string `json:"resolution"`
	Dpi        string `json:"dpi"`
	Language   string `json:"language"`
	CpuAbi     string `json:"cpuAbi"`
}

type DeviceSnapshot struct {
	Device         Device              `json:"device"`
	Profiles       []DeviceProfileInfo `json:"profiles"`
	AppVersion     string              `json:"appVersion"`
	AppVersionCode int                 `json:"appVersionCode"`
}

func DeviceProfiles() []DeviceProfileInfo {
	out := make([]DeviceProfileInfo, 0, len(deviceProfiles))
	for _, profile := range deviceProfiles {
		out = append(out, DeviceProfileInfo{
			ID: profile.ID, Name: profile.Name, Brand: profile.Brand, Model: profile.Model,
			OsVersion: profile.OsVersion, OsAPI: profile.OsAPI, BuildID: profile.BuildID,
			Resolution: profile.Resolution, Dpi: profile.Dpi,
			Language: profile.Language, CpuAbi: profile.CpuAbi,
		})
	}
	return out
}

func DeviceProfileInputFromDevice(device Device) DeviceProfileInput {
	return DeviceProfileInput{
		Brand:      device.DeviceBrand,
		Model:      device.DeviceType,
		OsVersion:  device.OsVersion,
		OsAPI:      device.OsAPI,
		BuildID:    device.BuildID,
		Resolution: device.Resolution,
		Dpi:        device.Dpi,
		Language:   device.Language,
		CpuAbi:     device.CpuAbi,
	}
}

func (a *AppApi) CurrentDevice() (Device, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	if a.st.device == nil {
		return Device{}, false
	}
	return *a.st.device, true
}

func (a *AppApi) DeviceRegistration() (DeviceSnapshot, error) {
	if _, err := a.ready(); err != nil {
		return DeviceSnapshot{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.device == nil {
		return DeviceSnapshot{}, errors.New("尚未注册设备")
	}
	return DeviceSnapshot{
		Device:         *a.st.device,
		Profiles:       DeviceProfiles(),
		AppVersion:     V2VersionName,
		AppVersionCode: V2VersionCode,
	}, nil
}

func (a *AppApi) UpdateCurrentDeviceProfile(input DeviceProfileInput) (Device, error) {
	a.regenMu.Lock()
	defer a.regenMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	if a.st.device == nil {
		return Device{}, errors.New("尚未注册设备")
	}
	profile, err := normalizeProfileInput(input, profileFromDevice(*a.st.device))
	if err != nil {
		return Device{}, err
	}
	device := *a.st.device
	applyProfileToDevice(&device, profile)
	a.st.device = &device
	a.preferredProfile = &profile
	saveCache(&a.st)
	return device, nil
}

func (a *AppApi) SetPreferredProfile(input DeviceProfileInput) error {
	profile, err := normalizeProfileInput(input, deviceProfiles[0])
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.preferredProfile = &profile
	a.mu.Unlock()
	return nil
}

func (a *AppApi) RenewDeviceWithProfile(input DeviceProfileInput) error {
	profile, err := normalizeProfileInput(input, deviceProfiles[0])
	if err != nil {
		return err
	}
	a.regenMu.Lock()
	defer a.regenMu.Unlock()
	a.mu.Lock()
	a.preferredProfile = &profile
	a.pendingReplace = true
	a.mu.Unlock()
	return a.replaceDeviceLocked(&profile, "", true)
}

func validNumericIdentity(value string) bool {
	if value == "" {
		return false
	}
	n, ok := new(big.Int).SetString(value, 10)
	return ok && n.Sign() > 0
}

func (a *AppApi) SetDeviceIdentity(deviceID, installID string) (Device, error) {
	deviceID = strings.TrimSpace(deviceID)
	installID = strings.TrimSpace(installID)
	if !validNumericIdentity(deviceID) || !validNumericIdentity(installID) {
		return Device{}, errors.New("设备 id 和 iid 必须是正整数")
	}
	a.regenMu.Lock()
	defer a.regenMu.Unlock()
	a.mu.Lock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	var device Device
	if a.st.device != nil {
		device = *a.st.device
	} else {
		applyProfileToDevice(&device, randomDeviceProfile())
	}
	if device.CdID == "" {
		device.CdID = uuid()
	}
	if device.OpenUDID == "" {
		device.OpenUDID = randHex(16)
	}
	profile := profileFromDevice(device)
	device.DeviceID = deviceID
	device.InstallID = installID
	device.RegisteredAt = int64(nowMs() / 1000)
	device.ManualIdentity = true
	device.PausedAt = 0
	device.PausedReason = ""
	device.V5Used = 0
	device.V5Total = 0
	device.V5PausedUntil = 0
	device.V5PausedReason = ""
	device.V5DisabledAt = 0
	device.V5LastSuccessAt = 0
	device.V5LastEmptyAt = 0
	device.V5EmptyStreak = 0
	device.ReplacedAt = 0
	device.PreviousDeviceID = ""
	device.ReplaceReason = ""
	a.mu.Unlock()

	temp := appState{device: &device}
	if err := registerKey(&temp); err != nil {
		return Device{}, fmt.Errorf("设备身份校验失败（正文密钥注册失败）: %w", err)
	}
	a.mu.Lock()
	a.st.device = &device
	a.st.key = temp.key
	a.st.keyVersion = temp.keyVersion
	a.preferredProfile = &profile
	a.pendingReplace = false
	a.devicesMade = 0
	saveCache(&a.st)
	handler := a.deviceBound
	a.mu.Unlock()
	if handler != nil {
		handler(device)
	}
	return device, nil
}

func normalizeProfileInput(input DeviceProfileInput, fallback deviceProfile) (deviceProfile, error) {
	profile := fallback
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
	if profile.Brand == "" || profile.Model == "" {
		return deviceProfile{}, errors.New("设备品牌和型号不能为空")
	}
	if profile.OsVersion == "" || profile.OsAPI <= 0 || profile.OsAPI > 100 {
		return deviceProfile{}, errors.New("Android 版本或 API 级别无效")
	}
	if profile.Resolution == "" || profile.Dpi == "" {
		return deviceProfile{}, errors.New("分辨率和 DPI 不能为空")
	}
	if profile.Language == "" {
		profile.Language = "zh-CN"
	}
	if profile.CpuAbi == "" {
		profile.CpuAbi = "arm64-v8a"
	}
	return profile, nil
}

func applyProfileToDevice(device *Device, profile deviceProfile) {
	device.DeviceBrand = profile.Brand
	device.DeviceType = profile.Model
	device.OsVersion = profile.OsVersion
	device.OsAPI = profile.OsAPI
	device.BuildID = profile.BuildID
	device.Resolution = profile.Resolution
	device.Dpi = profile.Dpi
	device.Language = profile.Language
	device.CpuAbi = profile.CpuAbi
}
