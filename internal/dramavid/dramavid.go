// Package dramavid 把番茄短剧的加密 mp4 变成浏览器能直接播的普通 H.264。
//
// 服务端只给 bytevc1(HEVC) + CENC-AES-CTR 加密的那一档：moov 是明文（所以
// <video> 能读到总时长），mdat 是密文（所以画面全黑、没有声音）。要用的
// AES-128 密钥不在响应里，得从 encrypt_info.spade_a 按固定字节变换推出来。
// 密钥到手后 ffmpeg 的 -decryption_key 自己就能处理 CENC，不必手写 senc/saiz。
package dramavid

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/audiofetch"
	"fanqie-go/internal/fcutil"
)

// Source 是转码一集需要的全部输入。
//
// Codec 是服务端标的编码：bytevc1 是 HEVC（ffmpeg 直接就能读），bytevc2 是 H.266/VVC
// （ffmpeg 8 能解，但只吃 annexb 裸流，得自己拆包，见 buildVVC）。Duration 只有 VVC
// 那条路用得上：裸流 demuxer 猜不出帧率，得靠「画面帧数 / 时长」反算，不然音画不同步。
type Source struct {
	VideoID  string
	SeriesID string
	URL      string
	SpadeA   string
	Codec    string
	Duration float64
}

// ProgressFunc receives a coarse stage and an overall percentage.
type ProgressFunc func(stage string, percent int)

// cacheTTL 是成品的有效期。源地址带签名 6 小时过期，但转好的文件已经不依赖它；
// 片源偶尔会被替换，留太久只是占盘。
const cacheTTL = 72 * time.Hour

// userAgent 只用于从 CDN 取密文：实测不带 Referer、不带 Cookie，普通 UA 就能下。
const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/120.0 Safari/537.36"

// ValidID 判断 video_id 是否像番茄的视频 id，同时挡掉目录穿越。
func ValidID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// KeyHex 从 spade_a 推出 32 位十六进制的 AES-128 内容密钥。
//
// 算法来自客户端 native 层（App 侧同样是一个字节一个字节算的）：
// base64 解开后取 raw[1:1+v8] 一段，逐字节做 (prev ^ old) - 21 - popcount(i)，
// 结果里 [1:33] 正好是 32 位 ascii 十六进制。
func KeyHex(spadeA string) (string, error) {
	s := strings.TrimSpace(spadeA)
	if s == "" {
		return "", errors.New("这一集没有 spade_a 密钥材料")
	}
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	}
	if err != nil {
		return "", fmt.Errorf("spade_a 不是合法的 base64: %w", err)
	}
	if len(raw) < 33 {
		return "", errors.New("spade_a 太短，推不出密钥")
	}
	n := len(raw) - (int(raw[0]) ^ int(raw[1]) ^ int(raw[2])) + 47
	if n > len(raw)-1 {
		n = len(raw) - 1
	}
	if n < 33 {
		return "", fmt.Errorf("spade_a 长度异常（n=%d）", n)
	}
	work := make([]byte, n)
	copy(work, raw[1:1+n])
	a, b := 85, 246
	for i := 0; i < n; i++ {
		old := int(work[i])
		prev := b
		if i&1 == 1 {
			prev = a
			a = old
		} else {
			b = old
		}
		work[i] = byte((-21 - bits.OnesCount(uint(i)) + (prev ^ old)) & 255)
	}
	hex := string(work[1:33])
	if !isHex32(hex) {
		return "", fmt.Errorf("推导出的密钥格式不对: %q", hex)
	}
	return strings.ToLower(hex), nil
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// PathOf 是未知归属剧集的成品位置。已知 seriesID 时写入 SeriesPathOf。
func PathOf(dir, videoID string) string {
	return filepath.Join(dir, "_items", videoID, videoID+".mp4")
}

// SeriesPathOf 把同一部短剧的各集放在一起。
func SeriesPathOf(dir, seriesID, videoID string) string {
	return filepath.Join(dir, seriesID, videoID+".mp4")
}

func legacyPathOf(dir, videoID string) string {
	return filepath.Join(dir, videoID+".mp4")
}

func safeVideoID(videoID string) bool {
	videoID = strings.TrimSpace(videoID)
	return videoID != "" && videoID != "." && videoID != ".." && filepath.Base(videoID) == videoID
}

