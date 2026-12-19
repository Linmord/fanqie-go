// Package audioogg 把番茄听书的 CENC 密文 MP4 解密并重封装成 Ogg Opus。
//
// 听书音频是 MP4 容器 + Opus 音轨 + CENC-AES-CTR 加密（ivsize=8，senc 里每样本
// 8 字节 IV，无 subsample）。浏览器对「MP4 里的 Opus」支持不稳，但 Ogg Opus
// 是 WebView2/Chromium 原生支持的，所以这里只做解密 + 重封装，不转码。
package audioogg

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// ErrNotOpus 表示源音频不是 Opus（番茄有一部分音源是 AAC/M4A）。
// 调用方应改走纯 Go 的 AAC/M4A 解密直出，而不是把 AAC 帧硬封成 Ogg Opus。
var ErrNotOpus = errors.New("音频不是 Opus 编码")

type stscEntry struct{ first, spc, desc uint32 }

type track struct {
	sizes      []uint32
	chunks     []uint64
	stsc       []stscEntry
	ivs        [][]byte
	ivSize     int
	senc       []byte
	tencFound  bool
	constIV    []byte
	codec      string
	dops       []byte
	stts       []uint32
	timescale  uint32
	channels   uint16
	sampleRate uint32
	asc        []byte
}

func u32(b []byte) uint32 { return binary.BigEndian.Uint32(b) }

// walk 遍历一层 box，回调收到 (type, body)。
func walk(b []byte, fn func(typ string, body []byte)) {
	off := 0
	for off+8 <= len(b) {
		sz := int(binary.BigEndian.Uint32(b[off:]))
		typ := string(b[off+4 : off+8])
		hdr := 8
		if sz == 1 {
			if off+16 > len(b) {
				return
			}
			sz = int(binary.BigEndian.Uint64(b[off+8:]))
			hdr = 16
		} else if sz == 0 {
			sz = len(b) - off
		}
		if sz < hdr || off+sz > len(b) {
			return
		}
		fn(typ, b[off+hdr:off+sz])
		off += sz
	}
}

var containers = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true,
	"stbl": true, "sinf": true, "schi": true,
}

