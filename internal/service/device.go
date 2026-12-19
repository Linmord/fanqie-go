package service

import (
	"errors"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
)

func (s *Service) DeviceRegistration() (appapi.DeviceSnapshot, error) {
	return s.api.DeviceRegistration()
}

func (s *Service) RenewDevice() (appapi.DeviceSnapshot, error) {
	if err := s.api.RenewDevice(); err != nil {
		return appapi.DeviceSnapshot{}, err
	}
	snapshot, err := s.api.DeviceRegistration()
	if err != nil {
		return appapi.DeviceSnapshot{}, err
	}
	if accountID := account.CurrentAccountID(); accountID != "" {
		_ = account.BindDevice(accountID, snapshot.Device.DeviceID)
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(snapshot.Device))
	}
	return snapshot, nil
}

func (s *Service) UpdateCurrentDeviceProfile(input appapi.DeviceProfileInput) (appapi.Device, error) {
	var fallback appapi.DeviceProfileInput
	if current, ok := s.api.CurrentDevice(); ok {
		fallback = appapi.DeviceProfileInputFromDevice(current)
	}
	fingerprint, err := appapi.NormalizeDeviceProfileInput(input, fallback)
	if err != nil {
		return appapi.Device{}, err
	}
	accountID := account.CurrentAccountID()
	if accountID != "" {
		key := appapi.DeviceProfileKey(fingerprint)
		for _, other := range account.OtherAccountFingerprints(accountID) {
			if appapi.DeviceProfileKey(other) == key {
				return appapi.Device{}, errors.New("这组设备指纹已被其他账号使用，请调整品牌、型号、分辨率或构建号")
			}
		}
	}
	device, err := s.api.UpdateCurrentDeviceProfile(fingerprint)
	if err != nil {
		return appapi.Device{}, err
	}
	if accountID != "" {
		_ = account.BindDevice(accountID, device.DeviceID)
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(device))
	}
	return device, nil
}

func (s *Service) SetDeviceIdentity(deviceID, installID string) (appapi.Device, error) {
	device, err := s.api.SetDeviceIdentity(deviceID, installID)
	if err != nil {
		return appapi.Device{}, err
	}
	if accountID := account.CurrentAccountID(); accountID != "" {
		_ = account.BindDevice(accountID, device.DeviceID)
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(device))
	}
	return device, nil
}