// locatePath 同时查找新的按剧分目录、未知归属目录和旧版平铺文件。
func locatePath(dir, videoID string) (string, bool) {
	if !safeVideoID(videoID) {
		return "", false
	}
	candidates := []string{
		PathOf(dir, videoID),
		filepath.Join(dir, "_items", videoID+".mp4"),
		legacyPathOf(dir, videoID),
	}
	if matches, err := filepath.Glob(filepath.Join(dir, "*", videoID+".mp4")); err == nil {
		candidates = append(candidates, matches...)
	}
	seen := map[string]bool{}
	for _, path := range candidates {
		if seen[path] {
			continue
		}
		seen[path] = true
		st, err := os.Stat(path)
		if err == nil && !st.IsDir() {
			return path, true
		}
	}
	return "", false
}

// CachedPath 报某一集是否已经转好（顺手把过期文件删掉）。
func CachedPath(dir, videoID string) (string, bool) {
	p, exists := locatePath(dir, videoID)
	if !exists {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 {
		return "", false
	}
	if time.Since(st.ModTime()) > cacheTTL {
		os.Remove(p)
		return "", false
	}
	if !usable(p, st) {
		// 坏成品直接删掉，下次按新片源重转，不要一直发黑屏
		os.Remove(p)
		return "", false
	}
	return p, true
}

// LocalPath 只看文件是否真实存在，不套转码缓存的 72 小时过期策略。
// 离线下载的剧集必须一直可用，清理交给设置页的缓存管理。
func LocalPath(dir, videoID string) (string, bool) {
	p, exists := locatePath(dir, videoID)
	if !exists {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 {
		return "", false
	}
	if !usable(p, st) {
		os.Remove(p)
		return "", false
	}
	return p, true
}

// usable 带缓存地判断成品能不能播：同一个文件（大小 + 修改时间不变）只探一次，
// 免得每次换集都起一次 ffprobe 进程。
var (
	probeMu    sync.Mutex
	probeCache = map[string]bool{}
)

func usable(path string, st os.FileInfo) bool {
	key := fmt.Sprintf("%s|%d|%d", path, st.Size(), st.ModTime().UnixNano())
	probeMu.Lock()
	if ok, hit := probeCache[key]; hit {
		probeMu.Unlock()
		return ok
	}
	probeMu.Unlock()

	ffprobe, _ := FindFFprobe()
	ok := ProbeUsable(ffprobe, path)

	probeMu.Lock()
	// 只留最近几条，避免长时间跑下来无限增长
	if len(probeCache) > 512 {
		probeCache = map[string]bool{}
	}
	probeCache[key] = ok
	probeMu.Unlock()
	return ok
}

// job 是一次正在进行的转码，同一集并发进来只做一份。
type job struct {
	done chan struct{}
	path string
	err  error
}

var (
	mu       sync.Mutex
	inflight = map[string]*job{}
	// sem 限制同时转码的集数，别让 ffmpeg 把机器占满
	sem = make(chan struct{}, 2)
)

// Prepare 确保某一集的 H.264 成品在本地，返回它的路径。
// 首次调用要下载密文并转码，720p 一集（约 160 秒）大概十几秒。
func Prepare(dir string, src Source, logf func(string, ...any)) (string, error) {
	return PrepareWithProgress(dir, src, logf, nil)
}

// PrepareWithProgress is Prepare with download/transcode progress reporting.
func PrepareWithProgress(dir string, src Source, logf func(string, ...any), progress ProgressFunc) (string, error) {
	if !ValidID(src.VideoID) {
		return "", errors.New("视频 id 不合法")
	}
	if p, ok := CachedPath(dir, src.VideoID); ok {
		if progress != nil {
			progress("done", 100)
		}
		return p, nil
	}
	mu.Lock()
	if j, ok := inflight[src.VideoID]; ok {
		mu.Unlock()
		<-j.done
		return j.path, j.err
	}
	j := &job{done: make(chan struct{})}
	inflight[src.VideoID] = j
	mu.Unlock()

	j.path, j.err = buildWithProgress(dir, src, logf, progress)

	mu.Lock()
	delete(inflight, src.VideoID)
	mu.Unlock()
	close(j.done)
	return j.path, j.err
}

func build(dir string, src Source, logf func(string, ...any)) (string, error) {
	return buildWithProgress(dir, src, logf, nil)
}

func buildWithProgress(dir string, src Source, logf func(string, ...any), progress ProgressFunc) (string, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	report := func(stage string, percent int) {
		if progress != nil {
			progress(stage, percent)
		}
	}
	key := ""
	if strings.TrimSpace(src.SpadeA) != "" {
		var err error
		key, err = KeyHex(src.SpadeA)
		if err != nil {
			return "", err
		}
	}
	ff, err := FindFFmpeg()
	if err != nil {
		return "", err
	}
	outputDir := filepath.Join(dir, "_items")
	if seriesID := strings.TrimSpace(src.SeriesID); safeVideoID(seriesID) && seriesID != "_items" {
		outputDir = filepath.Join(dir, seriesID)
	} else if safeVideoID(src.VideoID) {
		outputDir = filepath.Join(outputDir, src.VideoID)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return "", err
	}
	sem <- struct{}{}
	defer func() { <-sem }()

	enc := filepath.Join(outputDir, src.VideoID+".enc.part")
	start := time.Now()
	logf("短剧 %s：开始下载密文", src.VideoID)
	report("downloading", 5)
	if err := downloadWithProgress(src.URL, enc, func(percent int) {
		report("downloading", 5+percent*50/100)
	}); err != nil {
		os.Remove(enc)
		return "", err
	}
	defer os.Remove(enc)

	tmp := filepath.Join(outputDir, src.VideoID+".part.mp4")
	logf("短剧 %s：下载完成，开始解密转码（%s）", src.VideoID, codecName(src.Codec))
	report("transcoding", 58)
	transcodePct := func(pct int) {
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		report("transcoding", 58+pct*41/100)
	}
	if isVVC(src.Codec) {
		// VVC 要先拆成裸流再喂给 ffmpeg，走不了单遍这条路。
		if err := buildVVC(ff, key, enc, tmp, src, logf, transcodePct); err != nil {
			os.Remove(tmp)
			return "", err
		}
	} else {
		args := []string{"-y", "-hide_banner", "-loglevel", "error"}
		if key != "" {
			args = append(args, "-decryption_key", key)
		}
		args = append(args, "-i", enc)
		args = append(args, videoEncoderArgs(ff)...)
		args = append(args, "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", tmp)
		args = append(args[:len(args)-1], "-progress", "pipe:1", "-nostats", args[len(args)-1])
		if err := runFFProgress(ff, args, src.Duration, false, transcodePct); err != nil {
			os.Remove(tmp)
			return "", fmt.Errorf("转码失败：%w", err)
		}
	}
	out := filepath.Join(outputDir, src.VideoID+".mp4")
	// 落盘前先验一遍：坏产物一旦改名成正式缓存，只有等下次读取才会被 usable() 发现。
	// 两道：ffprobe 认结构，再抽几帧看亮度——结构合法但整片纯黑的情况真实存在。
	if ffprobe, _ := FindFFprobe(); !ProbeUsable(ffprobe, tmp) {
		os.Remove(tmp)
		return "", fmt.Errorf("转码产物没有可播放的画面，已丢弃：%s", src.VideoID)
	}
	if !hasPicture(ff, tmp) {
		os.Remove(tmp)
		return "", fmt.Errorf("转码产物是黑屏（解码没出画面），已丢弃：%s", src.VideoID)
	}
	if err := os.Rename(tmp, out); err != nil {
		os.Remove(tmp)
		return "", err
	}
	logf("短剧 %s：转码完成，用时 %s", src.VideoID, time.Since(start).Round(time.Second))
	report("done", 100)
	return out, nil
}

// isVVC 判断这一集是不是 H.266/VVC。服务端把这档叫 bytevc2，mp4 里的样本标签是 bvc2，
// ffmpeg 8 有原生 VVC 解码器，但它不认 mp4 里的 bvc2 样本条目，只认 annexb 裸流。
func isVVC(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "bytevc2", "bvc2", "h266", "vvc":
		return true
	}
	return false
}

// codecName 只用于日志。
func codecName(codec string) string {
	c := strings.ToLower(strings.TrimSpace(codec))
	switch {
	case c == "":
		return "未知编码"
	case isVVC(c):
		return "VVC/H.266"
	case c == "bytevc1", c == "h265", c == "hevc":
		return "HEVC"
	default:
		return c
	}
}

// buildVVC 处理 H.266 的集：先把密文里的画面裸流拆出来（mov 存的是 4 字节长度前缀的
// NAL 包），改写成 annexb，再让 ffmpeg 当原始流解。中间文件都放在成品旁边，跑完即删。
//
// 实测 720p 一集（125 秒）：拆流 86ms、抽音频 42ms、改起始码 ~200ms、重编码 5.7s。
func buildVVC(ff, key, enc, tmp string, src Source, logf func(string, ...any), progress func(int)) error {
	base := strings.TrimSuffix(tmp, ".part.mp4")
	es := base + ".vvc.es"
	adts := base + ".aac"
	annexb := base + ".h266"
	defer os.Remove(es)
	defer os.Remove(adts)
	defer os.Remove(annexb)

	// ① 解密并抽出画面裸流。-c copy 不重编码，只是把 mdat 拆成 data 包。
	videoArgs := []string{"-y", "-hide_banner", "-loglevel", "error"}
	if key != "" {
		videoArgs = append(videoArgs, "-decryption_key", key)
	}
	videoArgs = append(videoArgs, "-i", enc, "-map", "0:v", "-c", "copy", "-f", "data", es)
	if err := runFF(ff, videoArgs); err != nil {
		return fmt.Errorf("拆视频流失败：%w", err)
	}
	// ② 音频单独抽成 ADTS。有的集本来就没音轨，这一步失败不算错。
	audioArgs := []string{"-y", "-hide_banner", "-loglevel", "error"}
	if key != "" {
		audioArgs = append(audioArgs, "-decryption_key", key)
	}
	audioArgs = append(audioArgs, "-i", enc, "-map", "0:a", "-c", "copy", "-f", "adts", adts)
	hasAudio := runFF(ff, audioArgs) == nil
	if hasAudio {
		if st, err := os.Stat(adts); err != nil || st.Size() < 1024 {
			hasAudio = false
		}
	}
	// ③ 长度前缀 → 起始码，顺手数画面帧（VCL NAL，类型 0..11）。
	frames, err := lengthPrefixedToAnnexB(es, annexb)
	if err != nil {
		return err
	}
	// ④ 裸流 demuxer 猜不出帧率，不给就按 25fps 算，时长会差一大截、音画不同步。
	fps := guessFPS(frames, src.Duration)
	logf("短剧 %s：VVC 裸流 %d 帧，按 %s fps 转码", src.VideoID, frames, fps)

	args := []string{"-y", "-hide_banner", "-loglevel", "error", "-f", "vvc", "-framerate", fps, "-i", annexb}
	if hasAudio {
		args = append(args, "-i", adts)
	}
	args = append(args, "-map", "0:v")
	if hasAudio {
		args = append(args, "-map", "1:a")
	}
	args = append(args, videoEncoderArgs(ff)...)
	if hasAudio {
		args = append(args, "-c:a", "aac", "-b:a", "96k")
	}
	args = append(args, "-movflags", "+faststart", tmp)
	args = append(args[:len(args)-1], "-progress", "pipe:1", "-nostats", args[len(args)-1])
	if progress != nil {
		progress(0)
	}
	if err := runFFProgress(ff, args, src.Duration, true, progress); err != nil {
		return fmt.Errorf("VVC 转 H.264 失败：%w", err)
	}
	return nil
}

// lengthPrefixedToAnnexB 把 mov 里 4 字节长度前缀的 NAL 包改写成 annexb，返回画面帧数。
func lengthPrefixedToAnnexB(in, out string) (int, error) {
	src, err := os.Open(in)
	if err != nil {
		return 0, fmt.Errorf("打开裸流失败：%w", err)
	}
	defer src.Close()
	dst, err := os.Create(out)
	if err != nil {
		return 0, fmt.Errorf("写裸流失败：%w", err)
	}
	defer dst.Close()
	br := bufio.NewReaderSize(src, 1<<20)
	bw := bufio.NewWriterSize(dst, 1<<20)
	var head [4]byte
	var buf []byte
	vcl := 0
	for {
		if _, err := io.ReadFull(br, head[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			return 0, err
		}
		n := int(head[0])<<24 | int(head[1])<<16 | int(head[2])<<8 | int(head[3])
		if n <= 0 || n > 64<<20 {
			return 0, fmt.Errorf("裸流里有异常 NAL 长度：%d", n)
		}
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		if _, err := io.ReadFull(br, buf); err != nil {
			return 0, fmt.Errorf("裸流截断：%w", err)
		}
		// VVC 的 nal_unit_type 在第二个字节的高 5 位，0..11 是画面 VCL。
		if n >= 2 && ((buf[1]>>3)&0x1f) <= 11 {
			vcl++
		}
		if _, err := bw.Write([]byte{0, 0, 0, 1}); err != nil {
			return 0, err
		}
		if _, err := bw.Write(buf); err != nil {
			return 0, err
		}
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	if vcl == 0 {
		return 0, errors.New("裸流里没找到画面帧，片源可能不完整")
	}
	return vcl, nil
}

// guessFPS 用「画面帧数 / 时长」反算帧率。实测 3760 帧 / 125.341 秒 = 29.998，取整给 30；
// 差得多的（比如可变帧率）就按原值给四位小数，宁可慢一点点也别整体取错。
func guessFPS(frames int, duration float64) string {
	if frames <= 0 || duration <= 0 {
		return "30"
	}
	f := float64(frames) / duration
	for _, c := range []float64{24, 25, 30, 50, 60} {
		if math.Abs(f-c) < 0.05 {
			return strconv.Itoa(int(c))
		}
	}
	return strconv.FormatFloat(f, 'f', 4, 64)
}

// runFF 跑一次 ffmpeg。失败时把 stderr 尾部带出来——ffmpeg 的报错全在那里面。
func runFF(ff string, args []string) error {
	cmd := exec.Command(ff, args...)
	hideCmd(cmd)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		if msg := tail(errBuf.String(), 400); msg != "" {
			return fmt.Errorf("%v：%s", err, msg)
		}
		return err
	}
	return nil
}

// decodeErrorMarkers 是 ffmpeg 解坏帧时会吐、但退出码仍可能是 0 的措辞。
// 实测：把 VVC 裸流截断一半再转，ffmpeg 报 "Decoding error" 后正常收尾，exit=0，
// 产物里也有 h264 视频流——只看退出码和 ffprobe 都拦不住。
// 只挑解码头/帧级的措辞，别用 "failed with" 这种泛词，免得编码器的无害告警误伤。
var decodeErrorMarkers = []string{
	"Decoding error",
	"Error while decoding",
	"Error submitting packet to decoder",
	"Invalid data found when processing input",
	"corrupt decoded frame",
}

// stderrHasDecodeError 判断 stderr 里有没有解坏帧的痕迹。
func stderrHasDecodeError(msg string) bool {
	for _, marker := range decodeErrorMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// runFFStrict 跟 runFF 一样，但额外把「退出码 0 却解出错」也算失败。
// 正常转码在 -loglevel error 下 stderr 是空的，所以只在真有输出时才做匹配。
func runFFStrict(ff string, args []string) error {
	cmd := exec.Command(ff, args...)
	hideCmd(cmd)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	msg := errBuf.String()
	if runErr != nil {
		if tailMsg := tail(msg, 400); tailMsg != "" {
			return fmt.Errorf("%v：%s", runErr, tailMsg)
		}
		return runErr
	}
	if stderrHasDecodeError(msg) {
		return fmt.Errorf("ffmpeg 解码出错：%s", tail(msg, 400))
	}
	return nil
}

// parseFFProgressSeconds 解析 ffmpeg -progress 输出的时间字段。
// ffmpeg 的 out_time_ms 实际也是微秒（保留旧字段名），优先读 out_time_us。
func parseFFProgressSeconds(key, value string) (float64, bool) {
	value = strings.TrimSpace(value)
	switch key {
	case "out_time_us", "out_time_ms":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		return float64(n) / 1e6, true
	case "out_time":
		parts := strings.Split(value, ":")
		if len(parts) != 3 {
			return 0, false
		}
		h, errH := strconv.ParseFloat(parts[0], 64)
		m, errM := strconv.ParseFloat(parts[1], 64)
		s, errS := strconv.ParseFloat(parts[2], 64)
		if errH != nil || errM != nil || errS != nil {
			return 0, false
		}
		return h*3600 + m*60 + s, true
	}
	return 0, false
}

// runFFProgress 跑 ffmpeg 并从 -progress pipe:1 读转码进度；strict 为真时
// 额外把「退出码 0 却解出错」判为失败（与 runFFStrict 一致）。
func runFFProgress(ff string, args []string, duration float64, strict bool, onPercent func(int)) error {
	cmd := exec.Command(ff, args...)
	hideCmd(cmd)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	last := -1
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if !ok || duration <= 0 || onPercent == nil {
			continue
		}
		secs, ok := parseFFProgressSeconds(key, value)
		if !ok {
			continue
		}
		pct := int(secs / duration * 100)
		if pct < 0 {
			pct = 0
		}
		if pct > 99 {
			pct = 99
		}
		if pct != last {
			last = pct
			onPercent(pct)
		}
	}
	runErr := cmd.Wait()
	msg := errBuf.String()
	if runErr != nil {
		if tailMsg := tail(msg, 400); tailMsg != "" {
			return fmt.Errorf("%v：%s", runErr, tailMsg)
		}
		return runErr
	}
	if strict && stderrHasDecodeError(msg) {
		return fmt.Errorf("ffmpeg 解码出错：%s", tail(msg, 400))
	}
	return nil
}

// 编码器：AMD 机器上 h264_amf 明显更省 CPU，成品也只有 x264 的三分之一（94 秒片 12MB vs 32MB）；
// 探一帧就知道能不能用，用不了退回 libx264 ultrafast（同一片段 1.7 秒，够快）。
var (
	encoderOnce sync.Once
	encoderArgs []string
)

func videoEncoderArgs(ff string) []string {
	encoderOnce.Do(func() {
		if probeEncoder(ff, "h264_amf") {
			encoderArgs = []string{"-c:v", "h264_amf", "-rc", "cqp", "-qp_i", "24", "-qp_p", "26", "-pix_fmt", "yuv420p"}
			return
		}
		encoderArgs = []string{"-c:v", "libx264", "-preset", "ultrafast", "-crf", "26", "-pix_fmt", "yuv420p"}
	})
	return encoderArgs
}

// probeEncoder 让 ffmpeg 编一帧黑图，成功就说明这台机器的硬件编码器可用。
func probeEncoder(ff, name string) bool {
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=256x144:d=0.1", "-frames:v", "1",
		"-c:v", name, "-f", "null", "-")
	hideCmd(cmd)
	return cmd.Run() == nil
}

// 片源直链在 CDN 上，偶尔会回一个 403，或者 200 但正文是 tengine 的错误页。
// 这两种都会让 ffmpeg 报「找不到解码器」，看着像编码不兼容，其实是没下到东西。
// 所以这里校验状态码、Content-Type 和文件头，可疑失败按 1.5s / 3s 退避重试。
func download(url, path string) error {
	return downloadWithProgress(url, path, nil)
}

func downloadWithProgress(url, path string, progress func(int)) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("这一集没给片源地址")
	}
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			time.Sleep(time.Duration(attempt-1) * 1500 * time.Millisecond)
		}
		err := downloadOnce(url, path, progress)
		if err == nil {
			return nil
		}
		last = err
		os.Remove(path)
		var retryable retriableError
		if !errors.As(err, &retryable) {
			return err
		}
	}
	return fmt.Errorf("下载片源连续失败：%w", last)
}