func parseTrack(data []byte) (*track, error) {
	t := &track{}
	var rec func(b []byte, depth int)
	rec = func(b []byte, depth int) {
		if depth > 9 {
			return
		}
		walk(b, func(typ string, body []byte) {
			switch typ {
			case "stsz":
				if len(body) < 12 {
					return
				}
				n := int(u32(body[8:]))
				fixed := u32(body[4:])
				t.sizes = make([]uint32, n)
				if fixed == 0 {
					if len(body) < 12+n*4 {
						return
					}
					for i := 0; i < n; i++ {
						t.sizes[i] = u32(body[12+i*4:])
					}
				} else {
					for i := range t.sizes {
						t.sizes[i] = fixed
					}
				}
			case "stco":
				n := int(u32(body[4:]))
				if len(body) < 8+n*4 {
					return
				}
				t.chunks = make([]uint64, n)
				for i := 0; i < n; i++ {
					t.chunks[i] = uint64(u32(body[8+i*4:]))
				}
			case "co64":
				n := int(u32(body[4:]))
				if len(body) < 8+n*8 {
					return
				}
				t.chunks = make([]uint64, n)
				for i := 0; i < n; i++ {
					t.chunks[i] = binary.BigEndian.Uint64(body[8+i*8:])
				}
			case "stsc":
				n := int(u32(body[4:]))
				if len(body) < 8+n*12 {
					return
				}
				for i := 0; i < n; i++ {
					t.stsc = append(t.stsc, stscEntry{u32(body[8+i*12:]), u32(body[12+i*12:]), u32(body[16+i*12:])})
				}
			case "senc":
				// tenc 可能还没走到，先存下原始 body，等整棵树走完再按
				// iv_size 解析（8/16 字节，或 0 表示常量 IV）。
				t.senc = append([]byte(nil), body...)
			case "tenc":
				if len(body) >= 8 {
					t.tencFound = true
					t.ivSize = int(body[7])
					// version 0: [4]reserved [5]pattern [6]isProtected
					// [7]ivSize [8:24]KID [24]constIVSize [25:]constIV
					if t.ivSize == 0 && body[6] != 0 && len(body) >= 25 {
						n := int(body[24])
						if 25+n <= len(body) {
							t.constIV = append([]byte(nil), body[25:25+n]...)
						}
					}
				}
			case "frma":
				if len(body) >= 4 {
					t.codec = string(body[:4])
				}
			case "enca", "mp4a", "Opus", "alac", "ac-3", "ec-3":
				if t.codec == "" {
					t.codec = typ
				}
			case "dOps":
				t.dops = append([]byte(nil), body...)
			case "esds":
				if len(body) >= 4 {
					if asc := parseESDSAsc(body[4:]); len(asc) > 0 {
						t.asc = asc
					}
				}
			case "stts":
				n := int(u32(body[4:]))
				if len(body) < 8+n*8 {
					return
				}
				for i := 0; i < n; i++ {
					cnt := u32(body[8+i*8:])
					d := u32(body[12+i*8:])
					for j := uint32(0); j < cnt; j++ {
						t.stts = append(t.stts, d)
					}
				}
			case "mdhd":
				if len(body) >= 20 {
					t.timescale = u32(body[12:])
				}
			}
			if typ == "stsd" && len(body) > 8 {
				rec(body[8:], depth+1)
				return
			}
			if (typ == "enca" || typ == "mp4a") && len(body) > 28 {
				if t.channels == 0 {
					t.channels = binary.BigEndian.Uint16(body[16:18])
				}
				if t.sampleRate == 0 {
					t.sampleRate = u32(body[24:28]) >> 16
				}
				rec(body[28:], depth+1)
				return
			}
			if containers[typ] {
				rec(body, depth+1)
			}
		})
	}
	rec(data, 0)
	if len(t.sizes) == 0 {
		return nil, errors.New("音频里没有样本表")
	}
	if len(t.senc) >= 8 {
		if err := parseSenc(t); err != nil {
			return nil, err
		}
	}
	if len(t.ivs) > 0 && len(t.ivs) != len(t.sizes) {
		return nil, fmt.Errorf("IV 数量与样本数不一致：%d vs %d", len(t.ivs), len(t.sizes))
	}
	if len(t.ivs) == 0 && len(t.constIV) == 0 {
		return nil, fmt.Errorf("音频缺少解密 IV（senc=%d tenc=%v ivSize=%d）", len(t.senc), t.tencFound, t.ivSize)
	}
	if len(t.chunks) == 0 || len(t.stsc) == 0 {
		return nil, errors.New("音频缺少 chunk 映射")
	}
	return t, nil
}

func parseDescriptorSize(b []byte) (int, int, bool) {
	size := 0
	for i := 0; i < 4 && i < len(b); i++ {
		size = (size << 7) | int(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			return size, i + 1, true
		}
	}
	return 0, 0, false
}

func parseESDSAsc(b []byte) []byte {
	for off := 0; off+2 <= len(b); {
		tag := b[off]
		off++
		size, n, ok := parseDescriptorSize(b[off:])
		if !ok {
			return nil
		}
		off += n
		if off+size > len(b) {
			return nil
		}
		payload := b[off : off+size]
		switch tag {
		case 0x05:
			return append([]byte(nil), payload...)
		case 0x03:
			if len(payload) < 3 {
				return nil
			}
			pos := 3
			flags := payload[2]
			if flags&0x80 != 0 {
				pos += 2
			}
			if flags&0x40 != 0 && pos < len(payload) {
				pos += 1 + int(payload[pos])
			}
			if flags&0x20 != 0 {
				pos += 2
			}
			if pos < len(payload) {
				if asc := parseESDSAsc(payload[pos:]); len(asc) > 0 {
					return asc
				}
			}
		case 0x04:
			if len(payload) >= 13 {
				if asc := parseESDSAsc(payload[13:]); len(asc) > 0 {
					return asc
				}
			}
		}
		off += size
	}
	return nil
}

// parseSenc 按 tenc 里的 iv_size 解析 senc。没找到 tenc 时按历史行为用 8 字节。
// 兼容 senc 带 subsample 的情况（音频一般没有，但 flags 里可能标了）。
func parseSenc(t *track) error {
	b := t.senc
	n := int(u32(b[4:]))
	if n < 0 {
		return errors.New("senc 样本数不合法")
	}
	flags := uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	ivSize := t.ivSize
	if !t.tencFound {
		ivSize = 8
	}
	off := 8
	ivs := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		if ivSize > 0 {
			if off+ivSize > len(b) {
				return fmt.Errorf("senc 第 %d 个 IV 越界", i)
			}
			ivs = append(ivs, append([]byte(nil), b[off:off+ivSize]...))
			off += ivSize
		}
		if flags&0x2 != 0 {
			if off+2 > len(b) {
				return fmt.Errorf("senc 第 %d 个 subsample 越界", i)
			}
			c := int(binary.BigEndian.Uint16(b[off:]))
			off += 2 + 6*c
			if off > len(b) {
				return fmt.Errorf("senc 第 %d 个 subsample 表越界", i)
			}
		}
	}
	t.ivs = ivs
	return nil
}

