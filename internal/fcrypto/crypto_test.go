package fcrypto

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("读夹具失败: %v", err)
	}
	return strings.TrimSpace(string(b))
}

func TestSM3StandardVector(t *testing.T) {
	sum := SM3([]byte("abc"))
	got := hex.EncodeToString(sum[:])
	want := "66c7f0f462eeedd9d1f2d46bdc10e4e24167c4875cf2f7a2297da02b8f4ba8e0"
	if got != want {
		t.Fatalf("sm3(abc) = %s, want %s", got, want)
	}
}

// 期望值由原 Node 实现在同样的固定随机数和时间下算出（与 Rust 版共享同一组夹具）
func TestSignFixtures(t *testing.T) {
	url := "https://reading.snssdk.com/reading/crypt/registerkey?iid=1&device_id=7000000000000000001&version_name=7.0.1.32&aid=1967"
	body := []byte(`{"content":"abc"}`)
	h, err := SignRequestWith(url, body, 1700000000123, 123456789, [4]byte{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) string {
		for _, hdr := range h {
			if hdr.Name == name {
				return hdr.Value
			}
		}
		t.Fatalf("缺少请求头 %s", name)
		return ""
	}
	if got, want := get("x-argus"), fixture(t, "argus.txt"); got != want {
		t.Fatalf("x-argus 与夹具不一致:\n got  %s\n want %s", got, want)
	}
	if got, want := get("x-ladon"), fixture(t, "ladon.txt"); got != want {
		t.Fatalf("x-ladon 与夹具不一致:\n got  %s\n want %s", got, want)
	}
	if got, want := get("X-SS-STUB"), MD5Hex(body); got != want {
		t.Fatalf("X-SS-STUB = %s, want %s", got, want)
	}
}

func TestTTEncryptSmoke(t *testing.T) {
	out, err := TTEncrypt([]byte("hello fanqie"))
	if err != nil {
		t.Fatalf("TTEncrypt: %v", err)
	}
	prefix := []byte{116, 99, 5, 16, 0, 0}
	for i, b := range prefix {
		if out[i] != b {
			t.Fatalf("前缀字节 %d = %d, want %d", i, out[i], b)
		}
	}
	if len(out) <= 6+32 {
		t.Fatalf("密文长度异常: %d", len(out))
	}
}

func TestAESRoundtrip(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	data := []byte("番茄小说 fanqie novel 加密测试")
	enc, err := AESCBCEncrypt(key, iv, data)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := AESCBCDecrypt(key, iv, enc)
	if err != nil {
		t.Fatal(err)
	}
	if string(dec) != string(data) {
		t.Fatalf("往返不一致: %q", string(dec))
	}
}
