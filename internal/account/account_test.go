package account

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

func resetAccountStateForTest(t *testing.T) {
	accMu.Lock()
	acc = &accState{jar: map[string]string{}}
	profiles = map[string]accountProfile{}
	currentAccID = ""
	loginBackup = nil
	accMu.Unlock()
	t.Cleanup(func() {
		accMu.Lock()
		acc = &accState{jar: map[string]string{}}
		profiles = map[string]accountProfile{}
		currentAccID = ""
		loginBackup = nil
		accMu.Unlock()
	})
}

// TestAccountCookieState 覆盖不联网的 Cookie 状态机：account.json 加载、合并 Set-Cookie、
// 头部组装（BTreeMap 字典序）、persist 落盘与 clear。必须是本包第一个触碰全局状态的测试。
func TestAccountCookieState(t *testing.T) {
	resetAccountStateForTest(t)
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

func TestMultiAccountProfilesAndDeviceBindings(t *testing.T) {
	resetAccountStateForTest(t)
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	if err := os.MkdirAll(fcutil.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	disk := accountsDisk{
		Current: "a",
		Accounts: []accountProfile{
			{ID: "a", User: map[string]any{"id": "a", "name": "甲", "isVip": true}, Jar: map[string]string{"sessionid": "sa"}, DeviceID: "d1", UpdatedAt: 100},
			{ID: "b", User: map[string]any{"id": "b", "name": "乙"}, Jar: map[string]string{"sessionid": "sb", "sid_tt": "tb"}, DeviceID: "d2", UpdatedAt: 200},
		},
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accountsPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	withAcc(func(a *accState) { a.loaded = false })

	list := ListAccounts()
	if len(list) != 2 || !list[0].Current || list[0].ID != "a" || list[0].DeviceID != "d1" {
		t.Fatalf("ListAccounts = %#v", list)
	}
	if got := GetCookieHeader(); got != "sessionid=sa" {
		t.Fatalf("current cookie = %q", got)
	}
	if info, err := SwitchAccount("b"); err != nil || info.ID != "b" || info.DeviceID != "d2" {
		t.Fatalf("SwitchAccount = %#v, %v", info, err)
	}
	if got := GetCookieHeader(); got != "sessionid=sb; sid_tt=tb" {
		t.Fatalf("switched cookie = %q", got)
	}
	if info, ok := AccountByID("a"); !ok || info.DeviceID != "d1" {
		t.Fatalf("切换账号不应丢掉其他账号的绑定: %#v %v", info, ok)
	}
	used := UsedDeviceIDs("b")
	if !used["d1"] || used["d2"] {
		t.Fatalf("UsedDeviceIDs = %#v", used)
	}
	if err := BindDevice("b", "d3"); err != nil {
		t.Fatal(err)
	}
	if info, _ := AccountByID("b"); info.DeviceID != "d3" || len(info.DeviceIDs) != 2 {
		t.Fatalf("账号设备池应保留旧设备并切换活动设备: %#v", info)
	}
	if usedByA := UsedDeviceIDs("a"); !usedByA["d2"] || !usedByA["d3"] {
		t.Fatalf("其他账号应看到 b 的整组设备都被占用: %#v", usedByA)
	}
	if using := AccountsUsingDevice("d3"); len(using) != 1 || using[0] != "b" {
		t.Fatalf("AccountsUsingDevice = %#v", using)
	}
	if changed := UnbindDevice("d3"); len(changed) != 1 || changed[0] != "b" {
		t.Fatalf("UnbindDevice = %#v", changed)
	}
	if info, _ := AccountByID("b"); info.DeviceID != "d2" || len(info.DeviceIDs) != 1 {
		t.Fatalf("解绑活动设备后应回退到账号池剩余设备: %#v", info)
	}
	if err := RemoveAccount("b"); err != nil {
		t.Fatal(err)
	}
	if got := GetCookieHeader(); got != "sessionid=sa" {
		t.Fatalf("移除当前账号后 cookie = %q", got)
	}
	if err := RemoveAccount("a"); err != nil {
		t.Fatal(err)
	}
	if CurrentAccountID() != "" || GetCookieHeader() != "" {
		t.Fatal("移除最后一个账号后仍保留登录态")
	}
	data, err := os.ReadFile(accountsPath())
	if err != nil {
		t.Fatal(err)
	}
	var after accountsDisk
	if err := json.Unmarshal(data, &after); err != nil || len(after.Accounts) != 0 || after.Current != "" {
		t.Fatalf("accounts.json = %s, %v", data, err)
	}
}

func TestCancelLoginRestoresPreviousAccount(t *testing.T) {
	resetAccountStateForTest(t)
	accMu.Lock()
	profiles["a"] = accountProfile{ID: "a", Jar: map[string]string{"sessionid": "sa"}, User: map[string]any{"id": "a", "name": "甲"}}
	currentAccID = "a"
	acc = &accState{id: "a", jar: map[string]string{"sessionid": "sa"}, user: map[string]any{"id": "a", "name": "甲"}, loaded: true}
	loginBackup = cloneAccState(acc)
	acc = &accState{jar: map[string]string{}, loaded: true}
	accMu.Unlock()
	CancelLogin()
	if got := GetCookieHeader(); got != "sessionid=sa" {
		t.Fatalf("取消登录后 cookie = %q", got)
	}
	if CurrentAccountID() != "a" {
		t.Fatalf("当前账号 = %q", CurrentAccountID())
	}
	ids := []string{}
	for _, item := range ListAccounts() {
		ids = append(ids, item.ID)
	}
	sort.Strings(ids)
	if len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("账号列表 = %#v", ids)
	}
}

func TestAccountFingerprintsPersistAndStayScoped(t *testing.T) {
	resetAccountStateForTest(t)
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	if err := os.MkdirAll(fcutil.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	disk := accountsDisk{
		Current: "a",
		Accounts: []accountProfile{
			{ID: "a", User: map[string]any{"id": "a", "name": "甲"}, Jar: map[string]string{"sessionid": "sa"}, UpdatedAt: 100},
			{ID: "b", User: map[string]any{"id": "b", "name": "乙"}, Jar: map[string]string{"sessionid": "sb"}, UpdatedAt: 200},
		},
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accountsPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	withAcc(func(a *accState) { a.loaded = false })

	fpA := appapi.DeviceProfileInput{
		Brand: "Xiaomi", Model: "23127PN0CC", OsVersion: "14", OsAPI: 34,
		BuildID: "BUILD-A", Resolution: "1200*2670", Dpi: "460",
		Language: "zh-CN", CpuAbi: "arm64-v8a",
	}
	fpB := appapi.DeviceProfileInput{
		Brand: "vivo", Model: "V2218A", OsVersion: "14", OsAPI: 34,
		BuildID: "BUILD-B", Resolution: "1080*2400", Dpi: "480",
		Language: "zh-CN", CpuAbi: "arm64-v8a",
	}
	if err := SaveAccountFingerprint("a", fpA); err != nil {
		t.Fatal(err)
	}
	if err := SaveAccountFingerprint("b", fpB); err != nil {
		t.Fatal(err)
	}
	// Cookie 状态更新触发 persistLocked 时，指纹不能被 snapshotAccount 抹掉。
	mergeCookies(http.Header{"Set-Cookie": []string{"extra=1; Path=/"}})
	persist()

	// 模拟进程重启从 accounts.json 重载。
	accMu.Lock()
	profiles = map[string]accountProfile{}
	currentAccID = ""
	acc = &accState{jar: map[string]string{}}
	accMu.Unlock()
	withAcc(func(a *accState) { a.loaded = false })

	if got, ok := AccountFingerprint("a"); !ok || appapi.DeviceProfileKey(got) != appapi.DeviceProfileKey(fpA) {
		t.Fatalf("account a fingerprint after reload = %+v, %v", got, ok)
	}
	others := OtherAccountFingerprints("a")
	if len(others) != 1 || appapi.DeviceProfileKey(others[0]) != appapi.DeviceProfileKey(fpB) {
		t.Fatalf("other fingerprints for a = %+v", others)
	}
	info, ok := AccountByID("b")
	if !ok || info.Fingerprint == nil || info.Fingerprint.BuildID != "BUILD-B" {
		t.Fatalf("AccountByID should expose fingerprint: %+v %v", info, ok)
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
