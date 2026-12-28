package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

const (
	dramaCencChunkSize  int64 = 2 << 20
	dramaCencCacheTTL         = 20 * time.Minute
	dramaCencCacheLimit       = 16
)

type dramaCencEntry struct {
	url      string
	backup   string
	total    int64
	moov     []byte
	plan     *dramavid.CENCPlan
	key      []byte
	loadedAt time.Time
}

var dramaCencCache = struct {
	sync.Mutex
	entries map[string]dramaCencEntry
}{entries: make(map[string]dramaCencEntry)}

func dramaCencCacheKey(videoID, quality string) string {
	return videoID + "|" + strings.ToLower(strings.TrimSpace(quality))
}

func isDramaVVCCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "bytevc2", "bvc2", "h266", "vvc", "vvc1", "vvc2", "vvc3", "vvcC":
		return true
	}
	return false
}

func isBrowserPlayableDramaCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "h264", "avc1", "avc3", "hevc", "h265", "hvc1", "hev1", "bytevc1":
		return true
	}
	return false
}

// isDramaPlayableSourceCodec 判断片源编码能否由网关流式输出：
// H.264/HEVC 原生可播，VVC 由前端 libmedia WASM 解码。
func isDramaPlayableSourceCodec(codec string) bool {
	return isBrowserPlayableDramaCodec(codec) || isDramaVVCCodec(codec)
}

func loadDramaCencEntry(ctx context.Context, videoID, quality string, src webapi.DramaSource, key []byte, force bool) (dramaCencEntry, error) {
	cacheKey := dramaCencCacheKey(videoID, quality)
	keyCopy := append([]byte(nil), key...)
	if !force {
		dramaCencCache.Lock()
		hit, ok := dramaCencCache.entries[cacheKey]
		dramaCencCache.Unlock()
		if ok && hit.url == src.URL && time.Since(hit.loadedAt) < dramaCencCacheTTL && string(hit.key) == string(keyCopy) {
			return hit, nil
		}
	}
	info, err := dramavid.LoadCencSourceWithBackup(ctx, src.URL, src.Backup, force)
	if err != nil {
		return dramaCencEntry{}, err
	}
	if info.Total <= 0 {
		return dramaCencEntry{}, errors.New("视频文件长度未知")
	}
	entry := dramaCencEntry{
		url:      src.URL,
		backup:   strings.TrimSpace(src.Backup),
		total:    info.Total,
		moov:     append([]byte(nil), info.Moov...),
		plan:     info.Plan,
		key:      keyCopy,
		loadedAt: time.Now(),
	}
	dramaCencCache.Lock()
	dramaCencCache.entries[cacheKey] = entry
	if len(dramaCencCache.entries) > dramaCencCacheLimit {
		for len(dramaCencCache.entries) > dramaCencCacheLimit {
			oldestKey := ""
			var oldest time.Time
			for k, e := range dramaCencCache.entries {
				if k == cacheKey {
					continue
				}
				if oldestKey == "" || e.loadedAt.Before(oldest) {
					oldestKey, oldest = k, e.loadedAt
				}
			}
			if oldestKey == "" {
				break
			}
			delete(dramaCencCache.entries, oldestKey)
		}
	}
	dramaCencCache.Unlock()
	return entry, nil
}

func fetchDramaUpstreamRange(ctx context.Context, url string, start, end int64) ([]byte, int64, error) {
	if start < 0 || end < start {
		return nil, 0, errors.New("无效的 Range")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", dramaProxyUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := dramaProxyClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
		total := int64(0)
		cr := resp.Header.Get("Content-Range")
		if slash := strings.LastIndexByte(cr, '/'); slash >= 0 {
			total, _ = strconv.ParseInt(strings.TrimSpace(cr[slash+1:]), 10, 64)
		}
		body, rerr := io.ReadAll(resp.Body)
		if rerr != nil {
			return nil, 0, rerr
		}
		if len(body) == 0 {
			return nil, 0, errors.New("CDN 返回空的 Range 响应")
		}
		if total <= 0 {
			total = end + 1
		}
		return body, total, nil
	case http.StatusOK:
		body, rerr := io.ReadAll(resp.Body)
		if rerr != nil {
			return nil, 0, rerr
		}
		total := int64(len(body))
		if resp.ContentLength > 0 {
			total = resp.ContentLength
		}
		if total <= 0 || start >= int64(len(body)) {
			return nil, 0, errors.New("CDN 忽略 Range 且响应为空")
		}
		if end >= int64(len(body)) {
			end = int64(len(body)) - 1
		}
		out := append([]byte(nil), body[start:end+1]...)
		return out, total, nil
	case http.StatusRequestedRangeNotSatisfiable:
		return nil, 0, errors.New("CDN 拒绝了该 Range")
	default:
		return nil, 0, fmt.Errorf("CDN 返回 HTTP %d", resp.StatusCode)
	}
}

