package appapi

import "testing"

func TestMarkSuccessResetsRenewQuota(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	a := &AppApi{devicesMade: MAX_DEVICES}
	a.markSuccess()
	if a.devicesMade != 0 {
		t.Fatalf("devicesMade=%d, want 0", a.devicesMade)
	}
}
