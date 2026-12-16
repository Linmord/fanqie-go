// Package store 本地书架与设置的 JSON 存储（移植自 fanqie-desktop 的 store.rs）。
// 所有配置文件存放在固定的 fcutil.ConfigDir() 下；写文件语义与 Rust 一致：
// 两空格缩进的 pretty JSON、不转义 HTML 字符、对象键按字典序输出。
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

// at 取对象字段（非对象或缺失返回 nil，对应 serde_json 的 v["k"] → Null）
func at(v any, key string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m[key]
}

// decodeStrict 对应 serde_json::from_str：整段必须是一个合法 JSON 值，数字保留为 json.Number
func decodeStrict(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("JSON 含尾随数据")
	}
	return v, nil
}

var storeMu sync.Mutex // 多个命令可能同时读写同一个文件

func readJSON(name string, fallback any) any {
	data, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), name))
	if err != nil {
		return fallback
	}
	v, perr := decodeStrict(data)
	if perr != nil {
		return fallback
	}
	return v
}

// marshalPretty 对应 serde_json::to_string_pretty：两空格缩进、不转义 HTML 字符
func marshalPretty(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func writeJSON(name string, data any) {
	dir := fcutil.ConfigDir()
	_ = os.MkdirAll(dir, 0o755)
	if text, err := marshalPretty(data); err == nil {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
}

func shelfIDsEq(item any, bookID string) bool {
	return fcutil.StrOf(at(at(item, "book"), "id")) == bookID
}

func readShelf() []any {
	if a, ok := readJSON("bookshelf.json", []any{}).([]any); ok {
		return a
	}
	return []any{}
}

func GetBookshelf() any {
	storeMu.Lock()
	defer storeMu.Unlock()
	return readShelf()
}

func AddToBookshelf(item any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	shelf := readShelf()
	id := fcutil.StrOf(at(at(item, "book"), "id"))
	for _, b := range shelf {
		if shelfIDsEq(b, id) {
			return shelf
		}
	}
	shelf = append([]any{item}, shelf...)
	writeJSON("bookshelf.json", shelf)
	return shelf
}

func RemoveFromBookshelf(bookID string) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	out := []any{}
	for _, b := range readShelf() {
		if !shelfIDsEq(b, bookID) {
			out = append(out, b)
		}
	}
	writeJSON("bookshelf.json", out)
	return out
}

func UpdateBookshelfItem(bookID string, data any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	shelf := readShelf()
	for _, b := range shelf {
		if !shelfIDsEq(b, bookID) {
			continue
		}
		dst, ok1 := b.(map[string]any)
		src, ok2 := data.(map[string]any)
		if ok1 && ok2 {
			for k, v := range src {
				dst[k] = v
			}
			dst["updatedAt"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
			writeJSON("bookshelf.json", shelf)
		}
		return shelf
	}
	return shelf
}

// ReplaceBookshelf 整体替换书架文件（items 原样写入，即使不是数组；读取端按非数组回退为空）
func ReplaceBookshelf(items any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	writeJSON("bookshelf.json", items)
	return items
}

// ---- 书架分组 ----

// GetShelfGroups 书架分组只存本地：{ groups: [{ id, name }], books: { [bookId]: groupId } }。
// 单独一个文件，云书架同步整份覆盖 bookshelf.json 时不会把分组冲掉。
// 返回形状固定：groups 不是数组给空数组，books 不是对象给空对象。
func GetShelfGroups() any {
	storeMu.Lock()
	defer storeMu.Unlock()
	v := readJSON("shelf_groups.json", map[string]any{})
	groups, _ := at(v, "groups").([]any)
	if groups == nil {
		groups = []any{}
	}
	books, _ := at(v, "books").(map[string]any)
	if books == nil {
		books = map[string]any{}
	}
	return map[string]any{"groups": groups, "books": books}
}

// SaveShelfGroups 整体写入分组文件，返回写入的内容
func SaveShelfGroups(groups any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	writeJSON("shelf_groups.json", groups)
	return groups
}

func defaultSettings() any {
	return map[string]any{
		"fontSize":    json.Number("18"),
		"lineHeight":  json.Number("1.8"),
		"pageWidth":   json.Number("720"),
		"theme":       "auto",
		"fontFamily":  "serif",
		"readingMode": "scroll",
		"paraSpacing": json.Number("0.6"),
		"indent":      true,
		// 漫画：翻页模式（vertical/manga/normal）、画幅宽度（0=铺满）、自动阅读停留毫秒
		"comicMode":  "vertical",
		"comicWidth": json.Number("0"),
		"autoReadMs": json.Number("3000"),
	}
}

func GetSettings() any {
	storeMu.Lock()
	defer storeMu.Unlock()
	return readJSON("settings.json", defaultSettings())
}

func SaveSettings(settings any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	writeJSON("settings.json", settings)
	return settings
}

// GetAppState 客户端界面状态只存一份：下载任务、侧栏偏好、播放进度等不属于阅读器设置。
func GetAppState() any {
	storeMu.Lock()
	defer storeMu.Unlock()
	return readJSON("app-state.json", map[string]any{})
}

func SaveAppState(state any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	writeJSON("app-state.json", state)
	return state
}

const maxBackgroundImageBytes = 4 * 1024 * 1024

func backgroundImagePath() string {
	return filepath.Join(fcutil.ConfigDir(), "background-image.bin")
}

func GetBackgroundImage() []byte {
	storeMu.Lock()
	defer storeMu.Unlock()
	data, err := os.ReadFile(backgroundImagePath())
	if err != nil || len(data) == 0 || len(data) > maxBackgroundImageBytes {
		return nil
	}
	out := make([]byte, len(data))
	copy(out, data)
	return out
}

func SaveBackgroundImage(data []byte) error {
	storeMu.Lock()
	defer storeMu.Unlock()
	if len(data) == 0 {
		return errors.New("background image is empty")
	}
	if len(data) > maxBackgroundImageBytes {
		return errors.New("background image is too large")
	}
	dir := fcutil.ConfigDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := backgroundImagePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, backgroundImagePath())
}

func RemoveBackgroundImage() error {
	storeMu.Lock()
	defer storeMu.Unlock()
	err := os.Remove(backgroundImagePath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// GetBookmarks 书签只存本地：{ [bookId]: Bookmark[] }
func GetBookmarks(bookID string) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	if a, ok := at(readJSON("bookmarks.json", map[string]any{}), bookID).([]any); ok {
		return a
	}
	return []any{}
}

func SaveBookmarks(bookID string, list any) any {
	storeMu.Lock()
	defer storeMu.Unlock()
	all := readJSON("bookmarks.json", map[string]any{})
	if m, ok := all.(map[string]any); ok {
		if a, isArr := list.([]any); isArr && len(a) > 0 {
			m[bookID] = list
		} else {
			delete(m, bookID)
		}
	}
	writeJSON("bookmarks.json", all)
	return list
}

var appearances = map[string]bool{"system": true, "light": true, "dark": true}

// GetAppearance 全应用外观：跟随系统 / 浅色 / 深色，单独存一个文件，不和阅读设置互相覆盖
func GetAppearance() string {
	storeMu.Lock()
	defer storeMu.Unlock()
	mode := fcutil.StrOf(readJSON("appearance.json", "system"))
	if appearances[mode] {
		return mode
	}
	return "system"
}

func SaveAppearance(mode string) (string, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	value := mode
	if !appearances[mode] {
		value = "system"
	}
	writeJSON("appearance.json", value)
	return value, nil
}

// MigrateLegacy 首次启动时把旧版（Electron）数据目录里的书架、设置、设备信息拷过来。
// 云登录态是加密存的，带不过来，需重新扫码。
func MigrateLegacy(oldDir string) {
	dir := fcutil.ConfigDir()
	if _, err := os.Stat(filepath.Join(dir, "bookshelf.json")); err == nil {
		return
	}
	if _, err := os.Stat(oldDir); err != nil {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	for _, name := range [...]string{"bookshelf.json", "settings.json", "appearance.json", "device.json", "bookmarks.json"} {
		src := filepath.Join(oldDir, name)
		dst := filepath.Join(dir, name)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		_ = copyFile(src, dst) // 忽略错误，与 Rust 的 let _ = 一致
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
