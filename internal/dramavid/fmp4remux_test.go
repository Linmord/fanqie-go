package dramavid

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"strconv"
	"testing"
	"time"
)

// ---- 测试夹具：手工拼一个结构不平凡的 MP4 ----

type testTrack struct {
	id            uint32
	handler       string
	timescale     uint32
	duration      uint32
	widthRaw      uint32
	heightRaw     uint32
	entry         []byte
	durations     []uint32
	cts           []int64
	keys          []int // nil 表示 stss 缺省（全部关键帧）
	stsc          [][2]uint32
	sizes         []uint32
	fixedSize     uint32
	hasElst       bool
	elstSegDur    uint32
	elstMediaTime int64
	elstDwellDur  uint32 // >0 时 elst 首位插一条 media_time=-1 的 dwell
}

func testFtyp() []byte {
	return remuxBox("ftyp", []byte("isom"), remuxU32(0x200), []byte("isomiso6mp41"))
}

func testAvcEntry(encrypted bool) []byte {
	prefix := make([]byte, 78)
	binary.BigEndian.PutUint16(prefix[6:8], 1)
	binary.BigEndian.PutUint16(prefix[24:26], 640)
	binary.BigEndian.PutUint16(prefix[26:28], 360)
	binary.BigEndian.PutUint16(prefix[40:42], 1)
	binary.BigEndian.PutUint16(prefix[74:76], 0x0018)
	binary.BigEndian.PutUint16(prefix[76:78], 0xFFFF)
	avcC := remuxBox("avcC", []byte{1, 0x64, 0x00, 0x28, 0xFF, 0xE1, 0, 4, 0x67, 0x64, 0, 0x28})
	if !encrypted {
		return remuxBox("avc1", prefix, avcC)
	}
	frma := remuxBox("frma", []byte("avc1"))
	schm := remuxFullBox("schm", 0, 0, []byte("cenc"), remuxU32(0x10000))
	sinf := remuxBox("sinf", frma, schm)
	return remuxBox("encv", prefix, avcC, sinf)
}

func testHevcEntry(encrypted bool) []byte {
	prefix := make([]byte, 78)
	binary.BigEndian.PutUint16(prefix[6:8], 1)
	binary.BigEndian.PutUint16(prefix[24:26], 640)
	binary.BigEndian.PutUint16(prefix[26:28], 360)
	binary.BigEndian.PutUint16(prefix[40:42], 1)
	binary.BigEndian.PutUint16(prefix[74:76], 0x0018)
	binary.BigEndian.PutUint16(prefix[76:78], 0xFFFF)
	// configurationVersion=1, profile_space=0/tier=L/profile_idc=1,
	// compatibility=0x60000000（按位反转后为 0x6）, constraint=0xB0, level=93。
	hvcC := remuxBox("hvcC", []byte{1, 0x01, 0x60, 0, 0, 0, 0xB0, 0, 0, 0, 0, 0, 93})
	if !encrypted {
		return remuxBox("hvc1", prefix, hvcC)
	}
	frma := remuxBox("frma", []byte("hvc1"))
	schm := remuxFullBox("schm", 0, 0, []byte("cenc"), remuxU32(0x10000))
	sinf := remuxBox("sinf", frma, schm)
	return remuxBox("encv", prefix, hvcC, sinf)
}

