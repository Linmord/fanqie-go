package service

import (
	"sync"
	"testing"
)

func TestDramaPrepCallBroadcastsProgress(t *testing.T) {
	call := newDramaPrepCall()
	var mu sync.Mutex
	got := make([]string, 0, 2)
	callback := func(stage string, percent int) {
		mu.Lock()
		got = append(got, stage)
		mu.Unlock()
	}
	call.addProgress(nil)
	call.addProgress(callback)
	call.addProgress(callback)
	call.progress("downloading", 42)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "downloading" || got[1] != "downloading" {
		t.Fatalf("progress callbacks = %#v", got)
	}
}
