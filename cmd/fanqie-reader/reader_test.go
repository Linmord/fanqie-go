package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/store"
)

// newTestReader 造一个不联网的阅读器状态，用于无头界面测试。
func newTestReader() *reader {
	return &reader{
		out:        make(chan event, 8),
		mode:       modeRead,
		chapIdx:    0,
		fontSize:   19,
		fontFamily: familySong,
		dark:       true,
		chapters: []map[string]any{
			{"id": "1001", "title": "第1章 浩然天下"},
			{"id": "1002", "title": "第2章 呦呦有鹿鸣"},
		},
		paras: []string{"古老的昆仑山脉，巍峨绵延。", "盘踞西方，睥睨人间。"},
	}
}

// TestReadingPaneRenders 阅读页应显示章题、正文与进度，且不开窗口。
func TestReadingPaneRenders(t *testing.T) {
	a := newTestReader()
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"第1章 浩然天下", "古老的昆仑山脉，巍峨绵延。", "盘踞西方，睥睨人间。", "1 / 2"} {
		if !tt.HasText(want) {
			t.Errorf("阅读页缺少文本: %q", want)
		}
	}
}

// TestReadingPaneIsMeasureBounded 版心必须有限宽：正文不能横向溢出窗口。
func TestReadingPaneIsMeasureBounded(t *testing.T) {
	// 覆盖窄窗到宽窗：版心必须始终限宽且居中
	for _, winW := range []int{700, 1000, 1400, 1700} {
		t.Run(fmt.Sprintf("%dpx", winW), func(t *testing.T) {
			a := newTestReader()
			tt := ui.NewTester(a.view, winW, 800)
			tt.Frame()

			r, ok := tt.Find("古老的昆仑山脉，巍峨绵延。")
			if !ok {
				t.Fatal("找不到正文段落")
			}
			if r.X < 0 || r.X+r.W > float32(winW) {
				t.Errorf("正文横向溢出: x=%.0f w=%.0f 窗口宽=%d", r.X, r.W, winW)
			}
			left, right := r.X, float32(winW)-(r.X+r.W)
			if d := left - right; d > 80 || d < -80 {
				t.Errorf("版心未居中: 左留白=%.0f 右留白=%.0f", left, right)
			}
		})
	}
}

// newTestDetail 造一份详情页状态。
func newTestDetail() map[string]any {
	return map[string]any{
		"title":       "剑来",
		"author":      "烽火戏诸侯",
		"status":      "连载中",
		"category":    "武侠仙侠",
		"wordCount":   json.Number("1280000"),
		"description": "大千世界，无奇不有。",
	}
}

// TestDetailMetaFormat 元信息拼接：作者 · 状态 · 字数。
func TestDetailMetaFormat(t *testing.T) {
	cases := []struct {
		d    map[string]any
		want string
	}{
		{map[string]any{"author": "甲", "status": "已完结", "wordCount": json.Number("5000")}, "甲 · 已完结 · 5000 字"},
		{map[string]any{"author": "乙", "wordCount": json.Number("1280000")}, "乙 · 128.0 万字"},
		{map[string]any{}, ""},
	}
	for _, c := range cases {
		if got := detailMeta(c.d); got != c.want {
			t.Errorf("detailMeta(%v) = %q, 期望 %q", c.d, got, c.want)
		}
	}
}

// TestDetailPaneRenders 详情页应显示书名、元信息、分类、简介与主按钮。
func TestDetailPaneRenders(t *testing.T) {
	a := newTestReader()
	a.mode = modeDetail
	a.bookID = "1001"
	a.detail = newTestDetail()

	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"剑来", "烽火戏诸侯", "连载中", "128.0 万字", "武侠仙侠", "大千世界", "开始阅读", "加入书架"} {
		if !tt.HasText(want) {
			t.Errorf("详情页缺少文本: %q", want)
		}
	}
}

