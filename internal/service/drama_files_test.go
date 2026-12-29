package service

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func withDramaTestRoot(t *testing.T) {
	t.Helper()
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	t.Cleanup(func() { fcutil.SetRoot(prevRoot) })
}

func TestDramaOpenFolderUsesSeamAndRejectsBadIDs(t *testing.T) {
	withDramaTestRoot(t)
	prevOpener := dramaFolderOpener
	t.Cleanup(func() { dramaFolderOpener = prevOpener })

	var gotDir string
	calls := 0
	dramaFolderOpener = func(dir string) error {
		calls++
		gotDir = dir
		return nil
	}

	s := &Service{}
	res, err := s.DramaOpenFolder("series-1")
	if err != nil {
		t.Fatalf("打开文件夹失败：%v", err)
	}
	wantDir, err := filepath.Abs(filepath.Join(fcutil.DataDir(), "drama", "series-1"))
	if err != nil {
		t.Fatal(err)
	}
	if gotDir != wantDir {
		t.Fatalf("opener 收到目录 %q，想要 %q", gotDir, wantDir)
	}
	if st, err := os.Stat(wantDir); err != nil || !st.IsDir() {
		t.Fatalf("目标目录应已创建：%v", err)
	}
	m, ok := res.(map[string]any)
	if !ok || m["ok"] != true || m["dir"] != wantDir {
		t.Fatalf("返回值不符：%#v", res)
	}

	for _, bad := range []string{"", " ", ".", "..", "../foo", "a/b", `a\b`, "series.1", "a b"} {
		if _, err := s.DramaOpenFolder(bad); err == nil {
			t.Fatalf("非法 seriesId %q 应被拒绝", bad)
		}
	}
	if calls != 1 {
		t.Fatalf("非法参数不应调用 opener，调用次数 = %d", calls)
	}
}

func TestDramaOpenFolderCommandConstruction(t *testing.T) {
	dir := `C:\data\drama\series-1`
	if name, args := dramaOpenFolderCommand("windows", dir); name != "explorer" || len(args) != 1 || args[0] != dir {
		t.Fatalf("windows 命令构造不符：%s %#v", name, args)
	}
	if name, args := dramaOpenFolderCommand("darwin", "/tmp/drama/s"); name != "open" || len(args) != 1 || args[0] != "/tmp/drama/s" {
		t.Fatalf("darwin 命令构造不符：%s %#v", name, args)
	}
	if name, args := dramaOpenFolderCommand("linux", "/tmp/drama/s"); name != "xdg-open" || len(args) != 1 || args[0] != "/tmp/drama/s" {
		t.Fatalf("linux 命令构造不符：%s %#v", name, args)
	}
}

