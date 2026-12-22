package dramavid

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// CENC（cenc 方案，AES-128-CTR）加密 MP4 的按区间解密。
//
// 只读 moov：记下每个加密样本在文件里的位置、IV 和子样本划分，之后对任意字节区间
// 就地解密；同时把样本描述里的 encv/enca 改回原始编码，sinf、senc、saio、saiz
// 改名为 free。所有改写都是等长的，mdat 偏移不变，所以按区间取回并解完就是一份
// 可以直接交给 <video> 的明文 MP4。

type cencAtom struct {
	kind [4]byte
	at   int
	body int
	end  int
}

type cencPatch struct {
	at   uint64
	kind [4]byte
}

type cencPart struct {
	clear     uint64
	protected uint64
}

type cencSample struct {
	offset uint64
	size   uint64
	iv     [16]byte
	parts  []cencPart
}

// CENCPlan 是一个 MP4 的 CENC 解密计划。
type CENCPlan struct {
	patches    []cencPatch
	samples    []cencSample
	videoCodec [4]byte
	hasVideo   bool
}

// Encrypted 表示这个文件里是否有需要解密的样本。
func (p *CENCPlan) Encrypted() bool {
	return p != nil && len(p.samples) > 0
}

// VideoCodec 返回加密视频轨在 frma 里记录的原始编码（如 hvc1 / avc1）。
func (p *CENCPlan) VideoCodec() string {
	if p == nil || !p.hasVideo {
		return ""
	}
	return strings.TrimRight(string(p.videoCodec[:]), "\x00")
}

func cencU16(b []byte, at int) (uint64, error) {
	if at < 0 || at+2 > len(b) {
		return 0, errors.New("MP4 结构被截断")
	}
	return uint64(binary.BigEndian.Uint16(b[at : at+2])), nil
}

func cencU32(b []byte, at int) (uint64, error) {
	if at < 0 || at+4 > len(b) {
		return 0, errors.New("MP4 结构被截断")
	}
	return uint64(binary.BigEndian.Uint32(b[at : at+4])), nil
}

func cencU64(b []byte, at int) (uint64, error) {
	hi, err := cencU32(b, at)
	if err != nil {
		return 0, err
	}
	lo, err := cencU32(b, at+4)
	if err != nil {
		return 0, err
	}
	return hi<<32 | lo, nil
}

func cencHeader(b []byte, at int, limit uint64) (kind [4]byte, hdr, size uint64, err error) {
	if at < 0 || at+8 > len(b) {
		return kind, 0, 0, errors.New("MP4 结构被截断")
	}
	size32, _ := cencU32(b, at)
	copy(kind[:], b[at+4:at+8])
	switch size32 {
	case 0:
		hdr, size = 8, limit
	case 1:
		if at+16 > len(b) {
			return kind, 0, 0, errors.New("MP4 结构被截断")
		}
		hdr = 16
		size, err = cencU64(b, at+8)
		if err != nil {
			return kind, 0, 0, err
		}
	default:
		hdr, size = 8, size32
	}
	if size < hdr || size > limit {
		return kind, 0, 0, errors.New("MP4 盒子长度无效")
	}
	return kind, hdr, size, nil
}

func cencAtoms(b []byte, start, end int) ([]cencAtom, error) {
	if start < 0 || end > len(b) || start > end {
		return nil, errors.New("MP4 盒子越界")
	}
	out := make([]cencAtom, 0, 8)
	for at := start; at+8 <= end; {
		kind, hdr, size, err := cencHeader(b, at, uint64(end-at))
		if err != nil {
			return nil, err
		}
		out = append(out, cencAtom{
			kind: kind,
			at:   at + 4,
			body: at + int(hdr),
			end:  at + int(size),
		})
		at += int(size)
	}
	return out, nil
}

func cencChild(list []cencAtom, kind [4]byte) (cencAtom, bool) {
	for _, a := range list {
		if a.kind == kind {
			return a, true
		}
	}
	return cencAtom{}, false
}

