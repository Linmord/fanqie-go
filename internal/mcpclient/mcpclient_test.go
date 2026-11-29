package mcpclient

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// buildServer 把 cmd/fanqie-mcp 编译到临时目录，避免依赖预先存在的二进制。
func buildServer(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..")
	out := filepath.Join(t.TempDir(), "fanqie-mcp.exe")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/fanqie-mcp")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 MCP server 失败: %v / 输出: %s", err, b)
	}
	return out
}

func TestListAndCallTools(t *testing.T) {
	bin := buildServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	c, err := Launch(ctx, bin, "-data-dir", t.TempDir())
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer c.Close()

	tools, err := c.Tools(ctx)
	if err != nil {
		t.Fatalf("列工具失败: %v", err)
	}
	if len(tools) != 6 {
		t.Fatalf("期望 6 个工具，得到 %d: %+v", len(tools), tools)
	}
	for _, tl := range tools {
		if tl.Description == "" {
			t.Errorf("工具 %s 缺描述", tl.Name)
		}
		if tl.Schema == "" {
			t.Errorf("工具 %s 缺参数 schema", tl.Name)
		}
	}

	// 离线工具：读本地书架，不需要网络
	res, err := c.Call(ctx, "get_bookshelf", nil)
	if err != nil {
		t.Fatalf("调用 get_bookshelf 失败: %v", err)
	}
	if res.IsError {
		t.Fatalf("get_bookshelf 返回错误: %s", res.Text)
	}

	// 未知工具应报错而不是静默成功
	if _, err := c.Call(ctx, "no_such_tool", nil); err == nil {
		t.Fatal("调用未知工具居然成功")
	}

	// 参数校验错误应作为 isError 结果返回，连接保持可用
	bad, err := c.Call(ctx, "get_chapters", map[string]any{})
	if err != nil {
		t.Fatalf("缺参数调用不应是协议错误: %v", err)
	}
	if !bad.IsError {
		t.Fatalf("缺 book_id 应标记为错误，得到: %+v", bad)
	}

	// 出错后会话仍然可用
	if _, err := c.Call(ctx, "get_bookshelf", nil); err != nil {
		t.Fatalf("错误后会话应仍可用: %v", err)
	}
}
