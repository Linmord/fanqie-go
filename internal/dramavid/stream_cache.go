package dramavid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/fcutil"
)

const (
	// DefaultStreamBlockSize 与 CENC 流式分块对齐，便于整块解密与复用。
	DefaultStreamBlockSize int64 = 2 << 20
	// DefaultStreamCacheMaxBytes 是流式临时缓存默认上限（2 GiB），只清临时分片，
	// 不会动正式落盘的 .mp4 成品。
	DefaultStreamCacheMaxBytes int64 = 2 << 30
)

// BlockFetcher 按闭区间 [start, end] 取回一块已解密/明文的 MP4 字节。
type BlockFetcher func(ctx context.Context, start, end int64) ([]byte, error)

// StreamCacheOptions 配置流式 block cache。
type StreamCacheOptions struct {
	Dir       string
	BlockSize int64
	MaxBytes  int64
	Logf      func(string, ...any)
}

type streamBlockFlight struct {
	ready chan struct{}
	done  chan struct{}
	data  []byte
	err   error
}

type streamKeyState struct {
	key               string
	mapKey            string // 内部状态键：调用方 key + finalPath + total
	gen               uint64 // 状态代数；用于 finalize / 淘汰时校验目录归属
	dir               string
	total             int64
	finalPath         string // 首次创建时固化，之后只读
	declaredHeight    int    // 上游为该档声明的视频高度，转正校验时用于放宽误标档下限
	present           map[int64]int64
	bytes             int64
	lastAccess        time.Time
	active            int
	finalizing        bool
	completeAttempted bool
}

// StreamCache 是按固定大小 block 组织的流式播放临时磁盘缓存：
//   - 命中直接读本地；未命中从上游拉取，同一 block 的并发请求用 in-flight map 合并；
//   - 落盘异步进行，不阻塞主响应流；写失败只记日志降级；
//   - 某 key 的所有 block 齐全后，在后台拼装成正式 .mp4（校验 + 原子 rename）并清理分片；
//   - 总容量超过上限时按最近访问时间 LRU 淘汰整个 key 的分片集，跳过活跃任务。
type StreamCache struct {
	dir       string
	blockSize int64
	maxBytes  int64
	logf      func(string, ...any)
	now       func() time.Time

	mu      sync.Mutex
	keys    map[string]*streamKeyState
	flights map[string]*streamBlockFlight
	writeWG sync.WaitGroup
	genSeq  uint64
}

// NewStreamCache 创建流式 block cache（目录延迟到首次写入时创建）。
func NewStreamCache(opts StreamCacheOptions) *StreamCache {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = filepath.Join(fcutil.Paths().Drama, "_stream_cache")
	}
	blockSize := opts.BlockSize
	if blockSize <= 0 {
		blockSize = DefaultStreamBlockSize
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultStreamCacheMaxBytes
	}
	logf := opts.Logf
	if logf == nil {
		logf = log.Printf
	}
	return &StreamCache{
		dir:       dir,
		blockSize: blockSize,
		maxBytes:  maxBytes,
		logf:      logf,
		now:       time.Now,
		keys:      make(map[string]*streamKeyState),
		flights:   make(map[string]*streamBlockFlight),
	}
}

var defaultStreamCaches sync.Map // dir -> *StreamCache

// DefaultStreamCache 返回当前数据目录对应的全局流式缓存；数据目录切换后自动换实例。
func DefaultStreamCache() *StreamCache {
	dir := filepath.Join(fcutil.Paths().Drama, "_stream_cache")
	if cached, ok := defaultStreamCaches.Load(dir); ok {
		return cached.(*StreamCache)
	}
	created := NewStreamCache(StreamCacheOptions{
		Dir:       dir,
		BlockSize: DefaultStreamBlockSize,
		MaxBytes:  DefaultStreamCacheMaxBytes,
		Logf:      log.Printf,
	})
	actual, _ := defaultStreamCaches.LoadOrStore(dir, created)
	return actual.(*StreamCache)
}

// Dir 返回临时缓存根目录。
func (c *StreamCache) Dir() string { return c.dir }

