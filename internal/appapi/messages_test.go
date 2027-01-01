package appapi

import (
	"strings"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestAPICodeErrorMappings(t *testing.T) {
	err := apiCodeError("消息接口", map[string]any{"Code": "101015", "message": "forbidden"})
	if err == nil {
		t.Fatal("101015 must return an error")
	}
	if !strings.Contains(err.Error(), "101015") || !strings.Contains(err.Error(), "内容不可见或未登录") {
		t.Fatalf("101015 message = %q", err.Error())
	}
	// 既有 103006 行为保持不变
	loginErr := apiCodeError("消息接口", map[string]any{"code": "103006"})
	if loginErr == nil || loginErr.Error() != "番茄登录已失效，请重新登录" {
		t.Fatalf("103006 message changed: %v", loginErr)
	}
	// 正常 code=0 返回 nil
	if nilErr := apiCodeError("消息接口", map[string]any{"code": 0}); nilErr != nil {
		t.Fatalf("code=0 should be nil: %v", nilErr)
	}
}

func TestUgcConversationInfoFallback(t *testing.T) {
	old := ugcConversationInfoSend
	defer func() { ugcConversationInfoSend = old }()

	t.Run("http error then fallback /v", func(t *testing.T) {
		a := newV5TestAPI(t)
		var paths []string
		ugcConversationInfoSend = func(host, path string, device *Device, extra [][2]string, cookie string) (*fcutil.Resp, error) {
			paths = append(paths, path)
			if strings.Contains(path, "v:version") {
				return &fcutil.Resp{Status: 404}, nil
			}
			return &fcutil.Resp{Status: 200, Body: []byte(`{"code":0,"data":{"name":"群甲","member_count":3}}`)}, nil
		}
		data, err := a.UgcConversationInfo("cookie-x", "con-1", "short-1")
		if err != nil {
			t.Fatalf("fallback should succeed: %v", err)
		}
		if data["name"] != "群甲" || len(paths) != 2 {
			t.Fatalf("data=%v paths=%v", data, paths)
		}
		if paths[1] != "/reading/ugc/im/conversation_info/get/v" {
			t.Fatalf("fallback path = %q", paths[1])
		}
	})

	t.Run("business error then fallback /v", func(t *testing.T) {
		a := newV5TestAPI(t)
		var paths []string
		ugcConversationInfoSend = func(host, path string, device *Device, extra [][2]string, cookie string) (*fcutil.Resp, error) {
			paths = append(paths, path)
			if strings.Contains(path, "v:version") {
				return &fcutil.Resp{Status: 200, Body: []byte(`{"code":103006,"message":"login"}`)}, nil
			}
			return &fcutil.Resp{Status: 200, Body: []byte(`{"code":0,"data":{"name":"群乙"}}`)}, nil
		}
		data, err := a.UgcConversationInfo("cookie-x", "con-2", "")
		if err != nil {
			t.Fatalf("business-error fallback should succeed: %v", err)
		}
		if data["name"] != "群乙" || len(paths) != 2 {
			t.Fatalf("data=%v paths=%v", data, paths)
		}
	})

	t.Run("both paths fail surfaces mapped error", func(t *testing.T) {
		a := newV5TestAPI(t)
		var paths []string
		ugcConversationInfoSend = func(host, path string, device *Device, extra [][2]string, cookie string) (*fcutil.Resp, error) {
			paths = append(paths, path)
			if strings.Contains(path, "v:version") {
				return &fcutil.Resp{Status: 404}, nil
			}
			return &fcutil.Resp{Status: 200, Body: []byte(`{"code":101015,"message":"hidden"}`)}, nil
		}
		_, err := a.UgcConversationInfo("cookie-x", "con-3", "")
		if err == nil || !strings.Contains(err.Error(), "101015") || !strings.Contains(err.Error(), "内容不可见或未登录") {
			t.Fatalf("err = %v", err)
		}
		if len(paths) != 2 {
			t.Fatalf("should try both paths, got %v", paths)
		}
	})
}
