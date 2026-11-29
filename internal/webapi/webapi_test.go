package webapi

import (
	"encoding/json"
	"strings"
	"testing"

	"fanqie-go/internal/fcutil"
)

func mustParse(t *testing.T, s string) any {
	t.Helper()
	v, err := decodeStrict([]byte(s))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	return v
}

func TestEncodeURI(t *testing.T) {
	cases := [][2]string{
		{"/search/斗罗大陆", "/search/%E6%96%97%E7%BD%97%E5%A4%A7%E9%99%86"},
		{"a b+c", "a%20b+c"},
		{"/page/123?x=1&y=[]#f", "/page/123?x=1&y=[]#f"},
		{"!~*'()$", "!~*'()$"},
		{"%E5", "%E5"}, // % 保留
		{"a\"b)", "a%22b)"},
	}
	for _, c := range cases {
		if got := encodeURI(c[0]); got != c[1] {
			t.Errorf("encodeURI(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestExtractState(t *testing.T) {
	html := "<html><script>window.__INITIAL_STATE__=" +
		"{\"search\":{\"total\":5,\"searchBookList\":[{\"bookId\":\"123\",\"bookName\":\"书名\"}]}};</script></html>"
	state, ok := extractState(html)
	if !ok {
		t.Fatal("应解析成功")
	}
	search := at(state, "search")
	if got := fcutil.StrOf(at(search, "total")); got != "5" {
		t.Errorf("total = %q, want 5", got)
	}
	list, _ := at(search, "searchBookList").([]any)
	if len(list) != 1 || fcutil.StrOf(at(list[0], "bookId")) != "123" {
		t.Errorf("searchBookList 解析不符: %v", list)
	}

	state2, ok2 := extractState("window.__INITIAL_STATE__={\"a\":undefined,\"b\":{\"c\":undefined}}")
	if !ok2 {
		t.Fatal("undefined 替换后应解析成功")
	}
	if at(state2, "a") != nil || at(at(state2, "b"), "c") != nil {
		t.Error("undefined 应替换为 null")
	}

	if _, ok3 := extractState("window.__INITIAL_STATE__=null;"); ok3 {
		t.Error("起始非 JSON 应失败")
	}
	if _, ok4 := extractState("window.__INITIAL_STATE__={\"a\":1"); ok4 {
		t.Error("花括号未闭合应失败")
	}
	if _, ok5 := extractState("没有标记"); ok5 {
		t.Error("无标记应失败")
	}
}

func TestNormalizeWebBook(t *testing.T) {
	raw := mustParse(t, "{\"bookId\":\"700\",\"book_name\":\"名\",\"author\":\"作\",\"thumb_url\":\"u\","+
		"\"abstract\":\"简\",\"category\":\"玄幻\",\"wordNumber\":123456,\"creationStatus\":0,\"last_chapter_title\":\"尾\"}")
	book, ok := normalizeWebBook(raw)
	if !ok {
		t.Fatal("应归一化成功")
	}
	m := book.(map[string]any)
	want := map[string]string{
		"id": "700", "title": "名", "author": "作", "cover": "u", "description": "简",
		"category": "玄幻", "status": "已完结", "latestChapter": "尾",
	}
	for k, v := range want {
		if got := fcutil.StrOf(m[k]); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if m["wordCount"] != json.Number("123456") {
		t.Errorf("wordCount = %v, want 123456", m["wordCount"])
	}

	// 语义以 fanqienovel.com 书页实测为准：0 = 已完结，1 = 连载中
	if b, _ := normalizeWebBook(mustParse(t, "{\"creation_status\":\"0\"}")); fcutil.StrOf(b.(map[string]any)["status"]) != "已完结" {
		t.Error("creation_status 字符串 \"0\" 应为已完结")
	}
	if b, _ := normalizeWebBook(mustParse(t, "{\"creation_status\":\"1\"}")); fcutil.StrOf(b.(map[string]any)["status"]) != "连载中" {
		t.Error("creation_status 字符串 \"1\" 应为连载中")
	}
	if b, _ := normalizeWebBook(mustParse(t, "{\"creationStatus\":0}")); fcutil.StrOf(b.(map[string]any)["status"]) != "已完结" {
		t.Error("creationStatus 0 应为已完结")
	}
	if b, _ := normalizeWebBook(mustParse(t, "{\"creationStatus\":1}")); fcutil.StrOf(b.(map[string]any)["status"]) != "连载中" {
		t.Error("creationStatus 1 应为连载中")
	}
	if b, _ := normalizeWebBook(mustParse(t, "{\"creationStatus\":0.0}")); fcutil.StrOf(b.(map[string]any)["status"]) != "已完结" {
		t.Error("creationStatus 浮点 0.0 应为已完结")
	}
	// 字段缺失时按连载中兜底，免得未开更的新书一进来就写「已完结」
	if b, _ := normalizeWebBook(mustParse(t, "{\"bookId\":\"1\"}")); fcutil.StrOf(b.(map[string]any)["status"]) != "连载中" {
		t.Error("缺 creationStatus 时应兜底为连载中")
	}
	if _, ok := normalizeWebBook(nil); ok {
		t.Error("null 输入应返回 None")
	}
	empty, _ := normalizeWebBook(mustParse(t, "{}"))
	em := empty.(map[string]any)
	if em["id"] != "" || em["wordCount"] != json.Number("0") {
		t.Errorf("空对象字段默认值不符: %v", em)
	}
}

func TestCleanContent(t *testing.T) {
	in := "<div><p>第一段</p><img src=\"x\"/><br/>第二段</div><span>第三</span>"
	want := "第一段\n\n第二段\n第三"
	if got := cleanContent(in); got != want {
		t.Errorf("cleanContent = %q, want %q", got, want)
	}
	if got := cleanContent("a<br><br><br>b"); got != "a\n\nb" {
		t.Errorf("连续换行未收敛: %q", got)
	}
}

func TestGetCategories(t *testing.T) {
	cats, err := GetCategories()
	if err != nil {
		t.Fatal(err)
	}
	arr := cats.([]any)
	if len(arr) != 2 {
		t.Fatalf("应有男女频两组，got %d", len(arr))
	}
	c0 := arr[0].(map[string]any)
	c1 := arr[1].(map[string]any)
	if c0["id"] != "1" || c0["name"] != "男频" || c1["id"] != "0" || c1["name"] != "女频" {
		t.Errorf("分组 id/名称不符: %v %v", c0, c1)
	}
	m0 := c0["children"].([]any)
	m1 := c1["children"].([]any)
	if len(m0) != 19 || len(m1) != 18 {
		t.Fatalf("子分类数量不符: %d / %d", len(m0), len(m1))
	}
	first := m0[0].(map[string]any)
	if first["id"] != "1141" || first["name"] != "西方奇幻" {
		t.Errorf("男频首项不符: %v", first)
	}
	last := m1[len(m1)-1].(map[string]any)
	if last["id"] != "1017" || last["name"] != "民国言情" {
		t.Errorf("女频末项不符: %v", last)
	}
}

func TestDecodeText(t *testing.T) {
	if got := DecodeText("\uE3E8"); got != "D" {
		t.Errorf("首码位应还原为 D，got %q", got)
	}
	if got := DecodeText("abc"); got != "abc" {
		t.Errorf("普通文本应原样: %q", got)
	}
	table := []rune(fontCharset)
	idx := strings.Index(string(fontCharset), "_")
	firstUnderscore := []rune(fontCharset)[idx]
	pua := string(rune(fontStart + firstUnderscore))
	if got := DecodeText(pua); got != pua {
		t.Errorf("未对齐码位（表内 _）应原样保留: %q -> %q", pua, got)
	}
	beyond := string(rune(fontStart + len(table) + 5))
	if got := DecodeText(beyond); got != beyond {
		t.Errorf("超出码表应原样保留: %q -> %q", beyond, got)
	}
	if got := DecodeText("第" + "\uE3E8" + "章"); got != "第D章" {
		t.Errorf("混合文本还原不符: %q", got)
	}
}