// BlockSize 返回分块大小。
func (c *StreamCache) BlockSize() int64 { return c.blockSize }

// Flush 等待所有后台落盘/转正任务结束（测试与优雅退出用）。
func (c *StreamCache) Flush() {
	c.writeWG.Wait()
}

func streamStateKey(key, finalPath string, total int64) string {
	return streamStateKeyWithDeclaredHeight(key, finalPath, total, 0)
}

func streamStateKeyWithDeclaredHeight(key, finalPath string, total int64, declaredHeight int) string {
	base := key + "\x00" + finalPath + "\x00" + strconv.FormatInt(total, 10)
	if declaredHeight > 0 {
		return base + "\x00h=" + strconv.Itoa(declaredHeight)
	}
	return base
}

func (c *StreamCache) keyDir(stateKey string) string {
	sum := sha256.Sum256([]byte(stateKey))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:16]))
}

func (c *StreamCache) blockLen(index, total int64) int64 {
	start := index * c.blockSize
	if start >= total {
		return 0
	}
	limit := start + c.blockSize
	if limit > total {
		limit = total
	}
	return limit - start
}

func (c *StreamCache) blockCount(total int64) int64 {
	if total <= 0 {
		return 0
	}
	return (total + c.blockSize - 1) / c.blockSize
}

func (c *StreamCache) blockPath(st *streamKeyState, index int64) string {
	return filepath.Join(st.dir, fmt.Sprintf("%d.blk", index))
}

func (c *StreamCache) stateLocked(key string, total int64, finalPath string) *streamKeyState {
	return c.stateLockedWithDeclaredHeight(key, total, finalPath, 0)
}

func (c *StreamCache) stateLockedWithDeclaredHeight(key string, total int64, finalPath string, declaredHeight int) *streamKeyState {
	mapKey := streamStateKeyWithDeclaredHeight(key, finalPath, total, declaredHeight)
	if st, ok := c.keys[mapKey]; ok {
		// 同一内部键（key + finalPath + total）永远对应同一 state，finalPath 创建后只读。
		st.lastAccess = c.now()
		return st
	}
	// finalPath/total 不同即换独立状态与独立目录，避免不同来源字节混写到同一目录/成品。
	c.genSeq++
	st := &streamKeyState{
		key:            key,
		mapKey:         mapKey,
		gen:            c.genSeq,
		dir:            c.keyDir(mapKey),
		total:          total,
		finalPath:      finalPath,
		declaredHeight: declaredHeight,
		present:        make(map[int64]int64),
	}
	c.keys[mapKey] = st
	c.scanBlocksLocked(st)
	st.lastAccess = c.now()
	return st
}

func (c *StreamCache) scanBlocksLocked(st *streamKeyState) {
	st.present = make(map[int64]int64)
	st.bytes = 0
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".blk") {
			continue
		}
		index, err := strconv.ParseInt(strings.TrimSuffix(name, ".blk"), 10, 64)
		if err != nil || index < 0 {
			continue
		}
		want := c.blockLen(index, st.total)
		if want <= 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() != want {
			_ = os.Remove(filepath.Join(st.dir, name))
			continue
		}
		st.present[index] = want
		st.bytes += want
	}
}

func (c *StreamCache) allBlocksPresentLocked(st *streamKeyState) bool {
	if st.total <= 0 || st.finalPath == "" {
		return false
	}
	count := c.blockCount(st.total)
	if int64(len(st.present)) != count {
		return false
	}
	var sum int64
	for i := int64(0); i < count; i++ {
		size, ok := st.present[i]
		if !ok || size != c.blockLen(i, st.total) {
			return false
		}
		sum += size
	}
	return sum == st.total
}

func (c *StreamCache) shouldCompleteLocked(st *streamKeyState) bool {
	if st == nil || st.finalizing || st.completeAttempted {
		return false
	}
	if !c.allBlocksPresentLocked(st) {
		return false
	}
	st.finalizing = true
	st.completeAttempted = true
	st.active++
	return true
}

