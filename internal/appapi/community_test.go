package appapi

import (
	"encoding/json"
	"testing"
)

func TestCommunityVersionCandidatesOrder(t *testing.T) {
	got := communityVersionCandidates("/reading/ugc/postdata/detail/v:version/")
	want := []string{
		"/reading/ugc/postdata/detail/v:version/",
		"/reading/ugc/postdata/detail/v:version",
		"/reading/ugc/postdata/detail/v1/",
		"/reading/ugc/postdata/detail/v1",
		"/reading/ugc/postdata/detail/v/",
		"/reading/ugc/postdata/detail/v",
	}
	if len(got) != len(want) {
		t.Fatalf("candidates got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidate[%d] got %q want %q", i, got[i], want[i])
		}
	}
	// 非版本模板保持路径不变
	if c := communityVersionCandidates("/reading/bookapi/bookmall/tab/v"); len(c) != 1 || c[0] != "/reading/bookapi/bookmall/tab/v" {
		t.Fatalf("plain path should not change: %v", c)
	}
}

func TestCommunityJSONNumOrStringPreservesBigInt(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"7300000000000000001", "7300000000000000001"},
		{"0", "0"},
		{"", "0"},
		{"abc", `"abc"`},
		{"-5", "-5"},
	}
	for _, tc := range cases {
		v := communityJSONNumOrString(tc.in)
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%q marshal: %v", tc.in, err)
		}
		got := string(b)
		if got != tc.want {
			t.Fatalf("in=%q got=%q want=%q", tc.in, got, tc.want)
		}
	}
}

func TestCommunityPayloadValidators(t *testing.T) {
	postOK := []string{
		`{"data":{"post_id":"1"}}`,
		`{"data":{"title":"t"}}`,
		`{"data":{"content":"c"}}`,
		`{"data":{"pure_content":"p"}}`,
		`{"data":{"user_info":{"base_info":{"user_name":"u"}}}}`,
	}
	for _, raw := range postOK {
		p, err := parseJSONObjectBytes([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if !communityPostDetailOK(p) {
			t.Fatalf("expected post detail OK for %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"data":{}}`, `{"data":{"status":1}}`} {
		p, _ := parseJSONObjectBytes([]byte(raw))
		if communityPostDetailOK(p) {
			t.Fatalf("unexpected post detail OK for %s", raw)
		}
	}
	if communityPostDetailOK(nil) {
		t.Fatal("nil payload must not be OK")
	}

	if !communityTopicDataOK("topic_id,title")(map[string]any{"data": map[string]any{"title": "话题"}}) {
		t.Fatal("title should satisfy topic validator")
	}
	if communityTopicDataOK("topic_id,title")(map[string]any{"data": map[string]any{"other": "x"}}) {
		t.Fatal("missing keys must fail topic validator")
	}
	if !communityTopicDataOK("comment,comment_cnt,has_more")(map[string]any{"data": map[string]any{"comment": []any{}}}) {
		t.Fatal("non-nil comment list should satisfy generic topic validator")
	}
	if communityTopicDataOK("topic_id,title")(map[string]any{"data": map[string]any{}}) {
		t.Fatal("empty data must fail topic validator")
	}
}
