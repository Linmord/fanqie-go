package main

import (
	"context"
	"encoding/binary"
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
	"fanqie-go/internal/webapi"
)

const (
	dramaCencChunkSize  int64 = 2 << 20
	dramaCencHeadSize   int64 = 512 << 10
	dramaCencCacheTTL         = 20 * time.Minute
	dramaCencCacheLimit       = 16
)

type dramaCencEntry struct {
	url      string
	total    int64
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
	moov, base, total, err := loadDramaMoov(ctx, src.URL)
	if err != nil {
		return dramaCencEntry{}, err
	}
	plan, err := dramavid.ParseCENCPlan(moov, base)
	if err != nil {
		return dramaCencEntry{}, err
	}
	if total <= 0 {
		return dramaCencEntry{}, errors.New("视频文件长度未知")
	}
	entry := dramaCencEntry{
		url:      src.URL,
		total:    total,
		plan:     plan,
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

func loadDramaMoov(ctx context.Context, url string) ([]byte, uint64, int64, error) {
	head, total, err := fetchDramaUpstreamRange(ctx, url, 0, dramaCencHeadSize-1)
	if err != nil {
		return nil, 0, 0, err
	}
	if total <= 0 {
		return nil, 0, 0, errors.New("视频 CDN 没有返回文件长度")
	}
	if int64(len(head)) > total {
		head = head[:total]
	}
	for at := uint64(0); at+8 <= uint64(total); {
		var hdr []byte
		if at+16 <= uint64(len(head)) {
			hdr = head[at : at+16]
		} else {
			end := at + 15
			if end >= uint64(total) {
				end = uint64(total) - 1
			}
			hdr, _, err = fetchDramaUpstreamRange(ctx, url, int64(at), int64(end))
			if err != nil {
				return nil, 0, 0, err
			}
		}
		if len(hdr) < 8 {
			return nil, 0, 0, errors.New("MP4 结构被截断")
		}
		size := uint64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		hdrLen := uint64(8)
		if size == 0 {
			size = uint64(total) - at
		} else if size == 1 {
			if len(hdr) < 16 {
				return nil, 0, 0, errors.New("MP4 大盒子头被截断")
			}
			size = binary.BigEndian.Uint64(hdr[8:16])
			hdrLen = 16
		}
		if size < hdrLen || size > uint64(total)-at {
			return nil, 0, 0, errors.New("MP4 盒子长度无效")
		}
		if kind == "moov" {
			if at+size <= uint64(len(head)) {
				return head[at : at+size], at, total, nil
			}
			moov, _, err := fetchDramaUpstreamRange(ctx, url, int64(at), int64(at+size-1))
			if err != nil {
				return nil, 0, 0, err
			}
			if uint64(len(moov)) != size {
				return nil, 0, 0, errors.New("moov 盒子读取不完整")
			}
			return moov, at, total, nil
		}
		at += size
	}
	return nil, 0, 0, errors.New("视频文件里没有 moov")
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
	buf, total, err := fetchDramaUpstreamRange(ctx, entry.url, start, end)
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
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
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
	if !isBrowserPlayableDramaCodec(codec) {
		return false
	}
	w.Header().Set("X-Drama-Codec", dramaCodecHeader(codec))
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	start, end, partial, ok := parseDramaCencRange(rangeHeader, entry.total)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", entry.total))
		http.Error(w, "请求的 Range 无效", http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	if r.Method == http.MethodHead {
		writeDramaCencHeaders(w, start, end, entry.total, partial)
		return true
	}
	refreshSource := func() bool {
		if g.svc == nil {
			return false
		}
		webapi.ForgetDramaModel(videoID)
		fresh, freshErr := g.svc.DramaSource(videoID, quality)
		if freshErr != nil || fresh.URL == "" || !fresh.Encrypt {
			return false
		}
		freshKey, keyOK := decodeKey(fresh)
		if !keyOK {
			return false
		}
		next, loadErr := loadDramaCencEntry(r.Context(), videoID, quality, fresh, freshKey, true)
		if loadErr != nil {
			return false
		}
		nextCodec := fresh.Codec
		if next.plan != nil && next.plan.VideoCodec() != "" {
			nextCodec = next.plan.VideoCodec()
		}
		if !isBrowserPlayableDramaCodec(nextCodec) {
			return false
		}
		entry = next
		return true
	}
	chunkEnd := func(from int64) int64 {
		limit := from + dramaCencChunkSize - 1
		if limit > end {
			limit = end
		}
		return limit
	}
	firstEnd := chunkEnd(start)
	buf, err := fetchDramaCencChunk(r.Context(), entry, start, firstEnd)
	if err != nil {
		if refreshSource() {
			start, end, partial, ok = parseDramaCencRange(rangeHeader, entry.total)
			if !ok {
				return false
			}
			firstEnd = chunkEnd(start)
			buf, err = fetchDramaCencChunk(r.Context(), entry, start, firstEnd)
		}
	}
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧 %s CENC 取流失败: %v", videoID, err)
		}
		return false
	}
	streamTotal := entry.total
	writeDramaCencHeaders(w, start, end, entry.total, partial)
	if len(buf) > 0 {
		if _, werr := w.Write(buf); werr != nil {
			return true
		}
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	for next := start + int64(len(buf)); next <= end; {
		part, perr := fetchDramaCencChunk(r.Context(), entry, next, chunkEnd(next))
		if perr != nil {
			if refreshSource() && streamTotal == entry.total {
				part, perr = fetchDramaCencChunk(r.Context(), entry, next, chunkEnd(next))
			}
		}
		if perr != nil {
			if !isCanceled(r.Context(), perr) {
				log.Printf("短剧 %s CENC 续流失败: %v", videoID, perr)
			}
			return true
		}
		if _, werr := w.Write(part); werr != nil {
			return true
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		next += int64(len(part))
	}
	return true
}
