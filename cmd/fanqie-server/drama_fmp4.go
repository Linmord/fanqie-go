package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

var dramaRemuxSeq atomic.Uint32

var dramaURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

// redactDramaErr 抹掉错误文本里 URL 的 query/fragment（常带签名、token），
// 只保留 scheme://host/path 再写服务端日志，避免把带签名地址落盘或进日志。
func redactDramaErr(err error) string {
	if err == nil {
		return ""
	}
	return dramaURLPattern.ReplaceAllStringFunc(err.Error(), func(raw string) string {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			return raw[:i]
		}
		return raw
	})
}

type dramaRemuxSession struct {
	info    *dramavid.MP4Info
	fetch   dramavid.RemuxFetcher
	refresh func(ctx context.Context) error
	close   func()
}

// handleDramaRemux 提供纯 Go 无损重封装后的 fMP4：
//
//	GET /drama-remux/<videoID>/init?q=<quality>&hevc=0|1
//	GET /drama-remux/<videoID>/segment?q=<quality>&hevc=0|1&start=<localSec>&dur=<sec>&base=<globalSec>
//
// 片源按优先级取：本地已缓存成品 → 远端 CENC 加密源（复用 CENCPlan 解密）→
// 远端明文源（HTTP Range）。重封装逻辑全部在 internal/dramavid/fmp4remux.go。
func (g *gateway) handleDramaRemux() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.denyDramaCrossSite(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "只支持 GET/HEAD", http.StatusMethodNotAllowed)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/drama-remux/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 || slash == len(rest)-1 {
			http.Error(w, "路径不合法", http.StatusNotFound)
			return
		}
		videoID := strings.TrimSuffix(strings.TrimSpace(rest[:slash]), ".mp4")
		action := strings.TrimSpace(rest[slash+1:])
		if !dramavid.ValidID(videoID) {
			http.Error(w, "视频 id 不合法", http.StatusBadRequest)
			return
		}
		quality := strings.TrimSpace(r.URL.Query().Get("q"))
		if quality != "" && !validQuality(quality) {
			http.Error(w, "清晰度参数不合法", http.StatusBadRequest)
			return
		}
		hevcNative := parseDramaHevcPref(r.URL.Query().Get("hevc"))
		switch action {
		case "init":
			g.serveDramaRemuxInit(w, r, videoID, quality, hevcNative)
		case "segment":
			g.serveDramaRemuxSegment(w, r, videoID, quality, hevcNative)
		default:
			http.Error(w, "未知的 remux 动作", http.StatusNotFound)
		}
	}
}

func (g *gateway) dramaRemuxCachedPath(videoID, quality string, hevcNative bool) (string, bool) {
	if g.svc == nil {
		return "", false
	}
	if path, ok := g.svc.CachedDramaVideoQualityWithPref(videoID, quality, hevcNative); ok {
		return path, true
	}
	// 离线下载若产出的是 H.264 成品（旧版本/特定档位），同样可直接用于全剧 remux，
	// 避免断网时因为没有同名原始缓存又去请求远端片源。
	return webapi.CachedDramaH264PathWithPref(fcutil.Paths().Drama, videoID, quality, hevcNative)
}

func (g *gateway) dramaRemuxResolveSource(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
	if g.remuxSource != nil {
		return g.remuxSource(videoID, quality, hevcNative)
	}
	if g.svc == nil {
		return webapi.DramaSource{}, errors.New("服务未初始化")
	}
	return g.svc.DramaSourceWithPref(videoID, quality, hevcNative)
}

func (g *gateway) openDramaRemuxSession(ctx context.Context, videoID, quality string, hevcNative bool) (*dramaRemuxSession, error) {
	if path, ok := g.dramaRemuxCachedPath(videoID, quality, hevcNative); ok {
		return openLocalRemuxSession(path)
	}
	src, err := g.dramaRemuxResolveSource(videoID, quality, hevcNative)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(src.URL) == "" {
		return nil, errors.New("片源地址为空")
	}
	if src.Encrypt {
		return g.openDramaRemuxCencSession(ctx, videoID, quality, hevcNative, src)
	}
	return g.openDramaRemuxDirectSession(ctx, videoID, quality, hevcNative, src)
}