// ReadBlock 返回 key 对应的第 index 个 block。命中本地直接返回；未命中调用 fetch 拉取，
// 写盘在后台异步完成，本函数在拿到数据后立刻返回，不等待磁盘写完。
func (c *StreamCache) ReadBlock(ctx context.Context, key string, index, total int64, finalPath string, fetch BlockFetcher) ([]byte, error) {
	return c.ReadBlockWithDeclaredHeight(ctx, key, index, total, finalPath, 0, fetch)
}

// ReadBlockWithDeclaredHeight 与 ReadBlock 相同，但把上游声明高度带入分片状态，
// 使得全部 block 拼装转正时能按上游声明放行误标档（如 1080p 标签声明 720）。
func (c *StreamCache) ReadBlockWithDeclaredHeight(ctx context.Context, key string, index, total int64, finalPath string, declaredHeight int, fetch BlockFetcher) ([]byte, error) {
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("流式缓存 key 不能为空")
	}
	if total <= 0 {
		return nil, errors.New("流式缓存总长度未知")
	}
	if index < 0 || index >= c.blockCount(total) {
		return nil, fmt.Errorf("block 下标越界：%d/%d", index, c.blockCount(total))
	}
	if fetch == nil {
		return nil, errors.New("缺少 block 拉取函数")
	}
	start := index * c.blockSize
	need := c.blockLen(index, total)
	end := start + need - 1
	stateKey := streamStateKeyWithDeclaredHeight(key, finalPath, total, declaredHeight)
	flightKey := stateKey + "|" + strconv.FormatInt(index, 10)

	for {
		c.mu.Lock()
		st := c.stateLockedWithDeclaredHeight(key, total, finalPath, declaredHeight)
		st.active++
		path := c.blockPath(st, index)
		if size, ok := st.present[index]; ok && size == need {
			c.mu.Unlock()
			data, err := os.ReadFile(path)
			c.mu.Lock()
			st.active--
			if err == nil && int64(len(data)) == need {
				st.lastAccess = c.now()
				trigger := c.shouldCompleteLocked(st)
				c.mu.Unlock()
				if trigger {
					c.writeWG.Add(1)
					go func() {
						defer c.writeWG.Done()
						c.finalizeKey(st.mapKey, st)
					}()
				}
				return data, nil
			}
			// 文件损坏或被并发清理：删掉记录重新拉取。
			if ok {
				delete(st.present, index)
				st.bytes -= size
				if st.bytes < 0 {
					st.bytes = 0
				}
			}
			_ = os.Remove(path)
			c.mu.Unlock()
			continue
		}
		if fl, ok := c.flights[flightKey]; ok {
			c.mu.Unlock()
			select {
			case <-fl.ready:
			case <-ctx.Done():
				c.mu.Lock()
				st.active--
				c.mu.Unlock()
				return nil, ctx.Err()
			}
			c.mu.Lock()
			st.active--
			c.mu.Unlock()
			if fl.err != nil {
				return nil, fl.err
			}
			return append([]byte(nil), fl.data...), nil
		}
		fl := &streamBlockFlight{ready: make(chan struct{}), done: make(chan struct{})}
		c.flights[flightKey] = fl
		c.mu.Unlock()

		data, err := fetch(ctx, start, end)
		if err == nil && int64(len(data)) != need {
			if int64(len(data)) > need {
				data = data[:need]
			} else {
				err = fmt.Errorf("block 数据不完整：%d/%d", len(data), need)
			}
		}
		if err != nil {
			fl.err = err
			close(fl.ready)
			c.mu.Lock()
			if c.flights[flightKey] == fl {
				delete(c.flights, flightKey)
			}
			st.active--
			close(fl.done)
			c.mu.Unlock()
			return nil, err
		}
		fl.data = append([]byte(nil), data...)
		close(fl.ready)

		// 首个请求方立刻拿到数据；落盘在后台 goroutine 完成。
		c.writeWG.Add(1)
		go func() {
			defer c.writeWG.Done()
			c.writeBlock(key, index, total, st, fl, flightKey, data, need)
		}()
		return append([]byte(nil), data...), nil
	}
}