func cencDescend(b []byte, parent cencAtom, path ...[4]byte) (cencAtom, bool, error) {
	cur := parent
	for _, want := range path {
		list, err := cencAtoms(b, cur.body, cur.end)
		if err != nil {
			return cencAtom{}, false, err
		}
		next, ok := cencChild(list, want)
		if !ok {
			return cencAtom{}, false, nil
		}
		cur = next
	}
	return cur, true, nil
}

// ParseCENCPlan 解析完整的 moov 盒子；base 是它在整个文件里的起始偏移。
func ParseCENCPlan(moov []byte, base uint64) (*CENCPlan, error) {
	kind, hdr, size, err := cencHeader(moov, 0, uint64(len(moov)))
	if err != nil {
		return nil, err
	}
	if kind != [4]byte{'m', 'o', 'o', 'v'} || int(size) != len(moov) {
		return nil, errors.New("不是完整的 moov 盒子")
	}
	root := cencAtom{kind: kind, at: 4, body: int(hdr), end: len(moov)}
	plan := &CENCPlan{}
	abs := func(i int) uint64 { return base + uint64(i) }
	traks, err := cencAtoms(moov, root.body, root.end)
	if err != nil {
		return nil, err
	}
	for _, trak := range traks {
		if trak.kind != [4]byte{'t', 'r', 'a', 'k'} {
			continue
		}
		stbl, ok, err := cencDescend(moov, trak, [4]byte{'m', 'd', 'i', 'a'}, [4]byte{'m', 'i', 'n', 'f'}, [4]byte{'s', 't', 'b', 'l'})
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		boxes, err := cencAtoms(moov, stbl.body, stbl.end)
		if err != nil {
			return nil, err
		}
		stsd, ok := cencChild(boxes, [4]byte{'s', 't', 's', 'd'})
		if !ok {
			return nil, errors.New("缺少 stsd")
		}
		entryAt := stsd.body + 8
		entryKind, _, entrySize, err := cencHeader(moov, entryAt, uint64(stsd.end-entryAt))
		if err != nil {
			return nil, err
		}
		var childrenAt int
		isVideo := false
		switch entryKind {
		case [4]byte{'e', 'n', 'c', 'v'}:
			childrenAt = entryAt + 8 + 78
			isVideo = true
		case [4]byte{'e', 'n', 'c', 'a'}:
			version, err := cencU16(moov, entryAt+16)
			if err != nil {
				return nil, err
			}
			extra := 0
			if version == 1 {
				extra = 16
			} else if version == 2 {
				extra = 36
			}
			childrenAt = entryAt + 8 + 28 + extra
		default:
			continue
		}
		entryEnd := entryAt + int(entrySize)
		if childrenAt < 0 || childrenAt > entryEnd {
			return nil, errors.New("样本描述越界")
		}
		kids, err := cencAtoms(moov, childrenAt, entryEnd)
		if err != nil {
			return nil, err
		}
		sinf, ok := cencChild(kids, [4]byte{'s', 'i', 'n', 'f'})
		if !ok {
			return nil, errors.New("加密轨道缺少 sinf")
		}
		sinfKids, err := cencAtoms(moov, sinf.body, sinf.end)
		if err != nil {
			return nil, err
		}
		frma, ok := cencChild(sinfKids, [4]byte{'f', 'r', 'm', 'a'})
		if !ok || frma.body+4 > frma.end {
			return nil, errors.New("加密轨道缺少 frma")
		}
		schm, ok := cencChild(sinfKids, [4]byte{'s', 'c', 'h', 'm'})
		if !ok || schm.body+8 > schm.end {
			return nil, errors.New("加密轨道缺少 schm")
		}
		if string(moov[schm.body+4:schm.body+8]) != "cenc" {
			return nil, errors.New("只支持 cenc 加密方案")
		}
		tenc, ok, err := cencDescend(moov, sinf, [4]byte{'s', 'c', 'h', 'i'}, [4]byte{'t', 'e', 'n', 'c'})
		if err != nil {
			return nil, err
		}
		if !ok || tenc.body+8 > tenc.end {
			return nil, errors.New("加密轨道缺少 tenc")
		}
		ivSize := int(moov[tenc.body+7])
		if ivSize != 8 && ivSize != 16 {
			return nil, fmt.Errorf("不支持的 IV 长度 %d", ivSize)
		}
		var original [4]byte
		copy(original[:], moov[frma.body:frma.body+4])
		if isVideo {
			plan.videoCodec = original
			plan.hasVideo = true
		}
		plan.patches = append(plan.patches,
			cencPatch{at: abs(entryAt + 4), kind: original},
			cencPatch{at: abs(sinf.at), kind: [4]byte{'f', 'r', 'e', 'e'}},
		)
		offsets, err := cencSampleOffsets(moov, boxes)
		if err != nil {
			return nil, err
		}
		senc, ok := cencChild(boxes, [4]byte{'s', 'e', 'n', 'c'})
		if !ok {
			return nil, errors.New("加密轨道缺少 senc（不支持分片 MP4）")
		}
		for _, kind := range [][4]byte{
			{'s', 'e', 'n', 'c'},
			{'s', 'a', 'i', 'o'},
			{'s', 'a', 'i', 'z'},
		} {
			if a, ok := cencChild(boxes, kind); ok {
				plan.patches = append(plan.patches, cencPatch{at: abs(a.at), kind: [4]byte{'f', 'r', 'e', 'e'}})
			}
		}
		flags, err := cencU32(moov, senc.body)
		if err != nil {
			return nil, err
		}
		count, err := cencU32(moov, senc.body+4)
		if err != nil {
			return nil, err
		}
		if int(count) != len(offsets) {
			return nil, errors.New("senc 与样本表的样本数不一致")
		}
		pos := senc.body + 8
		for _, off := range offsets {
			if pos+ivSize > senc.end {
				return nil, errors.New("senc 被截断")
			}
			var iv [16]byte
			copy(iv[:ivSize], moov[pos:pos+ivSize])
			pos += ivSize
			var parts []cencPart
			if flags&2 != 0 {
				n, err := cencU16(moov, pos)
				if err != nil {
					return nil, err
				}
				pos += 2
				parts = make([]cencPart, 0, int(n))
				for i := 0; i < int(n); i++ {
					clear, err := cencU16(moov, pos)
					if err != nil {
						return nil, err
					}
					protected, err := cencU32(moov, pos+2)
					if err != nil {
						return nil, err
					}
					pos += 6
					parts = append(parts, cencPart{clear: clear, protected: protected})
				}
			}
			plan.samples = append(plan.samples, cencSample{
				offset: off.at,
				size:   off.size,
				iv:     iv,
				parts:  parts,
			})
		}
	}
	sort.Slice(plan.samples, func(i, j int) bool { return plan.samples[i].offset < plan.samples[j].offset })
	return plan, nil
}

