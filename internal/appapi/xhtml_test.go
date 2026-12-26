package appapi

import (
	"reflect"
	"strings"
	"testing"
)

func TestCleanFragmentDecodesHTMLEntities(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"十进制双引号", "&#34;你好&#34;", `"你好"`},
		{"十六进制双引号小写", "&#x22;你好&#x22;", `"你好"`},
		{"十六进制双引号大写X", "&#X22;你好&#X22;", `"你好"`},
		{"命名双引号", "&quot;你好&quot;", `"你好"`},
		{"十进制单引号", "&#39;", "'"},
		{"十六进制单引号", "&#x27;", "'"},
		{"命名apos", "&apos;", "'"},
		{"命名amp", "a &amp; b", "a & b"},
		{"命名lt", "a &lt; b", "a < b"},
		{"命名gt", "a &gt; b", "a > b"},
		{"命名nbsp", "a&nbsp;b", "a b"},
		{"十进制nbsp", "a&#160;b", "a b"},
		{"十六进制nbsp", "a&#xA0;b", "a b"},
		{"十进制中文", "&#20320;&#22909;", "你好"},
		{"十六进制中文", "&#x4E2D;&#x6587;", "中文"},
		{"不二次解码amp数字实体", "&amp;#34;", "&#34;"},
		{"不二次解码amp命名实体", "&amp;lt;", "&lt;"},
		{"非实体amp原样", "a & b", "a & b"},
		{"非法空数字实体", "&#; &#x; &#X;", "&#; &#x; &#X;"},
		{"超界码点原样", "&#x110000; &#1114112;", "&#x110000; &#1114112;"},
		{"代理区码点原样", "&#xD800; &#55296;", "&#xD800; &#55296;"},
		{"零码点原样", "&#0; &#x0;", "&#0; &#x0;"},
		{"溢出数字原样", "&#99999999999999999999;", "&#99999999999999999999;"},
		{"非数字原样", "&#12a; &#xZZ;", "&#12a; &#xZZ;"},
		{"未知命名实体原样", "&unknown; &copy;", "&unknown; &copy;"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanFragment(tc.in); got != tc.want {
				t.Fatalf("cleanFragment(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseChapterXhtmlDecodesNumericQuotes(t *testing.T) {
	// 取自《明末飞僵当皇上，江山哪有金山好》第二章的真实形态：
	// 番茄正文里双引号以 &#34; 数字实体出现，旧实现原样输出。
	x := `<html><head><style type="text/css">p{color:red}</style></head><body>` +
		`<h1>第二章 &#34;江山&#34;</h1>` +
		`<p idx="0">&#34;大明十六帝传承二百七十六年！朕纵是亡国之君，也断不会将江山社稷交给外族！&#34;</p>` +
		`<p idx="1">&#34;拉倒吧你。&#34;</p>` +
		`<p idx="2">他说&#x22;好&#x22;，又问&#39;谁&#39;。</p>` +
		`</body></html>`
	ch := ParseChapterXhtml(x)
	wantP := []string{
		`"大明十六帝传承二百七十六年！朕纵是亡国之君，也断不会将江山社稷交给外族！"`,
		`"拉倒吧你。"`,
		`他说"好"，又问'谁'。`,
	}
	wantI := []int64{0, 1, 2}
	if !reflect.DeepEqual(ch.Paragraphs, wantP) {
		t.Fatalf("段落不符：got=%q want=%q", ch.Paragraphs, wantP)
	}
	if !reflect.DeepEqual(ch.ParaIdx, wantI) {
		t.Fatalf("段索引不符：got=%v want=%v", ch.ParaIdx, wantI)
	}
	for _, p := range ch.Paragraphs {
		if strings.Contains(p, "&#") || strings.Contains(p, "&quot;") {
			t.Fatalf("正文仍含未解码实体：%q", p)
		}
	}
}