// sampleOffsets 按 stsc/stco 算出每个样本在文件里的绝对偏移。
func sampleOffsets(t *track) []uint64 {
	n := len(t.sizes)
	offs := make([]uint64, n)
	si := 0
	for ci := 0; ci < len(t.chunks); ci++ {
		spc := uint32(0)
		for _, e := range t.stsc {
			if uint32(ci+1) >= e.first {
				spc = e.spc
			}
		}
		var intra uint64
		for j := uint32(0); j < spc && si < n; j++ {
			offs[si] = t.chunks[ci] + intra
			intra += uint64(t.sizes[si])
			si++
		}
	}
	return offs
}

var oggCRCTable = func() [256]uint32 {
	var tb [256]uint32
	for i := 0; i < 256; i++ {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if r&0x80000000 != 0 {
				r = (r << 1) ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		tb[i] = r
	}
	return tb
}()

func crc32ogg(b []byte) uint32 {
	var c uint32
	for _, x := range b {
		c = (c << 8) ^ oggCRCTable[byte(c>>24)^x]
	}
	return c
}

// page 组一个 Ogg 页。packets 里每个是独立包（一个包一个 lacing 序列）。
func page(serial, seq uint32, granule uint64, hdrType byte, packets ...[]byte) []byte {
	hdr := make([]byte, 0, 64)
	hdr = append(hdr, 'O', 'g', 'g', 'S')
	hdr = append(hdr, 0, hdrType)
	var g [8]byte
	binary.LittleEndian.PutUint64(g[:], granule)
	hdr = append(hdr, g[:]...)
	var s [4]byte
	binary.LittleEndian.PutUint32(s[:], serial)
	hdr = append(hdr, s[:]...)
	binary.LittleEndian.PutUint32(s[:], seq)
	hdr = append(hdr, s[:]...)
	hdr = append(hdr, 0, 0, 0, 0) // CRC 占位
	var lacing []byte
	var payload []byte
	for _, p := range packets {
		n := len(p)
		for n >= 255 {
			lacing = append(lacing, 255)
			n -= 255
		}
		lacing = append(lacing, byte(n))
		payload = append(payload, p...)
	}
	hdr = append(hdr, byte(len(lacing)))
	hdr = append(hdr, lacing...)
	out := append(hdr, payload...)
	binary.LittleEndian.PutUint32(out[22:26], crc32ogg(out))
	return out
}

// opusHead 从 dOps 生成 Ogg 的 OpusHead（dOps 是大端，OpusHead 要求小端）。
func opusHead(dops []byte) []byte {
	ch := byte(1)
	preskip := uint16(312)
	rate := uint32(48000)
	gain := uint16(0)
	mapping := byte(0)
	if len(dops) >= 11 {
		ch = dops[1]
		preskip = binary.BigEndian.Uint16(dops[2:])
		rate = binary.BigEndian.Uint32(dops[4:])
		gain = binary.BigEndian.Uint16(dops[8:])
		mapping = dops[10]
	}
	h := []byte("OpusHead")
	h = append(h, 1, ch)
	var b2 [2]byte
	binary.LittleEndian.PutUint16(b2[:], preskip)
	h = append(h, b2[:]...)
	var b4 [4]byte
	binary.LittleEndian.PutUint32(b4[:], rate)
	h = append(h, b4[:]...)
	binary.LittleEndian.PutUint16(b2[:], gain)
	h = append(h, b2[:]...)
	h = append(h, mapping)
	return h
}

func opusTags(vendor string) []byte {
	h := []byte("OpusTags")
	var b4 [4]byte
	binary.LittleEndian.PutUint32(b4[:], uint32(len(vendor)))
	h = append(h, b4[:]...)
	h = append(h, []byte(vendor)...)
	binary.LittleEndian.PutUint32(b4[:], 0)
	h = append(h, b4[:]...)
	return h
}

// Convert 把番茄的 CENC 密文 MP4 解密并重封装成 Ogg Opus，返回完整 ogg 字节。
// key 是 16 字节 AES-128 密钥。onProgress 可为 nil，按已处理样本数回调。
func Convert(src []byte, key []byte, onProgress func(done, total int)) ([]byte, error) {
	if len(key) != 16 {
		return nil, fmt.Errorf("音频密钥长度不对：%d", len(key))
	}
	t, err := parseTrack(src)
	if err != nil {
		return nil, err
	}
	codec := t.codec
	if codec == "" {
		codec = "unknown"
	}
	if !strings.EqualFold(codec, "Opus") || len(t.dops) == 0 {
		return nil, fmt.Errorf("%w（%s）", ErrNotOpus, codec)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	offs := sampleOffsets(t)
	n := len(t.sizes)
	if len(offs) != n {
		return nil, errors.New("样本偏移表不完整")
	}

	out := make([]byte, 0, len(src)+65536)
	serial := uint32(0x5e3210a7)
	seq := uint32(0)
	out = append(out, page(serial, seq, 0, 2, opusHead(t.dops))...)
	seq++
	out = append(out, page(serial, seq, 0, 0, opusTags("fanqie-go"))...)
	seq++

	var granule uint64
	written := 0
	for i := 0; i < n; i++ {
		end := offs[i] + uint64(t.sizes[i])
		if end > uint64(len(src)) {
			return nil, fmt.Errorf("第 %d 个样本越界", i)
		}
		ct := src[offs[i]:end]
		iv := make([]byte, 16)
		if len(t.ivs) > 0 {
			copy(iv, t.ivs[i])
		} else {
			copy(iv, t.constIV)
		}
		plain := make([]byte, len(ct))
		cipher.NewCTR(block, iv).XORKeyStream(plain, ct)
		dur := uint32(960)
		if i < len(t.stts) {
			dur = t.stts[i]
		}
		granule += uint64(dur)
		last := i == n-1
		var ht byte
		if last {
			ht = 4
		}
		out = append(out, page(serial, seq, granule, ht, plain)...)
		seq++
		written++
		// 每 32 帧回调一次，足够让进度条平滑，又不至于每帧都抢锁
		if onProgress != nil && ((i+1)%32 == 0 || last) {
			onProgress(i+1, n)
		}
	}
	if written == 0 {
		return nil, errors.New("没有解出任何音频帧")
	}
	return out, nil
}

var aacFreqRates = []uint32{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350,
}

func parseAACConfig(asc []byte) (uint32, uint16) {
	if len(asc) < 2 {
		return 0, 0
	}
	freqIdx := int((asc[0]&0x07)<<1 | asc[1]>>7)
	channels := uint16((asc[1] >> 3) & 0x0f)
	if freqIdx >= 0 && freqIdx < len(aacFreqRates) {
		return aacFreqRates[freqIdx], channels
	}
	return 0, channels
}

func makeAACConfig(sampleRate uint32, channels uint16) []byte {
	freqIdx := 4
	bestDiff := ^uint32(0)
	for i, rate := range aacFreqRates {
		diff := uint32(0)
		if sampleRate > rate {
			diff = sampleRate - rate
		} else {
			diff = rate - sampleRate
		}
		if diff < bestDiff {
			bestDiff = diff
			freqIdx = i
		}
	}
	if channels == 0 || channels > 7 {
		channels = 2
	}
	return []byte{
		byte(2<<3) | byte(freqIdx>>1),
		byte(freqIdx&1)<<7 | byte(channels)<<3,
	}
}

func m4U16(v uint16) []byte {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return b[:]
}

func m4U32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func m4Box(typ string, parts ...[]byte) []byte {
	body := make([]byte, 0, 64)
	for _, part := range parts {
		body = append(body, part...)
	}
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out, uint32(8+len(body)))
	copy(out[4:8], typ)
	return append(out, body...)
}

func m4FullBox(typ string, version byte, flags uint32, parts ...[]byte) []byte {
	head := []byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}
	return m4Box(typ, append([][]byte{head}, parts...)...)
}

