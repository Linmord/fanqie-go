package main

import "testing"

func TestParseDramaCencRange(t *testing.T) {
	const chunk = int64(2 << 20)
	cases := []struct {
		name    string
		header  string
		total   int64
		start   int64
		end     int64
		partial bool
		ok      bool
	}{
		{"no range", "", 1000, 0, 999, false, true},
		{"open range caps chunk", "bytes=0-", chunk * 5, 0, chunk - 1, true, true},
		{"bounded", "bytes=0-1", 100, 0, 1, true, true},
		{"open to end", "bytes=10-", 100, 10, 99, true, true},
		{"suffix", "bytes=-30", 100, 70, 99, true, true},
		{"clamp end", "bytes=90-500", 100, 90, 99, true, true},
		{"first of multi", "bytes=5-9, 20-30", 100, 5, 9, true, true},
		{"prefix only", "bytes=0-", 10, 0, 9, true, true},
		{"suffix larger than file", "bytes=-500", 100, 0, 99, true, true},
		{"wrong unit", "items=0-1", 100, 0, 0, false, false},
		{"start at end", "bytes=100-", 100, 0, 0, false, false},
		{"reversed", "bytes=9-3", 100, 0, 0, false, false},
		{"zero total", "bytes=0-", 0, 0, 0, false, false},
		{"empty spec", "bytes=-", 100, 0, 0, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, partial, ok := parseDramaCencRange(tc.header, tc.total, chunk)
			if ok != tc.ok || start != tc.start || end != tc.end || partial != tc.partial {
				t.Fatalf("got (%d,%d,%v,%v), want (%d,%d,%v,%v)",
					start, end, partial, ok, tc.start, tc.end, tc.partial, tc.ok)
			}
		})
	}
}

func TestDramaDirectPlayCodecs(t *testing.T) {
	for _, codec := range []string{"h264", "bytevc1", "HEVC", "hvc1", "hev1", "avc1"} {
		if !isBrowserPlayableDramaCodec(codec) {
			t.Fatalf("%s should be directly playable", codec)
		}
	}
	for _, codec := range []string{"bytevc2", "vvc1", "h266", "", "bvc2"} {
		if isBrowserPlayableDramaCodec(codec) {
			t.Fatalf("%s should not be directly playable", codec)
		}
	}
	if !isDramaVVCCodec("bytevc2") || !isDramaVVCCodec("VVC1") || isDramaVVCCodec("bytevc1") {
		t.Fatal("VVC codec detection is wrong")
	}
}
