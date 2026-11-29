package fcutil

import (
	"encoding/json"
	"testing"
)

func num(s string) json.Number { return json.Number(s) }

func TestTruthy(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{nil, false}, {false, false}, {num("0"), false}, {num("0.0"), false},
		{"", false}, {num("1"), true}, {num("-1"), true}, {true, true},
		{"x", true}, {map[string]any{}, true}, {[]any{}, true},
	}
	for _, c := range cases {
		if got := Truthy(c.in); got != c.want {
			t.Fatalf("Truthy(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestNum(t *testing.T) {
	if got := Num(num("3.5")); got != 3.5 {
		t.Fatalf("Num(3.5) = %v", got)
	}
	if got := Num("  12  "); got != 12 {
		t.Fatalf("Num(space12) = %v", got)
	}
	if got := Num("abc"); got != 0 {
		t.Fatalf("Num(abc) = %v", got)
	}
	if got := Num(nil); got != 0 {
		t.Fatalf("Num(nil) = %v", got)
	}
	if got := Num(true); got != 1 {
		t.Fatalf("Num(true) = %v", got)
	}
}

func TestStrOf(t *testing.T) {
	if StrOf(num("42")) != "42" {
		t.Fatal("StrOf(42)")
	}
	if StrOf(num("1.5")) != "1.5" {
		t.Fatal("StrOf(1.5)")
	}
	if StrOf(nil) != "" {
		t.Fatal("StrOf(nil)")
	}
	if StrOf(true) != "true" {
		t.Fatal("StrOf(true)")
	}
}

func TestOr(t *testing.T) {
	if got := Or(nil, false, "x"); got != "x" {
		t.Fatalf("Or = %v", got)
	}
	if got := Or(nil, "", false); got != false {
		t.Fatalf("Or fallback = %v", got)
	}
}

func TestNumJSON(t *testing.T) {
	if string(NumJSON(3.0).(json.Number)) != "3" {
		t.Fatalf("NumJSON(3) = %v", NumJSON(3.0))
	}
	if string(NumJSON(1.5).(json.Number)) != "1.5" {
		t.Fatalf("NumJSON(1.5) = %v", NumJSON(1.5))
	}
}

func TestFormEncode(t *testing.T) {
	got := FormEncode([][2]string{{"a", "1"}, {"b", "x y"}, {"c", "中"}})
	want := "a=1&b=x+y&c=%E4%B8%AD"
	if got != want {
		t.Fatalf("FormEncode = %s, want %s", got, want)
	}
}

func TestDecodeJSONNumbers(t *testing.T) {
	v, err := DecodeJSON([]byte(`{"n":42,"f":1.5,"s":"hi","b":true,"z":null}`))
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	if StrOf(m["n"]) != "42" || Num(m["f"]) != 1.5 || StrOf(m["s"]) != "hi" || !Truthy(m["b"]) || Truthy(m["z"]) {
		t.Fatalf("DecodeJSON 取值异常: %v", m)
	}
}
