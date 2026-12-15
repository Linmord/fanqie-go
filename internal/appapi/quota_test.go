package appapi

import (
	"errors"
	"testing"
	"time"
)

// 一次成功响应就该把「连续换设备次数」清零，否则进程跑久了会永久卡在「已达上限」。
func TestMarkSuccessResetsDeviceQuota(t *testing.T) {
	a := &AppApi{}
	a.st.devicesMade = MAX_DEVICES
	a.markSuccess()
	if a.st.devicesMade != 0 {
		t.Fatalf("devicesMade=%d, want 0", a.st.devicesMade)
	}
	// 冷却仍在时不该因为配额被清零就去打网络：先撞冷却，确认逻辑没绕过它
	a.recoverMu.Lock()
	a.lastRecover = time.Now()
	a.recoverMu.Unlock()
	if err := a.recoverDeviceThrottled(); !errors.Is(err, errRecoverCooldown) {
		t.Fatalf("冷却期内应返回 errRecoverCooldown，得到 %v", err)
	}
}
