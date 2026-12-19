package appapi

import (
	"errors"
	"time"
)

const (
	v5EmptyCooldown = 30 * time.Minute
	v5MaxAttempts   = 3
)

const legacyEmptyPauseReason = "接口返回空响应（疑似失效）"

type v5Lease struct {
	deviceID string
	ready    Ready
}

type v5Outcome int

const (
	v5OutcomeAbort v5Outcome = iota
	v5OutcomeSuccess
	v5OutcomeEmpty
)

var (
	errV5NoDevice = errors.New("当前设备取流不可用")
)

func v5ReservationAllowed(d Device, now int64) bool {
	return !d.paused() && d.V5DisabledAt == 0 && d.V5PausedUntil <= now
}

// migrateLegacyV5Pauses 清理旧版整机暂停和旧版软预算留下的暂停标记。
// 现在设备只在取流实际返回空响应后才更换，旧暂停不应让升级后的当前设备直接失效。
func migrateLegacyV5Pauses(st *appState) bool {
	if st.device == nil {
		return false
	}
	d := st.device
	changed := false
	if d.PausedAt != 0 && d.PausedReason == legacyEmptyPauseReason {
		d.PausedAt = 0
		d.PausedReason = ""
		changed = true
	}
	if d.V5PausedUntil != 0 || d.V5PausedReason != "" {
		if d.V5LastEmptyAt == 0 {
			d.V5EmptyStreak = 0
		}
		d.V5PausedUntil = 0
		d.V5PausedReason = ""
		changed = true
	}
	return changed
}

func mutateDeviceState(st *appState, deviceID string, mutate func(*Device) bool) bool {
	return st.device != nil && st.device.DeviceID == deviceID && mutate(st.device)
}

func (a *AppApi) v5LeaseForCurrentLocked(now int64, skip map[string]bool) (v5Lease, bool) {
	if a.st.device == nil || len(a.st.key) == 0 {
		return v5Lease{}, false
	}
	d := a.st.device
	if skip[d.DeviceID] || !v5ReservationAllowed(*d, now) {
		return v5Lease{}, false
	}
	return v5Lease{
		deviceID: d.DeviceID,
		ready: Ready{
			Device: *d,
			Key:    append([]byte(nil), a.st.key...),
		},
	}, true
}

func (a *AppApi) reserveV5Lease(skip map[string]bool) (v5Lease, error) {
	now := time.Now().Unix()
	a.mu.Lock()
	if a.st.device == nil {
		loadCache(&a.st)
	}
	if lease, ok := a.v5LeaseForCurrentLocked(now, skip); ok {
		a.mu.Unlock()
		return lease, nil
	}
	a.mu.Unlock()
	return v5Lease{}, errV5NoDevice
}

func (a *AppApi) acquireV5Lease(skip map[string]bool) (v5Lease, error) {
	if lease, err := a.reserveV5Lease(skip); err == nil {
		return lease, nil
	} else if !errors.Is(err, errV5NoDevice) {
		return v5Lease{}, err
	}
	if err := a.recoverDevice(); err != nil {
		return v5Lease{}, err
	}
	lease, err := a.reserveV5Lease(skip)
	if err != nil {
		return v5Lease{}, err
	}
	return lease, nil
}

func (a *AppApi) finishV5Lease(lease v5Lease, outcome v5Outcome) {
	now := time.Now().Unix()
	success := false
	a.mu.Lock()
	changed := mutateDeviceState(&a.st, lease.deviceID, func(d *Device) bool {
		if outcome == v5OutcomeAbort {
			return false
		}
		d.V5Used++
		d.V5Total++
		if outcome == v5OutcomeEmpty {
			d.V5LastEmptyAt = now
			d.V5EmptyStreak++
			d.V5PausedUntil = now + int64(v5EmptyCooldown/time.Second)
			d.V5PausedReason = "取流接口返回空响应（额度可能已耗尽）"
			return true
		}
		d.V5LastSuccessAt = now
		d.V5EmptyStreak = 0
		d.V5PausedUntil = 0
		d.V5PausedReason = ""
		success = true
		return true
	})
	if changed {
		saveCache(&a.st)
	}
	a.mu.Unlock()
	if success {
		a.markSuccess()
	}
}