func (c *StreamCache) writeBlock(key string, index, total int64, st *streamKeyState, fl *streamBlockFlight, flightKey string, data []byte, need int64) {
	writeErr := c.persistBlock(st.dir, c.blockPath(st, index), index, data)
	if writeErr != nil {
		c.logf("短剧流式缓存写盘失败（降级为不缓存）：%v", writeErr)
	}

	c.mu.Lock()
	if writeErr == nil && c.keys[st.mapKey] == st && st.total == total {
		if old, had := st.present[index]; had {
			st.bytes -= old
		}
		st.present[index] = need
		st.bytes += need
		st.lastAccess = c.now()
	}
	if c.flights[flightKey] == fl {
		delete(c.flights, flightKey)
	}
	if st.active > 0 {
		st.active--
	}
	trigger := c.shouldCompleteLocked(st)
	close(fl.done)
	c.mu.Unlock()

	if trigger {
		c.finalizeKey(st.mapKey, st)
	}
	c.maybeEvict()
}

func (c *StreamCache) persistBlock(dir, target string, index int64, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".%d-*.part", index))
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, target); err != nil {
		_ = os.Remove(target)
		if err2 := os.Rename(name, target); err2 != nil {
			return err2
		}
	}
	ok = true
	return nil
}

// detachDirLocked 把即将删除的 state 目录改名成独立 trash 名，避免旧代数清理误删
// 同路径新一代 state 刚写入的分片目录。调用方必须已持锁且已摘除 state。
func (c *StreamCache) detachDirLocked(dir string, gen uint64) string {
	if dir == "" {
		return ""
	}
	trash := filepath.Join(c.dir, fmt.Sprintf(".trash-%d-%d", gen, time.Now().UnixNano()))
	if err := os.Rename(dir, trash); err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		return ""
	}
	return trash
}

// verifyBlocksForFinalize 在 rename 前复核：state 仍是当前代数、各 block 在册且
// 磁盘文件大小与 total 完全匹配。
func (c *StreamCache) verifyBlocksForFinalize(mapKey string, st *streamKeyState, gen uint64, total int64, dir string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if st == nil || c.keys[mapKey] != st || st.gen != gen || st.total != total || st.dir != dir {
		return false
	}
	if !c.allBlocksPresentLocked(st) {
		return false
	}
	count := c.blockCount(total)
	var sum int64
	for i := int64(0); i < count; i++ {
		want := c.blockLen(i, total)
		if size, ok := st.present[i]; !ok || size != want {
			return false
		}
		info, err := os.Stat(c.blockPath(st, i))
		if err != nil || info.Size() != want {
			return false
		}
		sum += want
	}
	return sum == total
}

