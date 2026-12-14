package audioogg

import (
	"bytes"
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
