// fanqie-mcp 把业务门面包装成 MCP server（stdio 传输）。
// 设计约定：stdout 只走 JSON-RPC 帧，任何日志都写 stderr；
// 所有工具都不返回 Cookie / 设备密钥等凭据。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/service"
)

const serverVersion = "0.1.0"

func main() {
	dataDir := flag.String("data-dir", "", "数据目录；缺省取 FANQIE_DATA_DIR，再次取系统配置目录下的 fanqie-go")
	flag.Parse()

	root := *dataDir
	if root == "" {
		root = os.Getenv("FANQIE_DATA_DIR")
	}
	if root == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "无法确定数据目录: %v\n", err)
			os.Exit(1)
		}
		root = filepath.Join(cfg, "fanqie-go")
	}
	fcutil.InitRoot(root)
	fmt.Fprintf(os.Stderr, "fanqie-mcp %s 启动，数据目录 %s\n", serverVersion, root)

	svc := service.New()
	srv := mcp.NewServer(&mcp.Implementation{
		Name:        "fanqie",
		Title:       "番茄小说",
		Description: "番茄小说搜索、详情、目录、正文解密、书架与听书音色",
		Version:     serverVersion,
	}, nil)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_books",
		Description: "按书名或作者搜索番茄小说。返回书名、作者、分类、简介与 book_id，book_id 可直接传给其它工具。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in searchArgs) (*mcp.CallToolResult, any, error) {
		v, err := svc.Search(in.Query, 0)
		return wrap(v, err)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_book_detail",
		Description: "按 book_id 取书籍详情（书名、作者、简介、分类等）。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in bookArgs) (*mcp.CallToolResult, any, error) {
		v, err := svc.BookDetail(in.BookID)
		return wrap(v, err)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_chapters",
		Description: "按 book_id 取章节目录。返回每章的 id（章节 item_id）、标题、序号、是否付费。默认返回 100 章，长书用 offset/limit 翻页。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in chaptersArgs) (*mcp.CallToolResult, any, error) {
		v, err := svc.Chapters(in.BookID, in.Offset, in.Limit)
		return wrap(v, err)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_chapter_content",
		Description: "按章节 item_id 取正文并完成解密与分段。返回段落数组 paragraphs 与段评定位 para_idx，可直接用于逐行朗读。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in contentArgs) (*mcp.CallToolResult, any, error) {
		v, err := svc.ChapterContent(in.ItemID, in.BookID)
		return wrap(v, err)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_bookshelf",
		Description: "读取本地书架（本机已加入书架的书籍列表）。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ emptyArgs) (*mcp.CallToolResult, any, error) {
		return wrap(svc.Bookshelf(), nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_audio_tones",
		Description: "按 book_id 取听书可用音色列表，返回音色 id 与名称，供后续按段朗读时指定声音。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in bookArgs) (*mcp.CallToolResult, any, error) {
		v, err := svc.AudioTones(in.BookID)
		return wrap(v, err)
	})

	var transport mcp.Transport = &mcp.StdioTransport{}
	if os.Getenv("FANQIE_MCP_DEBUG") != "" {
		transport = &mcp.LoggingTransport{Transport: transport, Writer: os.Stderr}
	}
	if err := srv.Run(context.Background(), transport); err != nil {
		fmt.Fprintf(os.Stderr, "MCP 服务退出: %v\n", err)
		os.Exit(1)
	}
}

// ---- 工具入参 ----

type searchArgs struct {
	Query string `json:"query" jsonschema:"书名或作者关键词"`
}

type bookArgs struct {
	BookID string `json:"book_id" jsonschema:"书籍 id，来自 search_books 结果"`
}

type chaptersArgs struct {
	BookID string `json:"book_id" jsonschema:"书籍 id，来自 search_books 结果"`
	Offset int    `json:"offset,omitempty" jsonschema:"从第几章开始，默认 0"`
	Limit  int    `json:"limit,omitempty" jsonschema:"本次返回多少章，默认 100，上限 1000"`
}

type contentArgs struct {
	ItemID string `json:"item_id" jsonschema:"章节 id，来自 get_chapters 结果的 id 字段"`
	BookID string `json:"book_id,omitempty" jsonschema:"所属书籍 id，可选，填了能提高段评等接口的正确率"`
}

type emptyArgs struct{}

// ---- 结果封装 ----

func wrap(v any, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return errResult(err.Error()), nil, nil
	}
	return jsonResult(v), nil, nil
}

func jsonResult(v any) *mcp.CallToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errResult("序列化结果失败: " + err.Error())
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func errResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		IsError: true,
	}
}
