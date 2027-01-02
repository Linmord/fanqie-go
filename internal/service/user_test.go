package service

import (
	"fmt"
	"testing"
)

func TestFormatReadDuration(t *testing.T) {
	if got := formatReadDuration(9445, 0); got != "157小时25分钟" {
		t.Errorf("got %q", got)
	}
	if got := formatReadDuration(0, 9445*60*1000); got != "157小时25分钟" {
		t.Errorf("got %q", got)
	}
	if got := formatReadDuration(0, 157*60*1000); got != "2小时37分钟" {
		t.Errorf("got %q", got)
	}
	if got := formatReadDuration(45, 0); got != "45分钟" {
		t.Errorf("got %q", got)
	}
	if got := formatReadDuration(0, 0); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestNormalizeUserProfile(t *testing.T) {
	x := map[string]any{
		"user_id": "750332637612441", "user_name": "灵翎铃凌",
		"user_avatar": "http://x/a.jpg", "description": "吃呀吃呀吃呀",
		"is_author": true, "read_book_num": 3696, "read_book_time": 15655380828,
		"follow_user_num": 27, "fans_num": 25, "recv_digg_num": 11064,
		"can_follow": true, "relation_type": 1, "user_type": 12,
		"user_read_time_tag": map[string]any{"read_minute_total": 9445},
	}
	got := normalizeUserProfile("750332637612441", false, x)
	if got["userId"] != "750332637612441" || got["isSelf"] != false {
		t.Fatalf("bad identity: %v", got)
	}
	if got["avatar"] != "https://x/a.jpg" {
		t.Errorf("avatar not https: %v", got["avatar"])
	}
	if got["readDurationText"] != "157小时25分钟" {
		t.Errorf("readDurationText=%v", got["readDurationText"])
	}
	if fmt.Sprint(got["followerCount"]) != "25" {
		t.Errorf("followerCount=%v", got["followerCount"])
	}
}

func TestNormalizeUserProfileFallback(t *testing.T) {
	u := map[string]any{
		"base_info":     map[string]any{"user_name": "A", "user_avatar": "http://a", "description": "sig"},
		"user_relation": map[string]any{"follow_user_num": 3, "fans_num": 4, "recv_digged_count": 5, "can_follow": true},
		"user_tag":      map[string]any{"is_author": true},
	}
	got := normalizeUserProfileFallback("1", true, u)
	if got["nickname"] != "A" || got["isSelf"] != true || got["avatar"] != "https://a" {
		t.Fatalf("unexpected: %v", got)
	}
}