func TestDramaDeleteFilesCancelsActiveDownloadWithoutResurrection(t *testing.T) {
	withDramaTestRoot(t)
	const videoID = "vid-1"
	const quality = "1080p"
	const seriesID = "series-del"
	key := dramaDownloadKey(videoID, quality)
	now := time.Now().UnixMilli()
	s := &Service{
		dramaDownloads: map[string]dramaDownloadState{
			key: {
				videoID: videoID, quality: quality, runID: 1,
				state: "queued", stage: "queued",
				startedAt: now, updatedAt: now,
			},
		},
		dramaDownloadQueue:  make(chan dramaDownloadQueueItem, 8),
		dramaTranscodeQueue: make(chan dramaDownloadQueueItem, 8),
	}

	// 删除前已存在的系列文件和平铺变体。
	existing := []string{
		filepath.Join(fcutil.DataDir(), "drama", seriesID, videoID+".mp4"),
		filepath.Join(fcutil.DataDir(), "drama", videoID+"_1080p.mp4"),
	}
	for _, p := range existing {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("done"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	s.dramaSourceFetch = func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error) {
		return webapi.DramaSource{VideoID: videoID, Quality: quality, URL: "https://cdn.example/e.mp4"}, nil
	}
	started := make(chan struct{})
	var startedOnce sync.Once
	s.dramaDownloadOnce = func(dir string, src dramavid.Source, run uint64, logf func(string, ...any), progress func(percent int, loaded, total int64)) (string, error) {
		progress(10, 100, 1000)
		startedOnce.Do(func() { close(started) })
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			s.dramaDownloadMu.Lock()
			canceled := s.dramaDownloads[key].cancel
			s.dramaDownloadMu.Unlock()
			if canceled {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// 模拟取消后仍在途的下载把临时密文写完。
		outputDir := filepath.Join(dir, seriesID)
		if err := os.MkdirAll(outputDir, 0o755); err != nil {
			return "", err
		}
		enc := filepath.Join(outputDir, src.VideoID+"."+strconv.FormatUint(run, 10)+".enc.part")
		if err := os.WriteFile(enc, []byte("late-partial"), 0o644); err != nil {
			return "", err
		}
		return enc, nil
	}

	done := make(chan struct{})
	go func() {
		s.prepareDramaDownload(key, 1)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("模拟下载未启动")
	}

	res, err := s.DramaDeleteFiles(seriesID, []string{videoID})
	if err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	m := res.(map[string]any)
	if m["ok"] != true || m["failedCount"] != 0 {
		t.Fatalf("删除结果不符：%#v", res)
	}
	if got := m["removedFiles"]; got != 2 {
		t.Fatalf("removedFiles = %#v，想要 2", got)
	}
	if freed, _ := m["freedBytes"].(int64); freed != 8 {
		t.Fatalf("freedBytes = %#v，想要 8", m["freedBytes"])
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后下载协程未及时退出")
	}
	s.dramaDownloadMu.Lock()
	st := s.dramaDownloads[key]
	s.dramaDownloadMu.Unlock()
	if !st.cancel || st.state != "canceled" {
		t.Fatalf("下载任务应被取消：%+v", st)
	}

	for _, p := range existing {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("已删除文件复活：%s (err=%v)", p, err)
		}
	}
	seriesDir := filepath.Join(fcutil.DataDir(), "drama", seriesID)
	if _, err := os.Stat(seriesDir); !os.IsNotExist(err) {
		t.Fatalf("取消后在途下载留下的临时文件/目录未清理：%v", err)
	}
	if _, err := s.DramaDeleteFiles("../escape", nil); err == nil {
		t.Fatal("删除接口必须拒绝路径穿越")
	}
	if _, err := s.DramaDeleteFiles(seriesID, []string{"../bad"}); err == nil {
		t.Fatal("删除接口必须拒绝非法 videoId")
	}
}

func TestTranscodeCancelRemovesGeneratedOutput(t *testing.T) {
	withDramaTestRoot(t)
	const videoID = "vid-2"
	const quality = "720p"
	const seriesID = "series-tc"
	key := dramaDownloadKey(videoID, quality)
	now := time.Now().UnixMilli()
	s := &Service{
		dramaDownloads: map[string]dramaDownloadState{
			key: {
				videoID: videoID, quality: quality, actualQuality: quality, runID: 1,
				state: "waiting_transcode", stage: "waiting_transcode",
				downloadedBytes: 100, bytes: 100, totalBytes: 100,
				startedAt: now, updatedAt: now,
				src: webapi.DramaSource{VideoID: videoID, Quality: quality, URL: "https://cdn.example/e.mp4"},
			},
		},
		dramaDownloadQueue:  make(chan dramaDownloadQueueItem, 8),
		dramaTranscodeQueue: make(chan dramaDownloadQueueItem, 8),
	}
	out := filepath.Join(fcutil.DataDir(), "drama", seriesID, videoID+"_"+quality+".mp4")
	started := make(chan struct{})
	s.dramaTranscodeOnce = func(dir, encPath string, src dramavid.Source, logf func(string, ...any), progress func(percent int, bytes, total int64)) (string, error) {
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(out, []byte("transcoded"), 0o644); err != nil {
			return "", err
		}
		close(started)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			s.dramaDownloadMu.Lock()
			canceled := s.dramaDownloads[key].cancel
			s.dramaDownloadMu.Unlock()
			if canceled {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		return out, nil
	}

	done := make(chan struct{})
	go func() {
		s.transcodeDramaDownload(key, 1)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("模拟转码未启动")
	}
	s.cancelDramaDownloadsForVideoIDs([]string{videoID})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后转码协程未及时退出")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("转码取消后成品不应留在磁盘：%v", err)
	}
	if _, err := os.Stat(filepath.Dir(out)); !os.IsNotExist(err) {
		t.Fatalf("转码取消后空系列目录应被清理：%v", err)
	}
}

func TestDramaDownloadStatusesExposeTranscodeProgressByVideoIDs(t *testing.T) {
	withDramaTestRoot(t)
	s := &Service{dramaDownloads: map[string]dramaDownloadState{}}
	key := dramaDownloadKey("7692402569892596761", "1080p")
	now := time.Now().UnixMilli()
	s.dramaDownloads[key] = dramaDownloadState{
		videoID: "7692402569892596761", quality: "1080p", actualQuality: "1080p", runID: 1,
		state: "transcoding", stage: "transcoding", percent: 60,
		bytes: 5000, totalBytes: 10000, downloadedBytes: 10000,
		speedBps: 2500, etaSec: 1.6, startedAt: now, updatedAt: now,
	}
	raw, err := s.DramaDownloadStatus("7692402569892596761", "1080p")
	if err != nil {
		t.Fatal(err)
	}
	m := raw.(map[string]any)
	if m["state"] != "transcoding" || m["stage"] != "transcoding" || m["quality"] != "1080p" || m["actualQuality"] != "1080p" {
		t.Fatalf("转码状态字段不符：%#v", m)
	}
	if m["bytes"] != int64(5000) || m["totalBytes"] != int64(10000) || m["speedBps"] != float64(2500) || m["etaSec"] != 1.6 {
		t.Fatalf("转码进度字段不符：%#v", m)
	}
	items := s.DramaDownloadStatuses([]string{"7692402569892596761", "bad/id-00000000", "7692402569892596762"}, "1080p").(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("应按指定 videoIds 返回且过滤非法 id，实际 %d 项：%#v", len(items), items)
	}
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	if first["videoId"] != "7692402569892596761" || first["state"] != "transcoding" {
		t.Fatalf("指定分集状态不符：%#v", first)
	}
	if second["videoId"] != "7692402569892596762" || second["state"] != "idle" {
		t.Fatalf("未开始分集应为 idle：%#v", second)
	}
}