func testMp4aEntry(encrypted bool) []byte {
	prefix := make([]byte, 28)
	binary.BigEndian.PutUint16(prefix[6:8], 1)
	binary.BigEndian.PutUint16(prefix[16:18], 2)
	binary.BigEndian.PutUint16(prefix[18:20], 16)
	binary.BigEndian.PutUint32(prefix[24:28], 48000<<16)
	dsi := []byte{0x05, 2, 0x12, 0x10}
	dcd := append([]byte{0x04, 17, 0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, dsi...)
	esd := append([]byte{0x03, 22, 0, 1, 0}, dcd...)
	esds := remuxFullBox("esds", 0, 0, esd)
	if !encrypted {
		return remuxBox("mp4a", prefix, esds)
	}
	frma := remuxBox("frma", []byte("mp4a"))
	schm := remuxFullBox("schm", 0, 0, []byte("cenc"), remuxU32(0x10000))
	sinf := remuxBox("sinf", frma, schm)
	return remuxBox("enca", prefix, esds, sinf)
}

func testSampleBytes(trackIdx, sampleIdx, size int) []byte {
	out := make([]byte, size)
	for j := range out {
		out[j] = byte(trackIdx*53 + sampleIdx*11 + j*3 + 1)
	}
	return out
}

func testTrackChunks(tr testTrack) [][]int {
	var chunks [][]int
	idx := 0
	for idx < len(tr.sizes) {
		chunkNo := uint32(len(chunks) + 1)
		per := uint32(0)
		for _, r := range tr.stsc {
			if r[0] <= chunkNo {
				per = r[1]
			} else {
				break
			}
		}
		if per == 0 {
			per = 1
		}
		var c []int
		for j := uint32(0); j < per && idx < len(tr.sizes); j++ {
			c = append(c, idx)
			idx++
		}
		chunks = append(chunks, c)
	}
	return chunks
}

func testTrackLayout(tr testTrack, start uint64) (sampleOffsets []uint64, chunkOffsets []uint64, end uint64) {
	chunks := testTrackChunks(tr)
	sampleOffsets = make([]uint64, len(tr.sizes))
	at := start
	for _, c := range chunks {
		chunkOffsets = append(chunkOffsets, at)
		for _, si := range c {
			sampleOffsets[si] = at
			at += uint64(tr.sizes[si])
		}
	}
	return sampleOffsets, chunkOffsets, at
}

func testStts(durations []uint32) []byte {
	type run struct {
		n uint32
		d uint32
	}
	var runs []run
	for _, d := range durations {
		if len(runs) > 0 && runs[len(runs)-1].d == d {
			runs[len(runs)-1].n++
		} else {
			runs = append(runs, run{n: 1, d: d})
		}
	}
	payload := append(remuxU32(0), remuxU32(uint32(len(runs)))...)
	for _, r := range runs {
		payload = append(payload, remuxU32(r.n)...)
		payload = append(payload, remuxU32(r.d)...)
	}
	return remuxBox("stts", payload)
}

func testCtts(cts []int64) []byte {
	version := byte(0)
	for _, c := range cts {
		if c < 0 {
			version = 1
		}
	}
	type run struct {
		n uint32
		v int64
	}
	var runs []run
	for _, c := range cts {
		if len(runs) > 0 && runs[len(runs)-1].v == c {
			runs[len(runs)-1].n++
		} else {
			runs = append(runs, run{n: 1, v: c})
		}
	}
	payload := append(remuxU32(0), remuxU32(uint32(len(runs)))...)
	for _, r := range runs {
		payload = append(payload, remuxU32(r.n)...)
		payload = append(payload, remuxU32(uint32(int32(r.v)))...)
	}
	return remuxFullBox("ctts", version, 0, payload[4:])
}

func testStss(keys []int, total int) []byte {
	if keys == nil {
		if total == 0 {
			return nil
		}
		return nil
	}
	payload := append(remuxU32(0), remuxU32(uint32(len(keys)))...)
	for _, k := range keys {
		payload = append(payload, remuxU32(uint32(k+1))...)
	}
	return remuxBox("stss", payload)
}

func testStsc(runs [][2]uint32) []byte {
	payload := append(remuxU32(0), remuxU32(uint32(len(runs)))...)
	for _, r := range runs {
		payload = append(payload, remuxU32(r[0])...)
		payload = append(payload, remuxU32(r[1])...)
		payload = append(payload, remuxU32(1)...)
	}
	return remuxBox("stsc", payload)
}

func testStsz(tr testTrack) []byte {
	if tr.fixedSize != 0 {
		payload := append(remuxU32(0), remuxU32(tr.fixedSize)...)
		payload = append(payload, remuxU32(uint32(len(tr.sizes)))...)
		return remuxBox("stsz", payload)
	}
	payload := append(remuxU32(0), remuxU32(0)...)
	payload = append(payload, remuxU32(uint32(len(tr.sizes)))...)
	for _, s := range tr.sizes {
		payload = append(payload, remuxU32(s)...)
	}
	return remuxBox("stsz", payload)
}

func testStco(offsets []uint64) []byte {
	payload := append(remuxU32(0), remuxU32(uint32(len(offsets)))...)
	for _, o := range offsets {
		payload = append(payload, remuxU32(uint32(o))...)
	}
	return remuxBox("stco", payload)
}

func testMvhd(durationMs uint32, nextID uint32) []byte {
	return remuxFullBox("mvhd", 0, 0,
		remuxU32(0), remuxU32(0), remuxU32(1000), remuxU32(durationMs),
		remuxU32(0x00010000), remuxU16(0x0100), remuxU16(0), remuxZeros(8),
		remuxMatrix, remuxZeros(24), remuxU32(nextID))
}

func testTkhd(tr testTrack, moovDurMs uint32) []byte {
	volume := uint16(0)
	if tr.handler == "soun" {
		volume = 0x0100
	}
	return remuxFullBox("tkhd", 0, 3,
		remuxU32(0), remuxU32(0), remuxU32(tr.id), remuxU32(0), remuxU32(moovDurMs),
		remuxZeros(8), remuxU16(0), remuxU16(0), remuxU16(volume), remuxU16(0),
		remuxMatrix, remuxU32(tr.widthRaw), remuxU32(tr.heightRaw))
}

func testEdts(elstSegDur uint32, mediaTime int64, dwellDur uint32) []byte {
	var elst []byte
	if dwellDur > 0 {
		elst = remuxFullBox("elst", 0, 0,
			remuxU32(2),
			remuxU32(dwellDur), remuxU32(^uint32(0)), remuxU16(1), remuxU16(0),
			remuxU32(elstSegDur), remuxU32(uint32(int32(mediaTime))), remuxU16(1), remuxU16(0))
	} else {
		elst = remuxFullBox("elst", 0, 0,
			remuxU32(1), remuxU32(elstSegDur), remuxU32(uint32(int32(mediaTime))),
			remuxU16(1), remuxU16(0))
	}
	return remuxBox("edts", elst)
}

func buildTestTrack(tr testTrack, moovDurMs uint32, sampleOffsets, chunkOffsets []uint64) []byte {
	handlerName := "VideoHandler\x00"
	if tr.handler == "soun" {
		handlerName = "SoundHandler\x00"
	}
	mdhd := remuxFullBox("mdhd", 0, 0,
		remuxU32(0), remuxU32(0), remuxU32(tr.timescale), remuxU32(tr.duration),
		remuxU16(0x55c4), remuxU16(0))
	hdlr := remuxFullBox("hdlr", 0, 0,
		remuxU32(0), []byte(tr.handler), remuxZeros(12), []byte(handlerName))
	stsd := remuxFullBox("stsd", 0, 0, remuxU32(1), tr.entry)
	stblKids := [][]byte{stsd, testStts(tr.durations)}
	if tr.cts != nil {
		stblKids = append(stblKids, testCtts(tr.cts))
	}
	if stss := testStss(tr.keys, len(tr.sizes)); stss != nil {
		stblKids = append(stblKids, stss)
	}
	stblKids = append(stblKids, testStsc(tr.stsc), testStsz(tr), testStco(chunkOffsets))
	stbl := remuxBox("stbl", stblKids...)
	dinf := remuxBox("dinf", remuxFullBox("dref", 0, 0, remuxU32(1), remuxBox("url ", remuxU32(1))))
	var mhd []byte
	if tr.handler == "soun" {
		mhd = remuxFullBox("smhd", 0, 0, remuxU16(0), remuxU16(0))
	} else {
		mhd = remuxFullBox("vmhd", 0, 1, remuxU16(0), remuxU16(0), remuxU16(0), remuxU16(0))
	}
	minf := remuxBox("minf", mhd, dinf, stbl)
	mdia := remuxBox("mdia", mdhd, hdlr, minf)
	tkhd := testTkhd(tr, moovDurMs)
	if tr.hasElst {
		return remuxBox("trak", tkhd, testEdts(tr.elstSegDur, tr.elstMediaTime, tr.elstDwellDur), mdia)
	}
	return remuxBox("trak", tkhd, mdia)
}

func buildTestMoov(tracks []testTrack, dataBase uint64, movieDurMs uint32) ([]byte, uint64) {
	at := dataBase
	traks := make([][]byte, 0, len(tracks))
	for _, tr := range tracks {
		sampleOffsets, chunkOffsets, end := testTrackLayout(tr, at)
		at = end
		traks = append(traks, buildTestTrack(tr, movieDurMs, sampleOffsets, chunkOffsets))
	}
	moov := remuxBox("moov", append([][]byte{testMvhd(movieDurMs, uint32(len(tracks)+1))}, traks...)...)
	return moov, at
}

func buildTestMP4(tracks []testTrack, movieDurMs uint32) []byte {
	ftyp := testFtyp()
	moov0, _ := buildTestMoov(tracks, 0, movieDurMs)
	dataBase := uint64(len(ftyp) + len(moov0) + 8)
	moov, _ := buildTestMoov(tracks, dataBase, movieDurMs)
	if len(moov) != len(moov0) {
		panic("测试 moov 长度不一致")
	}
	var payload []byte
	for ti, tr := range tracks {
		for si, sz := range tr.sizes {
			payload = append(payload, testSampleBytes(ti, si, int(sz))...)
		}
	}
	mdat := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(mdat[:4], uint32(len(mdat)))
	copy(mdat[4:8], "mdat")
	copy(mdat[8:], payload)
	return append(append(ftyp, moov...), mdat...)
}

func testMainTracks() []testTrack {
	videoSizes := []uint32{101, 103, 107, 109, 113, 127, 131, 137, 139, 149, 151, 157}
	audioSizes := make([]uint32, 14)
	for i := range audioSizes {
		audioSizes[i] = 50
	}
	video := testTrack{
		id: 1, handler: "vide", timescale: 1000, duration: 14000,
		widthRaw: 640 << 16, heightRaw: 360 << 16,
		entry:     testAvcEntry(false),
		durations: []uint32{1000, 1000, 500, 500, 500, 1500, 1500, 1500, 1500, 1500, 1500, 1500},
		cts:       []int64{0, 0, 0, 0, 0, 500, 0, 0, 0, 0, 0, 0},
		keys:      []int{0, 5, 8},
		stsc:      [][2]uint32{{1, 2}, {3, 1}, {4, 3}, {5, 4}},
		sizes:     videoSizes,
		hasElst:   true, elstSegDur: 14000, elstMediaTime: 0,
	}
	audio := testTrack{
		id: 2, handler: "soun", timescale: 1000, duration: 14000,
		entry:     testMp4aEntry(false),
		durations: []uint32{1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000},
		cts:       []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		keys:      nil,
		stsc:      [][2]uint32{{1, 7}},
		sizes:     audioSizes,
		fixedSize: 50,
		hasElst:   true, elstSegDur: 14000, elstMediaTime: 0,
	}
	return []testTrack{video, audio}
}

// ---- 测试辅助：严格校验 box 树和各层 size ----

var testContainerKinds = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true, "stbl": true,
	"edts": true, "mvex": true, "dinf": true, "sinf": true, "schi": true,
}

func testWalkBoxes(t *testing.T, b []byte, start, end int) {
	t.Helper()
	at := start
	for at < end {
		if at+8 > end {
			t.Fatalf("盒子头被截断 at=%d end=%d", at, end)
		}
		size := int(binary.BigEndian.Uint32(b[at : at+4]))
		kind := string(b[at+4 : at+8])
		hdr := 8
		if size == 1 {
			if at+16 > end {
				t.Fatalf("大盒子头被截断 at=%d", at)
			}
			size = int(binary.BigEndian.Uint64(b[at+8 : at+16]))
			hdr = 16
		}
		if size < hdr || at+size > end {
			t.Fatalf("盒子 %q 尺寸 %d 非法（at=%d end=%d）", kind, size, at, end)
		}
		if testContainerKinds[kind] {
			testWalkBoxes(t, b, at+hdr, at+size)
		}
		at += size
	}
	if at != end {
		t.Fatalf("子盒子没有对齐到末尾：at=%d end=%d", at, end)
	}
}

func testFindBox(t *testing.T, b []byte, start, end int, kind string) (mp4Box, bool) {
	t.Helper()
	at := start
	for at+8 <= end {
		size := int(binary.BigEndian.Uint32(b[at : at+4]))
		hdr := 8
		if size == 1 {
			size = int(binary.BigEndian.Uint64(b[at+8 : at+16]))
			hdr = 16
		}
		k := string(b[at+4 : at+8])
		if k == kind {
			return mp4Box{kind: k, start: at, body: at + hdr, end: at + size}, true
		}
		at += size
	}
	return mp4Box{}, false
}

func testDescend(t *testing.T, b []byte, start, end int, kinds ...string) mp4Box {
	t.Helper()
	box := mp4Box{start: start, body: start, end: end}
	for _, kind := range kinds {
		next, ok := testFindBox(t, b, box.body, box.end, kind)
		if !ok {
			t.Fatalf("找不到 %s", kind)
		}
		box = next
	}
	return box
}

