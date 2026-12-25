package webapi

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// dramaFetchError 给短剧取址链路里的失败打上「临时可重试 / 永久不可播」标签，
// 让上层（下载队列、前台播放）能分清片方限流、网关抖动与真正未开放的集数。
type dramaFetchError struct {
	msg        string
	transient  bool
	status     int
	retryAfter time.Duration
	cause      error
}

func (e *dramaFetchError) Error() string { return e.msg }
func (e *dramaFetchError) Unwrap() error { return e.cause }

// RetryAfter 返回上游建议的等待时间（目前来自 HTTP Retry-After 头）。
func (e *dramaFetchError) RetryAfter() time.Duration { return e.retryAfter }

func transientDramaError(msg string, cause error) error {
	return &dramaFetchError{msg: msg, transient: true, cause: cause}
}

func transientDramaStatusError(msg string, cause error, status int, retryAfter time.Duration) error {
	return &dramaFetchError{msg: msg, transient: true, status: status, retryAfter: retryAfter, cause: cause}
}

func permanentDramaError(msg string, cause error) error {
	return &dramaFetchError{msg: msg, transient: false, cause: cause}
}

// dramaMultiError 同时保留官网公开回退与 App 通道的失败原因，
// 避免以前「官网 403 游客未开通」把 App 的限流/超时错误整个盖掉。
type dramaMultiError struct {
	summary   string
	errs      []error
	transient bool
}

func (e *dramaMultiError) Error() string {
	parts := make([]string, 0, len(e.errs))
	for _, err := range e.errs {
		if err != nil {
			parts = append(parts, err.Error())
		}
	}
	if len(parts) == 0 {
		return e.summary
	}
	return e.summary + "：" + strings.Join(parts, "；")
}

func (e *dramaMultiError) Unwrap() []error { return e.errs }

func mergeDramaErrors(summary string, errs ...error) error {
	filtered := make([]error, 0, len(errs))
	transient := false
	for _, err := range errs {
		if err == nil {
			continue
		}
		filtered = append(filtered, err)
		if IsTransientDramaError(err) {
			transient = true
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	if len(filtered) == 1 {
		return fmt.Errorf("%s：%w", summary, filtered[0])
	}
	return &dramaMultiError{summary: summary, errs: filtered, transient: transient}
}

// IsTransientDramaError 判断短剧取址/下载错误是否值得退避重试：
// 限流 429、网关抖动 5xx、超时、连接重置、App 空响应等属于临时失败；
// 游客未开放（public_fallback_unavailable）、101121、BOOK_FULLLY_REMOVE、
// 没有播放地址等属于永久不可播。
func IsTransientDramaError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var multi *dramaMultiError
	if errors.As(err, &multi) {
		return multi.transient
	}
	var fe *dramaFetchError
	if errors.As(err, &fe) {
		return fe.transient
	}
	var wu webDramaUnavailable
	if errors.As(err, &wu) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return isTransientDramaMessage(strings.ToLower(err.Error()))
}

// IsPermanentDramaError 表示明确不可播、不应继续重试（取消不算永久不可播）。
func IsPermanentDramaError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	return !IsTransientDramaError(err)
}

// DramaRetryAfter 汇总错误链上的 Retry-After 等待时间。
func DramaRetryAfter(err error) time.Duration {
	if err == nil {
		return 0
	}
	var max time.Duration
	var withHeader interface{ RetryAfter() time.Duration }
	if errors.As(err, &withHeader) {
		if d := withHeader.RetryAfter(); d > max {
			max = d
		}
	}
	var multi *dramaMultiError
	if errors.As(err, &multi) {
		for _, child := range multi.errs {
			if d := DramaRetryAfter(child); d > max {
				max = d
			}
		}
	}
	return max
}