// finalizeKey 把同一 key 的全部分块拼成正式 .mp4：校验通过后原子 rename 到 finalPath，
// 并清理临时分片；任何一步失败都保留分片，播放不受影响。
func (c *StreamCache) finalizeKey(mapKey string, st *streamKeyState) {
	var finalPath string
	var total int64
	var dir string
	var gen uint64
	var declaredHeight int
	c.mu.Lock()
	if c.keys[mapKey] == st && st.gen > 0 {
		finalPath = st.finalPath
		total = st.total
		dir = st.dir
		gen = st.gen
		declaredHeight = st.declaredHeight
	}
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		st.finalizing = false
		if st.active > 0 {
			st.active--
		}
		c.mu.Unlock()
		c.maybeEvict()
	}()

	fail := func(err error) {
		c.logf("短剧流式缓存转正失败（保留分片）：%v", err)
	}
	if finalPath == "" || total <= 0 || dir == "" || gen == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		fail(err)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(finalPath), ".stream-*.part")
	if err != nil {
		fail(err)
		return
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	buf := make([]byte, 1<<20)
	var written int64
	count := c.blockCount(total)
	for i := int64(0); i < count; i++ {
		blockPath := c.blockPath(st, i)
		in, err := os.Open(blockPath)
		if err != nil {
			fail(err)
			return
		}
		want := c.blockLen(i, total)
		n, err := copyExact(tmp, in, buf, want)
		_ = in.Close()
		if err != nil || n != want {
			if err == nil {
				err = fmt.Errorf("block %d 长度不符：%d/%d", i, n, want)
			}
			fail(err)
			return
		}
		written += n
	}
	if err := tmp.Close(); err != nil {
		fail(err)
		return
	}
	if written != total {
		fail(fmt.Errorf("拼装长度不符：%d/%d", written, total))
		return
	}
	// VVC 片源解密后仍是 bvc2/bv2C 私有标签，转正前做无损容器标准化；其他编码会快速返回。
	if _, err := NormalizeByteVc2File(tmpName); err != nil {
		fail(fmt.Errorf("VVC 标准化失败：%w", err))
		return
	}
	if !validMP4File(tmpName) {
		fail(errors.New("拼装结果不是完整 MP4（ftyp/moov/mdat 或 box 长度不符）"))
		return
	}
	// 转正前再次确认分片完整性与 flight 代数：旧代数绝不能覆盖/转正新一代结果。
	if !c.verifyBlocksForFinalize(mapKey, st, gen, total, dir) {
		fail(errors.New("转正前分片完整性或代数校验失败"))
		return
	}
	if err := FinalizeArtifactWithDeclaredHeight(tmpName, finalPath, ArtifactQualityLabel(finalPath), declaredHeight); err != nil {
		fail(err)
		return
	}
	ok = true
	var trash string
	c.mu.Lock()
	if c.keys[mapKey] == st && st.gen == gen && st.finalPath == finalPath {
		delete(c.keys, mapKey)
		trash = c.detachDirLocked(dir, gen)
	}
	c.mu.Unlock()
	if trash != "" {
		_ = os.RemoveAll(trash)
	}
	InvalidateDirCache(filepath.Dir(c.dir))
	c.logf("短剧流式缓存转正完成：%s（%d 字节）", filepath.Base(finalPath), total)
}

func copyExact(dst *os.File, src *os.File, buf []byte, want int64) (int64, error) {
	var total int64
	for total < want {
		limit := int64(len(buf))
		if rest := want - total; rest < limit {
			limit = rest
		}
		n, rerr := src.Read(buf[:limit])
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if rerr != nil {
			if total == want {
				return total, nil
			}
			return total, rerr
		}
	}
	return total, nil
}

// maybeEvict 在总容量超限时按最近访问时间淘汰整个 key 的分片集；活跃/转正中的跳过。
func (c *StreamCache) maybeEvict() {
	if c.maxBytes <= 0 {
		return
	}
	type candidate struct {
		key  string
		st   *streamKeyState
		last time.Time
	}
	c.mu.Lock()
	var total int64
	for _, st := range c.keys {
		total += st.bytes
	}
	if total <= c.maxBytes {
		c.mu.Unlock()
		return
	}
	candidates := make([]candidate, 0, len(c.keys))
	for k, st := range c.keys {
		if st.active > 0 || st.finalizing || st.bytes <= 0 {
			continue
		}
		candidates = append(candidates, candidate{key: k, st: st, last: st.lastAccess})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].last.Equal(candidates[j].last) {
			return candidates[i].last.Before(candidates[j].last)
		}
		return candidates[i].key < candidates[j].key
	})
	toEvict := make([]*streamKeyState, 0, len(candidates))
	for _, item := range candidates {
		if total <= c.maxBytes {
			break
		}
		total -= item.st.bytes
		toEvict = append(toEvict, item.st)
	}
	c.mu.Unlock()

	for _, st := range toEvict {
		c.mu.Lock()
		if c.keys[st.mapKey] != st || st.active > 0 || st.finalizing {
			c.mu.Unlock()
			continue
		}
		delete(c.keys, st.mapKey)
		trash := c.detachDirLocked(st.dir, st.gen)
		c.mu.Unlock()
		if trash != "" {
			if err := os.RemoveAll(trash); err != nil {
				c.logf("短剧流式缓存清理失败：%v", err)
			}
		}
	}
}
