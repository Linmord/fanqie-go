// Package audioogg 把番茄听书的 CENC 密文 MP4 解密并重封装成 Ogg Opus。
//
// 听书音频是 MP4 容器 + Opus 音轨 + CENC-AES-CTR 加密（ivsize=8，senc 里每样本
// 8 字节 IV，无 subsample）。浏览器对「MP4 里的 Opus」支持不稳，但 Ogg Opus
// 是 WebView2/Chromium 原生支持的，所以这里只做解密 + 重封装，不转码——
// 整条路纯 Go，不依赖 ffmpeg。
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
// 调用方应改走 ffmpeg 解密转码，而不是把 AAC 帧硬封成 Ogg Opus。
var ErrNotOpus = errors.New("音频不是 Opus 编码")

type stscEntry struct{ first, spc, desc uint32 }

type track struct {
	sizes     []uint32
	chunks    []uint64
	stsc      []stscEntry
	ivs       [][]byte
	ivSize    int
	senc      []byte
	tencFound bool
	constIV   []byte
	codec     string
	dops      []byte
	stts      []uint32
	timescale uint32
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
			if typ == "enca" && len(body) > 28 {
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
