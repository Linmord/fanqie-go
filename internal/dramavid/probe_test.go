package dramavid

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func probeBox(kind string, payload ...[]byte) []byte {
	n := 8
	for _, part := range payload {
		n += len(part)
	}
	out := make([]byte, n)
	binary.BigEndian.PutUint32(out[:4], uint32(n))
	copy(out[4:8], kind)
	at := 8
	for _, part := range payload {
		at += copy(out[at:], part)
	}
	return out
}

func probeMP4(tag string) []byte {
	stsd := probeBox("stsd", make([]byte, 8), probeBox(tag, make([]byte, 24)))
	stbl := probeBox("stbl", stsd)
	minf := probeBox("minf", stbl)
	mdia := probeBox("mdia", minf)
	trak := probeBox("trak", mdia)
	moov := probeBox("moov", trak)
	ftyp := probeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mdat := probeBox("mdat", make([]byte, 16))
	return append(append(ftyp, mdat...), moov...)
}

func TestProbeVideoCodec(t *testing.T) {
	cases := []struct {
		tag  string
		want string
	}{
		{"avc1", "h264"},
		{"hvc1", "hevc"},
		{"vvc1", "vvc"},
		{"bvc2", "vvc"},
	}
	for _, tc := range cases {
		path := filepath.Join(t.TempDir(), tc.tag+".mp4")
		if err := os.WriteFile(path, probeMP4(tc.tag), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ProbeVideoCodec(path); got != tc.want {
			t.Fatalf("ProbeVideoCodec(%s) = %q, want %q", tc.tag, got, tc.want)
		}
	}
}

func TestProbeVideoCodecCachesModTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(path, probeMP4("vvc1"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, first, first); err != nil {
		t.Fatal(err)
	}
	if got := ProbeVideoCodec(path); got != "vvc" {
		t.Fatalf("first probe = %q", got)
	}
	if err := os.WriteFile(path, probeMP4("avc1"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, second, second); err != nil {
		t.Fatal(err)
	}
	if got := ProbeVideoCodec(path); got != "h264" {
		t.Fatalf("second probe = %q", got)
	}
}
