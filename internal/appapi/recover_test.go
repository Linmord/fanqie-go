package appapi

import (
	"errors"
	"testing"
	"time"
)

func TestWithEmptyRecoveryRetriesSameDeviceFirst(t *testing.T) {
	oldRetry := emptyRetryDelay
	emptyRetryDelay = 0
	defer func() { emptyRetryDelay = oldRetry }()

	calls := 0
	a := &AppApi{}
	got, err := a.withEmptyRecovery(func() (string, error) {
		calls++
		if calls < 2 {
			return "", errEmptyBody
		}
		return "ok", nil
	})
	if err != nil || got != "ok" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d, want 2（限流场景不应换设备）", calls)
	}
	if a.st.device != nil {
		t.Fatal("不该注册新设备")
	}
}

func TestWithEmptyRecoveryPassesThroughOtherErrors(t *testing.T) {
	a := &AppApi{}
	want := errors.New("APP 接口错误 101121：短剧不存在")
	_, err := a.withEmptyRecovery(func() (string, error) { return "", want })
	if !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

func TestRecoverDeviceThrottledCooldown(t *testing.T) {
	a := &AppApi{}
	a.lastRecover = time.Now()
	if err := a.recoverDeviceThrottled(); !errors.Is(err, errRecoverCooldown) {
		t.Fatalf("冷却期内应返回 errRecoverCooldown，得到 %v", err)
	}
}
