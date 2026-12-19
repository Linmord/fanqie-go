package dramavid

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func testAtom(kind string, bodies ...[]byte) []byte {
	body := bytes.Join(bodies, nil)
	out := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	copy(out[4:8], kind)
	copy(out[8:], body)
	return out
}

func testFull(kind string, flags uint32, bodies ...[]byte) []byte {
	body := bytes.Join(bodies, nil)
	out := make([]byte, 12+len(body))
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	copy(out[4:8], kind)
	binary.BigEndian.PutUint32(out[8:12], flags)
	copy(out[12:], body)
	return out
}

func testU32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func testU16(v uint16) []byte {
	b := make([]byte, 2)
	binary.BigEndian.PutUint16(b, v)
	return b
}

func testCTR(key, iv, data []byte) {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(data, data)
}

func testEncryptSample(key, ivIn []byte, data []byte, parts []cencPart) {
	iv := make([]byte, 16)
	copy(iv, ivIn)
	if len(parts) == 0 {
		testCTR(key, iv, data)
		return
	}
	var pos, ks uint64
	for _, part := range parts {
		pos += part.clear
		if part.protected > 0 {
			ctr := cencAddCounter([16]byte(iv), ks/16)
			block, _ := aes.NewCipher(key)
			stream := cipher.NewCTR(block, ctr[:])
			if skip := int(ks % 16); skip > 0 {
				var discard [16]byte
				stream.XORKeyStream(discard[:skip], discard[:skip])
			}
			stream.XORKeyStream(data[pos:pos+part.protected], data[pos:pos+part.protected])
			ks += part.protected
			pos += part.protected
		}
	}
}