func testCheckStsdEntries(t *testing.T, initData []byte, want map[string]string) {
	t.Helper()
	moov := testDescend(t, initData, 0, len(initData), "moov")
	remaining := make(map[string]string, len(want))
	for k, v := range want {
		remaining[k] = v
	}
	count := 0
	at := moov.body
	for at+8 <= moov.end {
		size := int(binary.BigEndian.Uint32(initData[at : at+4]))
		kind := string(initData[at+4 : at+8])
		if kind == "trak" {
			count++
			stsd := testDescend(t, initData, at+8, at+size, "mdia", "minf", "stbl", "stsd")
			entryAt := stsd.body + 8
			entrySize := int(binary.BigEndian.Uint32(initData[entryAt : entryAt+4]))
			entryKind := string(initData[entryAt+4 : entryAt+8])
			wantChild, ok := remaining[entryKind]
			if !ok {
				t.Fatalf("stsd entry 类型=%q 不在预期 %v（可能有未剥离的 encv/enca）", entryKind, want)
			}
			delete(remaining, entryKind)
			if entryAt+entrySize != stsd.end {
				t.Fatalf("stsd entry size=%d 没有对齐 stsd 末尾（entryAt=%d stsdEnd=%d）", entrySize, entryAt, stsd.end)
			}
			entryBody := entryAt + 8
			var childAt int
			switch entryKind {
			case "avc1", "avc3", "hvc1", "hev1":
				childAt = entryBody + 78
			case "mp4a":
				childAt = entryBody + 28
			}
			kids := map[string]bool{}
			p := childAt
			for p < entryAt+entrySize {
				sz := int(binary.BigEndian.Uint32(initData[p : p+4]))
				k := string(initData[p+4 : p+8])
				if sz < 8 || p+sz > entryAt+entrySize {
					t.Fatalf("entry 子盒 %q 尺寸非法 size=%d p=%d end=%d", k, sz, p, entryAt+entrySize)
				}
				if k == "sinf" {
					t.Fatalf("init 里不应残留 sinf")
				}
				kids[k] = true
				p += sz
			}
			if p != entryAt+entrySize {
				t.Fatalf("entry 子盒没有对齐")
			}
			if !kids[wantChild] {
				t.Fatalf("entry 缺少 %s，实际子盒=%v", wantChild, kids)
			}
		}
		at += size
	}
	if count != len(want) || len(remaining) != 0 {
		t.Fatalf("init 里 trak 数=%d，剩余未匹配=%v", count, remaining)
	}
}

func testFileFetcher(t *testing.T, data []byte) RemuxFetcher {
	t.Helper()
	return func(ctx context.Context, start, end uint64) ([]byte, error) {
		if start > end || end > uint64(len(data)) {
			t.Fatalf("请求区间越界 [%d,%d) 总长 %d", start, end, len(data))
		}
		out := make([]byte, end-start)
		copy(out, data[start:end])
		return out, nil
	}
}

type testTrunSample struct {
	Duration uint32
	Size     uint32
	CTS      int32
}

type testTrafParsed struct {
	TrackID    uint32
	TFHDFlags  uint32
	TFDT       uint64
	TFDTVer    byte
	TRUNVer    byte
	TRUNFlags  uint32
	DataOffset int32
	Samples    []testTrunSample
}

func parseTestFragment(t *testing.T, data []byte) (moofSize int, mdat []byte, trafs []testTrafParsed) {
	t.Helper()
	if len(data) < 16 {
		t.Fatalf("fragment 太短")
	}
	moofSize = int(binary.BigEndian.Uint32(data[:4]))
	if string(data[4:8]) != "moof" {
		t.Fatalf("fragment 首盒不是 moof，而是 %q", data[4:8])
	}
	if moofSize < 8 || moofSize+8 > len(data) {
		t.Fatalf("moof size=%d 非法", moofSize)
	}
	mdatSize := int(binary.BigEndian.Uint32(data[moofSize : moofSize+4]))
	if string(data[moofSize+4:moofSize+8]) != "mdat" {
		t.Fatalf("moof 后不是 mdat")
	}
	if moofSize+mdatSize != len(data) {
		t.Fatalf("mdat size=%d 与总长 %d 不一致（moof=%d）", mdatSize, len(data), moofSize)
	}
	mdat = data[moofSize+8:]

	at := 8
	for at < moofSize {
		sz := int(binary.BigEndian.Uint32(data[at : at+4]))
		kind := string(data[at+4 : at+8])
		body := at + 8
		if kind == "traf" {
			var tr testTrafParsed
			p := body
			for p < at+sz {
				csz := int(binary.BigEndian.Uint32(data[p : p+4]))
				ck := string(data[p+4 : p+8])
				cb := p + 8
				switch ck {
				case "tfhd":
					vf := binary.BigEndian.Uint32(data[cb : cb+4])
					tr.TFHDFlags = vf & 0xffffff
					tr.TrackID = binary.BigEndian.Uint32(data[cb+4 : cb+8])
				case "tfdt":
					tr.TFDTVer = data[cb]
					if tr.TFDTVer == 1 {
						tr.TFDT = binary.BigEndian.Uint64(data[cb+4 : cb+12])
					} else {
						tr.TFDT = uint64(binary.BigEndian.Uint32(data[cb+4 : cb+8]))
					}
				case "trun":
					vf := binary.BigEndian.Uint32(data[cb : cb+4])
					tr.TRUNVer = byte(vf >> 24)
					tr.TRUNFlags = vf & 0xffffff
					n := int(binary.BigEndian.Uint32(data[cb+4 : cb+8]))
					q := cb + 8
					if tr.TRUNFlags&0x1 != 0 {
						tr.DataOffset = int32(binary.BigEndian.Uint32(data[q : q+4]))
						q += 4
					}
					if tr.TRUNFlags&0x4 != 0 {
						q += 4
					}
					for i := 0; i < n; i++ {
						var s testTrunSample
						if tr.TRUNFlags&0x100 != 0 {
							s.Duration = binary.BigEndian.Uint32(data[q : q+4])
							q += 4
						}
						if tr.TRUNFlags&0x200 != 0 {
							s.Size = binary.BigEndian.Uint32(data[q : q+4])
							q += 4
						}
						if tr.TRUNFlags&0x400 != 0 {
							q += 4
						}
						if tr.TRUNFlags&0x800 != 0 {
							if tr.TRUNVer == 1 {
								s.CTS = int32(binary.BigEndian.Uint32(data[q : q+4]))
							} else {
								s.CTS = int32(binary.BigEndian.Uint32(data[q : q+4]))
							}
							q += 4
						}
						tr.Samples = append(tr.Samples, s)
					}
					if q != p+csz {
						t.Fatalf("trun 解析后位置 %d 不等于盒子末尾 %d", q, p+csz)
					}
				}
				p += csz
			}
			trafs = append(trafs, tr)
		}
		at += sz
	}
	return moofSize, mdat, trafs
}

// ---- 测试 ----

func TestParseMP4MoovSamples(t *testing.T) {
	tracks := testMainTracks()
	data := buildTestMP4(tracks, 14000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	if info.Video == nil || info.Audio == nil {
		t.Fatalf("应解析出视频与音频轨")
	}
	if info.Duration != 14.0 {
		t.Fatalf("Duration=%v，想要 14", info.Duration)
	}
	wantMime := `video/mp4; codecs="avc1.640028, mp4a.40.2"`
	if info.Mime != wantMime {
		t.Fatalf("Mime=%q，想要 %q", info.Mime, wantMime)
	}
	if info.Video.Timescale != 1000 || info.Audio.Timescale != 1000 {
		t.Fatalf("timescale 解析错误")
	}
	ftypLen := len(testFtyp())
	moovLen := len(info.Moov)
	dataBase := uint64(ftypLen + moovLen + 8)

	wantDTS := []int64{0, 1000, 2000, 2500, 3000, 3500, 5000, 6500, 8000, 9500, 11000, 12500}
	wantCTS := []int64{0, 0, 0, 0, 0, 500, 0, 0, 0, 0, 0, 0}
	wantDur := []uint32{1000, 1000, 500, 500, 500, 1500, 1500, 1500, 1500, 1500, 1500, 1500}
	wantSize := []uint32{101, 103, 107, 109, 113, 127, 131, 137, 139, 149, 151, 157}
	wantKey := map[int]bool{0: true, 5: true, 8: true}
	var off uint64
	for i := range wantDTS {
		s := info.Video.Samples[i]
		if s.Offset != dataBase+off || s.Size != wantSize[i] || s.DTS != wantDTS[i] || s.CTS != wantCTS[i] || s.Duration != wantDur[i] {
			t.Fatalf("视频样本 %d 解析错误: got %+v，want offset=%d size=%d dts=%d cts=%d dur=%d",
				i, s, dataBase+off, wantSize[i], wantDTS[i], wantCTS[i], wantDur[i])
		}
		if s.IsKey != wantKey[i] {
			t.Fatalf("视频样本 %d IsKey=%v，想要 %v", i, s.IsKey, wantKey[i])
		}
		off += uint64(wantSize[i])
	}
	if len(info.Video.Samples) != len(wantDTS) {
		t.Fatalf("视频样本数=%d，想要 %d", len(info.Video.Samples), len(wantDTS))
	}
	audioBase := dataBase + off
	for i := 0; i < 14; i++ {
		s := info.Audio.Samples[i]
		if s.Offset != audioBase+uint64(i*50) || s.Size != 50 || s.DTS != int64(i*1000) || s.CTS != 0 || !s.IsKey {
			t.Fatalf("音频样本 %d 解析错误: %+v", i, s)
		}
	}
}

func TestBuildInitBoxesAndCencStripping(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run("encrypted="+strconv.FormatBool(encrypted), func(t *testing.T) {
			tracks := testMainTracks()
			if encrypted {
				tracks[0].entry = testAvcEntry(true)
				tracks[1].entry = testMp4aEntry(true)
			}
			data := buildTestMP4(tracks, 14000)
			info, err := ParseMP4Bytes(data)
			if err != nil {
				t.Fatalf("ParseMP4Bytes: %v", err)
			}
			if encrypted {
				if !info.Video.Encrypted || !info.Audio.Encrypted {
					t.Fatalf("应检测到加密轨道")
				}
				if info.Video.Codec != "avc1" || info.Audio.Codec != "mp4a" {
					t.Fatalf("加密轨道原始 codec 解析错误: %q %q", info.Video.Codec, info.Audio.Codec)
				}
			}
			initData, err := info.BuildInit()
			if err != nil {
				t.Fatalf("BuildInit: %v", err)
			}
			// 顶层盒子严格铺满。
			testWalkBoxes(t, initData, 0, len(initData))
			ftyp, ok := testFindBox(t, initData, 0, len(initData), "ftyp")
			if !ok || ftyp.start != 0 {
				t.Fatalf("init 缺少 ftyp")
			}
			moov := testDescend(t, initData, 0, len(initData), "moov")
			if _, ok := testFindBox(t, initData, moov.body, moov.end, "mvhd"); !ok {
				t.Fatalf("缺少 mvhd")
			}
			mvex := testDescend(t, initData, 0, len(initData), "moov", "mvex")
			trexCount := 0
			for at := mvex.body; at < mvex.end; {
				sz := int(binary.BigEndian.Uint32(initData[at : at+4]))
				if string(initData[at+4:at+8]) == "trex" {
					trexCount++
					body := at + 8
					if got := binary.BigEndian.Uint32(initData[body+8 : body+12]); got != 1 {
						t.Fatalf("trex default_sample_description_index=%d，想要 1", got)
					}
				}
				at += sz
			}
			if trexCount != 2 {
				t.Fatalf("mvex/trex 数量=%d，想要 2", trexCount)
			}
			testCheckStsdEntries(t, initData, map[string]string{"avc1": "avcC", "mp4a": "esds"})

			// stbl 的空表必须都是 0 entries。
			moovAt := moov.body
			for moovAt < moov.end {
				sz := int(binary.BigEndian.Uint32(initData[moovAt : moovAt+4]))
				if string(initData[moovAt+4:moovAt+8]) == "trak" {
					stbl := testDescend(t, initData, moovAt+8, moovAt+sz, "mdia", "minf", "stbl")
					for at := stbl.body; at < stbl.end; {
						bsz := int(binary.BigEndian.Uint32(initData[at : at+4]))
						kind := string(initData[at+4 : at+8])
						body := at + 8
						switch kind {
						case "stts", "stsc", "stco":
							if n := binary.BigEndian.Uint32(initData[body+4 : body+8]); n != 0 {
								t.Fatalf("%s entry_count=%d，想要 0", kind, n)
							}
						case "stsz":
							if n := binary.BigEndian.Uint32(initData[body+8 : body+12]); n != 0 {
								t.Fatalf("stsz sample_count=%d，想要 0", n)
							}
						}
						at += bsz
					}
				}
				moovAt += sz
			}
		})
	}
}