func parseDramaCencRange(header string, total int64) (start, end int64, partial, ok bool) {
	if total <= 0 {
		return 0, 0, false, false
	}
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, total - 1, false, true
	}
	if !strings.HasPrefix(header, "bytes=") {
		return 0, 0, false, false
	}
	spec := strings.TrimSpace(strings.SplitN(header[len("bytes="):], ",", 2)[0])
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false, false
	}
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "" && b == "":
		return 0, 0, false, false
	case a == "":
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false, false
		}
		start = total - n
		if start < 0 {
			start = 0
		}
		end = total - 1
	default:
		v, err := strconv.ParseInt(a, 10, 64)
		if err != nil || v < 0 || v >= total {
			return 0, 0, false, false
		}
		start = v
		if b == "" {
			end = total - 1
		} else {
			e, err := strconv.ParseInt(b, 10, 64)
			if err != nil || e < start {
				return 0, 0, false, false
			}
			if e >= total {
				e = total - 1
			}
			end = e
		}
	}
	return start, end, true, true
}

func fetchDramaCencChunk(ctx context.Context, entry dramaCencEntry, start, end int64) ([]byte, error) {
	urls := []string{entry.url}
	if backup := strings.TrimSpace(entry.backup); backup != "" && backup != entry.url {
		urls = append(urls, backup)
	}
	var (
		buf   []byte
		total int64
		err   error
	)
	for i, u := range urls {
		if i > 0 {
			log.Printf("短剧 CENC 分块主地址拉取失败，切换备用地址重试: %v", err)
		}
		buf, total, err = fetchDramaUpstreamRange(ctx, u, start, end)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	if total > 0 && total != entry.total {
		return nil, fmt.Errorf("视频文件长度变化：%d -> %d", entry.total, total)
	}
	if entry.plan != nil {
		if err := entry.plan.Apply(entry.key, uint64(start), buf); err != nil {
			return nil, err
		}
	}
	return buf, nil
}

func writeDramaCencHeaders(w http.ResponseWriter, start, end, total int64, partial bool) {
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
	w.WriteHeader(http.StatusOK)
}

// proxyDramaCencStream 把 CENC 加密的 HEVC/H.264 片源按浏览器 Range 边取边解密。
// 在写出响应头之前失败会返回 false，让调用方退回本地解密成品兜底。
func (g *gateway) proxyDramaCencStream(w http.ResponseWriter, r *http.Request, videoID, quality string, src webapi.DramaSource) bool {
	return g.proxyDramaCencStreamWithOptions(w, r, videoID, quality, src, dramaCencStreamOptions{
		hevcNative: true,
		allowCodec: isBrowserPlayableDramaCodec,
	})
}

type dramaCencStreamOptions struct {
	hevcNative bool
	allowCodec func(string) bool
}

func (g *gateway) proxyDramaCencStreamWithOptions(w http.ResponseWriter, r *http.Request, videoID, quality string, src webapi.DramaSource, opts dramaCencStreamOptions) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if opts.allowCodec == nil {
		opts.allowCodec = isBrowserPlayableDramaCodec
	}
	decodeKey := func(source webapi.DramaSource) ([]byte, bool) {
		keyHex, keyErr := dramavid.KeyHex(source.SpadeA)
		if keyErr != nil {
			log.Printf("短剧 %s CENC 密钥推导失败: %v", videoID, keyErr)
			return nil, false
		}
		key, decErr := hex.DecodeString(keyHex)
		if decErr != nil || len(key) != 16 {
			log.Printf("短剧 %s CENC 密钥格式不对", videoID)
			return nil, false
		}
		return key, true
	}
	key, ok := decodeKey(src)
	if !ok {
		return false
	}
	entry, err := loadDramaCencEntry(r.Context(), videoID, quality, src, key, false)
	if err != nil {
		log.Printf("短剧 %s CENC 解密计划失败: %v", videoID, err)
		return false
	}
	codec := ""
	if entry.plan != nil {
		codec = entry.plan.VideoCodec()
	}
	if codec == "" {
		codec = src.Codec
	}
	if !opts.allowCodec(codec) {
		return false
	}
	entryQuality := strings.TrimSpace(src.Quality)
	if entryQuality == "" {
		entryQuality = quality
	}
	return g.serveDramaCencBlocks(w, r, dramaCencServeParams{
		videoID:        videoID,
		requestQuality: quality,
		entryQuality:   entryQuality,
		src:            src,
		entry:          entry,
		codec:          codec,
		key:            key,
		opts:           opts,
		decodeKey:      decodeKey,
	})
}

type dramaCencServeParams struct {
	videoID        string
	requestQuality string
	entryQuality   string
	src            webapi.DramaSource
	entry          dramaCencEntry
	codec          string
	key            []byte
	opts           dramaCencStreamOptions
	decodeKey      func(webapi.DramaSource) ([]byte, bool)
}

func dramaCencBlockCacheKey(videoID, quality, codec string, total int64, key []byte) string {
	return videoID + "|" + strings.ToLower(strings.TrimSpace(quality)) + "|" + dramaCodecHeader(codec) + "|" + strconv.FormatInt(total, 10) + "|" + hex.EncodeToString(key)
}

