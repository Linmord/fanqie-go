package audioogg

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"testing"
)

func be32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func mkBox(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b, uint32(8+len(body)))
	copy(b[4:], typ)
	return append(b, body...)
}

func mkFull(typ string, ver byte, flags uint32, parts ...[]byte) []byte {
	h := []byte{ver, byte(flags >> 16), byte(flags >> 8), byte(flags)}
	return mkBox(typ, append([][]byte{h}, parts...)...)
}

// buildMP4 造一个最小可解析的音频轨。codec 是 stsd 里的 sample entry
// （enca 时同时写 sinf/frma），ivSize 与 ivs 控制 senc/tenc。
func buildMP4(codec string, ivSize int, ivs [][]byte, constIV []byte) []byte {
	var frma []byte
	if codec == "enca" {
		frma = mkBox("sinf", mkBox("frma", []byte("mp4a")))
	}
	var tenc []byte
	if ivSize >= 0 {
		// mkFull 会补 version+flags 4 字节，这里的 body 从 reserved 开始。
		body := make([]byte, 20)
		body[2] = 1
		body[3] = byte(ivSize)
		if ivSize == 0 && len(constIV) > 0 {
			body = append(body, byte(len(constIV)))
			body = append(body, constIV...)
		}
		tenc = mkBox("schi", mkFull("tenc", 0, 0, body))
	}
	sinf := bytes.Join([][]byte{frma, tenc}, nil)
	entry := mkBox(codec, append(make([]byte, 28), sinf...))
	stsd := mkFull("stsd", 0, 0, be32(1), entry)

	size := uint32(32)
	stsz := mkFull("stsz", 0, 0, be32(0), be32(uint32(len(ivs))), be32(size))
	stco := mkFull("stco", 0, 0, be32(1), be32(4096))
	stsc := mkFull("stsc", 0, 0, be32(1), be32(1), be32(1), be32(1))

	var sencBody []byte
	sencBody = append(sencBody, be32(uint32(len(ivs)))...)
	for _, iv := range ivs {
		sencBody = append(sencBody, iv...)
	}
	senc := mkFull("senc", 0, 0, sencBody)

	stbl := mkBox("stbl", stsd, stsz, stco, stsc, senc)
	return mkBox("moov", mkBox("trak", mkBox("mdia", mkBox("minf", stbl))))
}

func TestConvertRejectsAAC(t *testing.T) {
	src := buildMP4("enca", 8, [][]byte{make([]byte, 8)}, nil)
	_, err := Convert(src, make([]byte, 16), nil)
	if !errors.Is(err, ErrNotOpus) {
		t.Fatalf("Convert 应返回 ErrNotOpus，实际 %v", err)
	}
}

func TestParseSencIVSize(t *testing.T) {
	iv1 := bytes.Repeat([]byte{0x11}, 16)
	iv2 := bytes.Repeat([]byte{0x22}, 16)
	src := buildMP4("enca", 16, [][]byte{iv1, iv2}, nil)

	tr, err := parseTrack(src)
	if err != nil {
		t.Fatalf("parseTrack: %v", err)
	}
	if len(tr.ivs) != 2 {
		t.Fatalf("IV 数量 = %d, want 2", len(tr.ivs))
	}
	if !bytes.Equal(tr.ivs[1], iv2) {
		t.Fatalf("第二个 IV 解析错误: %x", tr.ivs[1])
	}
}

func TestParseSencConstantIV(t *testing.T) {
	constIV := bytes.Repeat([]byte{0x33}, 16)
	src := buildMP4("enca", 0, [][]byte{{}, {}}, constIV)

	tr, err := parseTrack(src)
	if err != nil {
		t.Fatalf("parseTrack: %v", err)
	}
	if len(tr.ivs) != 0 {
		t.Fatalf("常量 IV 时不应有逐样本 IV，实际 %d", len(tr.ivs))
	}
	if !bytes.Equal(tr.constIV, constIV) {
		t.Fatalf("常量 IV 解析错误: %x", tr.constIV)
	}
}

func TestPageCRC(t *testing.T) {
	p := page(0x1234, 7, 960, 0, []byte("hello"), bytes.Repeat([]byte{0xab}, 300))
	if len(p) < 27 {
		t.Fatal("页太短")
	}
	want := binary.LittleEndian.Uint32(p[22:26])
	cp := append([]byte(nil), p...)
	clear(cp[22:26])
	if got := crc32ogg(cp); got != want {
		t.Fatalf("CRC = %08x, want %08x", got, want)
	}
	// 两个包：5 字节 -> lacing 05，300 字节 -> ff 2d
	if p[26] != 3 || p[27] != 5 || p[28] != 255 || p[29] != 45 {
		t.Fatalf("lacing 错误: % x", p[26:30])
	}
}