func TestBuildSegmentWindowsCoverAllSamples(t *testing.T) {
	tracks := testMainTracks()
	data := buildTestMP4(tracks, 14000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	fetch := testFileFetcher(t, data)

	// 记录每个样本在 mdat 里的字节，用来核对 fragment 数据。
	videoBytes := make([][]byte, 12)
	for i := 0; i < 12; i++ {
		sz := info.Video.Samples[i].Size
		videoBytes[i] = testSampleBytes(0, i, int(sz))
	}
	audioBytes := make([][]byte, 14)
	for i := 0; i < 14; i++ {
		audioBytes[i] = testSampleBytes(1, i, 50)
	}

	type windowExpect struct {
		start    float64
		vFrom    int
		vTo      int
		aFrom    int
		aTo      int
		videoTFD uint64
		audioTFD uint64
	}
	windows := []windowExpect{
		{0, 0, 5, 0, 4, 0, 0},
		{4, 5, 8, 4, 8, 3500, 4000},
		{8, 8, 12, 8, 14, 8000, 8000},
	}
	var collected []int
	for wi, w := range windows {
		seg, err := info.BuildSegment(context.Background(), w.start, 4, 0, uint32(wi+1), fetch)
		if err != nil {
			t.Fatalf("窗口 %v BuildSegment: %v", w.start, err)
		}
		if seg.Empty {
			t.Fatalf("窗口 %v 不应为空", w.start)
		}
		if seg.VideoStartIndex != w.vFrom || seg.VideoEndIndex != w.vTo {
			t.Fatalf("窗口 %v 视频样本范围=[%d,%d)，想要 [%d,%d)", w.start, seg.VideoStartIndex, seg.VideoEndIndex, w.vFrom, w.vTo)
		}
		if seg.AudioStartIndex != w.aFrom || seg.AudioEndIndex != w.aTo {
			t.Fatalf("窗口 %v 音频样本范围=[%d,%d)，想要 [%d,%d)", w.start, seg.AudioStartIndex, seg.AudioEndIndex, w.aFrom, w.aTo)
		}
		if seg.VideoTFDT != w.videoTFD || seg.AudioTFDT != w.audioTFD {
			t.Fatalf("窗口 %v tfdt video=%d audio=%d，想要 %d/%d", w.start, seg.VideoTFDT, seg.AudioTFDT, w.videoTFD, w.audioTFD)
		}
		if seg.VideoTimescale != 1000 || seg.AudioTimescale != 1000 {
			t.Fatalf("timescale 头错误")
		}
		for idx := w.vFrom; idx < w.vTo; idx++ {
			if !info.Video.Samples[idx].IsKey && idx == w.vFrom {
				t.Fatalf("窗口 %v 首样本不是关键帧", w.start)
			}
			collected = append(collected, idx)
		}
		moofSize, mdat, trafs := parseTestFragment(t, seg.Data)
		if len(trafs) != 2 {
			t.Fatalf("窗口 %v traf 数=%d，想要 2", w.start, len(trafs))
		}
		vt, at := trafs[0], trafs[1]
		if vt.TrackID != 1 || at.TrackID != 2 {
			t.Fatalf("track id 错误: %d %d", vt.TrackID, at.TrackID)
		}
		if vt.TFHDFlags != 0x020000 || at.TFHDFlags != 0x020000 {
			t.Fatalf("tfhd flags 应为 0x020000")
		}
		if vt.TFDTVer != 1 || at.TFDTVer != 1 {
			t.Fatalf("tfdt 应为 version 1")
		}
		if vt.TFDT != w.videoTFD || at.TFDT != w.audioTFD {
			t.Fatalf("窗口 %v moof tfdt=%d/%d，想要 %d/%d", w.start, vt.TFDT, at.TFDT, w.videoTFD, w.audioTFD)
		}
		wantFlag := uint32(0xB01)
		if vt.TRUNVer != 1 || vt.TRUNFlags != wantFlag || at.TRUNVer != 1 || at.TRUNFlags != wantFlag {
			t.Fatalf("trun 版本/flags 错误: %d/%x %d/%x", vt.TRUNVer, vt.TRUNFlags, at.TRUNVer, at.TRUNFlags)
		}
		if len(vt.Samples) != w.vTo-w.vFrom || len(at.Samples) != w.aTo-w.aFrom {
			t.Fatalf("窗口 %v trun 样本数错误", w.start)
		}
		if vt.DataOffset != int32(moofSize+8) {
			t.Fatalf("窗口 %v 视频 data_offset=%d，想要 %d", w.start, vt.DataOffset, moofSize+8)
		}
		var videoSizeSum uint32
		for _, s := range vt.Samples {
			videoSizeSum += s.Size
		}
		if at.DataOffset != int32(moofSize+8+int(videoSizeSum)) {
			t.Fatalf("窗口 %v 音频 data_offset=%d，想要 %d", w.start, at.DataOffset, moofSize+8+int(videoSizeSum))
		}
		// 核对每个视频样本的 duration / size / cts（ctsShift=0）。
		for i, s := range vt.Samples {
			idx := w.vFrom + i
			want := info.Video.Samples[idx]
			if s.Duration != want.Duration || s.Size != want.Size || int64(s.CTS) != want.CTS {
				t.Fatalf("窗口 %v 视频 trun 样本 %d: %+v，想要 dur=%d size=%d cts=%d",
					w.start, idx, s, want.Duration, want.Size, want.CTS)
			}
			got := mdat[func() uint64 {
				var pre uint64
				for _, prev := range vt.Samples[:i] {
					pre += uint64(prev.Size)
				}
				return pre
			}():][:s.Size]
			_ = got
		}
		// 直接从 mdat 按 offset/size 切片核对视频样本内容。
		vStart := int(vt.DataOffset) - (moofSize + 8)
		pos := vStart
		for i, s := range vt.Samples {
			idx := w.vFrom + i
			if pos+int(s.Size) > len(mdat) {
				t.Fatalf("窗口 %v mdat 越界", w.start)
			}
			if !bytes.Equal(mdat[pos:pos+int(s.Size)], videoBytes[idx]) {
				t.Fatalf("窗口 %v 视频样本 %d 内容不匹配", w.start, idx)
			}
			pos += int(s.Size)
		}
		aStart := int(at.DataOffset) - (moofSize + 8)
		pos = aStart
		for i, s := range at.Samples {
			idx := w.aFrom + i
			if pos+int(s.Size) > len(mdat) {
				t.Fatalf("窗口 %v 音频 mdat 越界", w.start)
			}
			if !bytes.Equal(mdat[pos:pos+int(s.Size)], audioBytes[idx]) {
				t.Fatalf("窗口 %v 音频样本 %d 内容不匹配", w.start, idx)
			}
			want := info.Audio.Samples[idx]
			if s.Duration != want.Duration || s.Size != want.Size {
				t.Fatalf("窗口 %v 音频 trun 样本 %d 不符", w.start, idx)
			}
			pos += int(s.Size)
		}
	}
	// 三次窗口收集到的视频样本序列必须与全集完全一致、不重不漏。
	if len(collected) != 12 {
		t.Fatalf("收集到 %d 个视频样本，想要 12：%v", len(collected), collected)
	}
	for i, idx := range collected {
		if idx != i {
			t.Fatalf("视频样本序列不连续：第 %d 个是 %d（全部=%v）", i, idx, collected)
		}
	}

	// 片尾前最后一段：start=12 虽已过最后一个关键帧，但还没到片尾（14s），
	// 必须返回 200 尾段并标记 EpisodeEnd，不能误报 204。
	tail, err := info.BuildSegment(context.Background(), 12, 4, 0, 99, fetch)
	if err != nil {
		t.Fatalf("start=12 BuildSegment: %v", err)
	}
	if tail.Empty || !tail.EpisodeEnd {
		t.Fatalf("start=12 应返回非空尾段且 EpisodeEnd=true: %+v", tail)
	}
	if tail.VideoStartIndex != 8 || tail.VideoEndIndex != 12 || tail.WindowStart != 8 || tail.WindowEnd != 14 {
		t.Fatalf("start=12 尾段范围错误: 样本=[%d,%d) 窗口=[%v,%v)", tail.VideoStartIndex, tail.VideoEndIndex, tail.WindowStart, tail.WindowEnd)
	}
	// 真正到达或超过本集片尾才返回空段（204 语义）。
	for _, start := range []float64{14, 20} {
		seg, err := info.BuildSegment(context.Background(), start, 4, 0, 99, fetch)
		if err != nil {
			t.Fatalf("start=%v BuildSegment: %v", start, err)
		}
		if !seg.Empty || !seg.EpisodeEnd {
			t.Fatalf("start=%v 应返回空段且 EpisodeEnd=true，实际 empty=%v episodeEnd=%v len=%d", start, seg.Empty, seg.EpisodeEnd, len(seg.Data))
		}
	}

	// base 偏移：视频 tfdt 与音频 tfdt 分别按各自 timescale 计算。
	seg, err := info.BuildSegment(context.Background(), 4, 4, 100, 7, fetch)
	if err != nil {
		t.Fatalf("base 分段失败: %v", err)
	}
	if seg.VideoTFDT != 103500 || seg.AudioTFDT != 104000 {
		t.Fatalf("base=100 tfdt video=%d audio=%d，想要 103500/104000", seg.VideoTFDT, seg.AudioTFDT)
	}
}

func TestBuildSegmentElstAndBFrames(t *testing.T) {
	video := testTrack{
		id: 1, handler: "vide", timescale: 1000, duration: 2000,
		widthRaw: 640 << 16, heightRaw: 360 << 16,
		entry:     testAvcEntry(false),
		durations: []uint32{500, 500, 500, 500},
		cts:       []int64{100, 200, 0, 100},
		keys:      []int{0, 2},
		stsc:      [][2]uint32{{1, 2}},
		sizes:     []uint32{10, 10, 10, 10},
		hasElst:   true, elstSegDur: 2000, elstMediaTime: 100,
	}
	audio := testTrack{
		id: 2, handler: "soun", timescale: 1000, duration: 500,
		entry:     testMp4aEntry(false),
		durations: []uint32{100, 100, 100, 100, 100},
		cts:       []int64{0, 0, 0, 0, 0},
		keys:      nil,
		stsc:      [][2]uint32{{1, 5}},
		sizes:     []uint32{20, 20, 20, 20, 20},
		hasElst:   true, elstSegDur: 500, elstMediaTime: 100,
	}
	data := buildTestMP4([]testTrack{video, audio}, 2000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	fetch := testFileFetcher(t, data)

	seg, err := info.BuildSegment(context.Background(), 0, 1, 0, 1, fetch)
	if err != nil {
		t.Fatalf("BuildSegment: %v", err)
	}
	if seg.Empty || seg.VideoStartIndex != 0 || seg.VideoEndIndex != 4 {
		t.Fatalf("视频窗口边界错误: %+v", seg)
	}
	// 音频 priming 帧（dts 0, edit 100）应被 elst 裁掉，从 sample1（dts 100）开始。
	if seg.AudioStartIndex != 1 || seg.AudioEndIndex != 5 {
		t.Fatalf("音频样本范围=[%d,%d)，想要 [1,5)", seg.AudioStartIndex, seg.AudioEndIndex)
	}
	if seg.VideoTFDT != 0 || seg.AudioTFDT != 0 {
		t.Fatalf("首窗 tfdt 应为 0/0，实际 %d/%d", seg.VideoTFDT, seg.AudioTFDT)
	}
	_, _, trafs := parseTestFragment(t, seg.Data)
	vt := trafs[0]
	// elst media_time=100，video raw tfdt = -100 < 0 → 钳到 0，ctts 整体减 100。
	wantCTS := []int32{0, 100, -100, 0}
	for i, s := range vt.Samples {
		if s.CTS != wantCTS[i] {
			t.Fatalf("视频样本 %d trun cts=%d，想要 %d", i, s.CTS, wantCTS[i])
		}
	}
	// 自洽验证：presentation = tfdt/ts + (累计 duration + cts)/ts = base + (dts + cts - elst)/ts。
	var accum int64
	firstDts := info.Video.Samples[0].DTS
	for i, s := range vt.Samples {
		src := info.Video.Samples[i]
		got := (float64(seg.VideoTFDT) + float64(accum+int64(s.CTS))) / float64(info.Video.Timescale)
		want := (src.DTS + src.CTS - info.Video.EditMediaTime - firstDts)
		// 这里直接比较整数 ticks，避免浮点误差。
		gotTicks := int64(seg.VideoTFDT) + accum + int64(s.CTS)
		wantTicks := int64(math.Round(0*float64(info.Video.Timescale))) + src.DTS + src.CTS - info.Video.EditMediaTime
		if gotTicks != wantTicks {
			t.Fatalf("视频样本 %d presentation ticks=%d，想要 %d（got=%v want=%v）", i, gotTicks, wantTicks, got, want)
		}
		accum += int64(s.Duration)
	}
	at := trafs[1]
	if at.TFDT != 0 || at.Samples[0].CTS != 0 {
		t.Fatalf("音频 tfdt/cts 应清零并去掉 priming：tfdt=%d cts=%d", at.TFDT, at.Samples[0].CTS)
	}

	// base=1：raw tfdt = 1000 - 100 = 900 ≥ 0，此时不再平移 cts。
	seg2, err := info.BuildSegment(context.Background(), 0, 1, 1.0, 2, fetch)
	if err != nil {
		t.Fatalf("base BuildSegment: %v", err)
	}
	if seg2.VideoTFDT != 1000 || seg2.AudioTFDT != 1000 {
		t.Fatalf("base=1 tfdt video=%d audio=%d，想要 1000/1000", seg2.VideoTFDT, seg2.AudioTFDT)
	}
	_, _, trafs2 := parseTestFragment(t, seg2.Data)
	vt2 := trafs2[0]
	for i, s := range vt2.Samples {
		src := info.Video.Samples[i]
		accum := int64(0)
		for _, prev := range vt2.Samples[:i] {
			accum += int64(prev.Duration)
		}
		gotTicks := int64(seg2.VideoTFDT) + accum + int64(s.CTS)
		wantTicks := int64(1000) + src.DTS + src.CTS - info.Video.EditMediaTime
		if gotTicks != wantTicks {
			t.Fatalf("base=1 视频样本 %d presentation ticks=%d，想要 %d", i, gotTicks, wantTicks)
		}
	}

	// 上面 -100 的 ctts 已经验证 trun v1 的有符号写回。
}

func TestBuildInitElstDwellAndEdtsAlignment(t *testing.T) {
	video := testTrack{
		id: 1, handler: "vide", timescale: 1000, duration: 2000,
		widthRaw: 640 << 16, heightRaw: 360 << 16,
		entry:     testAvcEntry(false),
		durations: []uint32{500, 500, 500, 500},
		cts:       []int64{100, 200, 0, 100},
		keys:      []int{0, 2},
		stsc:      [][2]uint32{{1, 2}},
		sizes:     []uint32{10, 10, 10, 10},
		hasElst:   true, elstDwellDur: 300, elstSegDur: 2000, elstMediaTime: 100,
	}
	audio := testTrack{
		id: 2, handler: "soun", timescale: 1000, duration: 500,
		entry:     testMp4aEntry(false),
		durations: []uint32{100, 100, 100, 100, 100},
		cts:       []int64{0, 0, 0, 0, 0},
		keys:      nil,
		stsc:      [][2]uint32{{1, 5}},
		sizes:     []uint32{20, 20, 20, 20, 20},
		hasElst:   true, elstDwellDur: 200, elstSegDur: 500, elstMediaTime: 100,
	}
	data := buildTestMP4([]testTrack{video, audio}, 2000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	// elst 首条是 media_time=-1 的 dwell，必须跳过取第一个有效 edit。
	if info.Video.EditMediaTime != 100 || info.Audio.EditMediaTime != 100 {
		t.Fatalf("EditMediaTime video=%d audio=%d，想要 100/100（跳过 dwell）", info.Video.EditMediaTime, info.Audio.EditMediaTime)
	}
	if math.Abs(info.Video.EditDuration-2.0) > 1e-9 || math.Abs(info.Audio.EditDuration-0.5) > 1e-9 {
		t.Fatalf("EditDuration video=%v audio=%v，想要 2.0/0.5（取有效 edit 的 segment_duration）", info.Video.EditDuration, info.Audio.EditDuration)
	}

	initData, err := info.BuildInit()
	if err != nil {
		t.Fatalf("BuildInit: %v", err)
	}
	testWalkBoxes(t, initData, 0, len(initData))
	moov := testDescend(t, initData, 0, len(initData), "moov")
	// 两条 trak 各自显式带 edts/elst：单条 media_time=0、rate=1.0，segment_duration 覆盖输出时长。
	traks := 0
	for at := moov.body; at < moov.end; {
		sz := int(binary.BigEndian.Uint32(initData[at : at+4]))
		if string(initData[at+4:at+8]) == "trak" {
			traks++
			edts := testDescend(t, initData, at+8, at+sz, "edts")
			elst, ok := testFindBox(t, initData, edts.body, edts.end, "elst")
			if !ok {
				t.Fatalf("trak %d 缺少 elst", traks)
			}
			body := elst.body
			if ver := initData[body]; ver != 0 {
				t.Fatalf("trak %d elst version=%d，想要 0", traks, ver)
			}
			count := binary.BigEndian.Uint32(initData[body+4 : body+8])
			if count != 1 {
				t.Fatalf("trak %d elst entry_count=%d，想要 1", traks, count)
			}
			segDur := binary.BigEndian.Uint32(initData[body+8 : body+12])
			mediaTime := int32(binary.BigEndian.Uint32(initData[body+12 : body+16]))
			rateInt := binary.BigEndian.Uint16(initData[body+16 : body+18])
			rateFrac := binary.BigEndian.Uint16(initData[body+18 : body+20])
			if mediaTime != 0 || rateInt != 1 || rateFrac != 0 {
				t.Fatalf("trak %d elst media_time=%d rate=%d/%d，想要 0 / 1/0", traks, mediaTime, rateInt, rateFrac)
			}
			if traks == 1 && segDur != 2000 {
				t.Fatalf("视频 elst segment_duration=%d，想要 2000", segDur)
			}
			if traks == 2 && segDur != 400 {
				t.Fatalf("音频 elst segment_duration=%d，想要 400", segDur)
			}
		}
		at += sz
	}
	if traks != 2 {
		t.Fatalf("init 应含 2 条 trak，实际 %d", traks)
	}

	// segment 时间轴与 init 声明一致：首样本 presentation = base + effPresentationSec。
	fetch := testFileFetcher(t, data)
	seg, err := info.BuildSegment(context.Background(), 0, 1, 0, 1, fetch)
	if err != nil {
		t.Fatalf("BuildSegment: %v", err)
	}
	_, _, trafs := parseTestFragment(t, seg.Data)
	vt := trafs[0]
	if firstPres := int64(vt.TFDT) + int64(vt.Samples[0].CTS); firstPres != 0 {
		t.Fatalf("首视频样本 presentation ticks=%d，想要 0（与 init elst media_time=0 起点一致）", firstPres)
	}
	if at := trafs[1]; at.TFDT != 0 || at.Samples[0].CTS != 0 {
		t.Fatalf("首音频样本 tfdt=%d cts=%d，想要 0/0", at.TFDT, at.Samples[0].CTS)
	}
}

func TestBuildInitNoAudioAndHEVCCodec(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run("encrypted="+strconv.FormatBool(encrypted), func(t *testing.T) {
			tracks := []testTrack{{
				id: 1, handler: "vide", timescale: 90000, duration: 90000,
				widthRaw: 640 << 16, heightRaw: 360 << 16,
				entry:     testHevcEntry(encrypted),
				durations: []uint32{3000, 3000},
				cts:       []int64{0, 0},
				keys:      []int{0},
				stsc:      [][2]uint32{{1, 2}},
				sizes:     []uint32{10, 10},
			}}
			data := buildTestMP4(tracks, 1000)
			info, err := ParseMP4Bytes(data)
			if err != nil {
				t.Fatalf("ParseMP4Bytes: %v", err)
			}
			if info.Audio != nil {
				t.Fatalf("不应解析出音轨")
			}
			wantCodec := "hvc1.1.6.L93.B0"
			if info.Video.Codec != "hvc1" || info.Video.CodecString != wantCodec {
				t.Fatalf("codec=%q codecString=%q，想要 hvc1 / %s", info.Video.Codec, info.Video.CodecString, wantCodec)
			}
			wantMime := `video/mp4; codecs="hvc1.1.6.L93.B0"`
			if info.Mime != wantMime {
				t.Fatalf("Mime=%q，想要 %q", info.Mime, wantMime)
			}
			initData, err := info.BuildInit()
			if err != nil {
				t.Fatalf("BuildInit: %v", err)
			}
			testWalkBoxes(t, initData, 0, len(initData))
			testCheckStsdEntries(t, initData, map[string]string{"hvc1": "hvcC"})
			if bytes.Contains(initData, []byte("sinf")) || bytes.Contains(initData, []byte("mp4a")) {
				t.Fatalf("init 不应包含 sinf 或音轨")
			}
		})
	}
}

func TestBuildSegmentSparseKeyframesAdvancesWindowEnd(t *testing.T) {
	// 30 秒片源，关键帧只在 0s / 12s / 24s（稀疏 GOP）。
	const totalSamples = 30
	videoSizes := make([]uint32, totalSamples)
	videoDurations := make([]uint32, totalSamples)
	videoCTS := make([]int64, totalSamples)
	for i := range videoSizes {
		videoSizes[i] = uint32(100 + i)
		videoDurations[i] = 1000
	}
	video := testTrack{
		id: 1, handler: "vide", timescale: 1000, duration: 30000,
		widthRaw: 640 << 16, heightRaw: 360 << 16,
		entry:     testAvcEntry(false),
		durations: videoDurations,
		cts:       videoCTS,
		keys:      []int{0, 12, 24},
		stsc:      [][2]uint32{{1, totalSamples}},
		sizes:     videoSizes,
		hasElst:   true, elstSegDur: 30000, elstMediaTime: 0,
	}
	audioSizes := make([]uint32, totalSamples)
	audioDurations := make([]uint32, totalSamples)
	audioCTS := make([]int64, totalSamples)
	for i := range audioSizes {
		audioSizes[i] = 50
		audioDurations[i] = 1000
	}
	audio := testTrack{
		id: 2, handler: "soun", timescale: 1000, duration: 30000,
		entry:     testMp4aEntry(false),
		durations: audioDurations,
		cts:       audioCTS,
		keys:      nil,
		stsc:      [][2]uint32{{1, totalSamples}},
		sizes:     audioSizes,
		fixedSize: 50,
		hasElst:   true, elstSegDur: 30000, elstMediaTime: 0,
	}
	data := buildTestMP4([]testTrack{video, audio}, 30000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	fetch := testFileFetcher(t, data)

	// 1) seek 落在第一个 GOP 内部（start=4）：窗口从“不超过 start 的最后一个关键帧”0s 开始，
	//    到下一个关键帧 12s 结束；覆盖 4~12s 不跳片，也不能误报 EpisodeEnd。
	mid, err := info.BuildSegment(context.Background(), 4, 4, 0, 1, fetch)
	if err != nil || mid.Empty {
		t.Fatalf("GOP 中间起点不应为空: err=%v", err)
	}
	if mid.WindowStart > 4 || mid.WindowEnd <= 4 || mid.WindowEnd < 12-1e-6 {
		t.Fatalf("start=4 窗口 = [%v,%v)，应覆盖 4~12s", mid.WindowStart, mid.WindowEnd)
	}
	if mid.VideoStartIndex != 0 || mid.VideoEndIndex != 12 {
		t.Fatalf("start=4 视频样本 = [%d,%d)，想要 [0,12)", mid.VideoStartIndex, mid.VideoEndIndex)
	}
	if mid.WindowStart != 0 || mid.WindowEnd != 12 || mid.EpisodeEnd {
		t.Fatalf("start=4 窗口/集尾 = [%v,%v)/%v，想要 [0,12)/false", mid.WindowStart, mid.WindowEnd, mid.EpisodeEnd)
	}

	// 2) 按 WindowEnd 连续推进：12 → 24 → 30，样本拼接后必须不重不漏覆盖全集。
	first, err := info.BuildSegment(context.Background(), 0, 4, 0, 2, fetch)
	if err != nil || first.Empty || first.WindowStart != 0 || first.WindowEnd != 12 || first.EpisodeEnd {
		t.Fatalf("首段异常: err=%v seg=%+v", err, first)
	}
	if first.VideoStartIndex != 0 || first.VideoEndIndex != 12 {
		t.Fatalf("首段视频样本 = [%d,%d)，想要 [0,12)", first.VideoStartIndex, first.VideoEndIndex)
	}
	second, err := info.BuildSegment(context.Background(), 12.0007, 4, 0, 3, fetch)
	if err != nil || second.Empty || second.EpisodeEnd {
		t.Fatalf("第二段异常: err=%v seg=%+v", err, second)
	}
	if second.VideoStartIndex != 12 || second.VideoEndIndex != 24 || second.WindowStart != 12 || second.WindowEnd != 24 {
		t.Fatalf("第二段样本/窗口错误: 样本=[%d,%d) 窗口=[%v,%v)", second.VideoStartIndex, second.VideoEndIndex, second.WindowStart, second.WindowEnd)
	}
	third, err := info.BuildSegment(context.Background(), 24, 4, 0, 4, fetch)
	if err != nil || third.Empty {
		t.Fatalf("第三段不应为空: err=%v", err)
	}
	if third.VideoStartIndex != 24 || third.VideoEndIndex != totalSamples || third.WindowStart != 24 || third.WindowEnd != 30 || !third.EpisodeEnd {
		t.Fatalf("第三段应为片尾 [24,30) 且 EpisodeEnd=true: %+v", third)
	}
	if got := append(append(append([]int(nil), rangeInts(first.VideoStartIndex, first.VideoEndIndex)...), rangeInts(second.VideoStartIndex, second.VideoEndIndex)...), rangeInts(third.VideoStartIndex, third.VideoEndIndex)...); len(got) != totalSamples {
		t.Fatalf("连续三段收集到 %d 个样本，想要 %d: %v", len(got), totalSamples, got)
	} else {
		for i, idx := range got {
			if idx != i {
				t.Fatalf("样本拼接不连续：第 %d 个是 %d", i, idx)
			}
		}
	}

	// 3) start=25（最后一个 GOP 内、且 start+dur 越过片尾）：必须返回 200 尾段直到片尾，
	//    不能再返回 Empty/204 让前端丢掉最后 5 秒。
	tail, err := info.BuildSegment(context.Background(), 25, 4, 0, 5, fetch)
	if err != nil {
		t.Fatalf("start=25 BuildSegment: %v", err)
	}
	if tail.Empty || len(tail.Data) == 0 {
		t.Fatalf("start=25 不应为空段（应为 200 尾段）")
	}
	if tail.VideoStartIndex != 24 || tail.VideoEndIndex != totalSamples || tail.WindowStart != 24 || tail.WindowEnd != 30 || !tail.EpisodeEnd {
		t.Fatalf("start=25 尾段错误: %+v", tail)
	}
	_, _, tailTrafs := parseTestFragment(t, tail.Data)
	if tailTrafs[0].TFDT != 24000 || len(tailTrafs[0].Samples) != totalSamples-24 {
		t.Fatalf("start=25 视频 traf 错误: tfdt=%d samples=%d", tailTrafs[0].TFDT, len(tailTrafs[0].Samples))
	}
	// 尾段第一帧的 presentation = base + WindowStart 且与 tfdt/cts 自洽。
	if got, want := float64(tailTrafs[0].TFDT)/1000, tail.WindowStart; math.Abs(got-want) > 1e-6 {
		t.Fatalf("start=25 首帧 presentation=%v，想要 WindowStart=%v", got, want)
	}

	// 4) start=30（>= duration）：才允许返回空段（HTTP 204 语义）并标记 EpisodeEnd。
	eof, err := info.BuildSegment(context.Background(), 30, 4, 0, 6, fetch)
	if err != nil {
		t.Fatalf("start=30 BuildSegment: %v", err)
	}
	if !eof.Empty || !eof.EpisodeEnd {
		t.Fatalf("start=30 应返回 Empty 且 EpisodeEnd=true，实际 %+v", eof)
	}

	// 5) base 偏移：从更早的关键帧起始时，首帧全剧时间 = base + WindowStart。
	withBase, err := info.BuildSegment(context.Background(), 4, 4, 10, 7, fetch)
	if err != nil || withBase.Empty {
		t.Fatalf("base BuildSegment: %v", err)
	}
	_, _, baseTrafs := parseTestFragment(t, withBase.Data)
	if baseTrafs[0].TFDT != 10000 {
		t.Fatalf("base=10 从关键帧 0 起始 tfdt=%d，想要 10000（= base + WindowStart=%v）", baseTrafs[0].TFDT, withBase.WindowStart)
	}
}

func TestBuildSegmentCrossEpisodeAudioVideoStartAlignment(t *testing.T) {
	makeEpisode := func(seconds int) ([]byte, *MP4Info) {
		t.Helper()
		videoSizes := make([]uint32, seconds)
		videoDurations := make([]uint32, seconds)
		videoCTS := make([]int64, seconds)
		keys := make([]int, 0, seconds)
		for i := 0; i < seconds; i++ {
			videoSizes[i] = uint32(100 + i)
			videoDurations[i] = 1000
			keys = append(keys, i)
		}
		video := testTrack{
			id: 1, handler: "vide", timescale: 1000, duration: uint32(seconds * 1000),
			widthRaw: 640 << 16, heightRaw: 360 << 16,
			entry:     testAvcEntry(false),
			durations: videoDurations,
			cts:       videoCTS,
			keys:      keys,
			stsc:      [][2]uint32{{1, uint32(seconds)}},
			sizes:     videoSizes,
			hasElst:   true, elstSegDur: uint32(seconds * 1000), elstMediaTime: 0,
		}
		audioSizes := make([]uint32, seconds)
		audioDurations := make([]uint32, seconds)
		audioCTS := make([]int64, seconds)
		for i := 0; i < seconds; i++ {
			audioSizes[i] = 50
			audioDurations[i] = 1000
		}
		audio := testTrack{
			id: 2, handler: "soun", timescale: 1000, duration: uint32(seconds * 1000),
			entry:     testMp4aEntry(false),
			durations: audioDurations,
			cts:       audioCTS,
			keys:      nil,
			stsc:      [][2]uint32{{1, uint32(seconds)}},
			sizes:     audioSizes,
			fixedSize: 50,
			hasElst:   true, elstSegDur: uint32(seconds * 1000), elstMediaTime: 0,
		}
		data := buildTestMP4([]testTrack{video, audio}, uint32(seconds*1000))
		info, err := ParseMP4Bytes(data)
		if err != nil {
			t.Fatalf("ParseMP4Bytes: %v", err)
		}
		return data, info
	}

	ep1Data, ep1 := makeEpisode(4)
	ep2Data, ep2 := makeEpisode(5)

	// 第 1 集尾段（2~4s）。
	tail, err := ep1.BuildSegment(context.Background(), 2, 2, 0, 1, testFileFetcher(t, ep1Data))
	if err != nil || tail.Empty || !tail.EpisodeEnd || tail.WindowStart != 2 || tail.WindowEnd != 4 {
		t.Fatalf("第 1 集尾段异常: err=%v seg=%+v", err, tail)
	}
	// 第 2 集从 0 开始，接在第 1 集结束的全局时间轴上（base=4s）。
	first, err := ep2.BuildSegment(context.Background(), 0, 2, 4, 2, testFileFetcher(t, ep2Data))
	if err != nil || first.Empty || first.WindowStart != 0 || first.WindowEnd != 2 || first.EpisodeEnd {
		t.Fatalf("第 2 集首段异常: err=%v seg=%+v", err, first)
	}

	_, _, tailTrafs := parseTestFragment(t, tail.Data)
	_, _, firstTrafs := parseTestFragment(t, first.Data)
	startPTS := func(trafs []testTrafParsed, trackID uint32, timescale float64) (float64, float64, *testTrafParsed) {
		for i := range trafs {
			if trafs[i].TrackID != trackID {
				continue
			}
			tr := &trafs[i]
			if len(tr.Samples) == 0 {
				t.Fatalf("track %d 没有样本", trackID)
			}
			return float64(tr.TFDT)/timescale + float64(tr.Samples[0].CTS)/timescale, float64(tr.TFDT) / timescale, tr
		}
		t.Fatalf("未找到 track %d 的 traf", trackID)
		return 0, 0, nil
	}

	// 相邻分段/跨集边界：第 1 集视频尾段与第 2 集首段都从各自全局时间轴起点呈现；
	// 第 2 集首样本必须是关键帧，音视频起点均对齐 base=4s 且时间差在 1 帧内。
	tailVideoPTS, _, _ := startPTS(tailTrafs, 1, 1000)
	if math.Abs(tailVideoPTS-2) > 0.002 {
		t.Fatalf("第 1 集尾段视频首帧 PTS=%v，想要 2s", tailVideoPTS)
	}
	firstVideoPTS, firstVideoTFDT, firstVideoTraf := startPTS(firstTrafs, 1, 1000)
	firstAudioPTS, firstAudioTFDT, _ := startPTS(firstTrafs, 2, 1000)
	if math.Abs(firstVideoPTS-4) > 0.002 || math.Abs(firstAudioPTS-4) > 0.002 {
		t.Fatalf("第 2 集首段音视频起点未对齐 base=4s：video=%v audio=%v", firstVideoPTS, firstAudioPTS)
	}
	if math.Abs(firstVideoTFDT-4) > 0.0005 || math.Abs(firstAudioTFDT-4) > 0.0005 {
		t.Fatalf("第 2 集首段 tfdt 未接上全局时间轴：video=%v audio=%v，想要 4s", firstVideoTFDT, firstAudioTFDT)
	}
	if math.Abs(firstVideoPTS-firstAudioPTS) > 0.034 {
		t.Fatalf("第 2 集首帧音视频起点差 %v，超过 1 帧", math.Abs(firstVideoPTS-firstAudioPTS))
	}
	if !ep2.Video.Samples[first.VideoStartIndex].IsKey || firstVideoTraf == nil || len(firstVideoTraf.Samples) == 0 {
		t.Fatalf("第 2 集首视频样本不是关键帧（VideoStartIndex=%d）", first.VideoStartIndex)
	}
}

func TestVideoSeamDurationAlignsCrossEpisodeVideoDecode(t *testing.T) {
	makeEpisode := func(audioTailMillis uint32) ([]byte, *MP4Info) {
		t.Helper()
		videoSizes := []uint32{100, 101, 102, 103}
		videoDurations := []uint32{1000, 1000, 1000, 1000}
		video := testTrack{
			id: 1, handler: "vide", timescale: 1000, duration: 4000,
			widthRaw: 640 << 16, heightRaw: 360 << 16,
			entry: testAvcEntry(false), durations: videoDurations,
			cts: make([]int64, 4), keys: []int{0, 1, 2, 3},
			stsc: [][2]uint32{{1, 4}}, sizes: videoSizes,
			hasElst: true, elstSegDur: 4000,
		}
		audioSizes := []uint32{50, 50, 50, 50}
		audioDurations := []uint32{1000, 1000, 1000, 1000 + audioTailMillis}
		audio := testTrack{
			id: 2, handler: "soun", timescale: 1000, duration: 4000 + audioTailMillis,
			entry: testMp4aEntry(false), durations: audioDurations,
			cts: make([]int64, 4), stsc: [][2]uint32{{1, 4}}, sizes: audioSizes, fixedSize: 50,
			hasElst: true, elstSegDur: 4000 + audioTailMillis,
		}
		data := buildTestMP4([]testTrack{video, audio}, 4000+audioTailMillis)
		info, err := ParseMP4Bytes(data)
		if err != nil {
			t.Fatalf("ParseMP4Bytes: %v", err)
		}
		return data, info
	}

	// 音频轨/MVHD 比视频解码结束晚 250ms，模拟真实分集（AAC priming/尾部音频）。
	ep1Data, ep1 := makeEpisode(250)
	ep2Data, ep2 := makeEpisode(0)
	if math.Abs(ep1.Duration-4.25) > 1e-6 {
		t.Fatalf("ep1.Duration=%v，想要 4.25", ep1.Duration)
	}
	seam := ep1.VideoSeamDuration()
	if math.Abs(seam-4.0) > 1e-6 {
		t.Fatalf("VideoSeamDuration=%v，想要 4.0（视频解码结束点）", seam)
	}
	tail, err := ep1.BuildSegment(context.Background(), 2, 2, 0, 1, testFileFetcher(t, ep1Data))
	if err != nil || tail.Empty {
		t.Fatalf("ep1 tail: err=%v seg=%+v", err, tail)
	}
	// 下一集按视频解码结束点 seam 作为 base，与按音频时长 4.25 相比应使 tfdt 连续。
	first, err := ep2.BuildSegment(context.Background(), 0, 2, seam, 2, testFileFetcher(t, ep2Data))
	if err != nil || first.Empty {
		t.Fatalf("ep2 first: err=%v seg=%+v", err, first)
	}
	_, _, tailTrafs := parseTestFragment(t, tail.Data)
	_, _, firstTrafs := parseTestFragment(t, first.Data)
	var tailVideoEnd uint64
	for _, tr := range tailTrafs {
		if tr.TrackID != 1 {
			continue
		}
		tailVideoEnd = tr.TFDT
		for _, s := range tr.Samples {
			tailVideoEnd += uint64(s.Duration)
		}
	}
	var firstVideo *testTrafParsed
	for i := range firstTrafs {
		if firstTrafs[i].TrackID == 1 {
			firstVideo = &firstTrafs[i]
			break
		}
	}
	if firstVideo == nil || len(firstVideo.Samples) == 0 {
		t.Fatalf("ep2 首段缺少视频 traf")
	}
	if tailVideoEnd != 4000 || firstVideo.TFDT != tailVideoEnd {
		t.Fatalf("跨集视频解码时间戳不连续：ep1末=%d ep2首=%d", tailVideoEnd, firstVideo.TFDT)
	}
	if !ep2.Video.Samples[first.VideoStartIndex].IsKey {
		t.Fatalf("ep2 首视频样本不是关键帧")
	}
}

func rangeInts(from, to int) []int {
	out := make([]int, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, i)
	}
	return out
}

// TestParseMP4MoovRejectsHugeCounts 验证畸形 stsc/stco/stsz/stts count 不会先大额分配内存。
func TestParseMP4MoovRejectsHugeCounts(t *testing.T) {
	// 构造一个极小的 stbl：只含固定大小 stsz + 恶意 count 的 stsc，盒子本身只有几十字节。
	// 先通过 ParseMP4Moov 的 moov 校验要求 ftpy? ParseMP4Moov 只要求根是 moov；构造嵌套 trak/mdia/minf/stbl/stsc。
	mkBox := func(kind string, payload ...[]byte) []byte {
		total := 8
		for _, p := range payload {
			total += len(p)
		}
		out := make([]byte, 8, total)
		out[3] = byte(total)
		out[4], out[5], out[6], out[7] = kind[0], kind[1], kind[2], kind[3]
		for _, p := range payload {
			out = append(out, p...)
		}
		return out
	}
	u32 := func(v uint32) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }

	for _, kind := range []string{"stsc", "stco", "co64", "stts", "stss"} {
		// count=0xffffffff，但 box 实际数据长度不够
		mal := mkBox(kind, u32(0xffffffff), u32(1))
		stsz := mkBox("stsz", u32(0), u32(4), u32(10), u32(10), u32(10), u32(10))
		extra := [][]byte{mal}
		if kind != "stsc" {
			stsc := mkBox("stsc", u32(1), u32(1), u32(4), u32(1))
			extra = append([][]byte{stsc}, extra...)
		}
		stblPayload := [][]byte{stsz}
		stblPayload = append(stblPayload, extra...)
		moov := mkBox("moov", mkBox("trak", mkBox("mdia", mkBox("minf", mkBox("stbl", stblPayload...)))))
		done := make(chan struct{})
		go func() {
			_, _ = ParseMP4Moov(moov)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s 恶意 count 导致解析卡死", kind)
		}
	}
}

func TestVideoSeamDurationUsesPresentationTimeWithCTTSAndElst(t *testing.T) {
	video := testTrack{
		id: 1, handler: "vide", timescale: 1000, duration: 4000,
		widthRaw: 640 << 16, heightRaw: 360 << 16,
		entry: testAvcEntry(false), durations: []uint32{1000, 1000, 1000, 1000},
		cts: []int64{2000, 0, 1000, 500}, keys: []int{0, 1, 2, 3},
		stsc: [][2]uint32{{1, 4}}, sizes: []uint32{100, 101, 102, 103},
		hasElst: true, elstSegDur: 3500, elstMediaTime: 1000,
	}
	data := buildTestMP4([]testTrack{video}, 4000)
	info, err := ParseMP4Bytes(data)
	if err != nil {
		t.Fatalf("ParseMP4Bytes: %v", err)
	}
	if info.Video == nil || info.Video.EditMediaTime != 1000 {
		t.Fatalf("EditMediaTime = %+v，想要 1000", info.Video)
	}
	if got := info.Video.Samples[0].CTS; got != 2000 {
		t.Fatalf("首样本 CTS = %d，想要 2000", got)
	}
	// max(DTS + CTS + Duration - EditMediaTime) / Timescale
	// = max(2000, 1000, 3000, 3500) / 1000 = 3.5s（旧 DTS+Duration 口径会算成 4.0s）。
	seam := info.VideoSeamDuration()
	if math.Abs(seam-3.5) > 1e-6 {
		t.Fatalf("VideoSeamDuration = %v，想要 3.5（按 presentation 结束点）", seam)
	}
}
