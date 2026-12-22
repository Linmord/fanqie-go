package dramavid

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func vvcTestNAL(typ byte, payload ...byte) []byte {
	nal := append([]byte{0x00, (typ << 3) | 1}, payload...)
	out := make([]byte, 4+len(nal))
	binary.BigEndian.PutUint32(out[:4], uint32(len(nal)))
	copy(out[4:], nal)
	return out
}

func TestNormalizeByteVc2File(t *testing.T) {
	vps := vvcTestNAL(14, 0x01, 0x02)
	sps := vvcTestNAL(15, 0x00, 0x61, 0x5a, 0x69, 0x10, 0xaa, 0xbb)
	pps := vvcTestNAL(16, 0x01, 0x02, 0x03)
	sample := bytes.Join([][]byte{vps, sps, pps}, nil)
	sample = append(sample, make([]byte, 4096)...)

	fixed := make([]byte, 78)
	cfg := testAtom("bv2C", make([]byte, 64))
	entry := testAtom("bvc2", fixed, cfg)
	stsd := testFull("stsd", 0, testU32(1), entry)
	stsz := testFull("stsz", 0, testU32(0), testU32(1), testU32(uint32(len(sample))))
	buildMoov := func(sampleOff uint32) []byte {
		stco := testFull("stco", 0, testU32(1), testU32(sampleOff))
		stbl := testAtom("stbl", stsd, stsz, stco)
		minf := testAtom("minf", stbl)
		mdia := testAtom("mdia", minf)
		trak := testAtom("trak", mdia)
		return testAtom("moov", trak)
	}
	ftyp := testAtom("ftyp", []byte("isom\x00\x00\x02\x00isommp41"))
	moov := buildMoov(0)
	sampleOff := uint32(len(ftyp) + len(moov) + 8)
	moov = buildMoov(sampleOff)
	mdat := testAtom("mdat", sample)
	file := bytes.Join([][]byte{ftyp, moov, mdat}, nil)

	path := filepath.Join(t.TempDir(), "bvc2.mp4")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := NormalizeByteVc2File(path)
	if err != nil || !changed {
		t.Fatalf("NormalizeByteVc2File = %v, %v", changed, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(file) {
		t.Fatalf("就地改写不应改变文件长度：%d -> %d", len(file), len(got))
	}
	if bytes.Contains(got, []byte("bvc2")) || bytes.Contains(got, []byte("bv2C")) {
		t.Fatal("旧私有标签仍残留")
	}
	if !bytes.Contains(got, []byte("vvc1")) || !bytes.Contains(got, []byte("vvcC")) {
		t.Fatal("缺少标准 vvc1/vvcC 标签")
	}
	changedAgain, err := NormalizeByteVc2File(path)
	if err != nil || changedAgain {
		t.Fatalf("二次标准化应为 no-op：%v, %v", changedAgain, err)
	}
}