func isTransientDramaMessage(s string) bool {
	if s == "" {
		return false
	}
	permanentMarkers := []string{
		"book_fullly_remove", "book_fully_remove", "101121",
		"public_fallback_unavailable", "没有播放地址", "短剧不存在",
		"已下架", "已删除", "未开放", "没给主链", "不提供 ", "不存在",
	}
	for _, p := range permanentMarkers {
		if strings.Contains(s, p) {
			return false
		}
	}
	transientMarkers := []string{
		"timeout", "deadline exceeded", "i/o timeout", "connection reset",
		"connection refused", "broken pipe", "unexpected eof", "temporarily",
		"too many requests", "rate limit", "限流", "繁忙", "稍后重试",
		"空响应", "取流不可用", "http 401", "http 403", "http 408", "http 425",
		"http 429", "http 500", "http 502", "http 503", "http 504",
	}
	for _, p := range transientMarkers {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func classifyDramaMessageError(msg string, cause error) error {
	if isTransientDramaMessage(strings.ToLower(msg)) {
		return transientDramaError(msg, cause)
	}
	return permanentDramaError(msg, cause)
}

// parseRetryAfterHeader 解析 HTTP Retry-After（秒数或 HTTP-date）。
func parseRetryAfterHeader(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if sec, err := strconv.Atoi(v); err == nil {
		if sec > 0 {
			return time.Duration(sec) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func classifyDramaTransportError(subject string, err error) error {
	if errors.Is(err, context.Canceled) {
		return permanentDramaError(subject+"已取消: "+err.Error(), err)
	}
	return transientDramaError(fmt.Sprintf("%s失败: %v", subject, err), err)
}

func classifyDramaStatusError(subject string, status int, reason string, retryAfter time.Duration) error {
	if status == http.StatusForbidden && strings.Contains(reason, "public_fallback_unavailable") {
		return webDramaUnavailable{status: status, reason: reason}
	}
	suffix := ""
	if strings.TrimSpace(reason) != "" {
		suffix = " " + strings.TrimSpace(reason)
	}
	switch {
	case status == http.StatusTooManyRequests:
		return transientDramaStatusError(fmt.Sprintf("%s被限流（HTTP %d%s）", subject, status, suffix), nil, status, retryAfter)
	case status == http.StatusUnauthorized || status == http.StatusForbidden ||
		status == http.StatusRequestTimeout || status == http.StatusTooEarly || status >= 500:
		return transientDramaStatusError(fmt.Sprintf("%s暂时不可用（HTTP %d%s）", subject, status, suffix), nil, status, retryAfter)
	default:
		return permanentDramaError(fmt.Sprintf("%s返回 HTTP %d%s", subject, status, suffix), nil)
	}
}

// fetchGate 给短剧取址（官网回退 + App v5/旧接口）加温和的并发上限和请求间隔，
// 批量多季同时下载时不会瞬间把几十个请求打到片方接口触发限流。
type fetchGate struct {
	sem         chan struct{}
	minInterval time.Duration
	jitter      time.Duration
	mu          sync.Mutex
	next        time.Time
}

func newFetchGate(maxConcurrent int, minInterval, jitter time.Duration) *fetchGate {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &fetchGate{
		sem:         make(chan struct{}, maxConcurrent),
		minInterval: minInterval,
		jitter:      jitter,
	}
}

func (g *fetchGate) acquire(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case g.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-g.sem }
	wait := g.reserve()
	if wait <= 0 {
		return release, nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return release, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

func (g *fetchGate) reserve() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	at := g.next
	if at.Before(now) {
		at = now
	}
	gap := g.minInterval
	if g.jitter > 0 {
		gap += time.Duration(rand.Int63n(int64(g.jitter) + 1))
	}
	g.next = at.Add(gap)
	return time.Until(at)
}

var (
	dramaFetchMaxConcurrent = 2
	dramaFetchMinInterval   = 250 * time.Millisecond
	dramaFetchJitter        = 200 * time.Millisecond
	dramaFetchGate          = newFetchGate(dramaFetchMaxConcurrent, dramaFetchMinInterval, dramaFetchJitter)
)

// resetDramaFetchGateForTest 替换全局取址闸门，返回恢复函数；仅供测试使用。
func resetDramaFetchGateForTest(maxConcurrent int, minInterval, jitter time.Duration) func() {
	old := dramaFetchGate
	dramaFetchGate = newFetchGate(maxConcurrent, minInterval, jitter)
	return func() { dramaFetchGate = old }
}
