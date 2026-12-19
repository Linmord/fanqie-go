package appapi

import (
	"bytes"
	"testing"
)

func TestDeviceCachePersistsCurrentAndCredential(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	current := Device{
		DeviceID: "1", InstallID: "i1", CdID: "c1",
		DeviceType: "M1", DeviceBrand: "B1", RegisteredAt: 123,
	}
	st := appState{device: &current, key: []byte{1, 2}, keyVersion: 1}
	saveCache(&st)
	var loaded appState
	if !loadCache(&loaded) {
		t.Fatal("loadCache failed")
	}
	if loaded.device == nil || loaded.device.DeviceID != "1" || loaded.device.RegisteredAt != 123 {
		t.Fatalf("device=%#v", loaded.device)
	}
	if !bytes.Equal(loaded.key, []byte{1, 2}) {
		t.Fatalf("key=%x", loaded.key)
	}
}

func TestDeviceSnapshotAndProfileUpdate(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	current := Device{
		DeviceID: "1", InstallID: "i1", CdID: "c1", OpenUDID: "o1",
		DeviceType: "M1", DeviceBrand: "B1", OsVersion: "14", OsAPI: 34,
		Resolution: "1080*2400", Dpi: "480", Language: "zh-CN", CpuAbi: "arm64-v8a",
	}
	a := New()
	a.st = appState{device: &current, key: []byte{1, 2}, keyVersion: 1}

	snapshot, err := a.DeviceRegistration()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Device.DeviceID != "1" || len(snapshot.Profiles) == 0 ||
		snapshot.AppVersion != "7.3.9.32" || snapshot.AppVersionCode != 73932 {
		t.Fatalf("snapshot=%#v", snapshot)
	}

	updated, err := a.UpdateCurrentDeviceProfile(DeviceProfileInput{
		Brand: "HONOR", Model: "LNA-AL00", OsVersion: "15", OsAPI: 35,
		BuildID: "LNA-15", Resolution: "1200*2652", Dpi: "480",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.DeviceBrand != "HONOR" || updated.DeviceType != "LNA-AL00" || updated.OsAPI != 35 {
		t.Fatalf("updated=%#v", updated)
	}
	var loaded appState
	if !loadCache(&loaded) || loaded.device.DeviceBrand != "HONOR" {
		t.Fatalf("profile not persisted: %#v", loaded.device)
	}
}

func TestSetDeviceIdentityRejectsInvalidInput(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	a := New()
	if _, err := a.SetDeviceIdentity("", "1"); err == nil {
		t.Fatal("empty device id should fail")
	}
	if _, err := a.SetDeviceIdentity("abc", "1"); err == nil {
		t.Fatal("non-numeric device id should fail")
	}
}

func TestLegacyPausesClearedOnLoad(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	now := int64(nowMs() / 1000)
	current := Device{
		DeviceID: "1", InstallID: "i1", CdID: "c1",
		DeviceType: "M1", DeviceBrand: "B1",
		PausedAt: now, PausedReason: legacyEmptyPauseReason,
		V5Used: 35, V5EmptyStreak: 2,
		V5PausedUntil: now + 3600, V5PausedReason: "取流额度已达安全预算，等待自动恢复",
	}
	st := appState{device: &current, key: []byte{1, 2}, keyVersion: 1}
	saveCache(&st)
	var loaded appState
	if !loadCache(&loaded) || loaded.device == nil {
		t.Fatal("loadCache failed")
	}
	d := loaded.device
	if d.PausedAt != 0 || d.PausedReason != "" {
		t.Fatalf("legacy pause should be cleared: %#v", d)
	}
	if d.V5PausedUntil != 0 || d.V5PausedReason != "" || d.V5EmptyStreak != 0 {
		t.Fatalf("stale v5 pause should be cleared: %#v", d)
	}
	var persisted appState
	if !loadCache(&persisted) || persisted.device.PausedAt != 0 || persisted.device.V5PausedUntil != 0 {
		t.Fatalf("cleared pauses should be persisted: %#v", persisted.device)
	}
}

func TestNormalizeProfileInput(t *testing.T) {
	profile, err := normalizeProfileInput(DeviceProfileInput{
		Brand: "Xiaomi", Model: "Test", OsVersion: "15", OsAPI: 35,
		Resolution: "1200*2670", Dpi: "460",
	}, deviceProfiles[0])
	if err != nil {
		t.Fatal(err)
	}
	if profile.Model != "Test" || profile.Language != "zh-CN" || profile.CpuAbi != "arm64-v8a" {
		t.Fatalf("profile = %#v", profile)
	}
}
