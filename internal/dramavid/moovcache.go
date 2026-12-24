package dramavid

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	moovHeadSize   int64 = 512 << 10
	moovCacheTTL         = 20 * time.Minute
	moovCacheLimit       = 24
)

// streamRangeClient 直连 CDN，配置与网关流代理保持一致。
var streamRangeClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
	},
}

const streamRangeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0"

// FetchRange 从上游按闭区间 [start, end] 拉取字节，并返回文件总长度。
func FetchRange(ctx context.Context, url string, start, end int64) ([]byte, int64, error) {
	if start < 0 || end < start {
		return nil, 0, errors.New("无效的 Range")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", streamRangeUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := streamRangeClient.Do(req)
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

// MoovInfo 是一个 MP4 的 moov 盒子及其在文件中的位置。
type MoovInfo struct {
	URL      string
	Moov     []byte
	Base     uint64
	Total    int64
	loadedAt time.Time
}

type cencSourceEntry struct {
	info     CencSourceInfo
	loadedAt time.Time
}

// CencSourceInfo 是 CENC 流式播放需要的 moov + 解密计划缓存。
type CencSourceInfo struct {
	URL   string
	Moov  []byte
	Base  uint64
	Total int64
	Plan  *CENCPlan
}

var (
	moovCacheMu sync.Mutex
	moovCache   = map[string]MoovInfo{}

	cencPlanMu    sync.Mutex
	cencPlanCache = map[string]cencSourceEntry{}
)

// LoadMoov 读取并缓存 MP4 的 moov（支持 faststart 与尾部 moov）。缓存按完整 URL 命中，
// 直链刷新后自然换 key；20 分钟内同 URL 不重复拉头部。
func LoadMoov(ctx context.Context, url string, force bool) (MoovInfo, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return MoovInfo{}, errors.New("片源地址为空")
	}
	now := time.Now()
	if !force {
		moovCacheMu.Lock()
		if hit, ok := moovCache[url]; ok && now.Sub(hit.loadedAt) < moovCacheTTL {
			moovCacheMu.Unlock()
			return hit, nil
		}
		moovCacheMu.Unlock()
	}
	head, total, err := FetchRange(ctx, url, 0, moovHeadSize-1)
	if err != nil {
		return MoovInfo{}, err
	}
	if total <= 0 {
		return MoovInfo{}, errors.New("视频 CDN 没有返回文件长度")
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
			hdr, _, err = FetchRange(ctx, url, int64(at), int64(end))
			if err != nil {
				return MoovInfo{}, err
			}
		}
		if len(hdr) < 8 {
			return MoovInfo{}, errors.New("MP4 结构被截断")
		}
		size := uint64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		hdrLen := uint64(8)
		if size == 0 {
			size = uint64(total) - at
		} else if size == 1 {
			if len(hdr) < 16 {
				return MoovInfo{}, errors.New("MP4 大盒子头被截断")
			}
			size = binary.BigEndian.Uint64(hdr[8:16])
			hdrLen = 16
		}
		if size < hdrLen || size > uint64(total)-at {
			return MoovInfo{}, errors.New("MP4 盒子长度无效")
		}
		if kind == "moov" {
			var moov []byte
			if at+size <= uint64(len(head)) {
				moov = append([]byte(nil), head[at:at+size]...)
			} else {
				moov, _, err = FetchRange(ctx, url, int64(at), int64(at+size-1))
				if err != nil {
					return MoovInfo{}, err
				}
				if uint64(len(moov)) != size {
					return MoovInfo{}, errors.New("moov 盒子读取不完整")
				}
			}
			info := MoovInfo{URL: url, Moov: moov, Base: at, Total: total, loadedAt: now}
			storeMoov(info)
			return info, nil
		}
		at += size
	}
	return MoovInfo{}, errors.New("视频文件里没有 moov")
}

func storeMoov(info MoovInfo) {
	moovCacheMu.Lock()
	moovCache[info.URL] = info
	if len(moovCache) > moovCacheLimit {
		for len(moovCache) > moovCacheLimit {
			oldestURL := ""
			var oldest time.Time
			for u, e := range moovCache {
				if u == info.URL {
					continue
				}
				if oldestURL == "" || e.loadedAt.Before(oldest) {
					oldestURL, oldest = u, e.loadedAt
				}
			}
			if oldestURL == "" {
				break
			}
			delete(moovCache, oldestURL)
		}
	}
	moovCacheMu.Unlock()
}

// PrefetchMoov 预热 moov 缓存（明文 direct 或任意 MP4）。
func PrefetchMoov(ctx context.Context, url string) error {
	_, err := LoadMoov(ctx, url, false)
	return err
}

// LoadCencSource 返回 moov + CENC 解密计划；两者分别按 URL 缓存，预热与正式播放共享。
func LoadCencSource(ctx context.Context, url string, force bool) (CencSourceInfo, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return CencSourceInfo{}, errors.New("片源地址为空")
	}
	now := time.Now()
	if !force {
		cencPlanMu.Lock()
		if hit, ok := cencPlanCache[url]; ok && now.Sub(hit.loadedAt) < moovCacheTTL && hit.info.Plan != nil {
			cencPlanMu.Unlock()
			return hit.info, nil
		}
		cencPlanMu.Unlock()
	}
	mi, err := LoadMoov(ctx, url, force)
	if err != nil {
		return CencSourceInfo{}, err
	}
	plan, err := ParseCENCPlan(mi.Moov, mi.Base)
	if err != nil {
		return CencSourceInfo{}, err
	}
	info := CencSourceInfo{URL: url, Moov: mi.Moov, Base: mi.Base, Total: mi.Total, Plan: plan}
	cencPlanMu.Lock()
	cencPlanCache[url] = cencSourceEntry{info: info, loadedAt: now}
	if len(cencPlanCache) > moovCacheLimit {
		for len(cencPlanCache) > moovCacheLimit {
			oldestURL := ""
			var oldest time.Time
			for u, e := range cencPlanCache {
				if u == url {
					continue
				}
				if oldestURL == "" || e.loadedAt.Before(oldest) {
					oldestURL, oldest = u, e.loadedAt
				}
			}
			if oldestURL == "" {
				break
			}
			delete(cencPlanCache, oldestURL)
		}
	}
	cencPlanMu.Unlock()
	return info, nil
}

// PrefetchCenc 预热 moov 与 CENCPlan 缓存。
func PrefetchCenc(ctx context.Context, url string) error {
	_, err := LoadCencSource(ctx, url, false)
	return err
}
