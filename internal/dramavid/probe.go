package dramavid

import (
	"encoding/binary"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

type probeCacheEntry struct {
	size  int64
	mod   time.Time
	codec string
}

var probeCache sync.Map

func InvalidateDirCache(dir string) {
	invalidateDirIndex(dir)
}

func ProbeVideoCodec(path string) string {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() < 16 {
		return ""
	}
	if cached, ok := probeCache.Load(path); ok {
		entry := cached.(probeCacheEntry)
		if entry.size == st.Size() && entry.mod.Equal(st.ModTime()) {
			return entry.codec
		}
	}
	codec := probeVideoCodecFile(path, st.Size())
	probeCache.Store(path, probeCacheEntry{size: st.Size(), mod: st.ModTime(), codec: codec})
	return codec
}

func probeVideoCodecFile(path string, size int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var hdr [16]byte
	for pos := int64(0); pos+8 <= size; {
		n, rerr := f.ReadAt(hdr[:8], pos)
		if (rerr != nil && rerr != io.EOF) || n < 8 {
			return ""
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		headerLen := int64(8)
		if boxSize == 1 {
			if n, rerr = f.ReadAt(hdr[8:16], pos+8); (rerr != nil && rerr != io.EOF) || n < 8 {
				return ""
			}
			boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			headerLen = 16
		} else if boxSize == 0 {
			boxSize = size - pos
		}
		if boxSize < headerLen || boxSize > size-pos {
			return ""
		}
		if kind == "moov" {
			if boxSize > 64<<20 {
				return ""
			}
			moov := make([]byte, int(boxSize))
			if _, rerr = f.ReadAt(moov, pos); rerr != nil {
				return ""
			}
			return codecFromMoov(moov, int(headerLen), len(moov))
		}
		pos += boxSize
	}
	return ""
}

func codecFromMoov(data []byte, start, end int) string {
	for pos := start; pos+8 <= end; {
		size := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		kind := string(data[pos+4 : pos+8])
		headerLen := 8
		if size == 1 {
			if pos+16 > end {
				return ""
			}
			size64 := binary.BigEndian.Uint64(data[pos+8 : pos+16])
			if size64 > uint64(end-pos) {
				return ""
			}
			size = int(size64)
			headerLen = 16
		} else if size == 0 {
			size = end - pos
		}
		if size < headerLen || size > end-pos {
			return ""
		}
		body := pos + headerLen
		boxEnd := pos + size
		if kind == "stsd" {
			if body+16 <= boxEnd {
				return normalizeProbeCodec(string(data[body+12 : body+16]))
			}
			return ""
		}
		switch kind {
		case "trak", "mdia", "minf", "stbl":
			if codec := codecFromMoov(data, body, boxEnd); codec != "" {
				return codec
			}
		}
		pos = boxEnd
	}
	return ""
}

func normalizeProbeCodec(tag string) string {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "avc1", "avc3":
		return "h264"
	case "hvc1", "hev1":
		return "hevc"
	case "vvc1", "vvi1", "vvc2", "bvc2":
		return "vvc"
	default:
		return strings.ToLower(strings.TrimSpace(tag))
	}
}
