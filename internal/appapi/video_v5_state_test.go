package appapi

import (
	"errors"
	"testing"
	"time"
)

func newV5TestAPI(t *testing.T) *AppApi {
	t.Helper()
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	current := Device{
		DeviceID: "1", InstallID: "i1", CdID: "c1",
		DeviceType: "M1", DeviceBrand: "B1",
	}
	a := New()
	a.st = appState{
		device: &current,
		key:    []byte{1, 2}, keyVersion: 1,
	}
	return a
}

func TestV5SuccessDoesNotPauseOrRotate(t *testing.T) {
	a := newV5TestAPI(t)
	for i := 0; i < 100; i++ {
		lease, err := a.acquireV5Lease(nil)
		if err != nil {
			t.Fatalf("acquire %d: %v", i+1, err)
		}
		if lease.deviceID != "1" {
			t.Fatalf("request %d used device %s, want 1", i+1, lease.deviceID)
		}
		a.finishV5Lease(lease, v5OutcomeSuccess)
	}
	if a.st.device.V5Used != 100 || a.st.device.V5Total != 100 {
		t.Fatalf("usage counters not updated: %#v", a.st.device)
	}
	if a.st.device.V5PausedUntil != 0 || a.st.device.V5PausedReason != "" {
		t.Fatalf("success must not pause v5 without a soft budget: %#v", a.st.device)
	}
	if _, err := a.reserveV5Lease(nil); err != nil {
		t.Fatalf("same device should stay reusable after success: %v", err)
	}
}

func TestV5EmptyCoolsV5AndRequiresFreshDevice(t *testing.T) {
	a := newV5TestAPI(t)
	lease, err := a.acquireV5Lease(nil)
	if err != nil {
		t.Fatal(err)
	}
	if lease.deviceID != "1" {
		t.Fatalf("used device %s, want current device 1", lease.deviceID)
	}
	a.finishV5Lease(lease, v5OutcomeEmpty)
	if a.st.device.PausedAt != 0 {
		t.Fatalf("v5 empty must not pause whole device: %#v", a.st.device)
	}
	if a.st.device.V5PausedUntil == 0 || a.st.device.V5EmptyStreak != 1 || a.st.device.V5LastEmptyAt == 0 {
		t.Fatalf("first empty should cool v5 immediately: %#v", a.st.device)
	}
	if _, err := a.reserveV5Lease(nil); !errors.Is(err, errV5NoDevice) {
		t.Fatalf("empty device must not be reused, got %v", err)
	}
}

func TestPerDeviceThrottleDoesNotSerializeDifferentDevices(t *testing.T) {
	old := INTERVAL
	INTERVAL = 250 * time.Millisecond
	defer func() { INTERVAL = old }()

	a := New()
	start := time.Now()
	a.throttle("1")
	a.throttle("2")
	if fast := time.Since(start); fast >= 150*time.Millisecond {
		t.Fatalf("different devices were serialized: %v", fast)
	}
	waitStart := time.Now()
	a.throttle("1")
	if waited := time.Since(waitStart); waited < 150*time.Millisecond {
		t.Fatalf("same device did not wait: %v", waited)
	}
}
