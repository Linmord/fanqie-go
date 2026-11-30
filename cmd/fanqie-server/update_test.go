package main

import "testing"

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.2", 1},
		{"1.2.2", "1.2.3", -1},
		{"1.2.3", "1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.10.0", "1.9.9", 1},
		{"1.2", "1.2.0", 0},
		{"1.2.0-beta", "1.2.0", 0},
		{"2.0.0", "1.99.99", 1},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// 只验证形状，不打网络：checkUpdate 在无网环境下要如实报错，而不是 panic。
func TestCheckUpdateShapeOrError(t *testing.T) {
	v, err := checkUpdate("1.2.3")
	if err != nil {
		if err.Error() == "" {
			t.Fatal("错误信息不该为空")
		}
		return
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("返回值类型 %T", v)
	}
	for _, k := range []string{"current", "latest", "hasUpdate", "url"} {
		if _, ok := m[k]; !ok {
			t.Errorf("缺少字段 %s", k)
		}
	}
	if m["current"] != "1.2.3" {
		t.Errorf("current = %v", m["current"])
	}
}
