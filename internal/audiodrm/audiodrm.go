// Package audiodrm 处理听书音频的下载与解密。
//
// 番茄 TTS 的音频是 MP4 容器 + Opus 音轨 + CENC-AES-CTR 加密：moov 是明文
// （所以 ffprobe 能读出 codec 和时长），mdat 里的样本是密文，直接播就是满幅噪声。
// 密钥材料在接口的 encryption_key 里，推导算法与短剧的 spade_a 完全相同，
// 因此复用 dramavid.KeyHex。
//
// 主路径是纯 Go：audiofetch（uTLS 伪装浏览器指纹下载）→ AES-CTR 解密 →
// 重封装成 Ogg Opus（audioogg）。不转码、不依赖 ffmpeg，首播只需下载+解密。
//
// ffmpeg 只作兜底：若纯 Go 路径因故失败（比如 CDN 又换了拦截方式），退回
// 「ffmpeg 直接从 URL 拉流 + 解密 + 转 AAC」，保证还能播。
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

	"fanqie-go/internal/audiofetch"
	"fanqie-go/internal/audioogg"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

// Dir 成品落盘目录。
func Dir() string { return filepath.Join(fcutil.DataDir(), "audio") }

// audioUA 是 CDN 认的客户端 UA，ffmpeg 兜底路径会用。
const audioUA = audiofetch.UA

