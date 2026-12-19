package webapi

import (
	"encoding/json"
	"testing"
)

func TestParseDramaPlayResponseVideoModelData(t *testing.T) {
	model := map[string]any{
		"video_duration": 56.0,
		"url_expire":     1797655906,
		"video_list": []any{
			map[string]any{
				"main_url":   "https://example.com/v.mp4",
				"backup_url": "https://example.com/v2.mp4",
				"video_meta": map[string]any{
					"definition": "720p", "vwidth": 1280, "vheight": 720,
					"bitrate": 250000, "codec_type": "bytevc2", "size": 1234,
				},
				"encrypt_info": map[string]any{"encrypt": true, "kid": "k1", "spade_a": "sp"},
			},
		},
	}
	inner, _ := json.Marshal(model)
	outer, _ := json.Marshal(map[string]any{
		"code": 0, "message": "SUCCESS",
		"data": map[string]any{
			"video_model_data": map[string]any{
				"7692402569892596760": map[string]any{"video_model": string(inner)},
			},
		},
	})
	u, err := parseDramaPlayResponse(string(outer), "7692402569892596760", "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if u.url != "https://example.com/v.mp4" || u.backup != "https://example.com/v2.mp4" {
		t.Fatalf("url=%q backup=%q", u.url, u.backup)
	}
	if u.spadeA != "sp" || u.kid != "k1" || u.codec != "bytevc2" || u.height != 720 || u.width != 1280 {
		t.Fatalf("meta mismatch: %+v", u)
	}
	if u.duration != 56.0 || u.expireAt != 1797655906 {
		t.Fatalf("duration/expire: %v %v", u.duration, u.expireAt)
	}
}
