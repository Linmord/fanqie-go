package dramavid

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
)

// VVC（bytevc2）片源本身是标准 H.266 码流，只是 MP4 里用了私有的样本条目名
// bvc2 和私有配置盒 bv2C；ffmpeg / VLC / mpv 这类标准解析器按标签找解码器时
// 会直接拒播。这里把解密后的 MP4 就地在原位置改写成标准 vvc1 / vvcC
// （盒子等长、样本偏移不变），再交给前端 libmedia WASM 解码器播放。

type vvcBox struct {
	kind     string
	at, body int
	end      int
}

func vvcBoxList(b []byte, start, end int) []vvcBox {
	var out []vvcBox
	for at := start; at+8 <= end; {
		size := int(binary.BigEndian.Uint32(b[at : at+4]))
		kind := string(b[at+4 : at+8])
		body := at + 8
		if size == 1 && at+16 <= end {
			size = int(binary.BigEndian.Uint64(b[at+8 : at+16]))
			body = at + 16
		}
		if size < 8 || at+size > end {
			break
		}
		out = append(out, vvcBox{kind: kind, at: at, body: body, end: at + size})
		at += size
	}
	return out
}

func vvcChild(b []byte, parent vvcBox, kind string) (vvcBox, bool) {
	for _, c := range vvcBoxList(b, parent.body, parent.end) {
		if c.kind == kind {
			return c, true
		}
	}
	return vvcBox{}, false
}

func vvcRBSPHead(nal []byte, n int) []byte {
	out := make([]byte, 0, n)
	for i := 2; i < len(nal) && len(out) < n; i++ {
		if nal[i] == 0 && i+2 < len(nal) && nal[i+1] == 0 && nal[i+2] == 3 {
			out = append(out, 0, 0)
			i += 2
		} else {
			out = append(out, nal[i])
		}
	}
	return out
}

func vvcParamSets(sample []byte) (vps, sps, pps []byte) {
	for p := 0; p+4 <= len(sample); {
		n := int(binary.BigEndian.Uint32(sample[p : p+4]))
		if n <= 0 || p+4+n > len(sample) {
			break
		}
		nal := sample[p+4 : p+4+n]
		if len(nal) >= 2 {
			switch (nal[1] >> 3) & 0x1f {
			case 14:
				if vps == nil {
					vps = nal
				}
			case 15:
				if sps == nil {
					sps = nal
				}
			case 16:
				if pps == nil {
					pps = nal
				}
			}
		}
		p += 4 + n
		if vps != nil && sps != nil && pps != nil {
			break
		}
	}
	return vps, sps, pps
}

// buildVvcConfigRecord 用关键帧里原样携带的 VPS/SPS/PPS 组一份完整标准
// VvcDecoderConfigurationRecord（ISO/IEC 14496-15，与 FFmpeg vvcc_write 一致）。
// 注意：vvcC 盒子的 4 字节 version/flags 由调用方补；本函数只返回记录本身。
// num_sub_profiles / max_picture_* / avg_frame_rate 这些固定字段不能省——
// 省略后 ffmpeg 可能宽容解析，但 libmedia 等严格解析器会读越界。
func buildVvcConfigRecord(vps, sps, pps []byte) []byte {
	if sps == nil || pps == nil {
		return nil
	}
	h := vvcRBSPHead(sps, 5)
	if len(h) < 2 {
		return nil
	}
	maxSubMinus1 := (h[1] >> 5) & 0x07
	chroma := (h[1] >> 3) & 0x03
	ptlPresent := h[1] & 0x01
	profile, tier, level, constraint := byte(1), byte(0), byte(105), byte(0)
	if ptlPresent == 1 && len(h) >= 5 {
		profile = (h[2] >> 1) & 0x7f
		tier = h[2] & 0x01
		level = h[3]
		constraint = h[4]
	}
	// 记录里的 num_sublayers 固定写 1：SPS 里的子层级信息（present flag / level）
	// 不展开到遥测字段，严格解析器按 1 读时无需额外的子层字节。
	_ = maxSubMinus1
	packed := uint16((1 << 4) | (0x01 << 2) | (chroma & 0x03))
	type nalArray struct {
		typ byte
		nal []byte
	}
	arrays := make([]nalArray, 0, 3)
	if vps != nil {
		arrays = append(arrays, nalArray{14, vps})
	}
	arrays = append(arrays, nalArray{15, sps}, nalArray{16, pps})
	out := []byte{
		0xff,                  // reserved(5)=11111 | lengthSizeMinusOne(2)=3 | ptl_present_flag(1)=1
		byte(packed >> 8),     // ols_idx(9)=0 的高位
		byte(packed),          // ols_idx 低位 | num_sublayers(3)=1 | constant_frame_rate(2)=1 | chroma(2)
		0x1f,                  // bit_depth_minus8(3)=0 | reserved(5)=11111
		0x01,                  // reserved(2)=00 | num_bytes_constraint_info(6)=1
		(profile << 1) | tier, // general_profile_idc(7) | general_tier_flag(1)
		level,                 // general_level_idc(8)
		constraint,            // frame_only(1) | multilayer(1) | general_constraint_info(6)
		0x00,                  // num_sub_profiles(8)=0
		0x00, 0x00,            // max_picture_width(16)
		0x00, 0x00, // max_picture_height(16)
		0x00, 0x00, // avg_frame_rate(16)
		byte(len(arrays)), // num_of_arrays(8)
	}
	for _, a := range arrays {
		out = append(out, 0x80|(a.typ&0x1f), 0, 1, byte(len(a.nal)>>8), byte(len(a.nal)))
		out = append(out, a.nal...)
	}
	return out
}