var safe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,40}$`)

// ValidID 章节 id / 音色 id 只允许这些字符，防止拼路径时被塞东西。
func ValidID(id string) bool { return safe.MatchString(strings.TrimSpace(id)) }

// oggFormatVersion 是纯 Go 成品的格式版本。1.5.12 及以前会把 AAC 音源
// 误当 Opus 封装，产出无法解码的 .ogg；换文件名可直接跳过这批坏缓存。
const oggFormatVersion = "v2"

// PathOf 纯 Go 路径的成品：Ogg Opus，浏览器原生支持。
func PathOf(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID, itemID+"-"+toneID+"."+oggFormatVersion+".ogg")
}

// legacyPathOfV2 是按章节分目录之前的 v2 Ogg 缓存路径，只用于读取和清理。
func legacyPathOfV2(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID+"-"+toneID+"."+oggFormatVersion+".ogg")
}

// legacyPathOf 是 1.5.12 及以前的 Ogg 缓存路径，只用于清理。
func legacyPathOf(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID+"-"+toneID+".ogg")
}

// PathOfM4A 是 ffmpeg 兜底路径的成品（历史缓存也用它）。
func PathOfM4A(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID, itemID+"-"+toneID+".m4a")
}

func legacyPathOfM4A(itemID, toneID string) string {
	return filepath.Join(Dir(), itemID+"-"+toneID+".m4a")
}

func cachePaths(itemID, toneID string) []string {
	return []string{
		PathOf(itemID, toneID),
		PathOfM4A(itemID, toneID),
		legacyPathOfV2(itemID, toneID),
		legacyPathOfM4A(itemID, toneID),
		legacyPathOf(itemID, toneID),
	}
}

// audioMinBytes 缓存有效性下限：截断的半章也比这大，真正的空文件不会。
const audioMinBytes = 1 << 20

// Cached 报成品是否已在本地，优先 Ogg。文件必须存在且够大——截断的输入
// 照样能解出半个文件，只查存在性会把坏缓存当好的。
func Cached(itemID, toneID string) (string, bool) {
	// 旧 .ogg 可能是 AAC 被误封成 Opus 的坏文件，一律清掉重做。
	if st, err := os.Stat(legacyPathOf(itemID, toneID)); err == nil && st.Size() >= audioMinBytes {
		_ = os.Remove(legacyPathOf(itemID, toneID))
	}
	for _, p := range cachePaths(itemID, toneID) {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.Size() < audioMinBytes {
			_ = os.Remove(p)
			continue
		}
		return p, true
	}
	return "", false
}

// 同一章并发请求只转一份。
type call struct {
	wg   sync.WaitGroup
	path string
	err  error
}

var (
	mu          sync.Mutex
	calls       = map[string]*call{}
	prepareGate = make(chan struct{}, 1)
)

// audioClient 只走 HTTP/1.1，ffmpeg 兜底路径用。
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

// Prepare 确保成品在本地，返回路径。
func Prepare(itemID, toneID, srcURL, encryptionKey string, logf func(string, ...any)) (string, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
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

	// 同一时刻只允许一个音频回源。连续切集或批量下载时并发请求会被 CDN
	// 直接断开；单集探测正常而多集同时失败就是这个原因。
	prepareGate <- struct{}{}
	c.path, c.err = doPrepare(itemID, toneID, srcURL, encryptionKey, logged)
	<-prepareGate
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
	keyHex, err := dramavid.KeyHex(encryptionKey)
	if err != nil {
		return "", fmt.Errorf("推导音频密钥失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(PathOf(itemID, toneID)), 0o755); err != nil {
		return "", err
	}
	start := time.Now()

	// 1. 纯 Go：uTLS 下载 + AES-CTR 解密 + Ogg 封装
	p, downloaded, err := preparePureGo(itemID, toneID, srcURL, keyHex, logf)
	if err == nil {
		logf("音频 %s/%s 纯 Go 解密完成，用时 %s", itemID, toneID, time.Since(start).Round(time.Millisecond))
		return p, nil
	}
	logf("音频 %s/%s 纯 Go 路径失败，改用 ffmpeg：%v", itemID, toneID, err)
	p, ferr := prepareWithFFmpeg(itemID, toneID, srcURL, keyHex, downloaded, logf)
	if ferr != nil {
		reportProgress(itemID, toneID, "retry", 0, 0, 0)
	}
	return p, ferr
}

func hexToBytes(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("密钥长度不对：%d", len(s))
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var b byte
		if _, err := fmt.Sscanf(s[i*2:i*2+2], "%02x", &b); err != nil {
			return nil, err
		}
		out[i] = b
	}
	return out, nil
}

// preparePureGo 用纯 Go 完成下载、解密与 Ogg 封装。
func preparePureGo(itemID, toneID, srcURL, keyHex string, logf func(string, ...any)) (string, []byte, error) {
	key, err := hexToBytes(keyHex)
	if err != nil {
		return "", nil, err
	}
	reportProgress(itemID, toneID, "download", 0, 0, 2)
	raw, err := audiofetch.Fetch(srcURL, func(loaded, total int64) {
		pct := 2
		if total > 0 {
			pct = 2 + int(68*loaded/total)
			if pct > 70 {
				pct = 70
			}
		}
		reportProgress(itemID, toneID, "download", loaded, total, pct)
	})
	if err != nil {
		return "", nil, err
	}
	if len(raw) < audioMinBytes {
		return "", nil, fmt.Errorf("下载内容过小：%d 字节", len(raw))
	}
	reportProgress(itemID, toneID, "download", int64(len(raw)), int64(len(raw)), 70)
	reportProgress(itemID, toneID, "decrypt", 0, 0, 72)
	ogg, err := audioogg.Convert(raw, key, func(done, total int) {
		pct := 72
		if total > 0 {
			pct = 72 + int(26*done/total)
			if pct > 98 {
				pct = 98
			}
		}
		reportProgress(itemID, toneID, "decrypt", int64(done), int64(total), pct)
	})
	if err != nil {
		return "", raw, fmt.Errorf("解密封装失败: %w", err)
	}
	tmp := PathOf(itemID, toneID) + ".tmp"
	if err := os.WriteFile(tmp, ogg, 0o644); err != nil {
		return "", nil, err
	}
	final := PathOf(itemID, toneID)
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", nil, err
	}
	reportProgress(itemID, toneID, "done", 0, 0, 100)
	return final, nil, nil
}

// prepareWithFFmpeg 是兜底：ffmpeg 直接从 URL 拉流 + 解密 + 转 AAC。
func prepareWithFFmpeg(itemID, toneID, srcURL, keyHex string, downloaded []byte, logf func(string, ...any)) (string, error) {
	ff, err := dramavid.FindFFmpeg()
	if err != nil {
		return "", err
	}
	// ffmpeg 的转码进度不解析，交给前端显示不确定动画
	reportProgress(itemID, toneID, "transcode", 0, 0, -1)
	// ffmpeg 靠扩展名认容器，临时文件必须以 .m4a 结尾
	tmp := filepath.Join(filepath.Dir(PathOfM4A(itemID, toneID)), itemID+"-"+toneID+".tmp.m4a")
	start := time.Now()
	source := srcURL
	srcDur := 0.0
	attempts := 3
	if len(downloaded) > 0 {
		source = filepath.Join(filepath.Dir(PathOfM4A(itemID, toneID)), itemID+"-"+toneID+".encrypted.m4a")
		if err := os.WriteFile(source, downloaded, 0o644); err != nil {
			return "", err
		}
		defer os.Remove(source)
		attempts = 1
	} else {
		srcDur = probeDuration(srcURL)
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		out, ferr := runFFmpegDecrypt(ff, keyHex, source, tmp)
		if ferr != nil {
			lastErr = fmt.Errorf("ffmpeg 拉流转码失败：%v：%s", ferr, tail(out, 200))
			logf("音频 %s/%s %s(第 %d 次)", itemID, toneID, lastErr.Error(), attempt)
			os.Remove(tmp)
			if attempt < attempts {
				time.Sleep(time.Duration(attempt) * 2 * time.Second)
			}
			continue
		}
		if got := probeDuration(tmp); srcDur > 0 && got > 0 && got < srcDur*0.9 {
			lastErr = fmt.Errorf("转码不完整 %.1f/%.1f 秒", got, srcDur)
			logf("音频 %s/%s %s(第 %d 次)", itemID, toneID, lastErr.Error(), attempt)
			os.Remove(tmp)
			if attempt < attempts {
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
	final := PathOfM4A(itemID, toneID)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	logf("音频 %s/%s ffmpeg 解密转码完成，用时 %s", itemID, toneID, time.Since(start).Round(time.Millisecond))
	return final, nil
}

func runFFmpegDecrypt(ff, key, url, out string) (string, error) {
	args := []string{
		"-y", "-v", "error",
		"-protocol_whitelist", "file,http,https,tcp,tls,crypto",
	}
	args = appendAudioUserAgent(args, url)
	args = append(args,
		"-decryption_key", key,
		"-i", url,
		"-vn", "-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart",
		out,
	)
	hideCmdCmd := exec.Command(ff, args...)
	hideCmd(hideCmdCmd)
	o, err := hideCmdCmd.CombinedOutput()
	return string(o), err
}

func appendAudioUserAgent(args []string, target string) []string {
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return append(args, "-user_agent", audioUA)
	}
	return args
}

// download 只在极少数需要本地密文的场景用，正常路径走 audiofetch。
func download(url, path string) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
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

// probeDuration 读文件或 URL 的时长（秒）；读不到返回 0。
func probeDuration(target string) float64 {
	fp, err := dramavid.FindFFprobe()
	if err != nil {
		return 0
	}
	args := []string{"-v", "error"}
	args = appendAudioUserAgent(args, target)
	args = append(args,
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1", target,
	)
	cmd := exec.Command(fp, args...)
	hideCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	var f float64
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%f", &f); err != nil {
		return 0
	}
	return f
}
