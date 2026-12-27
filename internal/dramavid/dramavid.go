// Package dramavid 把番茄短剧的加密 mp4 变成浏览器能直接播的普通 MP4。
//
// 服务端只给 bytevc1(HEVC) + CENC-AES-CTR 加密的那一档：moov 是明文（所以
// <video> 能读到总时长），mdat 是密文（所以画面全黑、没有声音）。要用的
// AES-128 密钥不在响应里，得从 encrypt_info.spade_a 按固定字节变换推出来。
// 常规 HEVC/H.264 由 cenc.go 按样本纯 Go 解密后直出，不需要任何外部媒体工具。
package dramavid

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/audiofetch"
)

// Source 是生成一集成品需要的全部输入。
//
// Codec 是服务端标的编码：bytevc1 是 HEVC，bytevc2 是 H.266/VVC；两者都由网关
// 纯 Go 解密（VVC 额外做容器标签标准化），再由前端 libmedia WASM 解码播放。
type Source struct {
	VideoID  string
	SeriesID string
	URL      string
	SpadeA   string
	Codec    string
	Duration float64
	Direct   bool
	// Quality 是请求/片源对应的显式清晰度标签（如 1080p）。留空时从 VideoID 后缀推断。
	Quality string
	// DeclaredHeight 是上游为该档位声明的视频高度（如误标 1080p 档实际声明 720）。
	// 仅用于放宽成品高度下限，0 表示未知/按原严格校验。
	DeclaredHeight int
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

type videoDirIndex struct {
	builtAt time.Time
	files   map[string]string
}

const dirIndexTTL = 2 * time.Second

var (
	dirIndexMu sync.RWMutex
	dirIndexes = map[string]videoDirIndex{}
)

func invalidateDirIndex(dir string) {
	clean := filepath.Clean(dir)
	dirIndexMu.Lock()
	delete(dirIndexes, clean)
	dirIndexMu.Unlock()
}

func buildVideoDirIndex(dir string) map[string]string {
	files := map[string]string{}
	ranks := map[string]int{}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == "_qualities" || entry.Name() == "_stream_cache" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".mp4") {
			return nil
		}
		base := strings.TrimSuffix(entry.Name(), ".mp4")
		if !safeVideoID(base) || strings.HasSuffix(base, ".part") || strings.Contains(base, ".invalid-") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		parts := strings.Split(rel, string(filepath.Separator))
		rank := 4
		switch {
		case len(parts) == 1:
			rank = 2
		case len(parts) == 2 && parts[0] == "_items":
			rank = 1
		case len(parts) == 3 && parts[0] == "_items" && parts[1] == base:
			rank = 0
		case len(parts) == 2:
			rank = 3
		}
		if prev, ok := ranks[base]; !ok || rank < prev || (rank == prev && path < files[base]) {
			files[base] = path
			ranks[base] = rank
		}
		return nil
	})
	return files
}

func indexedFiles(dir string) map[string]string {
	clean := filepath.Clean(dir)
	dirIndexMu.RLock()
	entry, ok := dirIndexes[clean]
	dirIndexMu.RUnlock()
	if ok && time.Since(entry.builtAt) <= dirIndexTTL {
		return entry.files
	}
	dirIndexMu.Lock()
	defer dirIndexMu.Unlock()
	entry, ok = dirIndexes[clean]
	if ok && time.Since(entry.builtAt) <= dirIndexTTL {
		return entry.files
	}
	entry = videoDirIndex{builtAt: time.Now(), files: buildVideoDirIndex(clean)}
	dirIndexes[clean] = entry
	return entry.files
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
	for _, path := range candidates {
		st, err := os.Stat(path)
		if err == nil && !st.IsDir() {
			return path, true
		}
	}
	if path, ok := indexedFiles(dir)[videoID]; ok {
		st, err := os.Stat(path)
		if err == nil && !st.IsDir() {
			return path, true
		}
		invalidateDirIndex(dir)
	}
	return "", false
}

