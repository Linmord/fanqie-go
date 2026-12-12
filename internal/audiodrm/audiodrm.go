// Package audiodrm 处理听书音频的下载与解密。
//
// 番茄 TTS 的音频是 MP4 容器 + Opus 音轨 + CENC-AES-CTR 加密：moov 是明文
// （所以 ffprobe 能读出 codec 和时长），mdat 里的样本是密文，直接播就是满幅噪声。
// 密钥材料在接口的 encryption_key 里，推导算法与短剧的 spade_a 完全相同，
// 因此复用 dramavid.KeyHex；解密交给 ffmpeg 的 -decryption_key。
//
// 浏览器对「MP4 里的 Opus」支持不稳定，所以统一转成 AAC/M4A 再喂 <audio>。
//
// 下载这步交给 ffmpeg：CDN 按 TLS 指纹挑客户端，Go 的 net/http 在部分节点
// （v6-fq-tts）直接 403，而 ffmpeg 链接的 TLS 后端能过。Go 下载只作兜底。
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

// audioUA 是 CDN 认的客户端 UA，下载和 ffmpeg 拉流都用它。
const audioUA = "com.dragon.read/70132 (Linux; U; Android 14; zh_CN; 23127PN0CC; Build/UKQ1.230804.001)"

var safe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,40}$`)

// ValidID 章节 id / 音色 id 只允许这些字符，防止拼路径时被塞东西。
func ValidID(id string) bool { return safe.MatchString(strings.TrimSpace(id)) }

// PathOf 某一章某一音色的成品路径。
func PathOf(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID+"-"+toneID+".m4a")
}

// audioMinBytes 缓存有效性下限：截断的半章也比这大，真正的空文件不会。
const audioMinBytes = 1 << 20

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

// audioClient 只走 HTTP/1.1：CDN 在 h2 上会直接断连。兜底下载用。
var audioClient = &http.Client{
	Transport: &http.Transport{
		ForceAttemptHTTP2:     false,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

// 日志写锁。audio.log 路径在 appendLog 里惰性算——包级变量会在
// fcutil.InitRoot 之前求值，算成临时目录，桌面壳里就找不到日志了。
var logMu sync.Mutex

// Log 追加一行到 audio.log，供各层在音频准备失败时落盘，
// 桌面壳看不到 stderr，落盘才能事后定位。
func Log(format string, args ...any) {
	appendLog(format, args...)
}

// appendLog 把一行日志追加到 <数据目录>/audio.log。
func appendLog(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	logMu.Lock()
	defer logMu.Unlock()
	path := filepath.Join(fcutil.DataDir(), "audio.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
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
	// ffmpeg 靠扩展名认容器，临时文件必须以 .m4a 结尾
	tmp := filepath.Join(Dir(), itemID+"-"+toneID+".tmp.m4a")
	start := time.Now()
	// 源时长从 moov 明文读，用来判断流式拉取有没有被截断；读不到就跳过该校验。
	srcDur := probeDuration(srcURL)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		out, ferr := runFFmpegDecrypt(ff, key, srcURL, tmp)
		if ferr != nil {
			lastErr = fmt.Errorf("ffmpeg 拉流转码失败：%v：%s", ferr, tail(out, 200))
			logf("音频 %s/%s %s(第 %d 次)", itemID, toneID, lastErr.Error(), attempt)
			os.Remove(tmp)
			// ffmpeg 不支持该 https 协议时退回 Go 下载 + 本地解密（部分节点放行）
			if strings.Contains(out, "Protocol not found") || strings.Contains(out, "https: Protocol") {
				if perr := prepareViaDownload(itemID, toneID, srcURL, key, tmp, logf); perr == nil {
					lastErr = nil
					break
				} else {
					lastErr = perr
					logf("音频 %s/%s 兜底下载也失败：%v", itemID, toneID, perr)
				}
			}
			if attempt < 3 {
				time.Sleep(time.Duration(attempt) * 2 * time.Second)
			}
			continue
		}
		// 完整性：成品时长不能明显短于源（流被截断时 ffmpeg 偶尔也 exit 0）
		if got := probeDuration(tmp); srcDur > 0 && got > 0 && got < srcDur*0.9 {
			lastErr = fmt.Errorf("转码不完整 %.1f/%.1f 秒", got, srcDur)
			logf("音频 %s/%s %s(第 %d 次)", itemID, toneID, lastErr.Error(), attempt)
			os.Remove(tmp)
			if attempt < 3 {
				time.Sleep(time.Duration(attempt) * 2 * time.Second)
			}
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return "", lastErr
	}
	if err := os.Rename(tmp, PathOf(itemID, toneID)); err != nil {
		return "", err
	}
	logf("音频 %s/%s 解密转码完成，用时 %s", itemID, toneID, time.Since(start).Round(time.Millisecond))
	return PathOf(itemID, toneID), nil
}

// runFFmpegDecrypt 让 ffmpeg 直接从 URL 拉流、解密、转 AAC 写到 out。
// ffmpeg 的 TLS 后端能过 CDN 的指纹检查，这是绕开 Go 403 的关键。
func runFFmpegDecrypt(ff, key, url, out string) (string, error) {
	args := []string{
		"-y", "-v", "error",
		"-protocol_whitelist", "file,http,https,tcp,tls,crypto",
		"-user_agent", audioUA,
		"-decryption_key", key,
		"-i", url,
		"-vn", "-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart",
		out,
	}
	o, err := exec.Command(ff, args...).CombinedOutput()
	return string(o), err
}

// prepareViaDownload 是兜底：Go http.Client 下载密文到本地，再 ffmpeg 解密转码。
// 只在 ffmpeg 拉流明确不支持该协议时才用（Go 下载对 v6 节点会被 403）。
func prepareViaDownload(itemID, toneID, srcURL, key, tmp string, logf func(string, ...any)) error {
	ff, err := dramavid.FindFFmpeg()
	if err != nil {
		return err
	}
	encPath := filepath.Join(Dir(), itemID+"-"+toneID+".enc.mp4")
	var expected int64
	for attempt := 1; attempt <= 3; attempt++ {
		if derr := download(srcURL, encPath); derr != nil {
			logf("音频 %s/%s 兜底下载失败(第 %d 次)：%v", itemID, toneID, attempt, derr)
			if attempt == 3 {
				os.Remove(encPath)
				return fmt.Errorf("下载音频失败(重试 3 次)：%w", derr)
			}
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
			continue
		}
		st, _ := os.Stat(encPath)
		if expected == 0 {
			expected = probeSize(encPath)
		}
		if expected > 0 && st.Size() < expected {
			logf("音频 %s/%s 兜底下载不完整 %d/%d 字节(第 %d 次)", itemID, toneID, st.Size(), expected, attempt)
			if attempt == 3 {
				os.Remove(encPath)
				return fmt.Errorf("下载音频不完整(重试 3 次)：%d/%d 字节", st.Size(), expected)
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
	out, err := exec.Command(ff, args...).CombinedOutput()
	os.Remove(encPath)
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("解密转码失败: %v：%s", err, tail(string(out), 300))
	}
	return nil
}

func download(url, path string) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	// CDN 会看 UA；App 的 UA 最稳
	req.Header.Set("User-Agent", audioUA)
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

// probeSize 读本地密文 MP4 的真实大小（兜底下载校验用）；没有 ffprobe 返回 0。
func probeSize(path string) int64 {
	fp, err := dramavid.FindFFprobe()
	if err != nil {
		return 0
	}
	out, err := exec.Command(fp, "-v", "error", "-show_entries", "format=size",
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

// probeDuration 读文件或 URL 的时长（秒）；读不到返回 0，表示不做截断校验。
func probeDuration(target string) float64 {
	fp, err := dramavid.FindFFprobe()
	if err != nil {
		return 0
	}
	out, err := exec.Command(fp, "-v", "error",
		"-user_agent", audioUA,
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1", target).Output()
	if err != nil {
		return 0
	}
	var f float64
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%f", &f); err != nil {
		return 0
	}
	return f
}
