package audiodrm

import "sync"

// Progress 是某一章某一音色「准备音频」的实时进度。
//
// Stage 取值：idle / download / decrypt / transcode / done / error。
// Percent 是整体进度 0~100；-1 表示这一步给不出确定进度
// （比如 ffmpeg 兜底转码），前端据此显示不确定动画。
type Progress struct {
	Stage   string `json:"stage"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Percent int    `json:"percent"`
}

var (
	progMu sync.Mutex
	progs  = map[string]Progress{}
)

func progKey(itemID, toneID string) string { return itemID + "/" + toneID }

// reportProgress 记下当前进度，供 /audio-progress 轮询。
func reportProgress(itemID, toneID, stage string, done, total int64, percent int) {
	progMu.Lock()
	progs[progKey(itemID, toneID)] = Progress{Stage: stage, Done: done, Total: total, Percent: percent}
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
	if _, ok := Cached(itemID, toneID); ok {
		return Progress{Stage: "done", Percent: 100}
	}
	progMu.Lock()
	defer progMu.Unlock()
	if p, ok := progs[progKey(itemID, toneID)]; ok {
		return p
	}
	return Progress{Stage: "idle", Percent: 0}
}