// LocalPathVariant 在缺元数据时按前缀兜底查找清晰度成品。
func LocalPathVariant(dir, videoID string) (string, bool) {
	return localPathVariantMatch(dir, videoID, "")
}

// LocalPathH264Variant 在缺元数据时按前缀兜底查找已转好的 `.h264.mp4` 缓存。
func LocalPathH264Variant(dir, videoID string) (string, bool) {
	return localPathVariantMatch(dir, videoID, ".h264")
}

func localPathVariantMatch(dir, videoID, suffix string) (string, bool) {
	videoID = strings.TrimSpace(videoID)
	if !safeVideoID(videoID) {
		return "", false
	}
	prefix := videoID + "_"
	var found []string
	for key, path := range indexedFiles(dir) {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if suffix != "" && !strings.HasSuffix(strings.ToLower(key), suffix) {
			continue
		}
		found = append(found, path)
	}
	if len(found) == 0 {
		return "", false
	}
	sort.SliceStable(found, func(i, j int) bool {
		ai, ei := os.Stat(found[i])
		aj, ej := os.Stat(found[j])
		if ei == nil && ej == nil && !ai.ModTime().Equal(aj.ModTime()) {
			return ai.ModTime().After(aj.ModTime())
		}
		return found[i] < found[j]
	})
	for _, path := range found {
		st, err := os.Stat(path)
		if err != nil || st.Size() == 0 {
			continue
		}
		if usable(path, st) {
			return path, true
		}
		_, _ = QuarantineArtifact(path)
		invalidateDirIndex(dir)
	}
	return "", false
}

// CachedPath 报某一集是否已经转好（顺手把过期文件删掉）。
func CachedPath(dir, videoID string) (string, bool) {
	return CachedPathWithDeclaredHeight(dir, videoID, 0)
}

// CachedPathWithDeclaredHeight 与 CachedPath 相同，但按上游声明高度校验成品，
// 避免上游自标错档的 720p 成品在缓存命中时被当成假画质隔离。
func CachedPathWithDeclaredHeight(dir, videoID string, declaredHeight int) (string, bool) {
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
		invalidateDirIndex(dir)
		return "", false
	}
	if !usableWithDeclaredHeight(p, st, declaredHeight) {
		// 坏成品/清晰度不符的脏缓存改名隔离，下次按新片源重转，不要一直发黑屏
		_, _ = QuarantineArtifact(p)
		invalidateDirIndex(dir)
		return "", false
	}
	return p, true
}

// LocalPath 只看文件是否真实存在，不套转码缓存的 72 小时过期策略。
// 离线下载的剧集必须一直可用，清理交给设置页的缓存管理。
func LocalPath(dir, videoID string) (string, bool) {
	return LocalPathWithDeclaredHeight(dir, videoID, 0)
}