func openLocalRemuxSession(path string) (*dramaRemuxSession, error) {
	moov, err := dramavid.ReadMP4MoovFile(path)
	if err != nil {
		return nil, err
	}
	info, err := dramavid.ParseMP4Moov(moov)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	size := uint64(st.Size())
	sess := &dramaRemuxSession{info: info}
	sess.fetch = func(ctx context.Context, start, end uint64) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if start > end || end > size {
			return nil, fmt.Errorf("读取区间越界：[%d,%d) 文件长度 %d", start, end, size)
		}
		buf := make([]byte, int(end-start))
		if len(buf) == 0 {
			return buf, nil
		}
		if _, rerr := f.ReadAt(buf, int64(start)); rerr != nil && rerr != io.EOF {
			return nil, rerr
		}
		return buf, nil
	}
	sess.close = func() { _ = f.Close() }
	return sess, nil
}

func (g *gateway) openDramaRemuxDirectSession(ctx context.Context, videoID, quality string, hevcNative bool, src webapi.DramaSource) (*dramaRemuxSession, error) {
	currentURL := src.URL
	currentBackup := strings.TrimSpace(src.Backup)
	load := func(ctx context.Context, url, backup string) (*dramavid.MP4Info, error) {
		mi, err := dramavid.LoadMoovWithBackup(ctx, url, backup, false)
		if err != nil {
			return nil, err
		}
		return dramavid.ParseMP4Moov(mi.Moov)
	}
	info, err := load(ctx, currentURL, currentBackup)
	if err != nil {
		if fresh, ferr := g.refreshPlainRemuxSource(ctx, videoID, quality, hevcNative); ferr == nil {
			currentURL = fresh.URL
			currentBackup = strings.TrimSpace(fresh.Backup)
			info, err = load(ctx, currentURL, currentBackup)
		}
	}
	if err != nil {
		return nil, err
	}
	sess := &dramaRemuxSession{info: info}
	sess.fetch = func(ctx context.Context, start, end uint64) ([]byte, error) {
		if start >= end {
			return []byte{}, nil
		}
		if end > math.MaxInt64 {
			return nil, errors.New("Range 超出范围")
		}
		fetchURL := currentURL
		body, _, ferr := fetchDramaUpstreamRange(ctx, fetchURL, int64(start), int64(end-1))
		if ferr != nil && currentBackup != "" && currentBackup != fetchURL && ctx.Err() == nil {
			log.Printf("短剧 remux 明文区间主地址拉取失败，切换备用地址重试: %v", ferr)
			body, _, ferr = fetchDramaUpstreamRange(ctx, currentBackup, int64(start), int64(end-1))
		}
		if ferr != nil {
			return nil, ferr
		}
		if uint64(len(body)) != end-start {
			return nil, fmt.Errorf("CDN 返回长度不符：期望 %d，实际 %d", end-start, len(body))
		}
		return body, nil
	}
	sess.refresh = func(ctx context.Context) error {
		fresh, ferr := g.refreshPlainRemuxSource(ctx, videoID, quality, hevcNative)
		if ferr != nil {
			return ferr
		}
		next, lerr := load(ctx, fresh.URL, fresh.Backup)
		if lerr != nil {
			return lerr
		}
		currentURL = fresh.URL
		currentBackup = strings.TrimSpace(fresh.Backup)
		sess.info = next
		return nil
	}
	return sess, nil
}

func (g *gateway) refreshPlainRemuxSource(ctx context.Context, videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
	webapi.ForgetDramaModel(videoID)
	fresh, err := g.dramaRemuxResolveSource(videoID, quality, hevcNative)
	if err != nil {
		return webapi.DramaSource{}, err
	}
	if strings.TrimSpace(fresh.URL) == "" || fresh.Encrypt {
		return webapi.DramaSource{}, errors.New("刷新后不是明文片源")
	}
	return fresh, nil
}

func decodeDramaCencKey(src webapi.DramaSource) ([]byte, error) {
	keyHex, err := dramavid.KeyHex(src.SpadeA)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil || len(key) != 16 {
		return nil, errors.New("CENC 密钥格式不对")
	}
	return key, nil
}

