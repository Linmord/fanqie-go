package fonts

import (
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestFonts(t *testing.T) {
	fcutil.InitRoot(t.TempDir())
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())

	if got := List(); len(got) != 0 {
		t.Fatalf("默认清单应为空，得到 %v", got)
	}

	// 扩展名不对的进不来
	if _, err := Import("x.ttc", []byte("fake")); err == nil {
		t.Fatal("ttc 应被拒绝")
	}
	if _, err := Import("x.txt", []byte("fake")); err == nil {
		t.Fatal("非字体扩展名应被拒绝")
	}
	if _, err := Import("空.ttf", nil); err == nil {
		t.Fatal("空文件应被拒绝")
	}

	font, err := Import("霞鹜文楷.TTF", []byte("fake-font"))
	if err != nil {
		t.Fatal(err)
	}
	if font["name"] != "霞鹜文楷" {
		t.Fatalf("字体名应取文件名主干，得到 %v", font["name"])
	}
	id, _ := font["id"].(string)
	if id == "" {
		t.Fatal("应有 id")
	}

	list := List()
	if len(list) != 1 || list[0]["id"] != id || list[0]["name"] != "霞鹜文楷" {
		t.Fatalf("清单不符: %v", list)
	}
	if _, err := os.Stat(filepath.Join(fcutil.ConfigDir(), "fonts.json")); err != nil {
		t.Fatalf("字体清单应在配置目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fcutil.DataDir(), "fonts.json")); !os.IsNotExist(err) {
		t.Fatal("字体清单不应写到数据目录")
	}
	// 清单里不暴露文件名
	if _, ok := list[0]["file"]; ok {
		t.Fatal("清单不应暴露 file 字段")
	}

	data, err := Data(id)
	if err != nil || string(data) != "fake-font" {
		t.Fatalf("Data(%q) = %q, %v", id, data, err)
	}
	// 不在清单里的 id 读不到，带路径的 id 也读不到
	if _, err := Data("../bookshelf"); err == nil {
		t.Fatal("未知 id 应报错")
	}
	if _, err := Data("../../etc"); err == nil {
		t.Fatal("带路径的 id 应报错")
	}

	// 删掉：清单空了，文件也没了
	rest, err := Remove(id)
	if err != nil || len(rest) != 0 {
		t.Fatalf("Remove = %v, %v", rest, err)
	}
	if _, err := Data(id); err == nil {
		t.Fatal("删除后应读不到")
	}
	if _, err := os.Stat(filepath.Join(dir(), id+".ttf")); !os.IsNotExist(err) {
		t.Fatal("字体文件应被删掉")
	}
	if _, err := Remove(id); err == nil {
		t.Fatal("重复删除应报错")
	}
}