// LocalPathWithDeclaredHeight 与 LocalPath 相同，但按上游声明高度校验成品。
func LocalPathWithDeclaredHeight(dir, videoID string, declaredHeight int) (string, bool) {
	p, exists := locatePath(dir, videoID)
	if !exists {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 {
		return "", false
	}
	if !usableWithDeclaredHeight(p, st, declaredHeight) {
		_, _ = QuarantineArtifact(p)
		invalidateDirIndex(dir)
		return "", false
	}
	return p, true
}

// LocalPathExisting 只看成品文件是否真实存在且非空，不做清晰度/结构隔离。
// 供上层先读取上游声明高度、再调用 ValidateArtifactQualityWithDeclaredHeight 做统一校验。
func LocalPathExisting(dir, videoID string) (string, bool) {
	p, exists := locatePath(dir, videoID)
	if !exists {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() == 0 {
		return "", false
	}
	return p, true
}

// usable 用纯 Go 检查 MP4 顶层结构与文件名里的显式清晰度标签，
// 确认成品仍可交给浏览器播放且没有用低清片源冒充高档次。
func usable(path string, _ os.FileInfo) bool {
	return ValidateArtifactPath(path) == nil
}

func usableWithDeclaredHeight(path string, _ os.FileInfo, declaredHeight int) bool {
	return ValidateArtifactPathWithDeclaredHeight(path, declaredHeight) == nil
}

// job 是一次正在进行的解密/标准化，同一集并发进来只做一份。
type job struct {
	done chan struct{}
	path string
	err  error
}

var (
	mu       sync.Mutex
	inflight = map[string]*job{}
	// transcodeSem 串行解密落盘：批量下载可以先把密文都拉下来，再逐集生成成品。
	transcodeSem = make(chan struct{}, 1)
)

func outputDirFor(dir string, src Source) string {
	outputDir := filepath.Join(dir, "_items")
	if seriesID := strings.TrimSpace(src.SeriesID); safeVideoID(seriesID) && seriesID != "_items" {
		return filepath.Join(dir, seriesID)
	}
	if safeVideoID(src.VideoID) {
		return filepath.Join(outputDir, src.VideoID)
	}
	return outputDir
}

// EncryptedPath 返回这一集下载阶段的临时密文路径，供批量下载队列先落盘。
func EncryptedPath(dir string, src Source) (encPath, outputDir string) {
	return encryptedPathForRun(dir, src, 0)
}

// encryptedPathForRun 给每次下载分配独立临时文件，暂停后马上重试时，
// 上一轮还没退出的下载不会和新任务写同一个 .enc.part。
func encryptedPathForRun(dir string, src Source, run uint64) (encPath, outputDir string) {
	outputDir = outputDirFor(dir, src)
	name := src.VideoID + ".enc.part"
	if run > 0 {
		name = fmt.Sprintf("%s.%d.enc.part", src.VideoID, run)
	}
	return filepath.Join(outputDir, name), outputDir
}

// Prepare 确保某一集的 H.264 成品在本地，返回它的路径。
// 首次调用要下载密文并解密（VVC 额外无损标准化容器）。
func Prepare(dir string, src Source, logf func(string, ...any)) (string, error) {
	return PrepareWithProgress(dir, src, logf, nil)
}

// PrepareWithProgress is Prepare with download/transcode progress reporting.
func PrepareWithProgress(dir string, src Source, logf func(string, ...any), progress ProgressFunc) (string, error) {
	return prepareWithProgress(dir, src, logf, progress, false)
}

// PrepareWithProgressOnce 与 PrepareWithProgress 相同，但下载阶段只尝试一次，
// 由上层统一做指数退避与重新取址。
func PrepareWithProgressOnce(dir string, src Source, logf func(string, ...any), progress ProgressFunc) (string, error) {
	return prepareWithProgress(dir, src, logf, progress, true)
}

func prepareWithProgress(dir string, src Source, logf func(string, ...any), progress ProgressFunc, once bool) (string, error) {
	if !ValidID(src.VideoID) {
		return "", errors.New("视频 id 不合法")
	}
	if p, ok := CachedPathWithDeclaredHeight(dir, src.VideoID, src.DeclaredHeight); ok {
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

	j.path, j.err = buildWithProgressMode(dir, src, logf, progress, once)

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
	return buildWithProgressMode(dir, src, logf, progress, false)
}

func buildWithProgressMode(dir string, src Source, logf func(string, ...any), progress ProgressFunc, once bool) (string, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	report := func(stage string, percent int) {
		if progress != nil {
			progress(stage, percent)
		}
	}
	logf("短剧 %s：开始下载密文", src.VideoID)
	report("downloading", 5)
	download := DownloadEncrypted
	if once {
		download = func(dir string, src Source, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
			return DownloadEncryptedRunOnce(dir, src, 0, logf, progress)
		}
	}
	enc, err := download(dir, src, logf, func(percent int, _, _ int64) {
		report("downloading", 5+percent*50/100)
	})
	if err != nil {
		return "", err
	}
	logf("短剧 %s：下载完成，开始纯 Go 解密直出（%s）", src.VideoID, codecName(src.Codec))
	report("transcoding", 58)
	out, err := TranscodeEncrypted(dir, enc, src, logf, func(pct int, _, _ int64) {
		report("transcoding", 58+pct*41/100)
	})
	if err != nil {
		return "", err
	}
	report("done", 100)
	return out, nil
}

// DownloadEncrypted 只负责把加密片源拉到 staging 文件。
// 批量下载时可以先并行把一批密文都下载好，再由 TranscodeEncrypted 串行解密。
func DownloadEncrypted(dir string, src Source, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
	return DownloadEncryptedRun(dir, src, 0, logf, progress)
}

// DownloadEncryptedRun 与 DownloadEncrypted 相同，但把这次下载的临时密文
// 按 run 编号隔离，供可取消/可立即重试的队列使用。
func DownloadEncryptedRun(dir string, src Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
	return downloadEncryptedRun(dir, src, run, logf, progress, false)
}

// DownloadEncryptedRunOnce 只下载一次，不内建重试；由上层统一做指数退避、
// 取消检查与重新取址，避免出现 3×3 嵌套重试和过期直链被反复使用。
func DownloadEncryptedRunOnce(dir string, src Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
	return downloadEncryptedRun(dir, src, run, logf, progress, true)
}

func downloadEncryptedRun(dir string, src Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64), once bool) (string, error) {
	if !ValidID(src.VideoID) {
		return "", errors.New("视频 id 不合法")
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	enc, outputDir := encryptedPathForRun(dir, src, run)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return "", err
	}
	cb := func(loaded, total int64) {
		if progress == nil {
			return
		}
		pct := 0
		if total > 0 {
			pct = int(loaded * 100 / total)
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		progress(pct, loaded, total)
	}
	var err error
	if once {
		err = downloadWithProgressBytesOnce(src.URL, enc, cb)
	} else {
		err = downloadWithProgressBytes(src.URL, enc, cb)
	}
	if err != nil {
		os.Remove(enc)
		return "", err
	}
	return enc, nil
}

// TranscodeEncrypted（历史名称）把已经下载好的片源保存为浏览器可播成品。
// HEVC/H.264 纯 Go 解密直出，官网明文源直接搬运；VVC 解密后把私有容器标签
// 无损标准化成标准 vvc1/vvcC，码流不变，交给前端 libmedia WASM 解码。
// 成功后删除密文；失败也清理，避免留下半成品占盘。
func TranscodeEncrypted(dir, encPath string, src Source, logf func(string, ...any), progress func(percent int, bytes, total int64)) (string, error) {
	if !ValidID(src.VideoID) {
		return "", errors.New("视频 id 不合法")
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	enc := strings.TrimSpace(encPath)
	if enc == "" {
		enc, _ = EncryptedPath(dir, src)
	}
	encInfo, err := os.Stat(enc)
	if err != nil || encInfo.IsDir() || encInfo.Size() == 0 {
		if err == nil {
			err = errors.New("密文文件为空")
		}
		return "", fmt.Errorf("解密输入文件不可用: %w", err)
	}
	sourceBytes := encInfo.Size()
	defer os.Remove(enc)

	key := ""
	if strings.TrimSpace(src.SpadeA) != "" {
		key, err = KeyHex(src.SpadeA)
		if err != nil {
			return "", err
		}
	}
	_, outputDir := EncryptedPath(dir, src)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return "", err
	}
	transcodeSem <- struct{}{}
	defer func() { <-transcodeSem }()

	tmp := filepath.Join(outputDir, src.VideoID+".part.mp4")
	start := time.Now()
	lastPct := -1
	reportBytes := func(pct int) {
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if progress == nil || pct == lastPct {
			return
		}
		lastPct = pct
		var outBytes int64
		if st, err := os.Stat(tmp); err == nil {
			outBytes = st.Size()
		}
		progress(pct, outBytes, sourceBytes)
	}
	out := filepath.Join(outputDir, src.VideoID+".mp4")

	if src.Direct {
		if err := copyProgressFile(enc, tmp, sourceBytes, func(pct int, _, _ int64) { reportBytes(pct) }); err != nil {
			os.Remove(tmp)
			return "", fmt.Errorf("保存明文片源失败：%w", err)
		}
		if err := FinalizeArtifactWithDeclaredHeight(tmp, out, src.Quality, src.DeclaredHeight); err != nil {
			os.Remove(tmp)
			return "", err
		}
		invalidateDirIndex(dir)
		logf("短剧 %s：明文片源直接保存，用时 %s", src.VideoID, time.Since(start).Round(time.Second))
		return out, nil
	}
	plan, err := readCENCPlanFile(enc)
	if err != nil {
		return "", fmt.Errorf("读取 CENC 解密信息失败：%w", err)
	}
	if !plan.Encrypted() {
		// 免费集/未加密片源（App 会直接给明文 HEVC/MP4）没有 spade_a 是正常的：
		// 不需要密钥，直接保存明文成品；VVC 仍要把私有容器标签标准化。
		if err := copyProgressFile(enc, tmp, sourceBytes, func(pct int, _, _ int64) { reportBytes(pct) }); err != nil {
			os.Remove(tmp)
			return "", fmt.Errorf("保存明文片源失败：%w", err)
		}
		plainCodec := ProbeVideoCodec(tmp)
		if isVVC(src.Codec) || isVVC(plainCodec) {
			if _, nerr := NormalizeByteVc2File(tmp); nerr != nil {
				os.Remove(tmp)
				return "", fmt.Errorf("VVC 片源标准化失败：%w", nerr)
			}
		}
		if err := FinalizeArtifactWithDeclaredHeight(tmp, out, src.Quality, src.DeclaredHeight); err != nil {
			os.Remove(tmp)
			return "", err
		}
		invalidateDirIndex(dir)
		reportBytes(100)
		logf("短剧 %s：明文片源直接保存，用时 %s（%s）", src.VideoID, time.Since(start).Round(time.Second), codecName(plainCodec))
		return out, nil
	}
	if key == "" {
		return "", errors.New("片源缺少解密密钥，无法生成可播放的成品")
	}
	keyBytes, err := decodeKeyHex(key)
	if err != nil {
		return "", err
	}
	in, err := os.Open(enc)
	if err != nil {
		return "", err
	}
	if plan.DirectPlayable() {
		decErr := decryptDirectFile(in, sourceBytes, tmp, keyBytes, plan, func(pct int, _, _ int64) { reportBytes(pct) })
		_ = in.Close()
		if decErr != nil {
			os.Remove(tmp)
			return "", fmt.Errorf("纯 Go 解密失败：%w", decErr)
		}
		if err := FinalizeArtifactWithDeclaredHeight(tmp, out, src.Quality, src.DeclaredHeight); err != nil {
			os.Remove(tmp)
			return "", err
		}
		invalidateDirIndex(dir)
		logf("短剧 %s：纯 Go 解密直出，用时 %s（%s）", src.VideoID, time.Since(start).Round(time.Second), plan.VideoCodec())
		return out, nil
	}
	if !isVVC(src.Codec) && !isVVC(plan.VideoCodec()) {
		_ = in.Close()
		return "", fmt.Errorf("这一集的视频编码 %s 无法由浏览器直接播放", plan.VideoCodec())
	}
	// VVC/H.266：码流本身就是标准 H.266，只把 moov 里的私有标签 bvc2/bv2C
	// 无损改写成 vvc1/vvcC；样本字节和文件布局保持不变，播放交给 libmedia WASM。
	decErr := decryptDirectFile(in, sourceBytes, tmp, keyBytes, plan, func(pct int, _, _ int64) {
		reportBytes(pct * 85 / 100)
	})
	_ = in.Close()
	if decErr != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("纯 Go 解密失败：%w", decErr)
	}
	reportBytes(88)
	changed, nerr := NormalizeByteVc2File(tmp)
	if nerr != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("VVC 片源标准化失败：%w", nerr)
	}
	if !changed && strings.EqualFold(plan.VideoCodec(), "bvc2") {
		os.Remove(tmp)
		return "", errors.New("VVC 片源标准化失败：未找到可改写的 bvc2/bv2C")
	}
	if err := FinalizeArtifactWithDeclaredHeight(tmp, out, src.Quality, src.DeclaredHeight); err != nil {
		os.Remove(tmp)
		return "", err
	}
	invalidateDirIndex(dir)
	reportBytes(100)
	logf("短剧 %s：纯 Go 解密并标准化 VVC 直出，用时 %s", src.VideoID, time.Since(start).Round(time.Second))
	return out, nil
}

// isVVC 判断这一集是不是 H.266/VVC。服务端把这档叫 bytevc2，mp4 里的样本标签是 bvc2，
// 需要标准化容器后交给前端 WASM 解码器。
func isVVC(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "bytevc2", "bvc2", "h266", "vvc", "vvc1", "vvi1", "vvc2", "vvc3":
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

// 片源直链在 CDN 上，偶尔会回一个 403，或者 200 但正文是 tengine 的错误页。
// 所以这里校验状态码、Content-Type 和文件头，可疑失败按 1.5s / 3s 退避重试。
func downloadWithProgressBytes(url, path string, progress func(loaded, total int64)) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("这一集没给片源地址")
	}
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			time.Sleep(time.Duration(attempt-1) * 1500 * time.Millisecond)
		}
		err := downloadOnceBytes(url, path, progress)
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