func (p *dramaCencServeParams) cacheKey() string {
	return dramaCencBlockCacheKey(p.videoID, p.entryQuality, p.codec, p.entry.total, p.key)
}

func (p *dramaCencServeParams) finalPath() string {
	artifact := webapi.DramaArtifactID(p.videoID, p.entryQuality, p.codec)
	return dramavid.PathOf(fcutil.Paths().Drama, artifact)
}

func (g *gateway) serveDramaCencBlocks(w http.ResponseWriter, r *http.Request, p dramaCencServeParams) bool {
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	start, end, partial, ok := parseDramaCencRange(rangeHeader, p.entry.total)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", p.entry.total))
		http.Error(w, "请求的 Range 无效", http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	w.Header().Set("X-Drama-Codec", dramaCodecHeader(p.codec))
	if r.Method == http.MethodHead {
		writeDramaCencHeaders(w, start, end, p.entry.total, partial)
		return true
	}
	refreshSource := func() bool {
		if g.svc == nil {
			return false
		}
		webapi.ForgetDramaModel(p.videoID)
		fresh, freshErr := g.svc.DramaSourceWithPref(p.videoID, p.requestQuality, p.opts.hevcNative)
		if freshErr != nil || fresh.URL == "" || !fresh.Encrypt {
			return false
		}
		freshKey, keyOK := p.decodeKey(fresh)
		if !keyOK {
			return false
		}
		next, loadErr := loadDramaCencEntry(r.Context(), p.videoID, p.requestQuality, fresh, freshKey, true)
		if loadErr != nil {
			return false
		}
		nextCodec := fresh.Codec
		if next.plan != nil && next.plan.VideoCodec() != "" {
			nextCodec = next.plan.VideoCodec()
		}
		if !p.opts.allowCodec(nextCodec) {
			return false
		}
		if req := strings.TrimSpace(p.requestQuality); req != "" && !strings.EqualFold(strings.TrimSpace(fresh.Quality), req) {
			return false
		}
		p.entry = next
		p.codec = nextCodec
		p.key = freshKey
		p.src = fresh
		if q := strings.TrimSpace(fresh.Quality); q != "" {
			p.entryQuality = q
		}
		return true
	}

	cache := dramavid.DefaultStreamCache()
	blockSize := cache.BlockSize()
	if blockSize <= 0 {
		blockSize = dramaCencChunkSize
	}
	rangeBlock := func(from int64) int64 { return from / blockSize }
	firstBlock := rangeBlock(start)
	lastBlock := rangeBlock(end)

	entryForFetch := p.entry
	fetchBlock := func(ctx context.Context, blockStart, blockEnd int64) ([]byte, error) {
		return fetchDramaCencChunk(ctx, entryForFetch, blockStart, blockEnd)
	}
	loadBlock := func(index int64) ([]byte, error) {
		return cache.ReadBlockWithDeclaredHeight(r.Context(), p.cacheKey(), index, p.entry.total, p.finalPath(), p.src.Height, fetchBlock)
	}

	buf, err := loadBlock(firstBlock)
	if err != nil {
		if refreshSource() {
			entryForFetch = p.entry
			start, end, partial, ok = parseDramaCencRange(rangeHeader, p.entry.total)
			if !ok {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", p.entry.total))
				http.Error(w, "请求的 Range 无效", http.StatusRequestedRangeNotSatisfiable)
				return true
			}
			firstBlock, lastBlock = rangeBlock(start), rangeBlock(end)
			buf, err = loadBlock(firstBlock)
		}
	}
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧 %s CENC 取流失败: %v", p.videoID, err)
		}
		w.Header().Set("X-Drama-Codec", dramaCodecHeader(p.codec))
		return false
	}
	streamTotal := p.entry.total
	writeDramaCencHeaders(w, start, end, p.entry.total, partial)
	writeChunk := func(block []byte, bi int64) bool {
		lo := int64(0)
		biStart := bi * blockSize
		if bi == firstBlock && start > biStart {
			lo = start - biStart
		}
		hi := int64(len(block)) - 1
		if biStart+hi > end {
			hi = end - biStart
		}
		if lo > hi || lo < 0 || hi >= int64(len(block)) {
			return true
		}
		if _, werr := w.Write(block[lo : hi+1]); werr != nil {
			return false
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return true
	}
	if !writeChunk(buf, firstBlock) {
		return true
	}
	for bi := firstBlock + 1; bi <= lastBlock; bi++ {
		part, perr := loadBlock(bi)
		if perr != nil {
			if refreshSource() && streamTotal == p.entry.total {
				entryForFetch = p.entry
				part, perr = loadBlock(bi)
			}
		}
		if perr != nil {
			if !isCanceled(r.Context(), perr) {
				log.Printf("短剧 %s CENC 续流失败: %v", p.videoID, perr)
			}
			return true
		}
		if !writeChunk(part, bi) {
			return true
		}
	}
	return true
}
