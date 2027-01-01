package main

import (
	"context"
	"encoding/base64"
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
	isolateSettingsDirs(t)
	g := newGateway()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", g.handleHealthz)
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

// TestVersion751 验证版本号与 APP 7.5.1 对齐：/healthz、WS hello、appVersion 都报告 7.5.1。
func TestVersion751(t *testing.T) {
	if serverVersion != "7.5.1" {
		t.Fatalf("serverVersion = %q，期望 7.5.1", serverVersion)
	}
	srv := newTestServer(t, "tk")

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("请求 /healthz 失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz 状态码 = %d，期望 200", resp.StatusCode)
	}
	var hz struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Methods int    `json:"methods"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hz); err != nil {
		t.Fatalf("解析 /healthz 失败: %v", err)
	}
	if !hz.OK || hz.Version != "7.5.1" || hz.Methods == 0 {
		t.Fatalf("/healthz 结果不符: %+v", hz)
	}

	c := dial(t, wsURL(srv, "tk"))
	hello := readMsg(t, c)
	data, _ := hello["data"].(map[string]any)
	if data["version"] != "7.5.1" {
		t.Fatalf("hello version = %v，期望 7.5.1", data["version"])
	}

	send(t, c, map[string]any{"id": "v", "method": "appVersion"})
	r := readMsg(t, c)
	if r["ok"] != true {
		t.Fatalf("appVersion 应成功，得到 %v", r)
	}
	result, _ := r["result"].(map[string]any)
	if result["version"] != "7.5.1" {
		t.Fatalf("appVersion version = %v，期望 7.5.1", result["version"])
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

// TestShelfGroupsRoundTrip 书架分组走 WS 的完整往返：空文件回退空形状，保存后原样读回。
func TestShelfGroupsRoundTrip(t *testing.T) {
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))
	readMsg(t, c) // hello

	send(t, c, map[string]any{"id": "1", "method": "getShelfGroups"})
	resp := readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("getShelfGroups 应成功，得到 %v", resp)
	}
	got, _ := resp["result"].(map[string]any)
	if groups, ok := got["groups"].([]any); !ok || len(groups) != 0 {
		t.Fatalf("默认 groups 应为空数组，得到 %v", got)
	}
	if books, ok := got["books"].(map[string]any); !ok || len(books) != 0 {
		t.Fatalf("默认 books 应为空对象，得到 %v", got)
	}

	groups := map[string]any{
		"groups": []any{map[string]any{"id": "g1", "name": "追更"}},
		"books":  map[string]any{"42": "g1"},
	}
	send(t, c, map[string]any{"id": "2", "method": "saveShelfGroups", "params": map[string]any{"groups": groups}})
	if resp := readMsg(t, c); resp["ok"] != true {
		t.Fatalf("saveShelfGroups 应成功，得到 %v", resp)
	}
	send(t, c, map[string]any{"id": "3", "method": "getShelfGroups"})
	resp = readMsg(t, c)
	got, _ = resp["result"].(map[string]any)
	if g, ok := got["groups"].([]any); !ok || len(g) != 1 {
		t.Fatalf("保存后 groups 读回不符: %v", got)
	}
	if b, ok := got["books"].(map[string]any); !ok || b["42"] != "g1" {
		t.Fatalf("保存后 books 读回不符: %v", got)
	}
}

// TestFontsRoundTrip 导入字体走 WS 的完整往返：清单、按 id 读字节、删除。
func TestFontsRoundTrip(t *testing.T) {
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))
	readMsg(t, c) // hello

	send(t, c, map[string]any{"id": "1", "method": "fontList"})
	resp := readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("fontList 应成功，得到 %v", resp)
	}
	if list, ok := resp["result"].([]any); !ok || len(list) != 0 {
		t.Fatalf("默认清单应为空数组，得到 %v", resp["result"])
	}

	// 扩展名不对的导入应失败
	send(t, c, map[string]any{"id": "2", "method": "fontImport", "params": map[string]any{
		"name": "x.ttc", "data": base64.StdEncoding.EncodeToString([]byte("fake")),
	}})
	if resp := readMsg(t, c); resp["ok"] != false {
		t.Fatalf("ttc 导入应失败，得到 %v", resp)
	}

	send(t, c, map[string]any{"id": "3", "method": "fontImport", "params": map[string]any{
		"name": "霞鹜文楷.ttf", "data": base64.StdEncoding.EncodeToString([]byte("fake-font")),
	}})
	resp = readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("fontImport 应成功，得到 %v", resp)
	}
	font, _ := resp["result"].(map[string]any)
	id, _ := font["id"].(string)
	if id == "" || font["name"] != "霞鹜文楷" {
		t.Fatalf("导入结果不符: %v", font)
	}

	send(t, c, map[string]any{"id": "4", "method": "fontData", "params": map[string]any{"id": id}})
	resp = readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("fontData 应成功，得到 %v", resp)
	}
	if data, _ := resp["result"].(map[string]any)["data"].(string); data == "" {
		t.Fatalf("fontData 应返回 base64 内容，得到 %v", resp["result"])
	}

	send(t, c, map[string]any{"id": "5", "method": "fontRemove", "params": map[string]any{"id": id}})
	resp = readMsg(t, c)
	if resp["ok"] != true {
		t.Fatalf("fontRemove 应成功，得到 %v", resp)
	}
	if list, ok := resp["result"].([]any); !ok || len(list) != 0 {
		t.Fatalf("删除后清单应为空，得到 %v", resp["result"])
	}
	send(t, c, map[string]any{"id": "6", "method": "fontData", "params": map[string]any{"id": id}})
	if resp := readMsg(t, c); resp["ok"] != false {
		t.Fatalf("删除后 fontData 应失败，得到 %v", resp)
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

// TestMethodRegistryCoverage 守住网关的方法面：Rust 版前端用到的每一类命令，
// 这里都必须有对应方法，缺一个就意味着前端迁过来会少一块功能。
func TestMethodRegistryCoverage(t *testing.T) {
	g := newGateway()
	want := []string{
		// 基本
		"ping", "search", "bookDetail", "chapters", "chapterContent", "bookshelf", "history",
		// 听书（Rust 版 audio_* 四条）
		"audioTones", "audioPlay", "audioTimeline", "audioNarration",
		// 段评（Rust 版 comment_* 七条）
		"commentStats", "commentList", "commentReplies", "commentAdd", "commentReply", "commentDigg", "emojis",
		// 书城（Rust 版 categories / ranking / recommend）
		"categories", "ranking", "recommend",
	}
	for _, name := range want {
		if _, ok := g.methods[name]; !ok {
			t.Errorf("网关缺少方法 %q", name)
		}
	}

	// 平替 Tauri 前端用的 camelCase 方法（native.go），参数名与前端一一对应。
	nativeWant := []string{
		"getBookshelf", "addToBookshelf", "removeFromBookshelf", "updateBookshelfItem", "replaceBookshelf",
		"getShelfGroups", "saveShelfGroups",
		"getBookmarks", "saveBookmarks", "getSettings", "saveSettings", "getAppearance", "setAppearance",
		"fontList", "fontImport", "fontData", "fontRemove",
		"bossKeyRegistered",
		"getQrcode", "checkQrcode", "getUser", "logout",
		"listAccounts", "switchAccount", "removeAccount", "cancelLogin",
		"getCloudShelf", "addToCloudShelf", "removeFromCloudShelf", "updateCloudProgress",
		"addVideoToCloudShelf", "removeVideoFromCloudShelf", "updateVideoCloudProgress",
		"commentEmojis", "audioPlayInfo", "audioTimepoints", "preheatAudio", "bookDetail",
		"bookReviews", "bookReviewSummary",
		"history", "rankBoards", "rankBoard",
		"dramaProbe", "dramaProbeBatch", "dramaSeasons", "dramaResolutions",
		"deviceRegistration", "renewDevice", "setDeviceIdentity", "updateDeviceProfile",
		"offlineList", "offlineStatus", "offlineDownload", "offlineCancel", "offlineRemove",
		"checkUpdate",
		"appVersion",
		"messageCenter", "messageList", "imGroups", "imMessages",
		"plazaFeed", "plazaMore", "postDetail", "postComments",
		"circleList", "circleFeed",
	}
	for _, name := range nativeWant {
		if _, ok := g.methods[name]; !ok {
			t.Errorf("网关缺少前端方法 %q", name)
		}
	}

	// snake_case 与 camelCase 两套名字要能同时存在，数量只增不减。
	if len(g.methods) < len(want) {
		t.Errorf("方法总数 %d，少于 snake_case 的 %d 条", len(g.methods), len(want))
	}
	if dup := len(want) + len(nativeWant) - len(g.methods); dup > 0 {
		t.Logf("camelCase 方法有 %d 条与 snake_case 同名，已覆盖", dup)
	}
}

// TestParamGuards 验证新方法的必填入参缺失时返回结构化错误而不是 panic。
func TestParamGuards(t *testing.T) {
	srv := newTestServer(t, "tk")
	c := dial(t, wsURL(srv, "tk"))
	readMsg(t, c) // hello

	cases := []struct {
		id     string
		method string
		params map[string]any
	}{
		{"g1", "commentStats", map[string]any{}},
		{"g2", "commentList", map[string]any{}},
		{"g3", "commentReplies", map[string]any{}},
		{"g4", "commentAdd", map[string]any{}},
		{"g5", "commentReply", map[string]any{}},
		{"g6", "commentDigg", map[string]any{}},
		{"g7", "audioPlay", map[string]any{}},
		{"g8", "audioNarration", map[string]any{}},
		{"g9", "updateVideoCloudProgress", map[string]any{}},
		{"g10", "bookReviews", map[string]any{}},
		{"g11", "bookReviewSummary", map[string]any{}},
	}
	for _, tc := range cases {
		send(t, c, map[string]any{"id": tc.id, "method": tc.method, "params": tc.params})
		resp := readMsg(t, c)
		if resp["id"] != tc.id {
			t.Fatalf("%s: 响应 id 不匹配: %v", tc.method, resp)
		}
		if resp["ok"] != false {
			t.Errorf("%s 缺参数应失败，得到 %v", tc.method, resp)
		}
	}
}

// TestSettingsMethods 覆盖设置页相关方法：appPaths/cacheStats/clearCache/setDataDir。
func TestSettingsMethods(t *testing.T) {
	isolateSettingsDirs(t)
	g := newGateway()

	t.Run("appPaths", func(t *testing.T) {
		v, err := g.mGetAppPaths(nil)
		if err != nil {
			t.Fatal(err)
		}
		paths, ok := v.(fcutil.AppPaths)
		if !ok {
			t.Fatalf("appPaths 返回类型不对: %T", v)
		}
		if paths.Root == "" || paths.Data == "" {
			t.Fatalf("appPaths 字段为空: %+v", paths)
		}
	})

	t.Run("cacheStats", func(t *testing.T) {
		v, err := g.mCacheStats(nil)
		if err != nil {
			t.Fatal(err)
		}
		stats, ok := v.([]fcutil.CacheStat)
		if !ok || len(stats) == 0 {
			t.Fatalf("cacheStats 结果不对: %v", v)
		}
	})

	t.Run("clearCacheMissingKind", func(t *testing.T) {
		if _, err := g.mClearCache(map[string]any{"kind": "nope"}); err == nil {
			t.Fatal("未知 kind 应报错")
		}
	})

}