func m4DescriptorSize(n int) []byte {
	switch {
	case n < 0x80:
		return []byte{byte(n)}
	case n < 0x4000:
		return []byte{byte(0x80 | n>>7), byte(n & 0x7f)}
	case n < 0x200000:
		return []byte{byte(0x80 | n>>14), byte(0x80 | n>>7&0x7f), byte(n & 0x7f)}
	default:
		return []byte{
			byte(0x80 | n>>21&0x7f),
			byte(0x80 | n>>14&0x7f),
			byte(0x80 | n>>7&0x7f),
			byte(n & 0x7f),
		}
	}
}

func m4Descriptor(tag byte, payload []byte) []byte {
	out := []byte{tag}
	out = append(out, m4DescriptorSize(len(payload))...)
	return append(out, payload...)
}

func m4ESDS(asc []byte) []byte {
	dsi := m4Descriptor(0x05, asc)
	dcdPayload := []byte{0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	dcdPayload = append(dcdPayload, dsi...)
	dcd := m4Descriptor(0x04, dcdPayload)
	sl := []byte{0x06, 0x01, 0x02}
	esPayload := append([]byte{0, 0, 0}, dcd...)
	esPayload = append(esPayload, sl...)
	return m4FullBox("esds", 0, 0, m4Descriptor(0x03, esPayload))
}

func putM4Matrix(dst []byte) {
	matrix := [9]uint32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000}
	for i, v := range matrix {
		binary.BigEndian.PutUint32(dst[i*4:], v)
	}
}