func TestCENCPlanDecryptsFullAndPartialRanges(t *testing.T) {
	key := []byte("0123456789abcdef")
	videoSamples := [][]byte{
		bytes.Repeat([]byte{1, 2, 3, 4}, 10),
		bytes.Repeat([]byte{5, 6, 7}, 20),
		bytes.Repeat([]byte{8, 9}, 27),
	}
	audioSamples := [][]byte{
		bytes.Repeat([]byte{0xaa, 0xbb}, 18),
		bytes.Repeat([]byte{0xcc, 0xdd}, 17),
	}
	audioParts := [][]cencPart{
		{{clear: 6, protected: 30}},
		{{clear: 3, protected: 12}, {clear: 4, protected: 15}},
	}
	videoIVs := [][]byte{
		{0x11, 0x11, 0x22, 0x22, 0x33, 0x33, 0x44, 0x40},
		{0x11, 0x11, 0x22, 0x22, 0x33, 0x33, 0x44, 0x41},
		{0x11, 0x11, 0x22, 0x22, 0x33, 0x33, 0x44, 0x42},
	}
	audioIVs := [][]byte{
		{0x99, 0x99, 0x88, 0x88, 0x77, 0x77, 0x66, 0x66},
		{0x99, 0x99, 0x88, 0x88, 0x77, 0x77, 0x66, 0x67},
	}
	layout := []struct {
		video bool
		idx   int
	}{
		{true, 0}, {true, 1}, {false, 0}, {false, 1}, {true, 2},
	}
	enc := make([][]byte, len(layout))
	sizes := make([]int, len(layout))
	plainSamples := make([][]byte, len(layout))
	for i, item := range layout {
		if item.video {
			plainSamples[i] = append([]byte(nil), videoSamples[item.idx]...)
		} else {
			plainSamples[i] = append([]byte(nil), audioSamples[item.idx]...)
		}
		enc[i] = append([]byte(nil), plainSamples[i]...)
		if item.video {
			testEncryptSample(key, videoIVs[item.idx], enc[i], nil)
		} else {
			testEncryptSample(key, audioIVs[item.idx], enc[i], audioParts[item.idx])
		}
		sizes[i] = len(enc[i])
	}

	buildMoov := func(dataStart uint64) []byte {
		tenc := testFull("tenc", 0, []byte{0, 0, 1, 8}, make([]byte, 16))
		sinf := func(orig string) []byte {
			return testAtom("sinf",
				testAtom("frma", []byte(orig)),
				testFull("schm", 0, []byte("cenc"), []byte{0, 1, 0, 0}),
				testAtom("schi", tenc),
			)
		}
		trak := func(entry []byte, sizes []int, chunkAt []uint64, runs [][2]uint32, senc []byte) []byte {
			stszBody := append(testU32(0), testU32(uint32(len(sizes)))...)
			for _, s := range sizes {
				stszBody = append(stszBody, testU32(uint32(s))...)
			}
			stscBody := testU32(uint32(len(runs)))
			for _, r := range runs {
				stscBody = append(stscBody, testU32(r[0])...)
				stscBody = append(stscBody, testU32(r[1])...)
				stscBody = append(stscBody, testU32(1)...)
			}
			stcoBody := testU32(uint32(len(chunkAt)))
			for _, off := range chunkAt {
				stcoBody = append(stcoBody, testU32(uint32(off))...)
			}
			return testAtom("trak", testAtom("mdia", testAtom("minf", testAtom("stbl",
				testFull("stsd", 0, testU32(1), entry),
				testFull("stsz", 0, stszBody),
				testFull("stsc", 0, stscBody),
				testFull("stco", 0, stcoBody),
				senc,
				testFull("saiz", 0, []byte{8, 0, 0, 0, 3}),
			))))
		}
		videoEntry := testAtom("encv", make([]byte, 78), testAtom("hvcC", []byte{1, 2, 3}), sinf("hvc1"))
		audioEntry := testAtom("enca", make([]byte, 28), testAtom("esds", []byte{4, 5}), sinf("mp4a"))
		offsets := []uint64{dataStart}
		for _, s := range sizes[:len(sizes)-1] {
			offsets = append(offsets, offsets[len(offsets)-1]+uint64(s))
		}
		vSenc := testFull("senc", 0, testU32(3), videoIVs[0], videoIVs[1], videoIVs[2])
		aSencBody := append(testU32(2), audioIVs[0]...)
		aSencBody = append(aSencBody, testU16(1)...)
		aSencBody = append(aSencBody, testU16(6)...)
		aSencBody = append(aSencBody, testU32(30)...)
		aSencBody = append(aSencBody, audioIVs[1]...)
		aSencBody = append(aSencBody, testU16(2)...)
		aSencBody = append(aSencBody, testU16(3)...)
		aSencBody = append(aSencBody, testU32(12)...)
		aSencBody = append(aSencBody, testU16(4)...)
		aSencBody = append(aSencBody, testU32(15)...)
		aSenc := testFull("senc", 2, aSencBody)
		return testAtom("moov",
			trak(videoEntry, []int{sizes[0], sizes[1], sizes[4]}, []uint64{offsets[0], offsets[4]}, [][2]uint32{{1, 2}, {2, 1}}, vSenc),
			trak(audioEntry, []int{sizes[2], sizes[3]}, []uint64{offsets[2]}, [][2]uint32{{1, 2}}, aSenc),
		)
	}
	ftyp := testAtom("ftyp", []byte("isom"), testU32(0), []byte("isommp41"))
	moov0 := buildMoov(0)
	mdatDataStart := uint64(len(ftyp) + len(moov0) + 8)
	moov := buildMoov(mdatDataStart)
	if len(moov) != len(moov0) {
		t.Fatalf("moov length changed: %d vs %d", len(moov), len(moov0))
	}
	var mdatBody []byte
	for i := range enc {
		mdatBody = append(mdatBody, enc[i]...)
	}
	file := bytes.Join([][]byte{ftyp, moov, testAtom("mdat", mdatBody)}, nil)
	plainFile := append([]byte(nil), file...)
	cursor := int(mdatDataStart)
	for i := range plainSamples {
		copy(plainFile[cursor:cursor+len(plainSamples[i])], plainSamples[i])
		cursor += len(plainSamples[i])
	}

	plan, err := ParseCENCPlan(moov, uint64(len(ftyp)))
	if err != nil {
		t.Fatalf("ParseCENCPlan: %v", err)
	}
	if !plan.Encrypted() {
		t.Fatal("plan should be encrypted")
	}
	if plan.VideoCodec() != "hvc1" {
		t.Fatalf("video codec = %q", plan.VideoCodec())
	}
	got := append([]byte(nil), file...)
	if err := plan.Apply(key, 0, got); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// Compare only the mdat payload and the patched box types; everything else stays.
	if !bytes.Equal(got[mdatDataStart:], plainFile[mdatDataStart:]) {
		for i := int(mdatDataStart); i < len(got); i++ {
			if got[i] != plainFile[i] {
				t.Fatalf("full-range sample decryption mismatch at file offset %d (mdat +%d)", i, i-int(mdatDataStart))
			}
		}
		t.Fatal("full-range sample decryption mismatch")
	}
	if !bytes.Contains(got[len(ftyp):len(ftyp)+len(moov)], []byte("hvc1")) || bytes.Contains(got, []byte("encv")) {
		t.Fatal("sample entry was not patched to hvc1")
	}
	if bytes.Contains(got[len(ftyp):len(ftyp)+len(moov)], []byte("senc")) {
		t.Fatal("senc box was not renamed")
	}

	// Arbitrary range crossing sample boundaries must match full decryption.
	start := uint64(mdatDataStart) + 30
	end := uint64(mdatDataStart) + 150
	part := append([]byte(nil), file[start:end]...)
	if err := plan.Apply(key, start, part); err != nil {
		t.Fatalf("Apply range: %v", err)
	}
	if !bytes.Equal(part, plainFile[start:end]) {
		t.Fatal("partial-range sample decryption mismatch")
	}
	// Patches in the moov range are applied when the range includes them.
	moovPart := append([]byte(nil), file[len(ftyp):len(ftyp)+len(moov)]...)
	if err := plan.Apply(key, uint64(len(ftyp)), moovPart); err != nil {
		t.Fatalf("Apply moov: %v", err)
	}
	if bytes.Contains(moovPart, []byte("sinf")) || bytes.Contains(moovPart, []byte("encv")) {
		t.Fatal("moov patches not applied")
	}
}