// IsRetriableError 判断错误是否属于可重试的片源下载失败（CDN 抖动/403/429/5xx 等）。
func IsRetriableError(err error) bool {
	var retryable retriableError
	return errors.As(err, &retryable)
}

func downloadWithProgressBytesOnce(url, path string, progress func(loaded, total int64)) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("这一集没给片源地址")
	}
	return downloadOnceBytes(url, path, progress)
}

// downloadErrorHTTPStatus 从下载错误文案里提取 HTTP 状态码（uTLS 的
// “源站返回 HTTP N” 与 Go 的 “下载片源失败: HTTP N” 都适用）。
func downloadErrorHTTPStatus(msg string) (int, bool) {
	idx := strings.Index(msg, "HTTP ")
	if idx < 0 {
		return 0, false
	}
	rest := msg[idx+len("HTTP "):]
	code, n := 0, 0
	for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
		code = code*10 + int(rest[n]-'0')
		n++
	}
	if n == 0 {
		return 0, false
	}
	return code, true
}

// isPermanentDownloadError 判断单路下载失败是否已经得到确定的永久结论：
// 坏 URL/协议/重定向、非 403/429 的 4xx，以及“已拿到 200 但内容不是合法 MP4”
// （错误 Content-Type、缺 ftyp、文件过小、坏 head）。这类错误不应再退避重试。
func isPermanentDownloadError(err error) bool {
	if err == nil || IsRetriableError(err) {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{
		"下载地址不合法", "下载地址协议不对", "重定向地址无效", "重定向次数过多",
		"这一集没给片源地址",
		"下载到的不是视频（Content-Type",
		"下载到的不是 mp4",
		"下载到的片源只有",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	if code, ok := downloadErrorHTTPStatus(msg); ok {
		return !(code == http.StatusForbidden || code == http.StatusTooManyRequests || code >= 500)
	}
	return false
}

// isTransientDownloadError 判断下载单路失败是否值得重试：只有 403/429/5xx、
// 超时/网络传输/TLS/响应读取异常这类无法确定或瞬时的失败才重试；永久错误直接失败。
func isTransientDownloadError(err error) bool {
	if err == nil {
		return false
	}
	if IsRetriableError(err) {
		return true
	}
	if isPermanentDownloadError(err) {
		return false
	}
	// 其余错误（连接/TLS/传输中断等）无法判定为永久错误，按可重试处理。
	return true
}

// combineDownloadErrors 合并 uTLS 与 Go 两路下载失败：任意一路给出永久结论
// （如 404/错误 Content-Type/坏 MP4）立即失败；只有两路都不永久且至少一路是
// 瞬态/可重试时才交给上层退避重试。
func combineDownloadErrors(utlsErr, httpErr error) error {
	// 用 %v 拼合两路错误，避免把其中一路的 retriableError 包进永久错误里被
	// errors.As 重新识别为可重试；是否重试由下面的分类结果决定。
	combined := fmt.Errorf("下载片源失败（uTLS: %v；Go: %v）", utlsErr, httpErr)
	// http:// 地址下 uTLS 分支只会报“协议不对”，这不是片源内容的永久结论，
	// 由 HTTP 分支的结果决定；其余任意一路给出永久结论都立即失败。
	utlsPermanent := isPermanentDownloadError(utlsErr) && !strings.Contains(utlsErr.Error(), "下载地址协议不对")
	httpPermanent := isPermanentDownloadError(httpErr)
	if utlsPermanent || httpPermanent {
		return combined
	}
	if IsRetriableError(httpErr) || isTransientDownloadError(utlsErr) || isTransientDownloadError(httpErr) {
		return retriableError{combined}
	}
	return combined
}

func downloadOnceBytes(url, path string, progress func(loaded, total int64)) error {
	utlsErr := downloadWithUTLS(url, path, progress)
	if utlsErr == nil {
		return nil
	}
	httpErr := downloadWithHTTP(url, path, progress)
	if httpErr == nil {
		return nil
	}
	return combineDownloadErrors(utlsErr, httpErr)
}

// fetchDramaSourceToFile 便于单测注入 uTLS 下载结果（模拟 HTTPS 200 返回 HTML/坏 MP4）。
var fetchDramaSourceToFile = audiofetch.FetchToFile

func downloadWithUTLS(url, path string, progress func(loaded, total int64)) error {
	var loaded, total int64
	err := fetchDramaSourceToFile(url, path, func(done, total int64) {
		loaded = done
		if progress != nil {
			progress(done, total)
		}
	})
	if err != nil {
		return err
	}
	if loaded < 128*1024 {
		return fmt.Errorf("下载到的片源只有 %d 字节，判为失败", loaded)
	}
	if err := checkMP4Head(path); err != nil {
		return err
	}
	if progress != nil && total <= 0 {
		progress(loaded, loaded)
	}
	return nil
}

func downloadWithHTTP(url, path string, progress func(loaded, total int64)) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// 只带普通 UA：实测加 Referer 反而稳定 403，Cookie 也没必要。
	req.Header.Set("User-Agent", userAgent)
	client := directDownloadClient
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
		// 错误 Content-Type 是永久错误（如 HTML 错误页），不重试，避免白等退避。
		return fmt.Errorf("下载到的不是视频（Content-Type: %s）", ct)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	body := io.Reader(resp.Body)
	if progress != nil {
		body = &progressReader{
			r:     resp.Body,
			total: total,
			progress: func(read int64) {
				progress(read, total)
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
		return fmt.Errorf("下载到的片源只有 %d 字节，判为失败", n)
	}
	if err := checkMP4Head(path); err != nil {
		return err
	}
	if progress != nil {
		progress(n, total)
	}
	return nil
}

var directDownloadClient = func() *http.Client {
	transport := &http.Transport{Proxy: nil}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
		transport.Proxy = nil
	}
	return &http.Client{
		Timeout:   5 * time.Minute,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			req.Header.Del("Referer")
			return nil
		},
	}
}()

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
		if r.total > 0 && r.read > r.total {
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
