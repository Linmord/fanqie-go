package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// streamAudio 是一个边下载边可读的 io.ReadSeeker：
// 后台把音频写进内存，Read 阻塞等到所需字节到达，因此不必等整章下完就能开播。
// Seek 只允许落在已下载范围内；目标超范围时等下载追上来（SeekEnd 会等到下完）。
type streamAudio struct {
	mu   sync.Mutex
	cond *sync.Cond
	data []byte
	done bool
	err  error
	pos  int64
}

// newStreamAudio 立刻开始后台下载并返回可读源。
func newStreamAudio(url string) *streamAudio {
	s := &streamAudio{}
	s.cond = sync.NewCond(&s.mu)
	go s.fetch(url)
	return s
}

// fetch 后台下载：直接走 net/http，因为需要边收边追加（fcutil 会整体读入）。
func (s *streamAudio) fetch(url string) {
	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		s.finish(err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.finish(fmt.Errorf("HTTP %d", resp.StatusCode))
		return
	}
	buf := make([]byte, 64*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.data = append(s.data, buf[:n]...)
			s.cond.Broadcast()
			s.mu.Unlock()
		}
		if rerr != nil {
			if rerr == io.EOF {
				s.finish(nil)
			} else {
				s.finish(rerr)
			}
			return
		}
	}
}

func (s *streamAudio) finish(err error) {
	s.mu.Lock()
	s.err = err
	s.done = true
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Downloaded 返回到目前为止已下载的字节数，用于界面显示进度。
func (s *streamAudio) Downloaded() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data)
}

// Complete 报告下载是否已结束。
func (s *streamAudio) Complete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done
}

// Read 从当前位置读；没有新数据就等下载。
func (s *streamAudio) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.pos >= int64(len(s.data)) && !s.done {
		s.cond.Wait()
	}
	if s.pos >= int64(len(s.data)) {
		if s.err != nil {
			return 0, s.err
		}
		return 0, io.EOF
	}
	n := copy(p, s.data[s.pos:])
	s.pos += int64(n)
	return n, nil
}

// Seek 定位；目标超出已下载范围时等待下载追上。
func (s *streamAudio) Seek(off int64, whence int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = off
	case io.SeekCurrent:
		abs = s.pos + off
	case io.SeekEnd:
		for !s.done {
			s.cond.Wait()
		}
		abs = int64(len(s.data)) + off
	default:
		return 0, errors.New("不支持的 whence")
	}
	if abs < 0 {
		return 0, errors.New("位置为负")
	}
	for abs > int64(len(s.data)) && !s.done {
		s.cond.Wait()
	}
	s.pos = abs
	return abs, nil
}
