// Package netstate 记「现在到底能不能联网」这一件事。
//
// 番茄的 App 通道在断网时要等 dial 超时（15 秒）才报错，正文页能忍，
// 详情页忍不了——用户点一本书，转十几秒才看到本地内容，体感就是卡死。
// 所以任何一次网络失败都记一笔，之后 30 秒内网关直接把请求交给本地数据，
// 不再往上游打；再靠一次轻量 TCP 探活判断网有没有回来。
package netstate

import (
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// offlineTTL 一次判定断网后，这段时间内直接走本地
	offlineTTL = 30 * time.Second
	// probeTTL 探活结果缓存多久，避免每个请求都拨一次 TCP
	probeTTL = 5 * time.Second
	// probeTimeout 探活超时，比任何上游超时都短，够判死就行
	probeTimeout = 1200 * time.Millisecond
	// defaultProbeAddr 探活目标，与 App 通道同一个域
	defaultProbeAddr = "reading.snssdk.com:443"
)

// probeAddr 允许用环境变量改：离线功能自测时指到一个必定不通的地址，
// 就能在联网的机器上模拟断网，不必真的拔网线。
var probeAddr = envAddr("FANQIE_PROBE_ADDR", defaultProbeAddr)

func envAddr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

var (
	mu           sync.Mutex
	offlineUntil time.Time
	probedAt     time.Time
	probedOK     bool
)

// Offline 现在该不该跳过网络直接走本地。
// 断网标记还在有效期内就返回 true；否则最多每 5 秒拨一次 TCP 确认。
func Offline() bool {
	mu.Lock()
	until, at, ok := offlineUntil, probedAt, probedOK
	mu.Unlock()

	if time.Now().Before(until) {
		return true
	}
	if time.Since(at) < probeTTL {
		return !ok
	}

	alive := probe()
	mu.Lock()
	probedAt, probedOK = time.Now(), alive
	if !alive {
		offlineUntil = time.Now().Add(offlineTTL)
	}
	mu.Unlock()
	return !alive
}

// MarkOffline 明确记一次断网
func MarkOffline() {
	mu.Lock()
	offlineUntil = time.Now().Add(offlineTTL)
	probedAt, probedOK = time.Time{}, false
	mu.Unlock()
}

// MarkOnline 有一次请求成功了，说明网是通的
func MarkOnline() {
	mu.Lock()
	offlineUntil = time.Time{}
	probedAt, probedOK = time.Now(), true
	mu.Unlock()
}

// Note 看这个错误是不是网络问题：是就记一笔并返回 true。
// 上游「书不存在」「设备被作废」这类业务错误不算断网，别把标记打上，
// 否则一次查不到的书会把整个网关按进离线模式半分钟。
func Note(err error) bool {
	if err == nil {
		return false
	}
	if IsNetworkError(err) {
		MarkOffline()
		return true
	}
	return false
}

// IsNetworkError 错误文本里带这些字样的当成网络故障
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, k := range []string{
		"timeout", "no such host", "dial tcp", "connection refused",
		"connection reset", "network is unreachable", "i/o timeout",
		"temporary failure", "server misbehaving", "connection timed out",
		"eof", "tls handshake", "no route to host",
	} {
		if strings.Contains(msg, k) {
			return true
		}
	}
	return false
}

func probe() bool {
	c, err := net.DialTimeout("tcp", probeAddr, probeTimeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
