package chapters

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fanqie-go/internal/fcutil"
)

func resetCache(t *testing.T) {
	t.Helper()
	fcutil.InitRoot(t.TempDir())
	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
}

func TestRegisterBook(t *testing.T) {
	resetCache(t)
	RegisterBook("bk1", []string{"c1", "c2", "c3"})
	withCache(func(c *cacheState) {
		if len(c.books) != 3 {
			t.Fatalf("期望登记 3 个章节，实际 %d", len(c.books))
		}
		for _, id := range []string{"c1", "c2", "c3"} {
			be, ok := c.books[id]
			if !ok {
				t.Fatalf("章节 %s 未登记", id)
			}
			if be.bookID != "bk1" {
				t.Fatalf("章节 %s 归属错误：%s", id, be.bookID)
			}
			if len(be.ids) != 3 || be.ids[0] != "c1" {
				t.Fatalf("章节 %s 的全书章节列表错误：%v", id, be.ids)
			}
		}
	})
}

func TestWriteReadCached(t *testing.T) {
	resetCache(t)
	data := ChapterData{Content: "第一段\n第二段", ParaIdx: []int64{0, -1, 3}}
	writeCached("rt-1", &data)

	got, ok := readCached("rt-1")
	if !ok || !reflect.DeepEqual(got, data) {
		t.Fatalf("内存命中不符：ok=%v got=%+v", ok, got)
	}

	// 清掉内存后应从磁盘命中
	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
	got2, ok := readCached("rt-1")
	if !ok || !reflect.DeepEqual(got2, data) {
		t.Fatalf("磁盘命中不符：ok=%v got=%+v", ok, got2)
	}
}