// TestDetailPaneEmpty 没有详情数据时不应崩。
func TestDetailPaneEmpty(t *testing.T) {
	a := newTestReader()
	a.mode = modeDetail
	a.detail = nil
	tt := ui.NewTester(a.view, 800, 600)
	tt.Frame()
	if !tt.HasText("无详情") {
		t.Error("空详情缺少提示")
	}
}

// TestTocOverlay 目录抽屉应列出章节，当前章带标记。
func TestTocOverlay(t *testing.T) {
	a := newTestReader()
	a.showToc = true
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"2 章", "● 第1章 浩然天下", "第2章 呦呦有鹿鸣"} {
		if !tt.HasText(want) {
			t.Errorf("目录缺少: %q", want)
		}
	}
}

// TestTocButtonOpens 点底条「目录」应打开抽屉。
func TestTocButtonOpens(t *testing.T) {
	a := newTestReader()
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if err := tt.Click("目录"); err != nil {
		t.Fatalf("点目录失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("2 章") {
		t.Error("点目录后抽屉没有打开")
	}
}

// TestSettingsOverlay 设置浮层应提供字号、字体、主题三组控件。
func TestSettingsOverlay(t *testing.T) {
	a := newTestReader()
	a.showSettings = true
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"阅读设置", "字号", "字体", "宋体", "楷体", "雅黑", "主题", "夜间", "日间"} {
		if !tt.HasText(want) {
			t.Errorf("设置缺少: %q", want)
		}
	}
	// 默认宋体 + 夜间，应带选中标记
	if !tt.HasText("● 宋体") {
		t.Error("默认字体未标记为宋体")
	}
	if !tt.HasText("● 夜间") {
		t.Error("默认主题未标记为夜间")
	}
}

// TestSettingsPersist 字号、字体、主题要能存下来再读回来。
func TestSettingsPersist(t *testing.T) {
	fcutil.InitRoot(t.TempDir())

	a := newTestReader()
	a.fontSize = 22
	a.fontFamily = familyKai
	a.dark = false
	a.saveSettings()

	b := newTestReader() // 默认值
	b.loadSettings()
	if b.fontSize != 22 {
		t.Errorf("字号未持久化: %v", b.fontSize)
	}
	if b.fontFamily != familyKai {
		t.Errorf("字体未持久化: %q", b.fontFamily)
	}
	if b.dark {
		t.Error("主题未持久化: 期望日间")
	}
}

// TestToHomeItems 云端条目（含进度）应转成界面结构。
func TestToHomeItems(t *testing.T) {
	list := []any{
		map[string]any{
			"book":                 map[string]any{"id": "1", "title": "剑来", "author": "烽火戏诸侯"},
			"lastReadChapterId":    "c1",
			"lastReadChapterTitle": "第12章 一指点",
			"progress":             json.Number("0.23"),
		},
		map[string]any{"noBook": true},
	}
	got := toHomeItems(list)
	if len(got) != 1 {
		t.Fatalf("应跳过错项，得到 %d 条", len(got))
	}
	if got[0].lastChapterID != "c1" || got[0].lastChapterTitle != "第12章 一指点" {
		t.Errorf("进度字段未解析: %+v", got[0])
	}
	if p := got[0].progress; p < 0.22 || p > 0.24 {
		t.Errorf("progress 应为 0.23，得到 %v", p)
	}
}

// TestHomePaneRenders 首页应显示继续阅读、书名、作者与百分比。
func TestHomePaneRenders(t *testing.T) {
	a := newTestReader()
	a.mode = modeHome
	a.home = []homeItem{
		{book: map[string]any{"id": "1", "title": "剑来", "author": "烽火戏诸侯"}},
		{book: map[string]any{"id": "2", "title": "雪中悍刀行", "author": "烽火戏诸侯"}},
	}
	a.resume = &homeItem{
		book:             a.home[0].book,
		lastChapterTitle: "第12章 一指点",
		progress:         0.23,
	}

	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"继续阅读", "剑来", "雪中悍刀行", "第12章 一指点", "23%"} {
		if !tt.HasText(want) {
			t.Errorf("首页缺少文本: %q", want)
		}
	}
}

