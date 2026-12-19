package audiodrm

import (
	"os"
	"sync"
)

// Progress 是某一章某一音色「准备音频」的实时进度。
//
// Stage 取值：idle / download / decrypt / retry / done / error。
// Percent 是整体进度 0~100；-1 表示这一步给不出确定进度，前端显示不确定动画。
type Progress struct {
	Stage      string `json:"stage"`
	Done       int64  `json:"done"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
	Bytes      int64  `json:"bytes,omitempty"`
	BytesTotal int64  `json:"bytesTotal,omitempty"`
}

var (
	progMu sync.Mutex
	progs  = map[string]Progress{}
)

func progKey(itemID, toneID string) string { return itemID + "/" + toneID }

// reportProgress 记下当前进度，供 /audio-progress 轮询。
func reportProgress(itemID, toneID, stage string, done, total int64, percent int) {
	progMu.Lock()
	key := progKey(itemID, toneID)
	p := progs[key]
	p.Stage = stage
	p.Done = done
	p.Total = total
	p.Percent = percent
	progs[key] = p
	progMu.Unlock()
}

func reportBytes(itemID, toneID string, bytes, total int64) {
	if bytes < 0 {
		bytes = 0
	}
	if total < bytes {
		total = bytes
	}
	progMu.Lock()
	key := progKey(itemID, toneID)
	p := progs[key]
	p.Bytes = bytes
	p.BytesTotal = total
	progs[key] = p
	progMu.Unlock()
}

func reportProgressWithBytes(itemID, toneID, stage string, done, total int64, percent int, bytes, bytesTotal int64) {
	progMu.Lock()
	key := progKey(itemID, toneID)
	p := progs[key]
	p.Stage = stage
	p.Done = done
	p.Total = total
	p.Percent = percent
	if bytes >= 0 {
		p.Bytes = bytes
	}
	if bytesTotal >= p.Bytes {
		p.BytesTotal = bytesTotal
	}
	progs[key] = p
	progMu.Unlock()
}

// ReportProgress 供服务层标记重新取址、最终失败等跨轮次状态。
func ReportProgress(itemID, toneID, stage string, done, total int64, percent int) {
	reportProgress(itemID, toneID, stage, done, total, percent)
}

// ClearError 只清掉上一轮的最终失败，不能覆盖正在进行的下载进度。
func ClearError(itemID, toneID string) {
	progMu.Lock()
	defer progMu.Unlock()
	key := progKey(itemID, toneID)
	if p, ok := progs[key]; ok && p.Stage == "error" {
		progs[key] = Progress{Stage: "queued", Percent: 0}
	}
}

// ProgressOf 返回某章某音色的准备进度。
//
// 本地已有成品就是 100%——缓存命中时根本不会走准备流程，
// 但前端可能还在轮询，这里要立刻给出「好了」。
func ProgressOf(itemID, toneID string) Progress {
	if path, ok := Cached(itemID, toneID); ok {
		size := int64(0)
		if st, err := os.Stat(path); err == nil {
			size = st.Size()
		}
		return Progress{Stage: "done", Percent: 100, Bytes: size, BytesTotal: size}
	}
	progMu.Lock()
	defer progMu.Unlock()
	if p, ok := progs[progKey(itemID, toneID)]; ok {
		return p
	}
	return Progress{Stage: "idle", Percent: 0}
}
