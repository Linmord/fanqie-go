package account

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/fcutil"
)

// TestAccountCookieState 覆盖不联网的 Cookie 状态机：account.json 加载、合并 Set-Cookie、
// 头部组装（BTreeMap 字典序）、persist 落盘与 clear。必须是本包第一个触碰全局状态的测试。
func TestAccountCookieState(t *testing.T) {
	root := t.TempDir()
	fcutil.InitRoot(root)
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())

	if err := os.MkdirAll(fcutil.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := "{\"jar\":{\"sessionid\":\"s1\",\"sid_tt\":\"t1\",\"zzz\":\"z\"},\"user\":{\"id\":\"9\",\"name\":\"旧名\"}}"
	if err := os.WriteFile(filepath.Join(fcutil.ConfigDir(), "account.json"), []byte(saved), 0o644); err != nil {
		t.Fatal(err)
	}

	// 首次访问触发加载；Cookie 头按键名字典序
	if got := GetCookieHeader(); got != "sessionid=s1; sid_tt=t1; zzz=z" {
		t.Fatalf("GetCookieHeader = %q, want \"sessionid=s1; sid_tt=t1; zzz=z\"", got)
	}

	h := http.Header{}
	h["Set-Cookie"] = []string{
		"sessionid=; Path=/; HttpOnly",      // 空值 → 删除
		"tmp=1; Max-Age=0",                  // max-age=0 → 不写入
		"passport_csrf_token=csrf1; Path=/", // 正常写入
		"k=v; max-age=0",                    // 属性大小写不敏感 → 不写入
	}
	mergeCookies(h)
	if got := GetCookieHeader(); got != "passport_csrf_token=csrf1; sid_tt=t1; zzz=z" {
		t.Fatalf("mergeCookies 后 GetCookieHeader = %q", got)
	}
	if v, ok := getJarValue("passport_csrf_token"); !ok || v != "csrf1" {
		t.Fatalf("csrf 取值不符: %q %v", v, ok)
	}

	// persist 落盘内容
	persist()
	data, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "account.json"))
	if err != nil {
		t.Fatal(err)
	}
	var savedMap map[string]any
	if err := json.Unmarshal(data, &savedMap); err != nil {
		t.Fatalf("account.json 非法: %v", err)
	}
	jarMap, _ := savedMap["jar"].(map[string]any)
	if len(jarMap) != 3 {
		t.Fatalf("落盘 jar 键数 = %d, want 3", len(jarMap))
	}
	if _, ok := savedMap["user"]; !ok {
		t.Fatal("落盘应含 user 字段")
	}
	if _, err := os.Stat(filepath.Join(fcutil.DataDir(), "account.json")); !os.IsNotExist(err) {
		t.Fatal("account.json 不应写到数据目录")
	}

	// clear：内存清空 + 文件删除 → 未登录返回空串
	clear()
	if got := GetCookieHeader(); got != "" {
		t.Fatalf("clear 后 GetCookieHeader = %q, want 空串", got)
	}
	if _, err := os.Stat(filepath.Join(fcutil.ConfigDir(), "account.json")); !os.IsNotExist(err) {
		t.Fatal("clear 后 account.json 应被删除")
	}

	// user 为 null 的存档：Cookie 恢复、user 保持 nil
	if err := os.WriteFile(filepath.Join(fcutil.ConfigDir(), "account.json"), []byte("{\"jar\":{\"sessionid_ss\":\"ss\"},\"user\":null}"), 0o644); err != nil {
		t.Fatal(err)
	}
	withAcc(func(a *accState) { a.loaded = false }) // 模拟进程重启后的首次加载
	if got := GetCookieHeader(); got != "sessionid_ss=ss" {
		t.Fatalf("重载后 GetCookieHeader = %q", got)
	}
	var u any
	withAcc(func(a *accState) { u = a.user })
	if u != nil {
		t.Fatalf("user 为 null 时应保持 nil, got %v", u)
	}
}

func TestNormalizeCover(t *testing.T) {
	in := "https://p3-sign.byteimg.com/novel-pic/x/abc.jpg~tplv-x.jpg?x=1"
	want := "https://p6-novel.byteimg.com/novel-pic/x/abc.jpg~tplv-shrink:320:0.image"
	if got := normalizeCover(in); got != want {
		t.Errorf("normalizeCover = %q, want %q", got, want)
	}
	if got := normalizeCover("https://example.com/plain.jpg"); got != "https://example.com/plain.jpg" {
		t.Errorf("无 novel-pic/static 前缀应原样: %q", got)
	}
	if got := normalizeCover("https://p6-novel.byteimg.com/novel-static/y/z.png"); got != "https://p6-novel.byteimg.com/novel-static/y/z.png~tplv-shrink:320:0.image" {
		t.Errorf("novel-static 分支不符: %q", got)
	}
}

func TestISO(t *testing.T) {
	if got := iso(1700000000123); got != "2023-11-14T22:13:20.123Z" {
		t.Errorf("iso = %q", got)
	}
	if got := iso(0); got != "1970-01-01T00:00:00.000Z" {
		t.Errorf("iso(0) = %q", got)
	}
}

func TestCheckCode(t *testing.T) {
	if err := checkCode(map[string]any{"code": json.Number("0")}, "X"); err != nil {
		t.Errorf("code 0 应成功: %v", err)
	}
	err := checkCode(map[string]any{"code": json.Number("101108")}, "X")
	if err == nil || err.Error() != "番茄登录已失效，请重新登录" {
		t.Errorf("101108 提示不符: %v", err)
	}
	err = checkCode(map[string]any{"code": json.Number("101119")}, "X")
	if err == nil || err.Error() != "番茄登录已失效，请重新登录" {
		t.Errorf("101119 提示不符: %v", err)
	}
	err = checkCode(map[string]any{"code": json.Number("5"), "message": "哦豁"}, "加入书架")
	if err == nil || err.Error() != "加入书架失败：哦豁" {
		t.Errorf("带 message 的错误不符: %v", err)
	}
	err = checkCode(map[string]any{"code": json.Number("5")}, "X")
	if err == nil || err.Error() != "X失败：5" {
		t.Errorf("无 message 应回退 code 字面量: %v", err)
	}
}

func TestPassportQuery(t *testing.T) {
	q := passportQuery([][2]string{{"token", "abc"}, {"next", "https://fanqienovel.com/"}})
	wantPrefix := "passport_jssdk_version=3.0.16&passport_jssdk_type=normal&aid=2503&language=zh&account_sdk_source=web"
	if !strings.HasPrefix(q, wantPrefix) {
		t.Errorf("固定参数顺序不符: %q", q)
	}
	if !strings.Contains(q, "&token=abc&next=") {
		t.Errorf("extra 参数应按传入顺序追加: %q", q)
	}
}
