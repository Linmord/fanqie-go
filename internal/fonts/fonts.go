// Package fonts 用户导入的阅读字体。
//
// 文件复制到 <data>/fonts/ 下（跟随数据目录迁移），清单存在固定配置目录的
// fonts.json：[{ id, name, file }]。
// 上游是 Tauri 命令（选择框、字节流走 IPC）；这里没有系统选择框，
// 导入改为前端把文件字节传上来（fontImport 带 name + data），其余语义一致。
package fonts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

var mu sync.Mutex

// Exts 网页 FontFace 认得的格式；ttc 是字体集合，浏览器不支持
var Exts = []string{"ttf", "otf", "woff", "woff2"}

func dir() string {
	return filepath.Join(fcutil.DataDir(), "fonts")
}

func indexFile() string {
	return filepath.Join(fcutil.ConfigDir(), "fonts.json")
}

type item struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	File string `json:"file"`
}

func readIndex() ([]item, error) {
	raw, err := os.ReadFile(indexFile())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []item
	if err := json.Unmarshal(raw, &list); err != nil {
		// 清单坏了当作没有，用户还能重新导入
		return nil, nil
	}
	return list, nil
}

func writeIndex(list []item) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(fcutil.ConfigDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(indexFile(), raw, 0o644)
}

// public 返回给前端的只有 id 和名字，文件名是内部细节
func public(it item) map[string]any {
	return map[string]any{"id": it.ID, "name": it.Name}
}

// List 全部导入的字体清单
func List() []map[string]any {
	mu.Lock()
	defer mu.Unlock()
	list, _ := readIndex()
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		out = append(out, public(it))
	}
	return out
}

// extOf 取小写扩展名，没有扩展名返回空串
func extOf(name string) string {
	return strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
}

func extAllowed(ext string) bool {
	for _, e := range Exts {
		if e == ext {
			return true
		}
	}
	return false
}

// nameOf 从文件名里取字体名：去扩展名、去首尾空白，空了给个兜底
func nameOf(fileName string) string {
	name := strings.TrimSpace(strings.TrimSuffix(fileName, filepath.Ext(fileName)))
	if name == "" {
		name = "自定义字体"
	}
	return name
}

// Import 把前端传来的字体字节落盘，返回新字体 { id, name }。
// data 为空、格式不支持都报错；id 用毫秒时间戳，同一毫秒连续导入会加随机后缀。
func Import(fileName string, data []byte) (map[string]any, error) {
	ext := extOf(fileName)
	if !extAllowed(ext) {
		return nil, errors.New("只支持 ttf、otf、woff、woff2 格式的字体")
	}
	if len(data) == 0 {
		return nil, errors.New("字体文件是空的")
	}
	mu.Lock()
	defer mu.Unlock()
	id := fmt.Sprintf("%x", time.Now().UnixMilli())
	if _, err := os.Stat(filepath.Join(dir(), id+"."+ext)); err == nil {
		suffix := make([]byte, 2)
		if _, rerr := rand.Read(suffix); rerr != nil {
			id += fmt.Sprintf("%x", time.Now().UnixNano()%0xffff)
		} else {
			id += hex.EncodeToString(suffix)
		}
	}
	file := id + "." + ext
	if err := os.MkdirAll(dir(), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir(), file), data, 0o644); err != nil {
		return nil, fmt.Errorf("保存字体失败：%w", err)
	}
	it := item{ID: id, Name: nameOf(fileName), File: file}
	list, _ := readIndex()
	list = append(list, it)
	if err := writeIndex(list); err != nil {
		return nil, err
	}
	return public(it), nil
}

// find 按 id 从清单里找条目；调用方要拿着锁。id 只认十六进制，杜绝路径拼接
func findLocked(id string) (item, bool) {
	if id == "" {
		return item{}, false
	}
	list, _ := readIndex()
	for _, it := range list {
		if it.ID == id {
			return it, true
		}
	}
	return item{}, false
}

// validID 清单里的 id 都是十六进制时间戳（可能带随机后缀），挡掉带分隔符的输入
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return false
	}
	return true
}

// Data 字体文件原始字节，按 id 从清单里找文件，不拼接前端传来的路径
func Data(id string) ([]byte, error) {
	mu.Lock()
	defer mu.Unlock()
	it, ok := findLocked(id)
	if !ok {
		return nil, errors.New("字体不存在")
	}
	data, err := os.ReadFile(filepath.Join(dir(), it.File))
	if err != nil {
		return nil, fmt.Errorf("读取字体失败：%w", err)
	}
	return data, nil
}

// Remove 删掉字体：清单里去掉，文件一并删；返回剩余清单
func Remove(id string) ([]map[string]any, error) {
	mu.Lock()
	defer mu.Unlock()
	if !validID(id) {
		return nil, errors.New("字体不存在")
	}
	list, _ := readIndex()
	kept := make([]item, 0, len(list))
	for _, it := range list {
		if it.ID == id {
			_ = os.Remove(filepath.Join(dir(), it.File))
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) == len(list) {
		return nil, errors.New("字体不存在")
	}
	if err := writeIndex(kept); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(kept))
	for _, it := range kept {
		out = append(out, public(it))
	}
	return out, nil
}