func buildAACMP4(t *testing.T, key []byte, plain [][]byte, ivs [][]byte) []byte {
	t.Helper()
	asc := []byte{0x12, 0x10}
	dsi := append([]byte{0x05, byte(len(asc))}, asc...)
	dcdPayload := append([]byte{0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, dsi...)
	dcd := append([]byte{0x04, byte(len(dcdPayload))}, dcdPayload...)
	esPayload := append([]byte{0, 0, 0}, dcd...)
	esPayload = append(esPayload, 0x06, 0x01, 0x02)
	esDesc := append([]byte{0x03, byte(len(esPayload))}, esPayload...)
	esds := mkFull("esds", 0, 0, esDesc)

	sampleFields := make([]byte, 28)
	binary.BigEndian.PutUint16(sampleFields[6:], 1)
	binary.BigEndian.PutUint16(sampleFields[16:], 2)
	binary.BigEndian.PutUint16(sampleFields[18:], 16)
	binary.BigEndian.PutUint32(sampleFields[24:], 48000<<16)
	sinf := mkBox("sinf", mkBox("frma", []byte("mp4a")))
	entry := mkBox("enca", sampleFields, sinf, esds)
	stsd := mkFull("stsd", 0, 0, be32(1), entry)

	sizes := make([][]byte, 0, len(plain)+2)
	sizes = append(sizes, be32(0), be32(uint32(len(plain))))
	for _, p := range plain {
		sizes = append(sizes, be32(uint32(len(p))))
	}
	stsz := mkFull("stsz", 0, 0, sizes...)
	stco := mkFull("stco", 0, 0, be32(1), be32(4096))
	stsc := mkFull("stsc", 0, 0, be32(1), be32(1), be32(uint32(len(plain))), be32(1))
	stts := mkFull("stts", 0, 0, be32(1), be32(uint32(len(plain))), be32(1024))
	mdhd := mkFull("mdhd", 0, 0, be32(0), be32(0), be32(48000), be32(uint32(len(plain)*1024)), uint16Bytes(0x55c4), uint16Bytes(0))
	sencBody := be32(uint32(len(ivs)))
	for _, iv := range ivs {
		sencBody = append(sencBody, iv...)
	}
	senc := mkFull("senc", 0, 0, sencBody)
	stbl := mkBox("stbl", stsd, stsz, stco, stsc, stts, senc)
	moov := mkBox("moov", mkBox("trak", mkBox("mdia", mdhd, mkBox("minf", stbl))))

	src := append([]byte(nil), moov...)
	if len(src) > 4096 {
		t.Fatalf("测试 MP4 过大：%d", len(src))
	}
	src = append(src, make([]byte, 4096-len(src))...)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range plain {
		iv := make([]byte, 16)
		copy(iv, ivs[i])
		ct := make([]byte, len(p))
		cipher.NewCTR(block, iv).XORKeyStream(ct, p)
		src = append(src, ct...)
	}
	return src
}

func uint16Bytes(v uint16) []byte {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return b[:]
}

func TestConvertAACBuildsM4A(t *testing.T) {
	key := []byte("0123456789abcdef")
	plain := [][]byte{
		bytes.Repeat([]byte{0x11, 0x22}, 24),
		bytes.Repeat([]byte{0x33, 0x44}, 32),
	}
	ivs := [][]byte{
		bytes.Repeat([]byte{0x01}, 8),
		bytes.Repeat([]byte{0x02}, 8),
	}
	src := buildAACMP4(t, key, plain, ivs)
	tr, err := parseTrack(src)
	if err != nil {
		t.Fatalf("parseTrack: %v", err)
	}
	if tr.sampleRate != 48000 || tr.channels != 2 || !bytes.Equal(tr.asc, []byte{0x12, 0x10}) {
		t.Fatalf("AAC 配置解析错误: rate=%d channels=%d asc=%x", tr.sampleRate, tr.channels, tr.asc)
	}

	done := 0
	out, err := ConvertAAC(src, key, func(d, total int) {
		done = d
		if total != len(plain) {
			t.Fatalf("total = %d, want %d", total, len(plain))
		}
	})
	if err != nil {
		t.Fatalf("ConvertAAC: %v", err)
	}
	if done != len(plain) {
		t.Fatalf("progress done = %d, want %d", done, len(plain))
	}
	if len(out) < 12 || !bytes.Equal(out[4:8], []byte("ftyp")) {
		t.Fatalf("输出缺少 ftyp：%x", out[:16])
	}
	if !bytes.Contains(out, []byte("mp4a")) || !bytes.Contains(out, []byte("esds")) {
		t.Fatal("输出缺少 mp4a/esds")
	}
	payload := bytes.Join(plain, nil)
	if !bytes.HasSuffix(out, payload) {
		t.Fatal("mdat 内不是解密后的 AAC 样本")
	}
	stco := bytes.Index(out, []byte("stco"))
	if stco < 0 || stco+16 > len(out) {
		t.Fatal("输出缺少 stco")
	}
	offset := binary.BigEndian.Uint32(out[stco+12 : stco+16])
	if int(offset) != len(out)-len(payload) {
		t.Fatalf("stco = %d, want %d", offset, len(out)-len(payload))
	}
}
