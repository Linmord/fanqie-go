package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInvokeCoalescesIdenticalReadCalls(t *testing.T) {
	g := &gateway{}
	var calls atomic.Int32
	fn := func(p map[string]any) (any, error) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		return p["bookId"], nil
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := g.invoke("bookDetail", map[string]any{"bookId": "book-1"}, fn)
			if err != nil || value != "book-1" {
				t.Errorf("invoke = %v, %v", value, err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("相同只读请求应只调用一次上游，实际 %d 次", got)
	}
}
