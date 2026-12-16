package offline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fanqie-go/internal/fcutil"
)

// resetOffline 每个测试换一个干净的数据目录与内存索引
func resetOffline(t *testing.T) {
	t.Helper()
	fcutil.InitRoot(t.TempDir())
	mu.Lock()
	tasks = map[string]*task{}
	loaded = true
	mu.Unlock()
	dramaManifestMu.Lock()
	dramaManifestCache = map[string]DramaMeta{}
	dramaManifestLoaded = false
	dramaManifestMu.Unlock()
}

func TestStartRejectsEmpty(t *testing.T) {
	resetOffline(t)
	if _, err := Start(nil, "", "书名", []string{"c1"}, Options{}); err == nil {
		t.Fatal("空 bookId 应报错")
	}
	if _, err := Start(nil, "bk1", "书名", nil, Options{}); err == nil {
		t.Fatal("没有章节应报错")
	}
	if _, err := Start(nil, "bk1", "书名", []string{"c1"}, Options{}); err == nil {
		t.Fatal("接口为空应报错")
	}
}

func TestStartKeepsIndex(t *testing.T) {
	resetOffline(t)
	// 不真的下载：只验证索引落盘与进度初值（api=nil 会在 Start 里被挡，这里直接造 task）
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{
		Item:       Item{BookID: "bk2", Title: "测试书", Total: 3, State: StateDownloading, StartedAt: 1},
		ChapterIDs: []string{"a", "b", "c"},
	}
	mu.Lock()
	ensureLoaded()
	tasks["bk2"] = tk
	mu.Unlock()
	save(tk)

	text, err := os.ReadFile(indexPath("bk2"))
	if err != nil {
		t.Fatalf("索引应落盘：%v", err)
	}
	var rec record
	if err := json.Unmarshal(text, &rec); err != nil {
		t.Fatalf("索引应是合法 JSON：%v", err)
	}
	if rec.BookID != "bk2" || rec.Total != 3 || len(rec.ChapterIDs) != 3 {
		t.Fatalf("索引内容不对：%+v", rec)
	}
	if rec.UpdatedAt == 0 {
		t.Fatal("索引应带更新时间")
	}
}

func TestListFillsRealCachedAndChapters(t *testing.T) {
	resetOffline(t)
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{
		Item:       Item{BookID: "bk-cache", Title: "进度书", Total: 10, State: StateDone, StartedAt: 1},
		ChapterIDs: []string{"a1", "a2", "a3", "a4"},
	}
	mu.Lock()
	ensureLoaded()
	tasks["bk-cache"] = tk
	mu.Unlock()
	for _, id := range []string{"a1", "a2"} {
		writeOfflineChapter(t, "bk-cache", id, "正文", 0)
	}

	items := List()
	if len(items) != 1 {
		t.Fatalf("应返回 1 条离线记录，实际 %#v", items)
	}
	it := items[0]
	if it.Chapters != 4 || it.Cached != 2 {
		t.Fatalf("List 应按真实落盘补 chapters/cached：%#v", it)
	}
}

func TestListReclassifiesMisclassifiedComicFromContent(t *testing.T) {
	resetOffline(t)
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{
		Item:       Item{BookID: "novel-with-images", Title: "图文小说", Total: 3, State: StateDone, Comic: true},
		ChapterIDs: []string{"c1", "c2", "c3"},
	}
	mu.Lock()
	ensureLoaded()
	tasks["novel-with-images"] = tk
	mu.Unlock()
	for _, id := range tk.rec.ChapterIDs {
		writeOfflineChapter(t, tk.rec.BookID, id, strings.Repeat("正文", 500), 1)
	}

	items := List()
	if len(items) != 1 || items[0].Comic {
		t.Fatalf("少量插图的小说不应继续归为漫画：%#v", items)
	}
}

func TestListSortsDownloadingFirst(t *testing.T) {
	resetOffline(t)
	mk := func(id, state string, updated int64) *task {
		tk := &task{cancel: make(chan struct{})}
		tk.rec = record{Item: Item{BookID: id, Title: id, State: state, UpdatedAt: updated}}
		return tk
	}
	mu.Lock()
	tasks["done-old"] = mk("done-old", StateDone, 10)
	tasks["doing"] = mk("doing", StateDownloading, 1)
	tasks["done-new"] = mk("done-new", StateDone, 99)
	mu.Unlock()

	got := List()
	if len(got) != 3 {
		t.Fatalf("应有 3 条记录，实际 %d", len(got))
	}
	if got[0].BookID != "doing" {
		t.Fatalf("正在下载的应排最前，实际 %s", got[0].BookID)
	}
	if got[1].BookID != "done-new" || got[2].BookID != "done-old" {
		t.Fatalf("其余按更新时间倒序，实际 %s / %s", got[1].BookID, got[2].BookID)
	}
}

func TestCancelAndRemove(t *testing.T) {
	resetOffline(t)
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{Item: Item{BookID: "bk3", Title: "t", Total: 2, State: StateDownloading}}
	mu.Lock()
	tasks["bk3"] = tk
	mu.Unlock()

	it, err := Cancel("bk3")
	if err != nil {
		t.Fatalf("取消应成功：%v", err)
	}
	if it.State != StateCanceled {
		t.Fatalf("取消后状态应为 canceled，实际 %s", it.State)
	}
	if !tk.stopped() {
		t.Fatal("取消后后台循环应能看到停止信号")
	}
	if err := Remove("bk3"); err != nil {
		t.Fatalf("删除应成功：%v", err)
	}
	if _, ok := Status("bk3"); ok {
		t.Fatal("删除后不应还能查到")
	}
	if _, err := os.Stat(indexPath("bk3")); !os.IsNotExist(err) {
		t.Fatal("删除后索引文件应消失")
	}
}

func TestProtectedIDs(t *testing.T) {
	resetOffline(t)
	tk := &task{cancel: make(chan struct{})}
	tk.rec = record{Item: Item{BookID: "bk4"}, ChapterIDs: []string{"c1", "c2"}}
	mu.Lock()
	tasks["bk4"] = tk
	mu.Unlock()

	got := ProtectedIDs()
	if len(got) != 2 {
		t.Fatalf("应有 2 个受保护章节，实际 %d", len(got))
	}
	if _, ok := got["c1"]; !ok {
		t.Fatal("c1 应在保护名单里")
	}
}

func TestEnsureLoadedResumesInterrupted(t *testing.T) {
	root := t.TempDir()
	fcutil.InitRoot(root)
	mu.Lock()
	tasks = nil
	loaded = false
	mu.Unlock()

	// 模拟上次关掉时还在下载：重新加载后应标成已中断
	rec := record{Item: Item{BookID: "bk5", Title: "t", Total: 5, State: StateDownloading}, ChapterIDs: []string{"x"}}
	if err := os.MkdirAll(fcutil.OfflineDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(fcutil.OfflineDir(), "bk5.json"), text, 0o644); err != nil {
		t.Fatal(err)
	}

	it, ok := Status("bk5")
	if !ok {
		t.Fatal("应能读到磁盘上的索引")
	}
	if it.State != StateCanceled {
		t.Fatalf("未下完的记录应标成 canceled，实际 %s", it.State)
	}
	if it.Error == "" {
		t.Fatal("应说明上次被中断")
	}
}
