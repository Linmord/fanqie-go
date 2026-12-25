package dramavid

import (
	"encoding/binary"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// VideoProbe 是从 MP4 视频轨读出的真实编码与显示宽高。
// 仅依赖纯 Go box 解析，不调用外部进程。
type VideoProbe struct {
	Codec    string
	Width    int
	Height   int
	HasVideo bool
}

type probeCacheEntry struct {
	size int64
	mod  time.Time
	info VideoProbe
}

var probeCache sync.Map

func InvalidateDirCache(dir string) {
	invalidateDirIndex(dir)
}

// ProbeVideoInfo 返回文件里视频轨的编码与宽高。找不到视频轨时返回零值。
func ProbeVideoInfo(path string) VideoProbe {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() < 16 {
		return VideoProbe{}
	}
	if cached, ok := probeCache.Load(path); ok {
		entry := cached.(probeCacheEntry)
		if entry.size == st.Size() && entry.mod.Equal(st.ModTime()) {
			return entry.info
		}
	}
	info := probeVideoFile(path, st.Size())
	probeCache.Store(path, probeCacheEntry{size: st.Size(), mod: st.ModTime(), info: info})
	return info
}

// ProbeVideoCodec 返回视频轨编码（h264/hevc/vvc/...）。注意 MP4 常把音轨放在
// 视频轨前面，必须按 trak 的 hdlr（vide）或样本入口类型选中视频轨，不能拿第一个
// stsd 就返回，否则带音轨的 H.264 会被误报成 mp4a。
func ProbeVideoCodec(path string) string {
	return ProbeVideoInfo(path).Codec
}

func probeVideoFile(path string, size int64) VideoProbe {
	f, err := os.Open(path)
	if err != nil {
		return VideoProbe{}
	}
	defer f.Close()
	var hdr [16]byte
	for pos := int64(0); pos+8 <= size; {
		n, rerr := f.ReadAt(hdr[:8], pos)
		if (rerr != nil && rerr != io.EOF) || n < 8 {
			return VideoProbe{}
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		headerLen := int64(8)
		if boxSize == 1 {
			if n, rerr = f.ReadAt(hdr[8:16], pos+8); (rerr != nil && rerr != io.EOF) || n < 8 {
				return VideoProbe{}
			}
			boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			headerLen = 16
		} else if boxSize == 0 {
			boxSize = size - pos
		}
		if boxSize < headerLen || boxSize > size-pos {
			return VideoProbe{}
		}
		if kind == "moov" {
			if boxSize > 64<<20 {
				return VideoProbe{}
			}
			moov := make([]byte, int(boxSize))
			if _, rerr = f.ReadAt(moov, pos); rerr != nil {
				return VideoProbe{}
			}
			return probeFromMoov(moov, int(headerLen), len(moov))
		}
		pos += boxSize
	}
	return VideoProbe{}
}

type moovTrack struct {
	handler string
	codec   string
	width   int
	height  int
}

func probeFromMoov(data []byte, start, end int) VideoProbe {
	var fallback *moovTrack
	for pos := start; pos+8 <= end; {
		size, headerLen, body, boxEnd, ok := nextProbeBox(data, pos, end)
		if !ok {
			break
		}
		if string(data[pos+4:pos+8]) == "trak" {
			var track moovTrack
			scanTrackBoxes(data, body, boxEnd, &track)
			if track.codec != "" {
				if strings.EqualFold(track.handler, "vide") {
					return VideoProbe{
						Codec:    normalizeProbeCodec(track.codec),
						Width:    track.width,
						Height:   track.height,
						HasVideo: true,
					}
				}
				if fallback == nil && isVisualProbeTag(track.codec) {
					copyTrack := track
					fallback = &copyTrack
				}
			}
		}
		_ = size
		_ = headerLen
		pos = boxEnd
	}
	if fallback != nil {
		return VideoProbe{
			Codec:    normalizeProbeCodec(fallback.codec),
			Width:    fallback.width,
			Height:   fallback.height,
			HasVideo: true,
		}
	}
	return VideoProbe{}
}

// nextProbeBox 解析 data[pos:end] 里的下一个 box，返回 box 大小、头长度、负载范围。
func nextProbeBox(data []byte, pos, end int) (size, headerLen, body, boxEnd int, ok bool) {
	if pos+8 > end {
		return 0, 0, 0, 0, false
	}
	u32 := binary.BigEndian.Uint32(data[pos : pos+4])
	headerLen = 8
	if u32 == 1 {
		if pos+16 > end {
			return 0, 0, 0, 0, false
		}
		u64 := binary.BigEndian.Uint64(data[pos+8 : pos+16])
		if u64 > uint64(end-pos) {
			return 0, 0, 0, 0, false
		}
		size = int(u64)
		headerLen = 16
	} else if u32 == 0 {
		size = end - pos
	} else {
		size = int(u32)
	}
	if size < headerLen || size > end-pos {
		return 0, 0, 0, 0, false
	}
	return size, headerLen, pos + headerLen, pos + size, true
}

func scanTrackBoxes(data []byte, start, end int, track *moovTrack) {
	for pos := start; pos+8 <= end; {
		_, headerLen, body, boxEnd, ok := nextProbeBox(data, pos, end)
		if !ok {
			return
		}
		kind := string(data[pos+4 : pos+8])
		switch kind {
		case "hdlr":
			// FullBox: version/flags(4) + pre_defined(4) + handler_type(4)
			if body+12 <= boxEnd {
				handler := strings.TrimSpace(string(data[body+8 : body+12]))
				if handler != "" {
					track.handler = handler
				}
			}
		case "stsd":
			parseProbeStsd(data, body, boxEnd, track)
		case "mdia", "minf", "stbl":
			scanTrackBoxes(data, body, boxEnd, track)
		}
		_ = headerLen
		pos = boxEnd
	}
}

func parseProbeStsd(data []byte, body, boxEnd int, track *moovTrack) {
	// FullBox: version/flags(4) + entry_count(4)，之后是 sample entry boxes。
	if body+8 > boxEnd {
		return
	}
	entryPos := body + 8
	// 有些文件 entry_count 为 0 但仍带条目，直接按 box 扫描更稳。
	for entryPos+8 <= boxEnd {
		entrySize, entryHeader, payload, entryEnd, ok := nextProbeBox(data, entryPos, boxEnd)
		if !ok {
			return
		}
		_ = entryHeader
		tag := strings.TrimSpace(string(data[entryPos+4 : entryPos+8]))
		if tag == "" {
			return
		}
		if track.codec == "" && !isAudioProbeTag(tag) {
			track.codec = tag
			// VisualSampleEntry: 8 字节 SampleEntry 字段 + 16 字节视觉字段后是 width/height。
			if isVisualProbeTag(tag) && payload+28 <= entryEnd {
				track.width = int(binary.BigEndian.Uint16(data[payload+24 : payload+26]))
				track.height = int(binary.BigEndian.Uint16(data[payload+26 : payload+28]))
			}
		}
		_ = entrySize
		entryPos = entryEnd
	}
}

func isVisualProbeTag(tag string) bool {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "avc1", "avc3", "hvc1", "hev1", "vvc1", "vvi1", "vvc2", "bvc2", "bv2c", "mp4v", "av01", "vp09":
		return true
	}
	return false
}

func isAudioProbeTag(tag string) bool {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "mp4a", "ac-3", "ec-3", "opus", "alac", "flac", "sowt", "twos", "ulaw", "alaw":
		return true
	}
	return false
}

func normalizeProbeCodec(tag string) string {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "avc1", "avc3":
		return "h264"
	case "hvc1", "hev1":
		return "hevc"
	case "vvc1", "vvi1", "vvc2", "bvc2", "bv2c":
		return "vvc"
	default:
		return strings.ToLower(strings.TrimSpace(tag))
	}
}
