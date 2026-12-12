package appsign

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestSignMatchesReferenceVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/appsign_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []map[string]any
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	pairs := [][2]string{
		{"iid", "2196144468534816"},
		{"device_id", "2196144468530720"},
		{"aid", "1967"},
		{"cdid", "b99edba5-a4de-42d7-bf85-8c017c557875"},
		{"item_id", "7647057709778387518"},
		{"x y", "中文*~'()!"},
	}
	ent := Entropy{
		EnvLaunch:     107,
		EnvPID:        11234,
		NowSecs:       0,
		MessageRandom: 0x9a3b1c2d,
		Random:        0x12345678,
		PackedRandom:  0xdeadbeef,
		GorgonRandom:  0xbeef,
		HeliosRandom:  0xcafebeef,
	}
	branches := map[uint64]bool{}
	for _, v := range vectors {
		var body []byte
		if b, ok := v["body"].(string); ok && b != "" {
			body = []byte(b)
		}
		now := uint64(v["now"].(float64))
		s := SignWith(pairs, now, "2196144468530720", "6.1.7.32", body, ent)
		if s.Query != v["query"] {
			t.Fatalf("query mismatch (now=%v)", v["now"])
		}
		wantHeaders, _ := v["headers"].(map[string]any)
		for k, w := range wantHeaders {
			ws, _ := w.(string)
			if ws == "" {
				continue
			}
			// 脱敏占位符（{{SECRET_...}}）无法本地复现，跳过。
			if strings.Contains(ws, "{{SECRET_") {
				continue
			}
			// x-medusa 全部脱敏（密钥在上游源码里是占位符），只留尾部可见，跳过断言。
			if k == "x-medusa" {
				continue
			}
			var got string
			found := false
			for _, h := range s.Headers {
				if h[0] == k {
					got = h[1]
					found = true
				}
			}
			if !found || got != ws {
				t.Fatalf("header %s mismatch (now=%v)", k, v["now"])
			}
		}
		branches[uint64(v["branch"].(float64))] = true
	}
	if !branches[0] || !branches[2] {
		t.Fatal("expected branch 0 and 2 both to appear")
	}
}