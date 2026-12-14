package fcutil

// 设置页用到的数据目录信息：当前目录、各缓存子目录的占用。
// 数据目录由 fanqie-server 启动时确定（用户配置目录下的 fanqie-go，或 -data-dir / FANQIE_DATA_DIR），
// 设置页读取它展示；迁移数据目录后 SetRoot 让后续读写落到新目录。
// 配置/登录态/设备态等小文件固定放在 ConfigDir，不随数据目录迁移。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// AppPaths 返回应用相关的路径（数据根目录、各缓存子目录）。
// 供设置页展示与迁移前预估。
type AppPaths struct {
	Root       string `json:"root"`
	Data       string `json:"data"`
	Chapters   string `json:"chapters"`
	Images     string `json:"images"`
	Offline    string `json:"offline"`
	Audio      string `json:"audio"`
	Drama      string `json:"drama"`
	Fonts      string `json:"fonts"`
	Log        string `json:"log"`
	ConfigFile string `json:"configFile"`
}

// Paths 计算各缓存目录的绝对路径。
func Paths() AppPaths {
	data := DataDir()
	return AppPaths{
		Root:       rootDir(),
		Data:       data,
		Chapters:   ChapterCacheDir(),
		Images:     filepath.Join(OfflineDir(), "images"),
		Offline:    OfflineDir(),
		Audio:      filepath.Join(data, "audio"),
		Drama:      filepath.Join(data, "drama"),
		Fonts:      filepath.Join(data, "fonts"),
		Log:        filepath.Join(data, "audio.log"),
		ConfigFile: filepath.Join(ConfigDir(), "app-config.json"),
	}
}

// CacheStat 一个缓存子目录的占用情况。
type CacheStat struct {
	Name  string `json:"name"`
	Dir   string `json:"dir"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// HumanBytes 把字节数格式化成易读形式。
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%.1f B", float64(n))
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	suffix := []string{"KB", "MB", "GB", "TB", "PB", "EB"}[exp]
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), suffix)
}

// StatDir 统计一个目录的占用（递归）。目录不存在时返回零值。
func StatDir(dir string) CacheStat {
	stat := CacheStat{Dir: dir}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return stat
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		stat.Files++
		if fi, err := d.Info(); err == nil {
			stat.Bytes += fi.Size()
		}
		return nil
	})
	return stat
}

// CacheStats 汇总所有缓存子目录的占用，供设置页展示。
func CacheStats() []CacheStat {
	p := Paths()
	names := []struct {
		name string
		dir  string
	}{
		{"正文缓存", p.Chapters},
		{"漫画图片", p.Images},
		{"离线缓存", p.Offline},
		{"听书音频", p.Audio},
		{"短剧视频", p.Drama},
		{"字体", p.Fonts},
	}
	out := make([]CacheStat, 0, len(names))
	for _, n := range names {
		st := StatDir(n.dir)
		st.Name = n.name
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}

// TotalCacheBytes 所有缓存子目录占用总和。
func TotalCacheBytes() int64 {
	var total int64
	for _, st := range CacheStats() {
		total += st.Bytes
	}
	return total
}

// ---- 数据目录迁移（设置页触发） ----

// choiceFile 用户选过的数据目录记录文件，放在用户配置目录（默认数据根旁边），
// 这样无论数据目录迁到哪，下次启动都能先读到它。
func choiceFile() string {
	if home, err := os.UserConfigDir(); err == nil && home != "" {
		return filepath.Join(home, "fanqie-go", "data-dir-choice.json")
	}
	return filepath.Join(os.TempDir(), "fanqie-data-dir-choice.json")
}

// SaveDataDirChoice 把用户选择的数据目录记到配置文件里，下次启动优先使用。
func SaveDataDirChoice(dir string) error {
	path := choiceFile()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	data, err := json.Marshal(map[string]string{"dir": dir})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// LoadDataDirChoice 读取用户选过的数据目录；没有则返回空串。
func LoadDataDirChoice() string {
	data, err := os.ReadFile(choiceFile())
	if err != nil {
		return ""
	}
	var m map[string]string
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	return m["dir"]
}

// NowForLog 供日志时间戳使用。
func NowForLog() string { return time.Now().Format("2006-01-02 15:04:05") }