// TestHomeEmpty 空书架给出提示而不是空白。
func TestHomeEmpty(t *testing.T) {
	a := newTestReader()
	a.mode = modeHome
	tt := ui.NewTester(a.view, 800, 600)
	tt.Frame()
	if !tt.HasText("书架是空的") {
		t.Error("空书架缺少提示")
	}
}

// TestHomeGridWraps 超过每行上限的书要换行排到下一行。
func TestHomeGridWraps(t *testing.T) {
	a := newTestReader()
	a.mode = modeHome
	for i := 0; i < 7; i++ {
		a.home = append(a.home, homeItem{book: map[string]any{
			"id":     fmt.Sprintf("%d", i),
			"title":  fmt.Sprintf("书%d", i),
			"author": "作者",
		}})
	}
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	first, ok1 := tt.Find("书0")
	last, ok2 := tt.Find("书6")
	if !ok1 || !ok2 {
		t.Fatal("找不到首尾两本书")
	}
	if last.Y <= first.Y {
		t.Errorf("第 7 本应换到下一行: 书0 y=%.0f, 书6 y=%.0f", first.Y, last.Y)
	}
}

// TestFindChapterIndex 云端进度里的 item_id 应能定位到章号。
func TestFindChapterIndex(t *testing.T) {
	chapters := []map[string]any{
		{"id": "a1", "title": "第1章"},
		{"id": "a2", "title": "第2章"},
		{"id": "a3", "title": "第3章"},
	}
	if got := findChapterIndex(chapters, "a2"); got != 1 {
		t.Errorf("应定位到第 2 章，得到 %d", got)
	}
	if got := findChapterIndex(chapters, "nope"); got != -1 {
		t.Errorf("找不到应返回 -1，得到 %d", got)
	}
	if got := findChapterIndex(nil, ""); got != -1 {
		t.Errorf("空输入应返回 -1，得到 %d", got)
	}
}

// TestBookmarkPos 书签定位。
func TestBookmarkPos(t *testing.T) {
	list := []any{
		map[string]any{"chapterId": "a1"},
		map[string]any{"chapterId": "a2"},
		"坏数据",
	}
	if got := bookmarkPos(list, "a2"); got != 1 {
		t.Errorf("应找到位置 1，得到 %d", got)
	}
	if got := bookmarkPos(list, "a9"); got != -1 {
		t.Errorf("不存在应返回 -1，得到 %d", got)
	}
}

// TestToggleBookmark 加书签、去书签，并落盘。
func TestToggleBookmark(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.bookID = "b1"
	a.chapIdx = 1

	a.toggleBookmark()
	if len(a.bookmarks) != 1 {
		t.Fatalf("应有一条书签，得到 %d", len(a.bookmarks))
	}
	if a.status != "已加书签" {
		t.Errorf("状态不对: %q", a.status)
	}
	// 落盘后再读
	saved, _ := store.GetBookmarks("b1").([]any)
	if len(saved) != 1 {
		t.Fatalf("书签未落盘，读到 %d 条", len(saved))
	}
	bm, _ := saved[0].(map[string]any)
	if str(bm, "chapterId") != "1002" || str(bm, "chapterTitle") != "第2章 呦呦有鹿鸣" {
		t.Errorf("书签内容不对: %+v", bm)
	}

	// 再去掉
	a.toggleBookmark()
	if len(a.bookmarks) != 0 {
		t.Fatalf("应已清空，得到 %d", len(a.bookmarks))
	}
	if a.status != "已取消书签" {
		t.Errorf("状态不对: %q", a.status)
	}
}