type cencOffset struct {
	at   uint64
	size uint64
}

func cencSampleOffsets(b []byte, boxes []cencAtom) ([]cencOffset, error) {
	stsz, ok := cencChild(boxes, [4]byte{'s', 't', 's', 'z'})
	if !ok {
		return nil, errors.New("缺少 stsz")
	}
	fixed, err := cencU32(b, stsz.body+4)
	if err != nil {
		return nil, err
	}
	count, err := cencU32(b, stsz.body+8)
	if err != nil {
		return nil, err
	}
	sizeOf := func(i int) (uint64, error) {
		if fixed != 0 {
			return fixed, nil
		}
		return cencU32(b, stsz.body+12+i*4)
	}
	var chunks []uint64
	if stco, ok := cencChild(boxes, [4]byte{'s', 't', 'c', 'o'}); ok {
		n, err := cencU32(b, stco.body+4)
		if err != nil {
			return nil, err
		}
		chunks = make([]uint64, 0, int(n))
		for i := 0; i < int(n); i++ {
			v, err := cencU32(b, stco.body+8+i*4)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, v)
		}
	} else if co64, ok := cencChild(boxes, [4]byte{'c', 'o', '6', '4'}); ok {
		n, err := cencU32(b, co64.body+4)
		if err != nil {
			return nil, err
		}
		chunks = make([]uint64, 0, int(n))
		for i := 0; i < int(n); i++ {
			v, err := cencU64(b, co64.body+8+i*8)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, v)
		}
	} else {
		return nil, errors.New("缺少 stco/co64")
	}
	stsc, ok := cencChild(boxes, [4]byte{'s', 't', 's', 'c'})
	if !ok {
		return nil, errors.New("缺少 stsc")
	}
	runsCount, err := cencU32(b, stsc.body+4)
	if err != nil {
		return nil, err
	}
	type run struct {
		first, perChunk uint64
	}
	runs := make([]run, 0, int(runsCount))
	for i := 0; i < int(runsCount); i++ {
		first, err := cencU32(b, stsc.body+8+i*12)
		if err != nil {
			return nil, err
		}
		per, err := cencU32(b, stsc.body+12+i*12)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run{first: first, perChunk: per})
	}
	out := make([]cencOffset, 0, int(count))
	for c, chunkOffset := range chunks {
		perChunk := uint64(0)
		for _, r := range runs {
			if r.first <= uint64(c)+1 {
				perChunk = r.perChunk
			} else {
				break
			}
		}
		at := chunkOffset
		for i := uint64(0); i < perChunk; i++ {
			if len(out) == int(count) {
				break
			}
			size, err := sizeOf(len(out))
			if err != nil {
				return nil, err
			}
			out = append(out, cencOffset{at: at, size: size})
			at += size
		}
	}
	if len(out) != int(count) {
		return nil, errors.New("样本表不完整")
	}
	return out, nil
}

