package chapters

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