func TestChapterPathsByBookAndLegacyFallback(t *testing.T) {
	resetCache(t)
	data := ChapterData{Content: "按书归档", ParaIdx: []int64{0, -1}}
	RegisterBook("bk-dir", []string{"ch-dir"})
	writeCached("ch-dir", &data)

	newPath := filepath.Join(fcutil.ChapterCacheDir(), "bk-dir", "ch-dir.json")
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("新正文应写入书目录：%v", err)
	}
	if _, err := os.Stat(chapterFile("ch-dir")); !os.IsNotExist(err) {
		t.Fatal("新写入不应再铺平在缓存根目录")
	}

	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
	got, ok := readCached("ch-dir")
	if !ok || got.Content != data.Content {
		t.Fatalf("书目录缓存读取失败：ok=%v got=%+v", ok, got)
	}

	if err := os.Remove(newPath); err != nil {
		t.Fatal(err)
	}
	legacyData := ChapterData{Content: "旧平铺", ParaIdx: []int64{1}}
	raw, err := json.Marshal(legacyData)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chapterFile("ch-dir"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
	got, ok = readCached("ch-dir")
	if !ok || got.Content != legacyData.Content {
		t.Fatalf("旧平铺缓存应继续可读：ok=%v got=%+v", ok, got)
	}

	otherPath := filepath.Join(fcutil.ChapterCacheDir(), "bk-other", "ch-dir.json")
	if err := os.MkdirAll(filepath.Dir(otherPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	writeCached("ch-dir", &data)
	Reset("ch-dir")
	for _, path := range []string{newPath, chapterFile("ch-dir"), otherPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("Reset 应删除所有副本 %s：%v", path, err)
		}
	}
}

func TestUnregisteredChapterUsesItemsDir(t *testing.T) {
	resetCache(t)
	writeCached("orphan-1", &ChapterData{Content: "未登记", ParaIdx: []int64{0}})
	path := filepath.Join(fcutil.ChapterCacheDir(), "_items", "orphan-1", "orphan-1.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("未登记章节应写入 _items：%v", err)
	}
	if !HasChapter("orphan-1") {
		t.Fatal("_items 中的章节应可命中")
	}
}

func TestReadCachedMalformed(t *testing.T) {
	resetCache(t)
	if err := os.MkdirAll(fcutil.ChapterCacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	// 缺 paraIdx 字段：与 Rust serde 必填字段语义一致，视为无缓存
	if err := os.WriteFile(chapterFile("bad1"), []byte(`{"content":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCached("bad1"); ok {
		t.Fatal("缺 paraIdx 的缓存文件应视为无缓存")
	}
	// 非 JSON：视为无缓存
	if err := os.WriteFile(chapterFile("bad2"), []byte("not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCached("bad2"); ok {
		t.Fatal("非法 JSON 缓存文件应视为无缓存")
	}
}

func TestPrune(t *testing.T) {
	resetCache(t)
	dir := fcutil.ChapterCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	for i := 0; i < DISK_SIZE+5; i++ {
		p := filepath.Join(dir, fmt.Sprintf("prune-%04d.json", i))
		if err := os.WriteFile(p, []byte(`{"content":"x","paraIdx":[0]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		st := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, st, st); err != nil {
			t.Fatal(err)
		}
	}
	Prune()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != DISK_SIZE {
		t.Fatalf("清理后应剩 %d 个文件，实际 %d", DISK_SIZE, len(entries))
	}
	for _, id := range []string{"prune-0000", "prune-0004"} {
		if _, err := os.Stat(filepath.Join(dir, id+".json")); !os.IsNotExist(err) {
			t.Fatalf("%s 应已被清理", id)
		}
	}
	keep := filepath.Join(dir, fmt.Sprintf("prune-%04d.json", DISK_SIZE+4))
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("最新文件应保留：%v", err)
	}
}

// TestPruneKeepsOffline 离线书下载的章节不能被清理掉：删了用户就白下了。
func TestPruneKeepsOffline(t *testing.T) {
	resetCache(t)
	SetProtectFn(nil)
	dir := fcutil.ChapterCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	// 最旧的两个文件名就是离线章节，本该被淘汰却要留下
	protected := map[string]struct{}{"keep-0000": {}, "keep-0001": {}}
	for i := 0; i < DISK_SIZE+2; i++ {
		p := filepath.Join(dir, fmt.Sprintf("keep-%04d.json", i))
		if err := os.WriteFile(p, []byte(`{"content":"x","paraIdx":[0]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		st := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, st, st); err != nil {
			t.Fatal(err)
		}
	}
	SetProtectFn(func() map[string]struct{} { return protected })
	defer SetProtectFn(nil)

	Prune()

	for _, id := range []string{"keep-0000", "keep-0001"} {
		if _, err := os.Stat(filepath.Join(dir, id+".json")); err != nil {
			t.Fatalf("离线章节 %s 不应被清理：%v", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "keep-0002.json")); !os.IsNotExist(err) {
		t.Fatal("未受保护的旧章节应被清理")
	}
}

func TestPruneRecursiveAndKeepsNestedOffline(t *testing.T) {
	resetCache(t)
	SetProtectFn(nil)
	defer SetProtectFn(nil)

	base := time.Now().Add(-2 * time.Hour)
	protectedID := "nested-0000"
	protected := map[string]struct{}{protectedID: {}}
	SetProtectFn(func() map[string]struct{} { return protected })

	for i := 0; i < DISK_SIZE+2; i++ {
		group := "bk-nested"
		if i%2 == 1 {
			group = "_items"
		}
		id := fmt.Sprintf("nested-%04d", i)
		dir := filepath.Join(fcutil.ChapterCacheDir(), group)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, id+".json")
		if err := os.WriteFile(p, []byte(`{"content":"x","paraIdx":[0]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		st := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, st, st); err != nil {
			t.Fatal(err)
		}
	}
	Prune()

	protectedPath := filepath.Join(fcutil.ChapterCacheDir(), "bk-nested", protectedID+".json")
	if _, err := os.Stat(protectedPath); err != nil {
		t.Fatalf("书目录中的离线章节不应删除：%v", err)
	}
	oldPath := filepath.Join(fcutil.ChapterCacheDir(), "_items", "nested-0001.json")
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("递归扫描发现的旧章节应被清理：%v", err)
	}
	newestGroup := "bk-nested"
	if (DISK_SIZE+1)%2 == 1 {
		newestGroup = "_items"
	}
	newestPath := filepath.Join(fcutil.ChapterCacheDir(), newestGroup, fmt.Sprintf("nested-%04d.json", DISK_SIZE+1))
	if _, err := os.Stat(newestPath); err != nil {
		t.Fatalf("最新章节应保留：%v", err)
	}
}

// TestStoreChapter 离线下载落盘走的就是在线阅读的缓存文件，读完能直接命中。
func TestStoreChapter(t *testing.T) {
	resetCache(t)
	if StoreChapter("sc-1", "") {
		t.Fatal("空正文不应写入")
	}
	if StoreChapter("sc-2", "<p></p>") {
		t.Fatal("解析不出段落的正文不应写入")
	}
	xhtml := `<article><p>第一段正文</p><p>第二段正文</p></article>`
	if !StoreChapter("sc-3", xhtml) {
		t.Fatal("正常正文应写入成功")
	}
	if !HasChapter("sc-3") {
		t.Fatal("写入后 HasChapter 应为 true")
	}
	got, ok := readCached("sc-3")
	if !ok || got.Content == "" || len(got.ParaIdx) == 0 {
		t.Fatalf("离线写入的章节应能被在线读取命中：ok=%v data=%+v", ok, got)
	}
}

// TestOfflineDir 离线索引与章节缓存分开放（InitRoot 只认第一次，这里沿用当前根目录）。
func TestOfflineDir(t *testing.T) {
	// 章节缓存在 <root>/cache/chapters，离线索引应是同级的 <root>/offline
	want := filepath.Join(filepath.Dir(filepath.Dir(fcutil.ChapterCacheDir())), "offline")
	if got := fcutil.OfflineDir(); got != want {
		t.Fatalf("OfflineDir = %s，期望 %s", got, want)
	}
}

// TestReadCachedDecodesLegacyEntityContent 旧版 cleanFragment 落盘的正文带着未解码实体，
// 读缓存时要单遍解码、回写，并且内存/磁盘/再次读取都不残留。
func TestReadCachedDecodesLegacyEntityContent(t *testing.T) {
	resetCache(t)
	if err := os.MkdirAll(fcutil.ChapterCacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"content":"&#34;大明十六帝&#34;\n&#34;拉倒吧你。&#34;\n&#x22;好&#x22;&quot;行&quot;","paraIdx":[0,1,2]}`
	if err := os.WriteFile(chapterFile("legacy-quote"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	got, ok := readCached("legacy-quote")
	if !ok {
		t.Fatal("旧实体缓存应可读（不能因判坏直接丢章）")
	}
	want := "\"大明十六帝\"\n\"拉倒吧你。\"\n\"好\"\"行\""
	if got.Content != want {
		t.Fatalf("旧缓存正文未正确解码：got=%q want=%q", got.Content, want)
	}
	if strings.Contains(got.Content, "&#") || strings.Contains(got.Content, "&quot;") {
		t.Fatalf("解码后仍含 HTML 实体：%q", got.Content)
	}
	if !reflect.DeepEqual(got.ParaIdx, []int64{0, 1, 2}) {
		t.Fatalf("段索引不应改变：%v", got.ParaIdx)
	}

	// 回写后的磁盘缓存应带版本号且正文已解码
	rewritten, err := os.ReadFile(preferredChapterFile("legacy-quote", ""))
	if err != nil {
		t.Fatalf("解码后应回写磁盘缓存：%v", err)
	}
	var disk chapterDiskFile
	if err := json.Unmarshal(rewritten, &disk); err != nil {
		t.Fatal(err)
	}
	if disk.CacheVersion != chapterCacheVersion || disk.Content != want {
		t.Fatalf("回写内容不符：%+v", disk)
	}

	// 清掉内存后从磁盘再读，结果仍然正确且不会二次解码
	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
	got2, ok := CachedData("legacy-quote")
	if !ok || got2.Content != want {
		t.Fatalf("磁盘二次命中不符：ok=%v got=%q", ok, got2.Content)
	}
}

// TestReadCachedDecodesLegacyMemoryHit 内存命中同样要处理旧版残留实体。
func TestReadCachedDecodesLegacyMemoryHit(t *testing.T) {
	resetCache(t)
	withCache(func(c *cacheState) {
		c.mem["mem-quote"] = ChapterData{Content: "&#34;内存旧正文&#34;", ParaIdx: []int64{0}}
		c.memOrder = append(c.memOrder, "mem-quote")
	})
	got, ok := readCached("mem-quote")
	if !ok {
		t.Fatal("内存缓存应命中")
	}
	if want := "\"内存旧正文\""; got.Content != want {
		t.Fatalf("内存旧缓存未解码：got=%q want=%q", got.Content, want)
	}
}

// TestReadCachedLegacyCleanContentUnchanged 无实体残留的老缓存保持原样命中，不触发回写。
func TestReadCachedLegacyCleanContentUnchanged(t *testing.T) {
	resetCache(t)
	if err := os.MkdirAll(fcutil.ChapterCacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{"content":"正常正文\n第二段","paraIdx":[0,1]}`
	path := chapterFile("legacy-clean")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := readCached("legacy-clean")
	if !ok || got.Content != "正常正文\n第二段" {
		t.Fatalf("正常老缓存命中不符：ok=%v got=%+v", ok, got)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("无变化不应搬动缓存文件：%v", err)
	}
	if string(onDisk) != raw {
		t.Fatalf("无实体残留章节不应被重写：%s", onDisk)
	}
	// GetChapter 正常缓存命中路径也不应联网（api 传 nil 即可验证）。
	RegisterBook("", []string{"legacy-clean"})
	ch, err := GetChapter(nil, "legacy-clean")
	if err != nil || ch.Content != "正常正文\n第二段" {
		t.Fatalf("正常缓存应直接命中：err=%v data=%+v", err, ch)
	}
}

// TestCachedEntityNotDoubleDecoded 修复版解析器把 &amp;#34; 解成字面量 &#34;，
// 写入的新缓存带版本号，之后读缓存不能把它再次解成引号。
func TestCachedEntityNotDoubleDecoded(t *testing.T) {
	resetCache(t)
	data, ok := StoreChapterDetail("amp-entity", `<p>&amp;#34;保持字面量&amp;#34;</p>`)
	if !ok {
		t.Fatal("正文应写入成功")
	}
	const want = "&#34;保持字面量&#34;"
	if data.Content != want {
		t.Fatalf("解析阶段单遍解码不符：got=%q want=%q", data.Content, want)
	}
	cacheMu.Lock()
	cache = newCacheState()
	cacheMu.Unlock()
	got, ok := readCached("amp-entity")
	if !ok || got.Content != want {
		t.Fatalf("读缓存不应二次解码：ok=%v got=%q want=%q", ok, got.Content, want)
	}
}