func cencAddCounter(base [16]byte, blocks uint64) [16]byte {
	out := base
	lo := binary.BigEndian.Uint64(base[8:])
	sum := lo + blocks
	binary.BigEndian.PutUint64(out[8:], sum)
	if sum < lo {
		hi := binary.BigEndian.Uint64(base[:8])
		binary.BigEndian.PutUint64(out[:8], hi+1)
	}
	return out
}

func cencXorCTR(block cipher.Block, iv [16]byte, byteOffset uint64, data []byte) {
	if len(data) == 0 {
		return
	}
	counter := cencAddCounter(iv, byteOffset/16)
	stream := cipher.NewCTR(block, counter[:])
	if skip := int(byteOffset % 16); skip > 0 {
		var discard [16]byte
		stream.XORKeyStream(discard[:skip], discard[:skip])
	}
	stream.XORKeyStream(data, data)
}

// Apply 把从文件 start 偏移取回的 buf 就地改成明文，并改写盒子类型。
func (p *CENCPlan) Apply(key []byte, start uint64, buf []byte) error {
	if len(key) != 16 {
		return errors.New("内容密钥长度不对")
	}
	if p == nil || len(buf) == 0 {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	end := start + uint64(len(buf))
	for _, patch := range p.patches {
		for i := 0; i < 4; i++ {
			pos := patch.at + uint64(i)
			if pos >= start && pos < end {
				buf[pos-start] = patch.kind[i]
			}
		}
	}
	first := sort.Search(len(p.samples), func(i int) bool {
		return p.samples[i].offset+p.samples[i].size > start
	})
	for _, s := range p.samples[first:] {
		if s.offset >= end {
			break
		}
		if len(s.parts) == 0 {
			lo := s.offset
			if lo < start {
				lo = start
			}
			hi := s.offset + s.size
			if hi > end {
				hi = end
			}
			if lo < hi {
				cencXorCTR(block, s.iv, lo-s.offset, buf[lo-start:hi-start])
			}
			continue
		}
		pos := s.offset
		var ks uint64
		for _, part := range s.parts {
			pos += part.clear
			if part.protected > 0 {
				lo := pos
				if lo < start {
					lo = start
				}
				hi := pos + part.protected
				if hi > end {
					hi = end
				}
				if lo < hi {
					cencXorCTR(block, s.iv, ks+(lo-pos), buf[lo-start:hi-start])
				}
				ks += part.protected
				pos += part.protected
			}
		}
	}
	return nil
}
