package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"fanqie-go/internal/fcutil"
)

// newTestServer 起一个只用内存数据目录的网关。
func newTestServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	fcutil.InitRoot(t.TempDir())
	g := newGateway()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", g.handleWS(token))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func wsURL(srv *httptest.Server, token string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?token=" + token
}

// readMsg 读一条消息并解成 map。
func readMsg(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("期望文本帧，得到 %v", typ)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("解析失败: %v (%s)", err, data)
	}
	return m
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
}

func dial(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

// TestTokenRequired 验证令牌是硬门禁：没有正确 token 根本连不上。
func TestTokenRequired(t *testing.T) {
	srv := newTestServer(t, "right-token")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, wsURL(srv, "wrong-token"), nil); err == nil {
		t.Fatal("错误 token 居然握手成功，令牌门禁失效")
	}
}

// TestHandshakeAndMethods 验证 hello 推送、方法清单与 ping。
func TestHandshakeAndMethods(t *testing.T) {
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))

	hello := readMsg(t, c)
	if hello["event"] != "hello" {
		t.Fatalf("首帧应是 hello，得到 %v", hello)
	}
	data, _ := hello["data"].(map[string]any)
	if data["version"] == "" {
		t.Error("hello 应带 version")
	}
	methods, _ := data["methods"].([]any)
	if len(methods) < 6 {
		t.Errorf("方法清单过短: %v", methods)
	}

	send(t, c, map[string]any{"id": "1", "method": "ping"})
	resp := readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("ping 应成功，得到 %v", resp)
	}
}

// TestErrorPaths 验证未知方法与参数缺失都走结构化错误，而不是断开连接。
func TestErrorPaths(t *testing.T) {
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))
	readMsg(t, c) // hello

	send(t, c, map[string]any{"id": "a", "method": "no_such_method"})
	resp := readMsg(t, c)
	if resp["ok"] != false {
		t.Fatalf("未知方法应失败，得到 %v", resp)
	}
	if e, _ := resp["error"].(map[string]any); e == nil || !strings.Contains(e["message"].(string), "未知方法") {
		t.Fatalf("错误信息应说明未知方法，得到 %v", resp["error"])
	}

	send(t, c, map[string]any{"id": "b", "method": "chapters", "params": map[string]any{}})
	resp = readMsg(t, c)
	if resp["ok"] != false {
		t.Fatalf("缺 book_id 应失败，得到 %v", resp)
	}
	if resp["id"] != "b" {
		t.Errorf("响应应回带请求 id，得到 %v", resp["id"])
	}

	// 连接应仍然可用
	send(t, c, map[string]any{"id": "c", "method": "bookshelf"})
	if resp := readMsg(t, c); resp["ok"] != true {
		t.Fatalf("错误后连接应仍可用，得到 %v", resp)
	}
}

// TestLiveSearch 走真实网络，默认跳过；FANQIE_LIVE=1 时执行。
func TestLiveSearch(t *testing.T) {
	if os.Getenv("FANQIE_LIVE") == "" {
		t.Skip("设置 FANQIE_LIVE=1 才跑真网络用例")
	}
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))
	readMsg(t, c) // hello

	send(t, c, map[string]any{"id": "1", "method": "search", "params": map[string]any{"query": "剑来"}})
	resp := readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("搜索失败: %v", resp["error"])
	}
	result, _ := resp["result"].(map[string]any)
	books, _ := result["books"].([]any)
	if len(books) == 0 {
		t.Fatal("搜索结果为空")
	}
	first, _ := books[0].(map[string]any)
	if first["title"] == "" || first["title"] == nil {
		t.Errorf("首条结果缺少 title: %v", first)
	}
	t.Logf("首条结果: %v / book_id=%v", first["title"], first["id"])
}
