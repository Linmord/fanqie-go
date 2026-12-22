package audiodrm

import "testing"

func TestProgressKeepsDownloadedBytesAcrossStages(t *testing.T) {
	itemID := "progress-test-item"
	toneID := "0"
	defer func() {
		progMu.Lock()
		delete(progs, progKey(itemID, toneID))
		progMu.Unlock()
	}()

	reportProgress(itemID, toneID, "download", 1024, 4096, 25)
	reportBytes(itemID, toneID, 1024, 4096)
	reportProgress(itemID, toneID, "decrypt", 12, 64, 81)
	got := ProgressOf(itemID, toneID)
	if got.Bytes != 1024 || got.BytesTotal != 4096 || got.Stage != "decrypt" {
		t.Fatalf("跨阶段进度丢失字节信息: %#v", got)
	}

	reportProgressWithBytes(itemID, toneID, "done", 0, 0, 100, 8192, 8192)
	got = ProgressOf(itemID, toneID)
	if got.Bytes != 8192 || got.BytesTotal != 8192 || got.Percent != 100 {
		t.Fatalf("完成进度应带最终字节数: %#v", got)
	}
}