func m4Moov(
	timescale uint32,
	duration uint64,
	sampleRate uint32,
	channels uint16,
	asc []byte,
	sizes []uint32,
	deltas []uint32,
	chunkOffset uint32,
) []byte {
	if duration > 0xffffffff {
		duration = 0xffffffff
	}
	dur32 := uint32(duration)

	mvhdPayload := make([]byte, 96)
	binary.BigEndian.PutUint32(mvhdPayload[8:], timescale)
	binary.BigEndian.PutUint32(mvhdPayload[12:], dur32)
	binary.BigEndian.PutUint32(mvhdPayload[16:], 0x00010000)
	binary.BigEndian.PutUint16(mvhdPayload[20:], 0x0100)
	putM4Matrix(mvhdPayload[32:])
	binary.BigEndian.PutUint32(mvhdPayload[92:], 2)
	mvhd := m4FullBox("mvhd", 0, 0, mvhdPayload)

	tkhdPayload := make([]byte, 80)
	binary.BigEndian.PutUint32(tkhdPayload[8:], 1)
	binary.BigEndian.PutUint32(tkhdPayload[16:], dur32)
	binary.BigEndian.PutUint16(tkhdPayload[32:], 0x0100)
	putM4Matrix(tkhdPayload[36:])
	tkhd := m4FullBox("tkhd", 0, 7, tkhdPayload)

	mdhdPayload := make([]byte, 20)
	binary.BigEndian.PutUint32(mdhdPayload[8:], timescale)
	binary.BigEndian.PutUint32(mdhdPayload[12:], dur32)
	binary.BigEndian.PutUint16(mdhdPayload[16:], 0x55c4)
	mdhd := m4FullBox("mdhd", 0, 0, mdhdPayload)

	hdlr := m4FullBox("hdlr", 0, 0, m4U32(0), []byte("soun"), make([]byte, 12), []byte("SoundHandler\x00"))
	smhd := m4FullBox("smhd", 0, 0, make([]byte, 4))
	url := m4FullBox("url ", 0, 1)
	dref := m4FullBox("dref", 0, 0, m4U32(1), url)
	dinf := m4Box("dinf", dref)

	sampleEntry := make([]byte, 28)
	binary.BigEndian.PutUint16(sampleEntry[6:], 1)
	binary.BigEndian.PutUint16(sampleEntry[16:], channels)
	binary.BigEndian.PutUint16(sampleEntry[18:], 16)
	binary.BigEndian.PutUint32(sampleEntry[24:], sampleRate<<16)
	mp4a := m4Box("mp4a", sampleEntry, m4ESDS(asc))
	stsd := m4FullBox("stsd", 0, 0, m4U32(1), mp4a)

	type run struct {
		count uint32
		delta uint32
	}
	runs := make([]run, 0, 4)
	for _, delta := range deltas {
		if len(runs) > 0 && runs[len(runs)-1].delta == delta {
			runs[len(runs)-1].count++
		} else {
			runs = append(runs, run{count: 1, delta: delta})
		}
	}
	sttsParts := [][]byte{m4U32(uint32(len(runs)))}
	for _, r := range runs {
		sttsParts = append(sttsParts, m4U32(r.count), m4U32(r.delta))
	}
	stts := m4FullBox("stts", 0, 0, sttsParts...)
	stsc := m4FullBox("stsc", 0, 0, m4U32(1), m4U32(1), m4U32(uint32(len(sizes))), m4U32(1))
	stszParts := [][]byte{m4U32(0), m4U32(uint32(len(sizes)))}
	for _, size := range sizes {
		stszParts = append(stszParts, m4U32(size))
	}
	stsz := m4FullBox("stsz", 0, 0, stszParts...)
	stco := m4FullBox("stco", 0, 0, m4U32(1), m4U32(chunkOffset))
	stbl := m4Box("stbl", stsd, stts, stsc, stsz, stco)
	minf := m4Box("minf", smhd, dinf, stbl)
	mdia := m4Box("mdia", mdhd, hdlr, minf)
	trak := m4Box("trak", tkhd, mdia)
	return m4Box("moov", mvhd, trak)
}