func (g *gateway) openDramaRemuxCencSession(ctx context.Context, videoID, quality string, hevcNative bool, src webapi.DramaSource) (*dramaRemuxSession, error) {
	key, err := decodeDramaCencKey(src)
	if err != nil {
		return nil, err
	}
	entry, err := loadDramaCencEntry(ctx, videoID, quality, src, key, false)
	if err != nil {
		return nil, err
	}
	if err := ensureCencEntryMoov(ctx, &entry, src.URL); err != nil {
		return nil, err
	}
	info, err := dramavid.ParseMP4Moov(entry.moov)
	if err != nil {
		return nil, err
	}
	sess := &dramaRemuxSession{info: info}
	sess.fetch = func(ctx context.Context, start, end uint64) ([]byte, error) {
		if start >= end {
			return []byte{}, nil
		}
		if end > math.MaxInt64 {
			return nil, errors.New("Range 超出范围")
		}
		buf, ferr := fetchDramaCencChunk(ctx, entry, int64(start), int64(end-1))
		if ferr != nil {
			return nil, ferr
		}
		if uint64(len(buf)) != end-start {
			return nil, fmt.Errorf("CENC 区间长度不符：期望 %d，实际 %d", end-start, len(buf))
		}
		return buf, nil
	}
	sess.refresh = func(ctx context.Context) error {
		webapi.ForgetDramaModel(videoID)
		fresh, ferr := g.dramaRemuxResolveSource(videoID, quality, hevcNative)
		if ferr != nil {
			return ferr
		}
		if !fresh.Encrypt {
			return errors.New("刷新后片源不是加密源")
		}
		freshKey, kerr := decodeDramaCencKey(fresh)
		if kerr != nil {
			return kerr
		}
		next, lerr := loadDramaCencEntry(ctx, videoID, quality, fresh, freshKey, true)
		if lerr != nil {
			return lerr
		}
		if merr := ensureCencEntryMoov(ctx, &next, fresh.URL); merr != nil {
			return merr
		}
		nextInfo, perr := dramavid.ParseMP4Moov(next.moov)
		if perr != nil {
			return perr
		}
		entry = next
		sess.info = nextInfo
		return nil
	}
	return sess, nil
}

func ensureCencEntryMoov(ctx context.Context, entry *dramaCencEntry, url string) error {
	if len(entry.moov) > 0 {
		return nil
	}
	info, err := dramavid.LoadCencSourceWithBackup(ctx, url, entry.backup, false)
	if err != nil {
		return err
	}
	entry.moov = append([]byte(nil), info.Moov...)
	return nil
}

func writeDramaRemuxHeaders(w http.ResponseWriter, info *dramavid.MP4Info) {
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("X-Drama-Mime", info.Mime)
	w.Header().Set("X-Drama-Codec", dramaCodecHeader(info.Video.Codec))
	w.Header().Set("X-Drama-Duration", strconv.FormatFloat(info.Duration, 'f', 6, 64))
	// 跨集拼接以视频解码结束点作为下一集起点，避免视频解码时间戳缺口触发 MSE 等待关键帧。
	w.Header().Set("X-Drama-Video-Duration", strconv.FormatFloat(info.VideoSeamDuration(), 'f', 6, 64))
	// 窗口按 start/dur 动态切成，不能用长缓存，避免跨窗口/跨 ctx 误用。
	w.Header().Set("Cache-Control", "no-cache")
}

func (g *gateway) serveDramaRemuxInit(w http.ResponseWriter, r *http.Request, videoID, quality string, hevcNative bool) {
	sess, err := g.openDramaRemuxSession(r.Context(), videoID, quality, hevcNative)
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧 %s remux 初始化解析失败: %s", videoID, redactDramaErr(err))
		}
		http.Error(w, "短剧重封装初始化失败，请稍后重试", http.StatusBadGateway)
		return
	}
	if sess.close != nil {
		defer sess.close()
	}
	data, err := sess.info.BuildInit()
	if err != nil {
		log.Printf("短剧 %s remux init 构建失败: %s", videoID, redactDramaErr(err))
		http.Error(w, "短剧重封装初始化失败，请稍后重试", http.StatusBadGateway)
		return
	}
	writeDramaRemuxHeaders(w, sess.info)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func parseDramaRemuxFloat(raw string, def float64) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("参数不是有效数字")
	}
	return v, nil
}