// retriableError 标记「多半是 CDN 偶发」的失败，值得再来一次。
type retriableError struct{ err error }

func (e retriableError) Error() string { return e.err.Error() }
func (e retriableError) Unwrap() error { return e.err }

func downloadOnce(url, path string, progress func(int)) error {
	utlsErr := downloadWithUTLS(url, path, progress)
	if utlsErr == nil {
		return nil
	}
	httpErr := downloadWithHTTP(url, path, progress)
	if httpErr == nil {
		return nil
	}
	return retriableError{fmt.Errorf("下载片源失败（uTLS: %v；Go: %w）", utlsErr, httpErr)}
}

func downloadWithUTLS(url, path string, progress func(int)) error {
	var loaded int64
	err := audiofetch.FetchToFile(url, path, func(done, total int64) {
		loaded = done
		if progress != nil && total > 0 {
			progress(int(done * 100 / total))
		}
	})
	if err != nil {
		return err
	}
	if loaded < 128*1024 {
		return retriableError{fmt.Errorf("下载到的片源只有 %d 字节，判为失败", loaded)}
	}
	if err := checkMP4Head(path); err != nil {
		return retriableError{err}
	}
	if progress != nil {
		progress(100)
	}
	return nil
}

func downloadWithHTTP(url, path string, progress func(int)) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// 只带普通 UA：实测加 Referer 反而稳定 403，Cookie 也没必要。
	req.Header.Set("User-Agent", userAgent)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return retriableError{fmt.Errorf("下载片源失败: %w", err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e := fmt.Errorf("下载片源失败: HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return retriableError{e}
		}
		return e
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); ct != "" &&
		!strings.Contains(ct, "video") && !strings.Contains(ct, "octet-stream") {
		return retriableError{fmt.Errorf("下载到的不是视频（Content-Type: %s）", ct)}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	lastPercent := -1
	body := io.Reader(resp.Body)
	if progress != nil && total > 0 {
		body = &progressReader{
			r:     resp.Body,
			total: total,
			progress: func(read int64) {
				percent := int(read * 100 / total)
				if percent != lastPercent {
					lastPercent = percent
					progress(percent)
				}
			},
		}
	}
	n, err := io.Copy(f, body)
	cerr := f.Close()
	if err != nil {
		return retriableError{fmt.Errorf("写片源失败: %w", err)}
	}
	if cerr != nil {
		return cerr
	}
	if n < 128*1024 {
		return retriableError{fmt.Errorf("下载到的片源只有 %d 字节，判为失败", n)}
	}
	if err := checkMP4Head(path); err != nil {
		return retriableError{err}
	}
	if progress != nil {
		progress(100)
	}
	return nil
}

type progressReader struct {
	r        io.Reader
	total    int64
	read     int64
	progress func(int64)
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.read += int64(n)
		if r.read > r.total {
			r.read = r.total
		}
		r.progress(r.read)
	}
	return n, err
}

