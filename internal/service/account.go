package service

import (
	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
)

func (s *Service) rememberCurrentDeviceFingerprint(accountID string) {
	if accountID == "" {
		return
	}
	if device, ok := s.api.CurrentDevice(); ok {
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(device))
	}
}

// RememberCurrentAccountFingerprint 在登录弹窗临时清空 Cookie 之前，把主账号当前指纹留档。
func (s *Service) RememberCurrentAccountFingerprint() {
	s.rememberCurrentDeviceFingerprint(account.CurrentAccountID())
}

func (s *Service) accountFingerprintFor(accountID string) (appapi.DeviceProfileInput, error) {
	used := account.OtherAccountFingerprints(accountID)
	existing, ok := account.AccountFingerprint(accountID)
	var current *appapi.DeviceProfileInput
	if ok {
		value := existing
		current = &value
	}
	selected := appapi.UniqueDeviceProfile(current, accountID, used)
	if err := account.SaveAccountFingerprint(accountID, selected); err != nil {
		return appapi.DeviceProfileInput{}, err
	}
	return selected, nil
}

// EnsureCurrentAccountDevice 在启动或恢复登录态时确认设备确实绑定在当前账号；
// 不匹配才重注册，避免普通启动额外消耗一次设备注册。
func (s *Service) EnsureCurrentAccountDevice() error {
	accountID := account.CurrentAccountID()
	if accountID == "" {
		return nil
	}
	device, ok := s.api.CurrentDevice()
	if ok {
		if info, exists := account.AccountByID(accountID); exists && info.DeviceID == device.DeviceID {
			fingerprint := appapi.DeviceProfileInputFromDevice(device)
			_ = account.SaveAccountFingerprint(accountID, fingerprint)
			_ = s.api.SetPreferredProfile(fingerprint)
			return nil
		}
	}
	return s.ActivateCurrentAccountDevice()
}

// ActivateCurrentAccountDevice 按当前账号的专属指纹重新注册设备。
// 注册失败时 preferred/pending 仍保留，后续 ready() 会自动按同一套指纹重试。
func (s *Service) ActivateCurrentAccountDevice() error {
	accountID := account.CurrentAccountID()
	if accountID == "" {
		return nil
	}
	fingerprint, err := s.accountFingerprintFor(accountID)
	if err != nil {
		return err
	}
	if err := s.api.RenewDeviceWithProfile(fingerprint); err != nil {
		return err
	}
	if device, ok := s.api.CurrentDevice(); ok {
		_ = account.BindDevice(accountID, device.DeviceID)
		_ = account.SaveAccountFingerprint(accountID, appapi.DeviceProfileInputFromDevice(device))
	}
	return nil
}

func (s *Service) ListAccounts() []account.AccountInfo {
	return account.ListAccounts()
}

func (s *Service) SwitchAccount(accountID string) (account.AccountInfo, error) {
	if previousID := account.CurrentAccountID(); previousID != "" {
		s.rememberCurrentDeviceFingerprint(previousID)
	}
	info, err := account.SwitchAccount(accountID)
	if err != nil {
		return account.AccountInfo{}, err
	}
	if err := s.ActivateCurrentAccountDevice(); err != nil {
		info.DeviceWarning = err.Error()
	}
	if refreshed, ok := account.AccountByID(accountID); ok {
		refreshed.Current = true
		refreshed.DeviceWarning = info.DeviceWarning
		return refreshed, nil
	}
	return info, nil
}

func (s *Service) RemoveAccount(accountID string) error {
	previousID := account.CurrentAccountID()
	if err := account.RemoveAccount(accountID); err != nil {
		return err
	}
	if account.CurrentAccountID() == "" {
		return nil
	}
	if previousID == account.CurrentAccountID() {
		return s.EnsureCurrentAccountDevice()
	}
	return s.ActivateCurrentAccountDevice()
}
