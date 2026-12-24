// fanqie-dev 是面向开发者的 MCP 测试台：MyGo 原生 UI，左侧选工具，右侧填参数看结果。
// 它把 cmd/fanqie-mcp 当子进程拉起，因此测的是真实的 stdio MCP 协议往返。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"fanqie-go/internal/mcpclient"
	"fanqie-go/internal/webviewdata"
)

// 默认 MCP server 可执行文件位置，可用 FANQIE_MCP_BIN 覆盖。
func defaultServerBinary() string {
	if p := os.Getenv("FANQIE_MCP_BIN"); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err == nil {
		cand := filepath.Join(filepath.Dir(exe), "fanqie-mcp.exe")
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return "fanqie-mcp.exe"
}

type app struct {
	win    *mygo.Window
	bin    string
	client *mcpclient.Client

	status string

	// 启动即调用一次（-method/-params），便于脚本化验证与演示
	autoMethod string
	autoParams string

	tools   []mcpclient.Tool
	sel     int
	params  string
	result  string
	hasErr  bool
	calling bool
}

func (a *app) setStatus(s string) {
	a.status = s
	a.refresh()
}

func (a *app) refresh() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

// connect 在后台连接 MCP server；网络与进程启动都不占用 UI 帧。
func (a *app) connect() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		if a.client != nil {
			_ = a.client.Close()
			a.client = nil
		}
		a.status = "正在连接 " + a.bin + " …"
		a.refresh()

		c, err := mcpclient.Launch(ctx, a.bin)
		if err != nil {
			a.setStatus("连接失败: " + err.Error())
			return
		}
		tools, err := c.Tools(ctx)
		if err != nil {
			_ = c.Close()
			a.setStatus("列工具失败: " + err.Error())
			return
		}
		a.client = c
		a.tools = tools
		a.sel = 0
		if len(tools) > 0 {
			a.params = prefill(tools[0].Schema)
		}
		a.setStatus(fmt.Sprintf("已连接，共 %d 个工具", len(tools)))

		if a.autoMethod != "" {
			for i, t := range tools {
				if t.Name == a.autoMethod {
					a.sel = i
					break
				}
			}
			if a.autoParams != "" {
				a.params = a.autoParams
			}
			a.call()
		}
	}()
}

// call 在后台发起工具调用。
func (a *app) call() {
	if a.client == nil {
		a.setStatus("尚未连接")
		return
	}
	if a.sel < 0 || a.sel >= len(a.tools) {
		return
	}
	name := a.tools[a.sel].Name
	args := map[string]any{}
	raw := strings.TrimSpace(a.params)
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			a.result = "参数不是合法 JSON: " + err.Error()
			a.hasErr = true
			a.refresh()
			return
		}
	}
	a.calling = true
	a.setStatus("调用 " + name + " …")

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := a.client.Call(ctx, name, args)
		a.calling = false
		if err != nil {
			a.result = err.Error()
			a.hasErr = true
			a.setStatus("调用失败")
			return
		}
		a.result = prettyJSON(res.Text)
		a.hasErr = res.IsError
		if res.IsError {
			a.setStatus(name + " 返回错误")
		} else {
			a.setStatus(name + " 调用成功")
		}
	}()
}

// prefill 从入参 schema 生成带占位值的参数骨架，省得每次从空对象想起。
func prefill(schema string) string {
	var s struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if json.Unmarshal([]byte(schema), &s) != nil || s.Properties == nil {
		return "{}"
	}
	out := map[string]any{}
	for _, k := range s.Required {
		if s.Properties[k].Type == "string" {
			out[k] = ""
		} else {
			out[k] = 0
		}
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

// prettyJSON 结果本身通常是 JSON 文本，能缩进就缩进。
func prettyJSON(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(b)
		}
	}
	return s
}

// reloadTools 重新拉取工具清单，用于 server 侧能力变化后刷新界面。
func (a *app) reloadTools() {
	if a.client == nil {
		a.connect()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		tools, err := a.client.Tools(ctx)
		if err != nil {
			a.setStatus("刷新失败: " + err.Error())
			return
		}
		a.tools = tools
		if a.sel >= len(tools) {
			a.sel = 0
		}
		a.setStatus(fmt.Sprintf("已刷新，共 %d 个工具", len(tools)))
	}()
}

func (a *app) view(c *ui.Context) {
	ui.Column(c).Fill().Padding(16).Gap(10).Children(func() {
		// 状态栏
		ui.Row(c).Gap(12).Center().Children(func() {
			if ui.PrimaryButton(c, "重新连接").Clicked() {
				a.connect()
			}
			if ui.Button(c, "刷新工具").Clicked() {
				a.reloadTools()
			}
			if a.calling {
				ui.Spinner(c)
			}
			ui.Text(c, a.status).MaxLines(1)
		})

		// 工具选择：横向换行排列，点谁选谁
		ui.Text(c, "工具").Bold()
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			for i, t := range a.tools {
				label := t.Name
				if i == a.sel {
					label = "▸ " + label
				}
				if ui.Button(c, label).Clicked() {
					a.sel = i
					a.params = prefill(t.Schema)
					a.result = ""
					a.hasErr = false
				}
			}
		})

		if a.sel >= 0 && a.sel < len(a.tools) {
			cur := a.tools[a.sel]
			ui.Text(c, cur.Name).Bold()
			ui.Text(c, cur.Description).MaxLines(3)
		}

		ui.Text(c, "参数 (JSON)").Bold()
		ui.TextArea(c, &a.params).Lines(3, 8)

		ui.Row(c).Gap(8).Center().Children(func() {
			if ui.PrimaryButton(c, "调用").Clicked() && !a.calling {
				a.call()
			}
		})

		ui.Text(c, "结果").Bold()
		ui.Scroll(c).Fill().Children(func() {
			body := a.result
			if body == "" {
				body = "（尚未调用）"
			}
			e := ui.Text(c, body).Font("monospace").FontSize(13).Selectable()
			if a.hasErr {
				e.Bold()
			}
		})
	})
}

func main() {
	method := flag.String("method", "", "启动后自动调用的工具名，便于脚本化验证")
	params := flag.String("params", "", "自动调用时使用的参数 JSON")
	winW := flag.Int("width", 1400, "窗口宽度；高 DPI 屏需要调大")
	winH := flag.Int("height", 900, "窗口高度")
	flag.Parse()

	// 与桌面壳共用固定 WebView2 用户数据目录，避免按 exe 文件名新建 profile。
	webviewdata.Prepare()
	mygo.App.SetName(webviewdata.AppName)

	a := &app{
		bin:        defaultServerBinary(),
		sel:        0,
		params:     "{}",
		status:     "启动中…",
		autoMethod: *method,
		autoParams: *params,
	}

	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:   "番茄 MCP 测试台",
			Width:   *winW,
			Height:  *winH,
			Content: ui.View(a.view),
		})
		a.connect()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