// checkMP4Head 用文件头的 ftyp 盒确认下到的真是 mp4，挡住「200 + 错误页正文」。
func checkMP4Head(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return fmt.Errorf("片源文件读不完整: %w", err)
	}
	if string(head[4:8]) != "ftyp" {
		return errors.New("下载到的不是 mp4（文件头缺少 ftyp），多半是 CDN 回的错误页")
	}
	return nil
}

// ffmpegCandidates 是找不到 PATH 时的兜底位置（本机装在 C:\ffmpeg-8.0.1-...）。
func ffmpegCandidates() []string {
	patterns := []string{
		`C:\ffmpeg*\bin\ffmpeg.exe`,
		`C:\ffmpeg\bin\ffmpeg.exe`,
		`C:\Program Files\ffmpeg*\bin\ffmpeg.exe`,
		`C:\ProgramData\chocolatey\bin\ffmpeg.exe`,
	}
	var out []string
	for _, p := range patterns {
		if m, err := filepath.Glob(p); err == nil {
			out = append(out, m...)
		}
	}
	return out
}

var (
	ffMu   sync.Mutex
	ffOnce sync.Once
	ffPath string
	ffErr  error
)

// FindFFmpeg 找到可用的 ffmpeg。先看 FANQIE_FFMPEG，再看 PATH，最后几个常见安装位置。
func FindFFmpeg() (string, error) {
	ffMu.Lock()
	defer ffMu.Unlock()
	ffOnce.Do(func() {
		if env := strings.TrimSpace(os.Getenv("FANQIE_FFMPEG")); env != "" {
			if st, err := os.Stat(env); err == nil && !st.IsDir() {
				ffPath = env
				return
			}
		}
		if p := externalFFmpeg(); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				ffPath = p
				return
			}
		}
		if p, err := exec.LookPath("ffmpeg"); err == nil {
			ffPath = p
			return
		}
		for _, p := range ffmpegCandidates() {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				ffPath = p
				return
			}
		}
		ffErr = errors.New("找不到 ffmpeg：装一个并加进 PATH，或设 FANQIE_FFMPEG 指向 ffmpeg.exe")
	})
	return ffPath, ffErr
}

