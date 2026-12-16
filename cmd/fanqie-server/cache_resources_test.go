package main

import (
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
)

func writeCacheResourceTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cacheResourcesByBook(t *testing.T, resources []cacheResource) map[string]cacheResource {
	t.Helper()
	byBook := make(map[string]cacheResource, len(resources))
	for _, resource := range resources {
		byBook[resource.BookID] = resource
		if resource.Key == "" || resource.Kind != "chapters" || !resource.Deletable {
			t.Fatalf("条目缺少必要字段: %+v", resource)
		}
	}
	return byBook
}

func TestCacheResourcesChaptersSelectiveDelete(t *testing.T) {
	isolateSettingsDirs(t)
	root := fcutil.ChapterCacheDir()
	chapterA1 := filepath.Join(root, "book-a", "chapter-a1.json")
	chapterA2 := filepath.Join(root, "book-a", "chapter-a2.json")
	chapterB1 := filepath.Join(root, "book-b", "chapter-b1.json")
	writeCacheResourceTestFile(t, chapterA1, `{"content":"a1","paraIdx":[0]}`)
	writeCacheResourceTestFile(t, chapterA2, `{"content":"a2","paraIdx":[0]}`)
	writeCacheResourceTestFile(t, chapterB1, `{"content":"b1","paraIdx":[0]}`)

	g := newGateway()
	value, err := g.mCacheResources(map[string]any{"kind": "chapters"})
	if err != nil {
		t.Fatal(err)
	}
	resources, ok := value.([]cacheResource)
	if !ok {
		t.Fatalf("cacheResources 返回类型不对: %T", value)
	}
	byBook := cacheResourcesByBook(t, resources)
	if len(byBook) != 2 {
		t.Fatalf("应按两本书聚合，实际 %+v", resources)
	}
	if got := byBook["book-a"].Files; got != 2 {
		t.Fatalf("book-a files = %d, want 2", got)
	}
	if got := byBook["book-a"].Bytes; got <= 0 {
		t.Fatalf("book-a bytes = %d, want > 0", got)
	}
	if got := byBook["book-b"].Files; got != 1 {
		t.Fatalf("book-b files = %d, want 1", got)
	}

	t.Run("emptyKeysDoesNothing", func(t *testing.T) {
		result, err := g.mClearCacheEntries(map[string]any{"kind": "chapters", "keys": []any{}})
		if err != nil {
			t.Fatal(err)
		}
		summary := result.(map[string]any)
		if fcutil.Num(summary["removed"]) != 0 || fcutil.Num(summary["bytes"]) != 0 {
			t.Fatalf("空 keys 应返回零删除: %+v", summary)
		}
		for _, path := range []string{chapterA1, chapterA2, chapterB1} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("空 keys 不应删除 %s: %v", path, err)
			}
		}
	})

	t.Run("invalidKeyRejectsWholeRequest", func(t *testing.T) {
		for _, key := range []string{"../book-b/chapter-b1.json", "/absolute/chapter.json", "cr1.not-base64", ".."} {
			_, err := g.mClearCacheEntries(map[string]any{
				"kind": "chapters",
				"keys": []any{byBook["book-a"].Key, key},
			})
			if err == nil {
				t.Fatalf("非法 key %q 应报错", key)
			}
			for _, path := range []string{chapterA1, chapterA2, chapterB1} {
				if _, statErr := os.Stat(path); statErr != nil {
					t.Fatalf("非法 key %q 不应产生部分删除，%s: %v", key, path, statErr)
				}
			}
		}
	})

	result, err := g.mClearCacheEntries(map[string]any{
		"kind": "chapters",
		"keys": []any{byBook["book-a"].Key},
	})
	if err != nil {
		t.Fatal(err)
	}
	summary := result.(map[string]any)
	if summary["removed"] != 2 {
		t.Fatalf("removed = %v, want 2", summary["removed"])
	}
	if summary["bytes"] != byBook["book-a"].Bytes {
		t.Fatalf("bytes = %v, want %d", summary["bytes"], byBook["book-a"].Bytes)
	}
	for _, path := range []string{chapterA1, chapterA2} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("选中的 book-a 文件应删除: %s, err=%v", path, err)
		}
	}
	if _, err := os.Stat(chapterB1); err != nil {
		t.Fatalf("未选中的 book-b 不应被删除: %v", err)
	}
}
