package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"time"

	"fanqie-go/internal/account"
	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/webapi"
)

// 短剧下载/取址重试策略：批量并发下载触发片方限流时，固定 3 次、1.5s/3s
// 的等待往往跨不过限流窗口；这里改成 6 次尝试、指数退避 + 抖动，
// 并尊重上游 Retry-After。变量形式便于单测注入短退避。
var (
	dramaRetryMaxAttempts   = 6
	dramaRetryBaseDelay     = 2 * time.Second
	dramaRetryMaxDelay      = 24 * time.Second
	dramaRetryMaxRetryAfter = 60 * time.Second
	dramaRetryJitter        = 0.25
	dramaRetryRand          = rand.Float64
	dramaRetryCancelPoll    = 100 * time.Millisecond
)

// isTransientDramaFailure 判断取址/下载错误是否值得退避重试。
func isTransientDramaFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if webapi.IsTransientDramaError(err) {
		return true
	}
	return dramavid.IsRetriableError(err)
}

// dramaRetryDelay 计算第 failedAttempt 次失败后的等待时间：
// base*2^(failedAttempt-1) 封顶 maxDelay，叠加 ±jitter 抖动；
// 若上游给了更长的 Retry-After 则采用它（封顶 maxRetryAfter）。
func dramaRetryDelay(failedAttempt int, err error) time.Duration {
	if failedAttempt < 1 {
		failedAttempt = 1
	}
	d := dramaRetryBaseDelay
	for i := 1; i < failedAttempt; i++ {
		if d >= dramaRetryMaxDelay {
			d = dramaRetryMaxDelay
			break
		}
		d *= 2
	}
	if d > dramaRetryMaxDelay {
		d = dramaRetryMaxDelay
	}
	if dramaRetryJitter > 0 && d > 0 {
		factor := 1 + (dramaRetryRand()*2-1)*dramaRetryJitter
		if factor < 0.1 {
			factor = 0.1
		}
		d = time.Duration(float64(d) * factor)
		if d > dramaRetryMaxDelay {
			d = dramaRetryMaxDelay
		}
	}
	if ra := webapi.DramaRetryAfter(err); ra > 0 {
		if ra > dramaRetryMaxRetryAfter {
			ra = dramaRetryMaxRetryAfter
		}
		if ra > d {
			d = ra
		}
	}
	return d
}

// sleepDramaRetry 在等待期间轮询任务是否仍有效（未取消/未被新 runID 替换）。
// 返回 false 表示任务已取消或过期，调用方应立即退出且不要把状态写成 error。
func (s *Service) sleepDramaRetry(key string, runID uint64, delay time.Duration) bool {
	if key == "" {
		if delay > 0 {
			time.Sleep(delay)
		}
		return true
	}
	if !s.dramaRunActive(key, runID) {
		return false
	}
	if delay <= 0 {
		return true
	}
	deadline := time.Now().Add(delay)
	poll := dramaRetryCancelPoll
	if poll <= 0 {
		poll = 100 * time.Millisecond
	}
	for {
		if !s.dramaRunActive(key, runID) {
			return false
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return s.dramaRunActive(key, runID)
		}
		wait := poll
		if remain < wait {
			wait = remain
		}
		timer := time.NewTimer(wait)
		<-timer.C
	}
}

// describeDramaDownloadError 把最终失败转成用户能区分「限流/超时」与「未开放」的文案。
func describeDramaDownloadError(err error, attempts int) error {
	if err == nil {
		return nil
	}
	if isTransientDramaFailure(err) {
		return fmt.Errorf("片方接口限流或网络超时，自动重试后仍失败（共尝试 %d 次）：%w", attempts, err)
	}
	if webapi.IsWebDramaUnavailable(err) {
		return fmt.Errorf("该集未开放，无法下载：%w", err)
	}
	return fmt.Errorf("该集无法下载：%w", err)
}

func describeDramaPrepareError(err error, attempts int) error {
	if err == nil {
		return nil
	}
	if isTransientDramaFailure(err) {
		return fmt.Errorf("片方接口限流或网络超时，请稍后重试（共尝试 %d 次）：%w", attempts, err)
	}
	if webapi.IsWebDramaUnavailable(err) {
		return fmt.Errorf("该集未开放：%w", err)
	}
	return err
}

// fetchDramaSourceWithPref 统一取址入口，既供测试注入也供下载/预热路径复用。
func (s *Service) fetchDramaSourceWithPref(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
	if s.dramaSourceFetch != nil {
		return s.dramaSourceFetch(videoID, quality, hevcNative)
	}
	return webapi.GetDramaSourceWithPref(s.api, videoID, quality, account.GetCookieHeader(), hevcNative)
}

// downloadDramaOnce 单次下载入口，默认不内建重试，由 prepareDramaDownload 统一控制次数与退避。
func (s *Service) downloadDramaOnce(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
	if s.dramaDownloadOnce != nil {
		return s.dramaDownloadOnce(dir, src, run, logf, progress)
	}
	if logf == nil {
		logf = log.Printf
	}
	return dramavid.DownloadEncryptedRunOnce(dir, src, run, logf, progress)
}