// ConvertAAC 把番茄 AAC CENC 密文 MP4 解密并重封装为普通 M4A。
func ConvertAAC(src []byte, key []byte, onProgress func(done, total int)) ([]byte, error) {
	if len(key) != 16 {
		return nil, fmt.Errorf("音频密钥长度不对：%d", len(key))
	}
	t, err := parseTrack(src)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(t.codec, "mp4a") {
		return nil, fmt.Errorf("音频不是 AAC 编码（%s）", t.codec)
	}
	sampleRate := t.sampleRate
	channels := t.channels
	asc := append([]byte(nil), t.asc...)
	if len(asc) >= 2 {
		parsedRate, parsedChannels := parseAACConfig(asc)
		if sampleRate == 0 {
			sampleRate = parsedRate
		}
		if channels == 0 {
			channels = parsedChannels
		}
	} else {
		if sampleRate == 0 {
			sampleRate = t.timescale
		}
		if sampleRate == 0 {
			sampleRate = 48000
		}
		if channels == 0 {
			channels = 2
		}
		asc = makeAACConfig(sampleRate, channels)
	}
	if channels == 0 {
		channels = 2
	}
	if sampleRate == 0 {
		sampleRate = 48000
	}
	timescale := t.timescale
	if timescale == 0 {
		timescale = sampleRate
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	offs := sampleOffsets(t)
	n := len(t.sizes)
	if len(offs) != n {
		return nil, errors.New("样本偏移表不完整")
	}
	sizes := append([]uint32(nil), t.sizes...)
	deltas := make([]uint32, n)
	var duration uint64
	for i := 0; i < n; i++ {
		delta := uint32(1024)
		if i < len(t.stts) && t.stts[i] > 0 {
			delta = t.stts[i]
		}
		deltas[i] = delta
		duration += uint64(delta)
	}

	plain := make([]byte, 0, len(src))
	for i := 0; i < n; i++ {
		end := offs[i] + uint64(t.sizes[i])
		if end > uint64(len(src)) {
			return nil, fmt.Errorf("第 %d 个样本越界", i)
		}
		ct := src[offs[i]:end]
		iv := make([]byte, 16)
		if len(t.ivs) > 0 {
			copy(iv, t.ivs[i])
		} else {
			copy(iv, t.constIV)
		}
		frame := make([]byte, len(ct))
		cipher.NewCTR(block, iv).XORKeyStream(frame, ct)
		plain = append(plain, frame...)
		if onProgress != nil && ((i+1)%256 == 0 || i == n-1) {
			onProgress(i+1, n)
		}
	}
	if len(plain) == 0 {
		return nil, errors.New("没有解出任何音频帧")
	}

	ftyp := m4Box("ftyp", []byte("M4A "), m4U32(0), []byte("M4A "), []byte("mp42"), []byte("isom"))
	moov0 := m4Moov(timescale, duration, sampleRate, channels, asc, sizes, deltas, 0)
	offset := uint32(len(ftyp) + len(moov0) + 8)
	moov := m4Moov(timescale, duration, sampleRate, channels, asc, sizes, deltas, offset)
	mdat := m4Box("mdat", plain)
	out := make([]byte, 0, len(ftyp)+len(moov)+len(mdat))
	out = append(out, ftyp...)
	out = append(out, moov...)
	out = append(out, mdat...)
	return out, nil
}