// TestBookmarksOverlay 书签夹浮层显示条数与章节名。
func TestBookmarksOverlay(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.showBookmarks = true
	a.bookmarks = []any{
		map[string]any{"chapterId": "1001", "chapterIndex": json.Number("0"), "chapterTitle": "第1章 浩然天下"},
		map[string]any{"chapterId": "1002", "chapterIndex": json.Number("1"), "chapterTitle": "第2章 呦呦有鹿鸣"},
	}
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	for _, want := range []string{"书签  2 条", "第1章 浩然天下", "第2章 呦呦有鹿鸣"} {
		if !tt.HasText(want) {
			t.Errorf("书签夹缺少: %q", want)
		}
	}
}

// TestBookmarksOverlayEmpty 没有书签时给提示。
func TestBookmarksOverlayEmpty(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.showBookmarks = true
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("还没有书签") {
		t.Error("空书签缺少提示")
	}
}

// TestToPoints 时间轴解析：排序、跳过不合法项。
func TestToPoints(t *testing.T) {
	v := []any{
		map[string]any{"start": json.Number("10008"), "end": json.Number("12768"), "para": json.Number("1")},
		map[string]any{"start": json.Number("0"), "end": json.Number("2808"), "para": json.Number("10000")},
		map[string]any{"start": json.Number("5"), "end": json.Number("5"), "para": json.Number("9")},
		"不是对象",
	}
	got := toPoints(v)
	if len(got) != 2 {
		t.Fatalf("应保留 2 段合法项，得到 %d", len(got))
	}
	if got[0].startMS != 0 || got[0].para != 10000 {
		t.Errorf("未按起点排序: %+v", got[0])
	}
}

// TestParagraphAt 按毫秒定位正在朗读的段落。
func TestParagraphAt(t *testing.T) {
	points := []audioPoint{
		{startMS: 0, endMS: 2808, para: 10000},
		{startMS: 2808, endMS: 10008, para: 0},
		{startMS: 10008, endMS: 12768, para: 1},
	}
	cases := []struct {
		ms   int64
		want int
	}{
		{0, 10000}, {2807, 10000}, {2808, 0}, {10007, 0}, {10008, 1}, {12767, 1},
		{12768, -1}, {999999, -1}, {-1, -1},
	}
	for _, c := range cases {
		if got := paragraphAt(points, c.ms); got != c.want {
			t.Errorf("paragraphAt(%dms) = %d, 期望 %d", c.ms, got, c.want)
		}
	}
}

// TestPickTone 取第一个音色；空列表返回空。
func TestPickTone(t *testing.T) {
	k, n := pickTone([]any{map[string]any{"key": "74", "title": "成熟大叔音升级版"}})
	if k != "74" || n != "成熟大叔音升级版" {
		t.Errorf("取音色失败: %q %q", k, n)
	}
	if k, n := pickTone([]any{}); k != "" || n != "" {
		t.Errorf("空列表应返回空: %q %q", k, n)
	}
}

// TestReadingStripHasAudioButton 阅读页底条应有「听书」入口。
func TestReadingStripHasAudioButton(t *testing.T) {
	a := newTestReader()
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("听书") {
		t.Error("底条缺少「听书」按钮")
	}
}

// TestReadingStripShowsStatus 听书状态与失败原因必须在阅读页可见。
// 曾经的 bug：错误只写进 status，而阅读页没有状态栏，用户看到的就是「没反应」。
func TestReadingStripShowsStatus(t *testing.T) {
	a := newTestReader()
	a.status = "解码音频失败: audio: unknown format"
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("unknown format") {
		t.Error("阅读页没有显示听书状态，失败会被静默吞掉")
	}
}

// TestSpeedLabel 倍速标签格式。
func TestSpeedLabel(t *testing.T) {
	cases := map[float64]string{1: "1×", 1.25: "1.25×", 1.5: "1.5×", 2: "2×", 0.75: "0.75×"}
	for s, want := range cases {
		if got := speedLabel(s); got != want {
			t.Errorf("speedLabel(%v) = %q, 期望 %q", s, got, want)
		}
	}
}