func (g *gateway) serveDramaRemuxSegment(w http.ResponseWriter, r *http.Request, videoID, quality string, hevcNative bool) {
	q := r.URL.Query()
	start, err := parseDramaRemuxFloat(q.Get("start"), 0)
	if err != nil {
		http.Error(w, "start 参数不合法", http.StatusBadRequest)
		return
	}
	dur, err := parseDramaRemuxFloat(q.Get("dur"), 4)
	if err != nil {
		http.Error(w, "dur 参数不合法", http.StatusBadRequest)
		return
	}
	if endRaw := strings.TrimSpace(q.Get("end")); endRaw != "" {
		end, eerr := parseDramaRemuxFloat(endRaw, 0)
		if eerr != nil {
			http.Error(w, "end 参数不合法", http.StatusBadRequest)
			return
		}
		dur = end - start
	}
	if start < 0 || dur <= 0 || dur > 120 {
		http.Error(w, "start/dur 超出允许范围（dur 需在 0~120 秒）", http.StatusBadRequest)
		return
	}
	base, err := parseDramaRemuxFloat(q.Get("base"), 0)
	if err != nil {
		http.Error(w, "base 参数不合法", http.StatusBadRequest)
		return
	}
	if start < 0 || dur <= 0 {
		http.Error(w, "start/dur 参数不合法", http.StatusBadRequest)
		return
	}

	sess, err := g.openDramaRemuxSession(r.Context(), videoID, quality, hevcNative)
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧 %s remux 分段解析失败: %s", videoID, redactDramaErr(err))
		}
		http.Error(w, "短剧重封装取流失败，请稍后重试", http.StatusBadGateway)
		return
	}
	if sess.close != nil {
		defer sess.close()
	}
	seq := dramaRemuxSeq.Add(1)
	seg, err := sess.info.BuildSegment(r.Context(), start, dur, base, seq, sess.fetch)
	if err != nil && sess.refresh != nil {
		if rerr := sess.refresh(r.Context()); rerr == nil {
			seg, err = sess.info.BuildSegment(r.Context(), start, dur, base, seq, sess.fetch)
		}
	}
	if err != nil {
		if !isCanceled(r.Context(), err) {
			log.Printf("短剧 %s remux 分段失败: %s", videoID, redactDramaErr(err))
		}
		http.Error(w, "短剧重封装分段失败，请稍后重试", http.StatusBadGateway)
		return
	}
	if seg.Empty {
		writeDramaRemuxHeaders(w, sess.info)
		w.Header().Set("X-Drama-Video-Timescale", strconv.FormatUint(uint64(seg.VideoTimescale), 10))
		w.Header().Set("X-Drama-Audio-Timescale", strconv.FormatUint(uint64(seg.AudioTimescale), 10))
		// 204 仅用于请求已到片尾（或本集没有可出样本）：明确告知前端这是集尾。
		w.Header().Set("X-Drama-Episode-End", "1")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeDramaRemuxHeaders(w, sess.info)
	w.Header().Set("X-Drama-Video-Timescale", strconv.FormatUint(uint64(seg.VideoTimescale), 10))
	w.Header().Set("X-Drama-Audio-Timescale", strconv.FormatUint(uint64(seg.AudioTimescale), 10))
	// 实际窗口按关键帧对齐后可能比请求的 dur 长；把真实起止秒回传，前端据此推进游标。
	w.Header().Set("X-Drama-Segment-Start", strconv.FormatFloat(seg.WindowStart, 'f', 6, 64))
	w.Header().Set("X-Drama-Segment-End", strconv.FormatFloat(seg.WindowEnd, 'f', 6, 64))
	if seg.EpisodeEnd {
		w.Header().Set("X-Drama-Episode-End", "1")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(seg.Data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(seg.Data)
}
