package appapi

import (
	"errors"
	"strings"
	"testing"
)

func TestWithEmptyRecoveryPassesThroughOtherErrors(t *testing.T) {
	a := &AppApi{}
	want := errors.New("APP 接口错误 101121：短剧不存在")
	_, err := a.withEmptyRecovery(func() (string, error) { return "", want })
	if !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

func TestWithEmptyRecoveryStopsAtRenewQuota(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	a := &AppApi{devicesMade: MAX_DEVICES}
	calls := 0
	_, err := a.withEmptyRecovery(func() (string, error) {
		calls++
		return "", errEmptyBody
	})
	if err == nil || !strings.Contains(err.Error(), "自动注册新设备失败") {
		t.Fatalf("err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d, want 1", calls)
	}
}