// ResetFFmpegCache 清掉 ffmpeg 路径缓存，让设置页改完立即生效。
func ResetFFmpegCache() {
	ffMu.Lock()
	defer ffMu.Unlock()
	ffOnce = sync.Once{}
	ffPath = ""
	ffErr = nil
}

// externalFFmpeg 读固定配置目录下的 external.json 里配置的 ffmpeg 路径
// （设置页可改，优先级低于环境变量 FANQIE_FFMPEG）。
func externalFFmpeg() string {
	data, err := os.ReadFile(filepath.Join(fcutil.ConfigDir(), "external.json"))
	if err != nil {
		return ""
	}
	var m map[string]string
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	return strings.TrimSpace(m["ffmpeg"])
}

// FindFFprobe 找 ffprobe，规则同 FindFFmpeg：同目录优先（ffmpeg 旁边基本都有）。
func FindFFprobe() (string, error) {
	if ff, err := FindFFmpeg(); err == nil {
		dir := filepath.Dir(ff)
		for _, name := range []string{"ffprobe.exe", "ffprobe"} {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	if env := strings.TrimSpace(os.Getenv("FANQIE_FFMPEG")); env != "" {
		dir := filepath.Dir(env)
		for _, name := range []string{"ffprobe.exe", "ffprobe"} {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		return p, nil
	}
	for _, p := range ffmpegCandidates() {
		dir := filepath.Dir(p)
		for _, name := range []string{"ffprobe.exe", "ffprobe"} {
			q := filepath.Join(dir, name)
			if st, err := os.Stat(q); err == nil && !st.IsDir() {
				return q, nil
			}
		}
	}
	return "", errors.New("找不到 ffprobe（通常和 ffmpeg 在同一目录）")
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// ProbeUsable 报一个成品文件能不能直接喂给浏览器。
//
// 用 ffprobe 只看流结构，不解码：
//   - 必须有 video 流，且 codec_name 不是 "none"/"unknown"
//   - 有 audio 流的话，同样不能是未知编码
//
// 这条检查是为了兜住「转码命令成功退出、产物其实是坏的」这种情况。
// 实测《明末孤城》第 114 集：源是 bytevc2(H.266) + CENC，ffmpeg 转 H.264 时
// 音轨能过、视频流因为 mp4 里的 bvc2 样本条目不被认而整条丢掉，产物只剩 AAC，
// 浏览器拿到的就是黑屏 + 只有声音。以前只判断文件存在且非空，于是坏文件一直
// 被当成品发出去，用户看到的就是「黑屏 + 杂音」。
func ProbeUsable(ffprobe, path string) bool {
	if ffprobe == "" || path == "" {
		return true // 没有 ffprobe 就不拦，别把正常播放也挡住
	}
	cmd := exec.Command(ffprobe,
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=codec_name,width,height",
		"-of", "default=noprint_wrappers=1",
		path,
	)
	hideCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			fields[key] = value
		}
	}
	codec := strings.ToLower(strings.TrimSpace(fields["codec_name"]))
	if codec == "" || codec == "none" || codec == "unknown" {
		return false
	}
	if w, err := strconv.Atoi(fields["width"]); err != nil || w <= 0 {
		return false
	}
	if h, err := strconv.Atoi(fields["height"]); err != nil || h <= 0 {
		return false
	}
	return true
}

// sampleFrames 从成品里均匀取几帧，交给 analyze 判断。
// 用 -ss 定位而不是整片解码：一集 1~2 分钟，取 5 帧不到 1 秒。
func sampleFrames(ffmpeg, path string, count int) ([]string, error) {
	if ffmpeg == "" || path == "" || count < 1 {
		return nil, errors.New("没有 ffmpeg，跳过抽帧")
	}
	dur := probeDurationSec(ffmpeg, path)
	if dur <= 0 {
		return nil, errors.New("读不出时长")
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		at := dur * (float64(i) + 0.5) / float64(count)
		cmd := exec.Command(ffmpeg,
			"-hide_banner", "-nostats", "-loglevel", "info",
			"-ss", strconv.FormatFloat(at, 'f', 2, 64),
			"-i", path, "-frames:v", "1",
			"-vf", "signalstats,metadata=print",
			"-f", "null", "-",
		)
		hideCmd(cmd)
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		_ = cmd.Run()
		out = append(out, buf.String())
	}
	return out, nil
}

// hasPicture 判断成品是不是「整片黑屏」。
//
// 用户报的《明末孤城》114 集：转码 exit=0、ffprobe 也认 h264 1280x720，
// 但解出来的每一帧都是纯黑——VVC 的 SPS 里有几处字段没被解析对时就是这样，
// 产物结构完全合法，只是画面全没了。只有真解几帧看亮度才能发现。
func hasPicture(ffmpeg, path string) bool {
	samples, err := sampleFrames(ffmpeg, path, 5)
	if err != nil {
		return true // 抽帧本身失败不拦，别把能播的挡掉
	}
	bright := 0
	for _, s := range samples {
		yavg, ok := statValue(s, "lavfi.signalstats.YAVG")
		if !ok {
			continue
		}
		if yavg > 24 { // 纯黑约 16，全黑+压缩噪声也不到 20
			bright++
		}
	}
	return bright*2 >= len(samples) // 至少一半采样点不是黑的
}

// statValue 从 signalstats 输出里取一个数值
func statValue(text, key string) (float64, bool) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		// metadata=print 的行带前缀：[Parsed_metadata_1 @ 0x...] lavfi.signalstats.YAVG=97.4
		if i := strings.Index(line, key+"="); i >= 0 {
			line = line[i:]
		} else {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimPrefix(line, key+"="), 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

// probeDurationSec 读成品时长（秒）
func probeDurationSec(ffprobeOrFFmpeg, path string) float64 {
	ffprobe, err := FindFFprobe()
	if err != nil || ffprobe == "" {
		return 0
	}
	cmd := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path)
	hideCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return v
}
