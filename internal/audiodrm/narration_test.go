package audiodrm

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/fcutil"
)

func TestNarrationCachePersistsAndRequiresAudioFile(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	audioPath := PathOf("audio-1", "0")
	if err := os.MkdirAll(filepath.Dir(audioPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audioPath, bytes.Repeat([]byte{1}, audioMinBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	points := []any{map[string]any{"start": 0, "end": 1000, "para": 1}}
	if err := RememberNarration("book-1", "chapter-1", "9001", "audio-1", points); err != nil {
		t.Fatal(err)
	}

	narrMu.Lock()
	narrLoaded = false
	narrMu.Unlock()
	entry, ok := CachedNarration("book-1", "chapter-1", "9001")
	if !ok || entry.AudioItemID != "audio-1" || len(entry.Points) != 1 {
		t.Fatalf("主播映射未命中：ok=%v entry=%+v", ok, entry)
	}

	if err := os.Remove(audioPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := CachedNarration("book-1", "chapter-1", "9001"); ok {
		t.Fatal("音频文件删除后主播映射不应继续命中")
	}
	if entry, ok := NarrationMapping("book-1", "chapter-1", "9001"); !ok || entry.AudioItemID != "audio-1" {
		t.Fatalf("文件删除后仍应保留映射供清理/核对：ok=%v entry=%+v", ok, entry)
	}
}