// TestCycleSpeed 倍速循环并在两端回绕。
func TestCycleSpeed(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.speed = 1
	a.cycleSpeed()
	if a.speed != 1.25 {
		t.Errorf("1 之后应为 1.25，得到 %v", a.speed)
	}
	a.speed = 2
	a.cycleSpeed()
	if a.speed != 0.75 {
		t.Errorf("2 之后应回绕到 0.75，得到 %v", a.speed)
	}
}

// TestPointStart 按段落 idx 找起始时间；没有则 false。
func TestPointStart(t *testing.T) {
	points := []audioPoint{{startMS: 0, endMS: 100, para: 5}, {startMS: 100, endMS: 200, para: 7}}
	if ms, ok := pointStart(points, 7); !ok || ms != 100 {
		t.Errorf("应找到 100ms，得到 %d %v", ms, ok)
	}
	if _, ok := pointStart(points, 99); ok {
		t.Error("不存在的段落应返回 false")
	}
}

// TestSeekWithoutPlayer 没开听书时双击段落应给出提示而不是静默。
func TestSeekWithoutPlayer(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.paraIDs = []int64{0, 1}
	a.seekToParagraph(0)
	if !strings.Contains(a.status, "先点") {
		t.Errorf("应提示先开听书，得到 %q", a.status)
	}
}

// TestToneOverlay 音色浮层列出所有音色并标出当前选择。
func TestToneOverlay(t *testing.T) {
	a := newTestReader()
	a.showTones = true
	a.toneID = "4"
	a.tones = []map[string]any{
		{"key": "74", "title": "成熟大叔音升级版", "description": "超自然"},
		{"key": "4", "title": "成熟大叔音", "description": "经典"},
	}
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	for _, want := range []string{"朗读音色", "● 成熟大叔音", "○ 成熟大叔音升级版"} {
		if !tt.HasText(want) {
			t.Errorf("音色浮层缺少: %q", want)
		}
	}
}

// TestOrderTones 音色候选顺序：选中的排最前，其余保持原序。
func TestOrderTones(t *testing.T) {
	list := []map[string]any{
		{"key": "74", "title": "大叔升级版"},
		{"key": "4", "title": "成熟大叔音"},
		{"key": "1", "title": "甜美女声"},
	}
	got := orderTones(list, "4")
	if len(got) != 3 || got[0].id != "4" {
		t.Fatalf("选中音色应排最前: %+v", got)
	}
	if got[1].id != "74" || got[2].id != "1" {
		t.Errorf("其余应保持原序: %+v", got)
	}
	if all := orderTones(list, ""); all[0].id != "74" {
		t.Errorf("未选音色时应保持原序: %+v", all)
	}
	if n := len(orderTones(nil, "4")); n != 0 {
		t.Errorf("空列表应返回 0 项，得到 %d", n)
	}
}

// TestReadingStripHasHomeButton 阅读页必须有回书架的出口。
func TestReadingStripHasHomeButton(t *testing.T) {
	a := newTestReader()
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("书架") {
		t.Fatal("阅读页没有「书架」按钮，进去就出不来")
	}
}