func TestDecryptDirectFileWritesPlayablePlainMP4(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	plain := bytes.Repeat([]byte("HEVC-frame-data!"), 4)
	encrypted := append([]byte(nil), plain...)
	testCTR(key, append(append([]byte(nil), iv...), make([]byte, 8)...), encrypted)

	buildMoov := func(dataStart uint64) []byte {
		tenc := testFull("tenc", 0, []byte{0, 0, 1, 8}, make([]byte, 16))
		sinf := testAtom("sinf",
			testAtom("frma", []byte("hvc1")),
			testFull("schm", 0, []byte("cenc"), []byte{0, 1, 0, 0}),
			testAtom("schi", tenc),
		)
		entry := testAtom("encv", make([]byte, 78), sinf)
		stsz := testFull("stsz", 0, testU32(0), testU32(1), testU32(uint32(len(encrypted))))
		stsc := testFull("stsc", 0, testU32(1), testU32(1), testU32(1), testU32(1))
		stco := testFull("stco", 0, testU32(1), testU32(uint32(dataStart)))
		senc := testFull("senc", 0, testU32(1), iv)
		return testAtom("moov", testAtom("trak", testAtom("mdia", testAtom("minf", testAtom("stbl",
			testFull("stsd", 0, testU32(1), entry), stsz, stsc, stco, senc,
		)))))
	}
	ftyp := testAtom("ftyp", []byte("isom"), testU32(0), []byte("isommp41"))
	moov0 := buildMoov(0)
	dataStart := uint64(len(ftyp) + len(moov0) + 8)
	moov := buildMoov(dataStart)
	file := bytes.Join([][]byte{ftyp, moov, testAtom("mdat", encrypted)}, nil)

	dir := t.TempDir()
	inPath := filepath.Join(dir, "episode.enc.part")
	if err := os.WriteFile(inPath, file, 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := readCENCPlanFile(inPath)
	if err != nil {
		t.Fatalf("readCENCPlanFile: %v", err)
	}
	if !plan.Encrypted() || !plan.DirectPlayable() || plan.VideoCodec() != "hvc1" {
		t.Fatalf("unexpected plan: encrypted=%v direct=%v codec=%q", plan.Encrypted(), plan.DirectPlayable(), plan.VideoCodec())
	}
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	outPath := filepath.Join(dir, "episode.mp4")
	if err := decryptDirectFile(in, int64(len(file)), outPath, key, plan, nil); err != nil {
		t.Fatalf("decryptDirectFile: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[dataStart:], plain) {
		t.Fatal("decrypted samples mismatch")
	}
	if bytes.Contains(got, []byte("encv")) || bytes.Contains(got, []byte("sinf")) {
		t.Fatal("encryption boxes were not cleared")
	}
}
