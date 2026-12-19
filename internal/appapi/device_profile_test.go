package appapi

import (
	"strings"
	"testing"
)

func TestProfileFromDeviceRoundTrip(t *testing.T) {
	profile := deviceProfiles[1]
	device := Device{
		DeviceBrand: profile.Brand,
		DeviceType:  profile.Model,
		OsVersion:   profile.OsVersion,
		OsAPI:       profile.OsAPI,
		BuildID:     profile.BuildID,
		Resolution:  profile.Resolution,
		Dpi:         profile.Dpi,
		Language:    profile.Language,
		CpuAbi:      profile.CpuAbi,
	}
	got := profileFromDevice(device)
	if got != profile {
		t.Fatalf("profile round-trip mismatch: got %+v want %+v", got, profile)
	}
}

func TestProfilesAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, profile := range deviceProfiles {
		key := profile.Brand + "/" + profile.Model
		if seen[key] {
			t.Fatalf("duplicate profile: %s", key)
		}
		seen[key] = true
	}
}

func TestUniqueDeviceProfileAvoidsExistingAccounts(t *testing.T) {
	used := make([]DeviceProfileInput, 0, 8)
	seen := map[string]bool{}
	for _, accountID := range []string{"account-a", "account-b", "account-c", "account-d", "account-e", "account-f"} {
		Input := UniqueDeviceProfile(nil, accountID, used)
		key := DeviceProfileKey(Input)
		if seen[key] {
			t.Fatalf("%s reused fingerprint %q", accountID, key)
		}
		seen[key] = true
		used = append(used, Input)
	}
	// 第五、第六个账号开始在同一机型下派生不同分辨率、DPI 与构建号。
	if len(used) >= 6 && used[4].BuildID == used[5].BuildID {
		t.Fatalf("derived build ids should also differ: %+v %+v", used[4], used[5])
	}
}

func TestUniqueDeviceProfileKeepsCustomAndReplacesConflict(t *testing.T) {
	existing := DeviceProfileInput{
		Brand: "Xiaomi", Model: "23127PN0CC", OsVersion: "15", OsAPI: 35,
		BuildID: "CUSTOM-BUILD", Resolution: "1200*2670", Dpi: "460",
		Language: "zh-CN", CpuAbi: "arm64-v8a",
	}
	kept := UniqueDeviceProfile(&existing, "account-x", nil)
	if DeviceProfileKey(kept) != DeviceProfileKey(existing) {
		t.Fatalf("custom profile changed unexpectedly: %+v", kept)
	}
	replaced := UniqueDeviceProfile(&existing, "account-y", []DeviceProfileInput{existing})
	if DeviceProfileKey(replaced) == DeviceProfileKey(existing) {
		t.Fatalf("conflicting profile was not replaced: %+v", replaced)
	}
	if strings.TrimSpace(replaced.Brand) == "" || strings.TrimSpace(replaced.BuildID) == "" {
		t.Fatalf("replacement profile incomplete: %+v", replaced)
	}
}

func TestDeviceProfileKeyNormalizesWhitespaceAndCase(t *testing.T) {
	base := profileInputFromProfile(deviceProfiles[0])
	spaced := base
	spaced.Brand = "  xiaomi "
	spaced.Model = base.Model + " "
	if DeviceProfileKey(base) != DeviceProfileKey(spaced) {
		t.Fatalf("keys should normalize case and surrounding whitespace: %q vs %q",
			DeviceProfileKey(base), DeviceProfileKey(spaced))
	}
}
