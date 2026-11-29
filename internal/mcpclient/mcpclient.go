// Package mcpclient 是最小 MCP 客户端封装：把 stdio MCP server 当子进程拉起并调用其工具。
// 它不依赖 UI，便于在测试里独立验证协议往返。
package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const clientVersion = "0.1.0"

// Tool 是暴露给调用方看的工具摘要。
type Tool struct {
	Name        string
	Description string
	// Schema 是入参 JSON Schema 的原始文本，便于界面直接展示。
	Schema string
}

// Result 是一次工具调用的结果。
type Result struct {
	Text    string
	IsError bool
}

// Client 持有一个已初始化的 MCP 会话。
type Client struct {
	session *mcp.ClientSession
}

// Launch 拉起子进程作为 MCP server 并完成初始化握手。
func Launch(ctx context.Context, command string, args ...string) (*Client, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "fanqie-dev", Version: clientVersion}, nil)
	cs, err := c.Connect(ctx, &mcp.CommandTransport{Command: exec.Command(command, args...)}, nil)
	if err != nil {
		return nil, fmt.Errorf("连接 MCP server 失败: %w", err)
	}
	return &Client{session: cs}, nil
}

// Tools 列出 server 提供的工具，按名称排序。
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	res, err := c.session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("列工具失败: %w", err)
	}
	out := make([]Tool, 0, len(res.Tools))
	for _, t := range res.Tools {
		schema := ""
		if t.InputSchema != nil {
			if b, err := json.MarshalIndent(t.InputSchema, "", "  "); err == nil {
				schema = string(b)
			}
		}
		out = append(out, Tool{Name: t.Name, Description: t.Description, Schema: schema})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Call 调用一个工具，把返回内容拼成纯文本。
func (c *Client) Call(ctx context.Context, name string, args map[string]any) (Result, error) {
	if args == nil {
		args = map[string]any{}
	}
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return Result{}, fmt.Errorf("调用 %s 失败: %w", name, err)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return Result{Text: text, IsError: res.IsError}, nil
}

// Close 结束会话并回收子进程。
func (c *Client) Close() error { return c.session.Close() }