// TestClickHomeFromReading 点「书架」必须真的切回首页。
func TestClickHomeFromReading(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader() // 未登录 → 走本地书架，不联网
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	if err := tt.Click("书架"); err != nil {
		t.Fatalf("点击书架失败: %v", err)
	}
	// 事件要等 goroutine 送到，多刷几帧
	for i := 0; i < 50 && a.mode != modeHome; i++ {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if a.mode != modeHome {
		t.Fatalf("点书架后应回到首页，当前模式 %d", a.mode)
	}
}

// TestSettingsReachableEverywhere 设置浮层在任何页面都能打开（以前只在阅读页）。
func TestSettingsReachableEverywhere(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	a := newTestReader()
	a.mode = modeHome
	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()

	if !tt.HasText("设置") {
		t.Fatal("首页顶栏没有「设置」按钮")
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("点击设置失败: %v", err)
	}
	tt.Frame()
	if !a.showSettings {
		t.Error("点击后设置浮层未打开")
	}
	if !tt.HasText("阅读设置") {
		t.Error("设置浮层内容未渲染")
	}
}

// TestReadingStripFits 底条按钮不能挤出窗口：一旦溢出，最右边的按钮就等于消失。
func TestReadingStripFits(t *testing.T) {
	// 900 ≈ 150% 缩放下 1400 物理像素对应的逻辑宽度
	for _, winW := range []int{900, 1000, 1200, 1400, 1700} {
		t.Run(fmt.Sprintf("%dpx", winW), func(t *testing.T) {
			a := newTestReader()
			// 用最长的状态文字：缓冲进度 + 音色名，这是底条最挤的时刻
			a.status = "缓冲中 11264 KB · 成熟大叔音升级版"
			tt := ui.NewTester(a.view, winW, 800)
			tt.Frame()
			for _, label := range []string{"书架", "上一章", "听书", "书签", "目录", "设置"} {
				r, ok := tt.Find(label)
				if !ok {
					t.Errorf("底条缺少按钮 %q（被挤出或未渲染）", label)
					continue
				}
				if r.X < 0 || r.X+r.W > float32(winW) {
					t.Errorf("按钮 %q 溢出窗口: x=%.0f w=%.0f 窗口=%d", label, r.X, r.W, winW)
				}
			}
		})
	}
}

// TestPercent 章内进度：边界与除零。
func TestPercent(t *testing.T) {
	cases := []struct {
		y, maxY float32
		want    int
	}{
		{0, 0, 0}, {0, 100, 0}, {50, 100, 50}, {100, 100, 100},
		{200, 100, 100}, {-10, 100, 0},
	}
	for _, c := range cases {
		if got := percent(c.y, c.maxY); got != c.want {
			t.Errorf("percent(%v,%v) = %d, 期望 %d", c.y, c.maxY, got, c.want)
		}
	}
}

// TestDetailBackReturns 详情页「返回」应回到进来时的列表。
func TestDetailBackReturns(t *testing.T) {
	a := newTestReader()
	a.books = []map[string]any{{"id": "1", "title": "剑来"}}
	a.mode = modeSearch
	a.openDetail("1") // 只记录来源，不联网（goroutine 内的请求结果会被丢弃）
	if a.backMode != modeSearch {
		t.Fatalf("应记录来源为搜索页，得到 %d", a.backMode)
	}
	a.detail = newTestDetail()
	a.mode = modeDetail

	tt := ui.NewTester(a.view, 1000, 800)
	tt.Frame()
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("点不到返回按钮: %v", err)
	}
	tt.Frame()
	if a.mode != modeSearch {
		t.Errorf("返回后应回到搜索页，当前 %d", a.mode)
	}
}

// TestChapterListEmpty 空目录不应崩，应给出提示。
func TestChapterListEmpty(t *testing.T) {
	a := newTestReader()
	a.mode = modeChapters
	a.chapters = nil
	tt := ui.NewTester(a.view, 800, 600)
	tt.Frame()
	if !tt.HasText("没有目录") {
		t.Error("空目录缺少提示")
	}
}

// TestHistoryPane 云端历史页应显示书名、进度与同步按钮。
func TestHistoryPane(t *testing.T) {
	a := newTestReader()
	a.mode = modeHistory
	a.history = []map[string]any{
		{
			"title":             "历史书A",
			"author":            "作者A",
			"progress":          0.42,
			"updatedAt":         "2026-11-01T00:00:00Z",
			"lastReadChapterId": "ch9",
			"book":              map[string]any{"id": "b1", "title": "历史书A"},
		},
	}
	tt := ui.NewTester(a.view, 800, 600)
	tt.Frame()
	if !tt.HasText("历史书A") {
		t.Error("历史页缺少书名")
	}
	if !tt.HasText("42%") {
		t.Error("历史页缺少进度")
	}
	if !tt.HasText("同步到本地书架") {
		t.Error("历史页缺少同步按钮")
	}
}
