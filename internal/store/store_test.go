package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestStore(t *testing.T) {
	// 数据根只用于缓存；配置文件固定写到隔离后的 ConfigDir。
	root := t.TempDir()
	fcutil.InitRoot(root)
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())

	t.Run("BookshelfRoundTrip", func(t *testing.T) {
		b1 := map[string]any{"book": map[string]any{"id": "b1", "title": "书一"}}
		b2 := map[string]any{"book": map[string]any{"id": "b2", "title": "书二"}}

		got := AddToBookshelf(b1).([]any)
		if len(got) != 1 {
			t.Fatalf("首次加入后长度 = %d, want 1", len(got))
		}
		got = AddToBookshelf(b2).([]any)
		if len(got) != 2 || fcutil.StrOf(at(at(got[0], "book"), "id")) != "b2" {
			t.Fatalf("新书应插到队首: %v", got)
		}
		got = AddToBookshelf(b1).([]any)
		if len(got) != 2 {
			t.Fatal("重复 id 不应重复加入")
		}
		if len(GetBookshelf().([]any)) != 2 {
			t.Fatal("GetBookshelf 与内存态不符")
		}

		got = RemoveFromBookshelf("b1").([]any)
		if len(got) != 1 || fcutil.StrOf(at(at(got[0], "book"), "id")) != "b2" {
			t.Fatalf("移除后剩 b2: %v", got)
		}

		up := UpdateBookshelfItem("b2", map[string]any{"progress": json.Number("50")}).([]any)
		if len(up) != 1 {
			t.Fatalf("更新后长度不符: %v", up)
		}
		b2m := up[0].(map[string]any)
		if b2m["progress"] != json.Number("50") {
			t.Fatalf("progress 未合并: %v", b2m["progress"])
		}
		if s, _ := b2m["updatedAt"].(string); s == "" {
			t.Fatal("更新应写入 updatedAt")
		}
		// 文件往返校验
		data, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "bookshelf.json"))
		if err != nil {
			t.Fatal(err)
		}
		fileShelf, err := decodeStrict(data)
		if err != nil {
			t.Fatalf("bookshelf.json 非法: %v", err)
		}
		if len(fileShelf.([]any)) != 1 {
			t.Fatalf("落盘书架长度 = %d", len(fileShelf.([]any)))
		}
		if _, err := os.Stat(filepath.Join(fcutil.DataDir(), "bookshelf.json")); !os.IsNotExist(err) {
			t.Fatal("bookshelf.json 不应写到数据目录")
		}
		if miss := UpdateBookshelfItem("nope", map[string]any{"x": json.Number("1")}).([]any); len(miss) != 1 {
			t.Fatal("更新不存在的书不应改变书架")
		}
	})

	t.Run("ReplaceBookshelf", func(t *testing.T) {
		ReplaceBookshelf("weird")
		raw, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "bookshelf.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "\"weird\"" {
			t.Fatalf("非数组 items 应原样落盘, got %q", raw)
		}
		if got := GetBookshelf().([]any); len(got) != 0 {
			t.Fatalf("非数组文件读取应回退为空书架, got %v", got)
		}
		ReplaceBookshelf([]any{})
		if got := GetBookshelf().([]any); len(got) != 0 {
			t.Fatalf("空数组替换后应为空, got %v", got)
		}
	})

	t.Run("ShelfGroups", func(t *testing.T) {
		// 没有文件时：固定形状 { groups: [], books: {} }
		empty := GetShelfGroups().(map[string]any)
		if g, ok := empty["groups"].([]any); !ok || len(g) != 0 {
			t.Fatalf("默认 groups 应为空数组, got %v", empty["groups"])
		}
		if b, ok := empty["books"].(map[string]any); !ok || len(b) != 0 {
			t.Fatalf("默认 books 应为空对象, got %v", empty["books"])
		}
		// 保存后原样读回
		groups := map[string]any{
			"groups": []any{map[string]any{"id": "g1", "name": "追更"}},
			"books":  map[string]any{"42": "g1"},
		}
		SaveShelfGroups(groups)
		got := GetShelfGroups().(map[string]any)
		if len(got["groups"].([]any)) != 1 || fcutil.StrOf(at(got["groups"].([]any)[0], "name")) != "追更" {
			t.Fatalf("分组读回不符: %v", got)
		}
		if got["books"].(map[string]any)["42"] != "g1" {
			t.Fatalf("分组成员读回不符: %v", got)
		}
		// 形状不对的文件要回退成空
		_ = os.WriteFile(filepath.Join(fcutil.ConfigDir(), "shelf_groups.json"), []byte(`"weird"`), 0o644)
		if got := GetShelfGroups().(map[string]any); len(got["groups"].([]any)) != 0 || len(got["books"].(map[string]any)) != 0 {
			t.Fatalf("非法文件应回退为空, got %v", got)
		}
		// groups 不是数组、books 不是对象时同样回退
		_ = os.WriteFile(filepath.Join(fcutil.ConfigDir(), "shelf_groups.json"),
			[]byte(`{"groups": "x", "books": [1,2]}`), 0o644)
		if got := GetShelfGroups().(map[string]any); len(got["groups"].([]any)) != 0 || len(got["books"].(map[string]any)) != 0 {
			t.Fatalf("形状不对应回退为空, got %v", got)
		}
	})

	t.Run("Settings", func(t *testing.T) {
		s := GetSettings().(map[string]any)
		defaults := map[string]string{
			"fontSize": "18", "lineHeight": "1.8", "pageWidth": "720", "theme": "auto",
			"fontFamily": "serif", "readingMode": "scroll", "paraSpacing": "0.6",
		}
		for k, v := range defaults {
			if got := fcutil.StrOf(s[k]); got != v {
				t.Errorf("默认 %s = %q, want %q", k, got, v)
			}
		}
		if s["indent"] != true {
			t.Errorf("默认 indent = %v, want true", s["indent"])
		}

		SaveSettings(map[string]any{"fontSize": json.Number("22")})
		s2 := GetSettings().(map[string]any)
		if len(s2) != 1 || fcutil.StrOf(s2["fontSize"]) != "22" {
			t.Fatalf("save_settings 为整体替换（不合并），got %v", s2)
		}
	})

	t.Run("AppState", func(t *testing.T) {
		if got := GetAppState().(map[string]any); len(got) != 0 {
			t.Fatalf("缺失 app-state 应返回空对象, got %v", got)
		}
		state := map[string]any{
			"sidebarTabLimit": json.Number("6"),
			"dramaProgress": map[string]any{
				"series-1": map[string]any{"index": json.Number("3")},
			},
		}
		SaveAppState(state)
		got := GetAppState().(map[string]any)
		if fcutil.StrOf(got["sidebarTabLimit"]) != "6" {
			t.Fatalf("app-state 读回不符: %v", got)
		}
		if _, err := os.Stat(filepath.Join(fcutil.ConfigDir(), "app-state.json")); err != nil {
			t.Fatalf("app-state.json 未落盘: %v", err)
		}
		SaveSettings(map[string]any{"fontSize": json.Number("22")})
		if got := GetAppState().(map[string]any); fcutil.StrOf(got["sidebarTabLimit"]) != "6" {
			t.Fatalf("保存 settings 不应冲掉 app-state: %v", got)
		}
	})

	t.Run("BackgroundImage", func(t *testing.T) {
		if got := GetBackgroundImage(); len(got) != 0 {
			t.Fatalf("missing background should be empty, got %d bytes", len(got))
		}
		data := []byte("webp-background-bytes")
		if err := SaveBackgroundImage(data); err != nil {
			t.Fatalf("save background: %v", err)
		}
		got := GetBackgroundImage()
		if string(got) != string(data) {
			t.Fatalf("background mismatch: %q", got)
		}
		got[0] = 'X'
		if string(GetBackgroundImage()) != string(data) {
			t.Fatal("background read must return a copy")
		}
		if err := RemoveBackgroundImage(); err != nil {
			t.Fatalf("remove background: %v", err)
		}
		if err := RemoveBackgroundImage(); err != nil {
			t.Fatalf("second remove should be idempotent: %v", err)
		}
		if got := GetBackgroundImage(); len(got) != 0 {
			t.Fatalf("removed background should be empty, got %d bytes", len(got))
		}
	})

	t.Run("Bookmarks", func(t *testing.T) {
		SaveBookmarks("bk1", []any{map[string]any{"page": json.Number("3")}})
		if got := GetBookmarks("bk1").([]any); len(got) != 1 {
			t.Fatalf("书签读取不符: %v", got)
		}
		SaveBookmarks("bk1", []any{})
		if got := GetBookmarks("bk1").([]any); len(got) != 0 {
			t.Fatalf("空列表应删除键, got %v", got)
		}
		raw, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "bookmarks.json"))
		if err != nil {
			t.Fatal(err)
		}
		all, err := decodeStrict(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := all.(map[string]any)["bk1"]; ok {
			t.Fatal("bookmarks.json 不应再含 bk1")
		}
		if got := GetBookmarks("missing").([]any); len(got) != 0 {
			t.Fatalf("缺失键应返回空数组, got %v", got)
		}
	})

	t.Run("Appearance", func(t *testing.T) {
		if got := GetAppearance(); got != "system" {
			t.Fatalf("默认外观 = %q, want system", got)
		}
		if got, err := SaveAppearance("dark"); err != nil || got != "dark" {
			t.Fatalf("SaveAppearance = %q %v", got, err)
		}
		if got := GetAppearance(); got != "dark" {
			t.Fatalf("保存后读取 = %q", got)
		}
		if got, err := SaveAppearance("bogus"); err != nil || got != "system" {
			t.Fatalf("非法值应回退 system, got %q %v", got, err)
		}
		raw, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "appearance.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "\"system\"" {
			t.Fatalf("appearance.json 应为 JSON 字符串字面量, got %q", raw)
		}
	})

	t.Run("MigrateLegacy", func(t *testing.T) {
		// 迁移的触发条件是数据目录里没有 bookshelf.json
		if err := os.Remove(filepath.Join(fcutil.ConfigDir(), "bookshelf.json")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		oldDir := t.TempDir()
		for name, content := range map[string]string{
			"settings.json":  "{\"fontSize\":14}",
			"device.json":    "{\"device_id\":\"dev1\"}",
			"bookmarks.json": "{\"old\":[]}",
		} {
			if err := os.WriteFile(filepath.Join(oldDir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		MigrateLegacy(oldDir)
		data, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "settings.json"))
		if err != nil {
			t.Fatalf("settings.json 未迁移: %v", err)
		}
		v, err := decodeStrict(data)
		if err != nil || fcutil.StrOf(at(v, "fontSize")) != "22" {
			t.Fatalf("迁移内容不符（应为上次保存的 22）: %v %v", v, err)
		}
		if _, err := os.Stat(filepath.Join(fcutil.ConfigDir(), "device.json")); err != nil {
			t.Fatal("device.json 未迁移")
		}
		if _, err := os.Stat(filepath.Join(fcutil.ConfigDir(), "bookmarks.json")); err != nil {
			t.Fatal("bookmarks.json 未迁移")
		}
		// 再次迁移：目标文件已存在 → 不覆盖
		MigrateLegacy(oldDir)
		data2, _ := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "settings.json"))
		v2, _ := decodeStrict(data2)
		if fcutil.StrOf(at(v2, "fontSize")) != "22" {
			t.Fatal("重复迁移不应覆盖已有文件（应仍为 22）")
		}
	})
}
