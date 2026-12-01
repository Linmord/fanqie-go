package dramavid

import "testing"

func TestKeyHex(t *testing.T) {
	// 真实样片（api/fplaytest/model.json 里那一集的 spade_a）
	spade := "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA=="
	want := "2bc9ec34890c1d3b077cac9a072dbf93"
	got, err := KeyHex(spade)
	if err != nil {
		t.Fatalf("KeyHex 报错: %v", err)
	}
	if got != want {
		t.Fatalf("KeyHex = %q，期望 %q", got, want)
	}
}

func TestKeyHexEmpty(t *testing.T) {
	if _, err := KeyHex("  "); err == nil {
		t.Fatal("空 spade_a 应该报错")
	}
}

func TestKeyHexGarbage(t *testing.T) {
	if _, err := KeyHex("abc"); err == nil {
		t.Fatal("坏 base64 应该报错")
	}
}

func TestValidID(t *testing.T) {
	if !ValidID("7709460605186346008") {
		t.Fatal("正常 vid 应通过")
	}
	for _, bad := range []string{"", "../etc/passwd", "abc", "a/b"} {
		if ValidID(bad) {
			t.Fatalf("%q 应该被拒绝", bad)
		}
	}
}
