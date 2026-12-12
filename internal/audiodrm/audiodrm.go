// Package audiodrm 处理听书音频的下载与解密。
//
// 番茄 TTS 的音频是 MP4 容器 + Opus 音轨 + CENC-AES-CTR 加密：moov 是明文
// （所以 ffprobe 能读出 codec 和时长），mdat 里的样本是密文，直接播就是满幅噪声。
// 密钥材料在接口的 encryption_key 里，推导算法与短剧的 spade_a 完全相同，
// 因此复用 dramavid.KeyHex；解密交给 ffmpeg 的 -decryption_key。
//
// 浏览器对「MP4 里的 Opus」支持不稳定，所以统一转成 AAC/M4A 再喂 <audio>。
package audiodrm

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

// Dir 成品（解密 + 转码后的 m4a）落盘目录。
func Dir() string { return filepath.Join(fcutil.DataDir(), "audio") }

var safe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,40}$`)

// ValidID 章节 id / 音色 id 只允许这些字符，防止拼路径时被塞东西。
func ValidID(id string) bool { return safe.MatchString(strings.TrimSpace(id)) }

// PathOf 某一章某一音色的成品路径。
func PathOf(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID+"-"+toneID+".m4a")
}

// Cached 报成品是否已在本地。文件必须存在且够大——ffmpeg 对截断的输入
// 不报错照样出半个文件，只查存在性会把坏缓存当好的。
func Cached(itemID, toneID string) (string, bool) {
	p := PathOf(itemID, toneID)
	st, err := os.Stat(p)
	if err != nil || st.Size() < audioMinBytes {
		// 不够大的多半是上次下载中断的残骸，清掉让这次重下
		if err == nil {
			_ = os.Remove(p)
		}
		return "", false
	}
	return p, true
}

// 同一章并发请求只转一份。
type call struct {
	wg   sync.WaitGroup
	path string
	err  error
}

var (
	mu    sync.Mutex
	calls = map[string]*call{}
)

// audioClient 只走 HTTP/1.1：CDN 在 h2 上会直接断连。
var audioClient = &http.Client{
	Transport: &http.Transport{
		ForceAttemptHTTP2:     false,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

// audioMinBytes 缓存有效性下限：截断的半章也比这大，真正的空文件不会。
// Cached 用它挡「上次下载失败留下的半个文件」。
const audioMinBytes = 1 << 20

// 日志文件与写锁：音频预热/转码在后台并发跑，都往同一个文件追加。
var (
	logMu    sync.Mutex
	audioLog = filepath.Join(fcutil.DataDir(), "audio.log")
)

// Log 追加一行到 audio.log，供各层在音频准备失败时落盘，
// 桌面壳看不到 stderr，落盘才能事后定位。
func Log(format string, args ...any) {
	appendLog(format, args...)
}

// appendLog 把一行日志追加到 audio.log，同时保留给调用方的 logf。
// 桌面壳是 windowsgui，stderr 看不到，落盘才能事后定位失败原因。
func appendLog(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	logMu.Lock()
	defer logMu.Unlock()
	f, err := os.OpenFile(audioLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintln(f, line)
}

// Prepare 确保成品在本地，返回路径。首次要下载 + 转码，9 分钟音频实测十几秒。
func Prepare(itemID, toneID, srcURL, encryptionKey string, logf func(string, ...any)) (string, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	// 每条日志同时落盘，后台转码失败才能事后从 audio.log 看到
	logged := func(format string, args ...any) {
		appendLog(format, args...)
		logf(format, args...)
	}
	if p, ok := Cached(itemID, toneID); ok {
		return p, nil
	}
	mu.Lock()
	if c, ok := calls[itemID+"/"+toneID]; ok {
		mu.Unlock()
		c.wg.Wait()
		return c.path, c.err
	}
	c := &call{}
	c.wg.Add(1)
	calls[itemID+"/"+toneID] = c
	mu.Unlock()

	c.path, c.err = doPrepare(itemID, toneID, srcURL, encryptionKey, logged)
	if c.err != nil {
		logged("音频 %s/%s 准备失败：%v", itemID, toneID, c.err)
	}

	mu.Lock()
	delete(calls, itemID+"/"+toneID)
	mu.Unlock()
	c.wg.Done()
	return c.path, c.err
}

func doPrepare(itemID, toneID, srcURL, encryptionKey string, logf func(string, ...any)) (string, error) {
	key, err := dramavid.KeyHex(encryptionKey)
	if err != nil {
		return "", fmt.Errorf("推导音频密钥失败: %w", err)
	}
	ff, err := dramavid.FindFFmpeg()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return "", err
	}
	encPath := filepath.Join(Dir(), itemID+"-"+toneID+".enc.mp4")
	// ffmpeg 靠扩展名认容器，临时文件也必须以 .m4a 结尾
	tmp := filepath.Join(Dir(), itemID+"-"+toneID+".tmp.m4a")
	start := time.Now()
	// CDN 偶发中途断流；io.Copy 不报错只说明连接关了，长度对不上才算数。
	// 先拿 moov 里的真实大小，下载完校验，失败重试，最多 3 次。
	var expected int64
	for attempt := 1; attempt <= 3; attempt++ {
		err := download(srcURL, encPath)
		if err != nil {
			logf("音频 %s/%s 下载失败(第 %d 次)：%v", itemID, toneID, attempt, err)
			if attempt == 3 {
				return "", fmt.Errorf("下载音频失败(重试 3 次)：%w", err)
			}
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}
		st, _ := os.Stat(encPath)
		if expected == 0 {
			expected = probeSize(encPath)
		}
		if expected > 0 && st.Size() < expected {
			logf("音频 %s/%s 下载不完整 %d/%d 字节(第 %d 次)", itemID, toneID, st.Size(), expected, attempt)
			if attempt == 3 {
				return "", fmt.Errorf("下载音频不完整(重试 3 次)：%d/%d 字节", st.Size(), expected)
			}
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}
		break
	}
	args := []string{
		"-y", "-v", "error",
		"-decryption_key", key,
		"-i", encPath,
		"-vn", "-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart",
		tmp,
	}
	if out, err := exec.Command(ff, args...).CombinedOutput(); err != nil {
		os.Remove(tmp)
		os.Remove(encPath)
		return "", fmt.Errorf("解密转码失败: %v：%s", err, tail(string(out), 300))
	}
	os.Remove(encPath)
	if err := os.Rename(tmp, PathOf(itemID, toneID)); err != nil {
		return "", err
	}
	logf("音频 %s/%s 解密转码完成，用时 %s", itemID, toneID, time.Since(start).Round(time.Millisecond))
	return PathOf(itemID, toneID), nil
}

func download(url, path string) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	// CDN 会看 UA；App 的 UA 最稳
	req.Header.Set("User-Agent", "com.dragon.read/70132 (Linux; U; Android 14; zh_CN; 23127PN0CC; Build/UKQ1.230804.001)")
	res, err := audioClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 206 {
		return fmt.Errorf("源站返回 HTTP %d", res.StatusCode)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, res.Body); err != nil {
		return err
	}
	return f.Close()
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// probeSize 从密文 MP4 的 moov 里读真实大小（stbl/co64 之后通常还有 mdat 声明，
// 但最稳的是 ffprobe format=size；没有 ffprobe 就返回 0，表示不做长度校验）。
func probeSize(path string) int64 {
	ff, err := dramavid.FindFFprobe()
	if err != nil {
		return 0
	}
	out, err := exec.Command(ff, "-v", "error", "-show_entries", "format=size",
		"-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		return 0
	}
	var n int64
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n); err != nil {
		return 0
	}
	return n
}