// NormalizeByteVc2File 就地把解密后 MP4 的 bvc2/bv2C 改写成标准 vvc1/vvcC。
// 返回 true 表示完成改写；不是 bvc2 片源（或已改写过）时返回 false, nil。
func NormalizeByteVc2File(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	size := st.Size()
	if size < 4096 {
		return false, nil
	}
	probeLen := int64(1 << 20)
	if probeLen > size {
		probeLen = size
	}
	probe := make([]byte, probeLen)
	if _, err := f.ReadAt(probe, 0); err != nil {
		return false, err
	}
	if !bytes.Contains(probe, []byte("bv2C")) {
		return false, nil
	}
	var moovAt int64 = -1
	var moovSize uint64
	var head [16]byte
	for at := int64(0); at < size; {
		n := int64(len(head))
		if rest := size - at; rest < n {
			n = rest
		}
		if _, err := f.ReadAt(head[:n], at); err != nil {
			return false, err
		}
		kind, hdr, boxSize, err := cencHeader(head[:n], 0, uint64(size-at))
		if err != nil {
			return false, err
		}
		if hdr == 0 || boxSize < hdr {
			return false, errors.New("MP4 盒子长度无效")
		}
		if kind == [4]byte{'m', 'o', 'o', 'v'} {
			if boxSize > 64<<20 {
				return false, errors.New("moov 过大")
			}
			moovAt, moovSize = at, boxSize
			break
		}
		at += int64(boxSize)
	}
	if moovAt < 0 {
		return false, nil
	}
	moov := make([]byte, int(moovSize))
	if _, err := f.ReadAt(moov, moovAt); err != nil {
		return false, err
	}
	root := vvcBox{kind: "moov", at: 0, body: 8, end: len(moov)}
	var entry, cfg, stbl vvcBox
	found := false
	for _, trak := range vvcBoxList(moov, root.body, root.end) {
		if trak.kind != "trak" {
			continue
		}
		mdia, ok1 := vvcChild(moov, trak, "mdia")
		minf, ok2 := vvcChild(moov, mdia, "minf")
		sb, ok3 := vvcChild(moov, minf, "stbl")
		stsd, ok4 := vvcChild(moov, sb, "stsd")
		if !(ok1 && ok2 && ok3 && ok4) {
			continue
		}
		entries := vvcBoxList(moov, stsd.body+8, stsd.end)
		if len(entries) == 0 || entries[0].kind != "bvc2" {
			continue
		}
		entry, stbl = entries[0], sb
		for _, c := range vvcBoxList(moov, entry.body+78, entry.end) {
			if c.kind == "bv2C" {
				cfg, found = c, true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		return false, errors.New("VVC 片源缺少 bv2C 配置盒")
	}
	stsz, ok1 := vvcChild(moov, stbl, "stsz")
	stco, ok2 := vvcChild(moov, stbl, "stco")
	co64, ok3 := vvcChild(moov, stbl, "co64")
	if !ok1 || stsz.body+16 > stsz.end {
		return false, errors.New("VVC 片源缺少完整的 stsz")
	}
	sampleSize := int(binary.BigEndian.Uint32(moov[stsz.body+4 : stsz.body+8]))
	if sampleSize == 0 {
		sampleSize = int(binary.BigEndian.Uint32(moov[stsz.body+12 : stsz.body+16]))
	}
	var sampleOff int64
	switch {
	case ok2 && stco.body+12 <= stco.end:
		sampleOff = int64(binary.BigEndian.Uint32(moov[stco.body+8 : stco.body+12]))
	case ok3 && co64.body+16 <= co64.end:
		sampleOff = int64(binary.BigEndian.Uint64(moov[co64.body+8 : co64.body+16]))
	default:
		return false, errors.New("VVC 片源缺少 stco/co64")
	}
	if sampleSize <= 0 || sampleOff <= 0 || sampleOff+int64(sampleSize) > size {
		return false, errors.New("VVC 首帧位置无效")
	}
	sample := make([]byte, sampleSize)
	if _, err := f.ReadAt(sample, sampleOff); err != nil {
		return false, err
	}
	vps, sps, pps := vvcParamSets(sample)
	record := buildVvcConfigRecord(vps, sps, pps)
	if len(record) == 0 {
		return false, errors.New("VVC 首帧缺少 SPS/PPS 参数集")
	}
	record = append([]byte{0, 0, 0, 0}, record...) // vvcC 是 FullBox：先写 4 字节 version/flags
	room := cfg.end - cfg.body
	if len(record) > room {
		return false, errors.New("VVC 配置盒空间不足")
	}
	if _, err := f.WriteAt([]byte("vvc1"), moovAt+int64(entry.at+4)); err != nil {
		return false, err
	}
	if _, err := f.WriteAt([]byte("vvcC"), moovAt+int64(cfg.at+4)); err != nil {
		return false, err
	}
	payload := make([]byte, room)
	copy(payload, record)
	if _, err := f.WriteAt(payload, moovAt+int64(cfg.body)); err != nil {
		return false, err
	}
	return true, nil
}
