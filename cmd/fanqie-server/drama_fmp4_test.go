package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

// ---- 测试夹具：手拼一个 4 秒 30fps H.264 + 48kHz AAC 的明文 MP4 ----

func rtBox(kind string, payload ...[]byte) []byte {
	size := 8
	for _, p := range payload {
		size += len(p)
	}
	out := make([]byte, size)
	binary.BigEndian.PutUint32(out[:4], uint32(size))
	copy(out[4:8], kind)
	pos := 8
	for _, p := range payload {
		pos += copy(out[pos:], p)
	}
	return out
}

func rtU16(v uint16) []byte {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return b[:]
}

func rtU32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func rtFullBox(kind string, version byte, flags uint32, payload ...[]byte) []byte {
	vf := []byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}
	return rtBox(kind, append([][]byte{vf}, payload...)...)
}

var rtMatrix = []byte{
	0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x40, 0x00, 0x00, 0x00,
}

const (
	rtVideoSamples    = 120
	rtVideoTimescale  = 15360
	rtVideoDelta      = 512
	rtVideoSampleSize = 10
	rtAudioSamples    = 188
	rtAudioTimescale  = 48000
	rtAudioDelta      = 1024
	rtAudioSampleSize = 8
)

type rtFixture struct {
	data       []byte
	videoChunk uint64
	audioChunk uint64
}

func buildRemuxHTTPFixture() rtFixture {
	ftyp := rtBox("ftyp", []byte("isom"), rtU32(0x200), []byte("isomiso6mp41"))

	avcPrefix := make([]byte, 78)
	binary.BigEndian.PutUint16(avcPrefix[6:8], 1)
	binary.BigEndian.PutUint16(avcPrefix[24:26], 640)
	binary.BigEndian.PutUint16(avcPrefix[26:28], 360)
	binary.BigEndian.PutUint16(avcPrefix[40:42], 1)
	binary.BigEndian.PutUint16(avcPrefix[74:76], 0x0018)
	binary.BigEndian.PutUint16(avcPrefix[76:78], 0xFFFF)
	avcC := rtBox("avcC", []byte{1, 0x64, 0x00, 0x28, 0xFF, 0xE1, 0, 4, 0x67, 0x64, 0, 0x28})
	videoEntry := rtBox("avc1", avcPrefix, avcC)

	audioPrefix := make([]byte, 28)
	binary.BigEndian.PutUint16(audioPrefix[6:8], 1)
	binary.BigEndian.PutUint16(audioPrefix[16:18], 2)
	binary.BigEndian.PutUint16(audioPrefix[18:20], 16)
	binary.BigEndian.PutUint32(audioPrefix[24:28], 48000<<16)
	dsi := []byte{0x05, 2, 0x12, 0x10}
	dcd := append([]byte{0x04, 17, 0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, dsi...)
	esd := append([]byte{0x03, 22, 0, 1, 0}, dcd...)
	audioEntry := rtBox("mp4a", audioPrefix, rtFullBox("esds", 0, 0, esd))

	buildMoov := func(videoOff, audioOff uint32) []byte {
		mvhd := rtFullBox("mvhd", 0, 0,
			rtU32(0), rtU32(0), rtU32(1000), rtU32(4000),
			rtU32(0x00010000), rtU16(0x0100), rtU16(0), make([]byte, 8),
			rtMatrix, make([]byte, 24), rtU32(3))

		dinf := rtBox("dinf", rtFullBox("dref", 0, 0, rtU32(1), rtBox("url ", rtU32(1))))

		videoTkhd := rtFullBox("tkhd", 0, 3,
			rtU32(0), rtU32(0), rtU32(1), rtU32(0), rtU32(4000),
			make([]byte, 8), rtU16(0), rtU16(0), rtU16(0), rtU16(0),
			rtMatrix, rtU32(640<<16), rtU32(360<<16))
		videoMdhd := rtFullBox("mdhd", 0, 0,
			rtU32(0), rtU32(0), rtU32(rtVideoTimescale), rtU32(rtVideoSamples*rtVideoDelta),
			rtU16(0x55c4), rtU16(0))
		videoHdlr := rtFullBox("hdlr", 0, 0, rtU32(0), []byte("vide"), make([]byte, 12), []byte("VideoHandler\x00"))
		vmhd := rtFullBox("vmhd", 0, 1, rtU16(0), rtU16(0), rtU16(0), rtU16(0))
		videoStbl := rtBox("stbl",
			rtFullBox("stsd", 0, 0, rtU32(1), videoEntry),
			rtFullBox("stts", 0, 0, rtU32(1), rtU32(rtVideoSamples), rtU32(rtVideoDelta)),
			rtFullBox("stsc", 0, 0, rtU32(1), rtU32(1), rtU32(rtVideoSamples), rtU32(1)),
			rtFullBox("stsz", 0, 0, rtU32(rtVideoSampleSize), rtU32(rtVideoSamples)),
			rtFullBox("stco", 0, 0, rtU32(1), rtU32(videoOff)),
			rtFullBox("stss", 0, 0, rtU32(2), rtU32(1), rtU32(61)),
		)
		videoTrak := rtBox("trak", videoTkhd,
			rtBox("mdia", videoMdhd, videoHdlr, rtBox("minf", vmhd, dinf, videoStbl)))

		audioTkhd := rtFullBox("tkhd", 0, 3,
			rtU32(0), rtU32(0), rtU32(2), rtU32(0), rtU32(4000),
			make([]byte, 8), rtU16(0), rtU16(0), rtU16(0x0100), rtU16(0),
			rtMatrix, rtU32(0), rtU32(0))
		audioMdhd := rtFullBox("mdhd", 0, 0,
			rtU32(0), rtU32(0), rtU32(rtAudioTimescale), rtU32(rtAudioSamples*rtAudioDelta),
			rtU16(0x55c4), rtU16(0))
		audioHdlr := rtFullBox("hdlr", 0, 0, rtU32(0), []byte("soun"), make([]byte, 12), []byte("SoundHandler\x00"))
		smhd := rtFullBox("smhd", 0, 0, rtU16(0), rtU16(0))
		audioStbl := rtBox("stbl",
			rtFullBox("stsd", 0, 0, rtU32(1), audioEntry),
			rtFullBox("stts", 0, 0, rtU32(1), rtU32(rtAudioSamples), rtU32(rtAudioDelta)),
			rtFullBox("stsc", 0, 0, rtU32(1), rtU32(1), rtU32(rtAudioSamples), rtU32(1)),
			rtFullBox("stsz", 0, 0, rtU32(rtAudioSampleSize), rtU32(rtAudioSamples)),
			rtFullBox("stco", 0, 0, rtU32(1), rtU32(audioOff)),
		)
		audioTrak := rtBox("trak", audioTkhd,
			rtBox("mdia", audioMdhd, audioHdlr, rtBox("minf", smhd, dinf, audioStbl)))

		trex1 := rtFullBox("trex", 0, 0, rtU32(1), rtU32(1), rtU32(0), rtU32(0), rtU32(0))
		trex2 := rtFullBox("trex", 0, 0, rtU32(2), rtU32(1), rtU32(0), rtU32(0), rtU32(0))
		return rtBox("moov", mvhd, videoTrak, audioTrak, rtBox("mvex", trex1, trex2))
	}

	moov0 := buildMoov(0, 0)
	dataBase := uint64(len(ftyp) + len(moov0) + 8)
	videoChunk := dataBase
	audioChunk := dataBase + rtVideoSamples*rtVideoSampleSize
	moov := buildMoov(uint32(videoChunk), uint32(audioChunk))
	if len(moov) != len(moov0) {
		panic("测试 moov 长度不一致")
	}

	videoPayload := make([]byte, rtVideoSamples*rtVideoSampleSize)
	for i := range videoPayload {
		videoPayload[i] = byte(i*7 + 3)
	}
	audioPayload := make([]byte, rtAudioSamples*rtAudioSampleSize)
	for i := range audioPayload {
		audioPayload[i] = byte(100 + i)
	}
	mdat := rtBox("mdat", videoPayload, audioPayload)
	data := append(append(append([]byte(nil), ftyp...), moov...), mdat...)
	return rtFixture{data: data, videoChunk: videoChunk, audioChunk: audioChunk}
}

// serveRemuxFixture 起一个支持 Range 的本地静态文件服务，模拟明文 CDN。
func serveRemuxFixture(t *testing.T, data []byte, deny func(*http.Request) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deny != nil && deny(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		start, end, partial, ok := parseDramaCencRange(r.Header.Get("Range"), int64(len(data)))
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		}
		if r.Method != http.MethodHead {
			_, _ = w.Write(data[start : end+1])
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ---- 测试用 box / fragment 解析 ----

type rtParsedBox struct {
	kind  string
	start int
	body  int
	end   int
}

func rtParseBoxes(t *testing.T, b []byte, start, end int) []rtParsedBox {
	t.Helper()
	var out []rtParsedBox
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
			t.Fatalf("盒子 %q 尺寸非法 size=%d at=%d end=%d", kind, size, at, end)
		}
		out = append(out, rtParsedBox{kind: kind, start: at, body: at + hdr, end: at + size})
		at += size
	}
	if at != end {
		t.Fatalf("盒子没有铺满：at=%d end=%d", at, end)
	}
	return out
}

func rtFindBox(t *testing.T, b []byte, parent rtParsedBox, kind string) rtParsedBox {
	t.Helper()
	for _, c := range rtParseBoxes(t, b, parent.body, parent.end) {
		if c.kind == kind {
			return c
		}
	}
	t.Fatalf("%s 里找不到 %s", parent.kind, kind)
	return rtParsedBox{}
}

func rtDescend(t *testing.T, b []byte, parent rtParsedBox, kinds ...string) rtParsedBox {
	t.Helper()
	for _, k := range kinds {
		parent = rtFindBox(t, b, parent, k)
	}
	return parent
}

type rtTrunSample struct {
	Duration uint32
	Size     uint32
	CTS      int32
}

type rtTrafInfo struct {
	TrackID     uint32
	TFHDFlags   uint32
	TFDTVersion byte
	TFDT        uint64
	TrunVersion byte
	TrunFlags   uint32
	SampleCount uint32
	DataOffset  int32
	Samples     []rtTrunSample
}

func rtParseFragment(t *testing.T, data []byte) (moofSize int, trafs []rtTrafInfo) {
	t.Helper()
	top := rtParseBoxes(t, data, 0, len(data))
	if len(top) != 2 || top[0].kind != "moof" || top[1].kind != "mdat" {
		t.Fatalf("fragment 顶层应为 moof+mdat，实际 %v", top)
	}
	moof := top[0]
	if top[1].end != len(data) {
		t.Fatalf("mdat 没有铺满 fragment")
	}
	for _, c := range rtParseBoxes(t, data, moof.body, moof.end) {
		switch c.kind {
		case "mfhd":
			// sequence_number 只要求存在。
		case "traf":
			var info rtTrafInfo
			for _, tc := range rtParseBoxes(t, data, c.body, c.end) {
				switch tc.kind {
				case "tfhd":
					info.TFHDFlags = binary.BigEndian.Uint32(data[tc.body:tc.body+4]) & 0xFFFFFF
					info.TrackID = binary.BigEndian.Uint32(data[tc.body+4 : tc.body+8])
				case "tfdt":
					info.TFDTVersion = data[tc.body]
					if info.TFDTVersion == 1 {
						info.TFDT = binary.BigEndian.Uint64(data[tc.body+4 : tc.body+12])
					} else {
						info.TFDT = uint64(binary.BigEndian.Uint32(data[tc.body+4 : tc.body+8]))
					}
				case "trun":
					info.TrunVersion = data[tc.body]
					info.TrunFlags = binary.BigEndian.Uint32(data[tc.body:tc.body+4]) & 0xFFFFFF
					info.SampleCount = binary.BigEndian.Uint32(data[tc.body+4 : tc.body+8])
					off := tc.body + 8
					if info.TrunFlags&0x000001 != 0 {
						info.DataOffset = int32(binary.BigEndian.Uint32(data[off : off+4]))
						off += 4
					}
					if info.TrunFlags&0x000004 != 0 {
						off += 4
					}
					for i := uint32(0); i < info.SampleCount; i++ {
						var s rtTrunSample
						if info.TrunFlags&0x000100 != 0 {
							s.Duration = binary.BigEndian.Uint32(data[off : off+4])
							off += 4
						}
						if info.TrunFlags&0x000200 != 0 {
							s.Size = binary.BigEndian.Uint32(data[off : off+4])
							off += 4
						}
						if info.TrunFlags&0x000400 != 0 {
							off += 4
						}
						if info.TrunFlags&0x000800 != 0 {
							s.CTS = int32(binary.BigEndian.Uint32(data[off : off+4]))
							off += 4
						}
						info.Samples = append(info.Samples, s)
					}
					if off != tc.end {
						t.Fatalf("trun 解析没有对齐：off=%d end=%d", off, tc.end)
					}
				}
			}
			trafs = append(trafs, info)
		}
	}
	return moof.end, trafs
}

func rtCheckStsdEntry(t *testing.T, initData []byte, trak rtParsedBox, wantKind string) {
	t.Helper()
	stsd := rtDescend(t, initData, trak, "mdia", "minf", "stbl", "stsd")
	count := binary.BigEndian.Uint32(initData[stsd.body+4 : stsd.body+8])
	if count != 1 {
		t.Fatalf("stsd entry_count=%d，想要 1", count)
	}
	entryAt := stsd.body + 8
	entrySize := int(binary.BigEndian.Uint32(initData[entryAt : entryAt+4]))
	entryKind := string(initData[entryAt+4 : entryAt+8])
	if entryKind != wantKind {
		t.Fatalf("stsd entry=%q，想要 %q", entryKind, wantKind)
	}
	if entryAt+entrySize != stsd.end {
		t.Fatalf("stsd entry size=%d 没有对齐 stsd 末尾", entrySize)
	}
}

// ---- 测试 ----

func TestDramaRemuxInitAndSegment(t *testing.T) {
	fix := buildRemuxHTTPFixture()
	var sourceCalls atomic.Int32
	upstream := serveRemuxFixture(t, fix.data, nil)
	videoID := "7000000000000000001"
	g := &gateway{remuxSource: func(vid, quality string, hevcNative bool) (webapi.DramaSource, error) {
		sourceCalls.Add(1)
		return webapi.DramaSource{
			VideoID: vid, Quality: quality, URL: upstream.URL + "/" + t.Name() + ".mp4",
			Direct: true, Codec: "h264",
		}, nil
	}}
	handler := g.handleDramaRemux()

	// 1) init segment
	initReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/init?q=720p&hevc=0", nil)
	initRec := httptest.NewRecorder()
	handler(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("init status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	if ct := initRec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("init Content-Type=%q", ct)
	}
	wantMime := `video/mp4; codecs="avc1.640028, mp4a.40.2"`
	if got := initRec.Header().Get("X-Drama-Mime"); got != wantMime {
		t.Fatalf("X-Drama-Mime=%q，想要 %q", got, wantMime)
	}
	if got := initRec.Header().Get("X-Drama-Codec"); got != "h264" {
		t.Fatalf("X-Drama-Codec=%q，想要 h264", got)
	}
	if got := initRec.Header().Get("X-Drama-Duration"); got != "4.000000" {
		t.Fatalf("X-Drama-Duration=%q，想要 4.000000", got)
	}
	initBody := initRec.Body.Bytes()
	if got := initRec.Header().Get("Content-Length"); got != strconv.Itoa(len(initBody)) {
		t.Fatalf("init Content-Length=%q，body 实际 %d", got, len(initBody))
	}
	top := rtParseBoxes(t, initBody, 0, len(initBody))
	if len(top) != 2 || top[0].kind != "ftyp" || top[1].kind != "moov" {
		t.Fatalf("init 顶层应为 ftyp+moov，实际 %v", top)
	}
	moov := top[1]
	if bytes.Contains(initBody, []byte("sinf")) || bytes.Contains(initBody, []byte("encv")) || bytes.Contains(initBody, []byte("enca")) {
		t.Fatalf("init 不应包含 CENC 残留")
	}
	mvex := rtFindBox(t, initBody, moov, "mvex")
	trexes := rtParseBoxes(t, initBody, mvex.body, mvex.end)
	if len(trexes) != 2 || trexes[0].kind != "trex" || trexes[1].kind != "trex" {
		t.Fatalf("mvex 应含 2 个 trex，实际 %v", trexes)
	}
	// 用生产解析器反向校验 init 的 moov 结构、codec 串与空样本表。
	parsedInit, err := dramavid.ParseMP4Bytes(initBody)
	if err != nil {
		t.Fatalf("ParseMP4Bytes(init): %v", err)
	}
	if parsedInit.Mime != wantMime || parsedInit.Video.Codec != "avc1" || parsedInit.Audio == nil || parsedInit.Audio.Codec != "mp4a" {
		t.Fatalf("init 解析结果异常: mime=%q video=%q audio=%v", parsedInit.Mime, parsedInit.Video.Codec, parsedInit.Audio)
	}
	if len(parsedInit.Video.Samples) != 0 || len(parsedInit.Audio.Samples) != 0 {
		t.Fatalf("init 的 stbl 应为空样本表")
	}
	traks := rtParseBoxes(t, initBody, moov.body, moov.end)
	var trakBoxes []rtParsedBox
	for _, c := range traks {
		if c.kind == "trak" {
			trakBoxes = append(trakBoxes, c)
		}
	}
	if len(trakBoxes) != 2 {
		t.Fatalf("moov 里应有 2 条 trak，实际 %d", len(trakBoxes))
	}
	rtCheckStsdEntry(t, initBody, trakBoxes[0], "avc1")
	rtCheckStsdEntry(t, initBody, trakBoxes[1], "mp4a")

	// 2) segment [0,2) base=10
	segReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&hevc=0&start=0&dur=2&base=10", nil)
	segRec := httptest.NewRecorder()
	handler(segRec, segReq)
	if segRec.Code != http.StatusOK {
		t.Fatalf("segment status=%d body=%s", segRec.Code, segRec.Body.String())
	}
	if ct := segRec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("segment Content-Type=%q", ct)
	}
	if got := segRec.Header().Get("X-Drama-Video-Timescale"); got != strconv.Itoa(rtVideoTimescale) {
		t.Fatalf("X-Drama-Video-Timescale=%q", got)
	}
	if got := segRec.Header().Get("X-Drama-Audio-Timescale"); got != strconv.Itoa(rtAudioTimescale) {
		t.Fatalf("X-Drama-Audio-Timescale=%q", got)
	}
	if got := segRec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("segment Cache-Control=%q，想要 no-cache", got)
	}
	if got := segRec.Header().Get("X-Drama-Episode-End"); got != "" {
		t.Fatalf("非尾段不应带 X-Drama-Episode-End，得到 %q", got)
	}
	segBody := segRec.Body.Bytes()
	if got := segRec.Header().Get("Content-Length"); got != strconv.Itoa(len(segBody)) {
		t.Fatalf("segment Content-Length=%q，body 实际 %d", got, len(segBody))
	}
	moofSize, trafs := rtParseFragment(t, segBody)
	if len(trafs) != 2 {
		t.Fatalf("fragment 应有视频+音频 2 个 traf，实际 %d", len(trafs))
	}
	vt, at := trafs[0], trafs[1]
	wantVTfdt := uint64(math.Round(10 * float64(rtVideoTimescale)))
	if vt.TrackID != 1 || vt.TFHDFlags != 0x020000 || vt.TFDTVersion != 1 || vt.TFDT != wantVTfdt {
		t.Fatalf("视频 traf 头错误: %+v，想要 tfdt=%d", vt, wantVTfdt)
	}
	if vt.TrunVersion != 1 || vt.TrunFlags != 0x000B01 || vt.SampleCount != 60 || len(vt.Samples) != 60 {
		t.Fatalf("视频 trun 头错误: version=%d flags=0x%x count=%d", vt.TrunVersion, vt.TrunFlags, vt.SampleCount)
	}
	if vt.DataOffset != int32(moofSize+8) {
		t.Fatalf("视频 data_offset=%d，想要 moof+8=%d", vt.DataOffset, moofSize+8)
	}
	if vt.Samples[0].Duration != rtVideoDelta || vt.Samples[0].Size != rtVideoSampleSize || vt.Samples[0].CTS != 0 {
		t.Fatalf("视频首样本错误: %+v", vt.Samples[0])
	}
	wantATfdt := uint64(math.Round(10 * float64(rtAudioTimescale)))
	if at.TrackID != 2 || at.TFHDFlags != 0x020000 || at.TFDTVersion != 1 || at.TFDT != wantATfdt {
		t.Fatalf("音频 traf 头错误: %+v，想要 tfdt=%d", at, wantATfdt)
	}
	// 窗口 [0,2) 内音频样本：idx*1024/48000 < 2 → idx 0..93，共 94 个。
	if at.SampleCount != 94 || len(at.Samples) != 94 {
		t.Fatalf("音频样本数=%d，想要 94", at.SampleCount)
	}
	if at.DataOffset != int32(moofSize+8+60*rtVideoSampleSize) {
		t.Fatalf("音频 data_offset=%d，想要 %d", at.DataOffset, moofSize+8+60*rtVideoSampleSize)
	}
	if at.Samples[0].Duration != rtAudioDelta || at.Samples[0].Size != rtAudioSampleSize || at.Samples[0].CTS != 0 {
		t.Fatalf("音频首样本错误: %+v", at.Samples[0])
	}
	if len(segBody) != moofSize+8+60*rtVideoSampleSize+94*rtAudioSampleSize {
		t.Fatalf("segment 长度=%d 与样本表不符", len(segBody))
	}
	// 首视频样本字节应来自 fixture 的视频 chunk 开头。
	if !bytes.Equal(segBody[moofSize+8:moofSize+8+rtVideoSampleSize], fix.data[fix.videoChunk:fix.videoChunk+rtVideoSampleSize]) {
		t.Fatalf("首视频样本字节与源文件不一致")
	}

	// 3) 第二段 [2,4) base=14：首视频样本为关键帧 60，tfdt = 14s + 60*512 ticks。
	segReq2 := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&hevc=0&start=2&dur=2&base=14", nil)
	segRec2 := httptest.NewRecorder()
	handler(segRec2, segReq2)
	if segRec2.Code != http.StatusOK {
		t.Fatalf("segment2 status=%d body=%s", segRec2.Code, segRec2.Body.String())
	}
	moofSize2, trafs2 := rtParseFragment(t, segRec2.Body.Bytes())
	if len(trafs2) != 2 {
		t.Fatalf("segment2 应有 2 个 traf")
	}
	vt2, at2 := trafs2[0], trafs2[1]
	wantVTfdt2 := uint64(math.Round(14*float64(rtVideoTimescale))) + 60*rtVideoDelta
	if vt2.TFDT != wantVTfdt2 || vt2.SampleCount != 60 || vt2.DataOffset != int32(moofSize2+8) {
		t.Fatalf("segment2 视频 traf 错误: tfdt=%d（想要 %d）count=%d off=%d", vt2.TFDT, wantVTfdt2, vt2.SampleCount, vt2.DataOffset)
	}
	// 窗口 [2,4) 音频样本：idx 94..187，共 94 个。
	wantATfdt2 := uint64(math.Round(14*float64(rtAudioTimescale))) + 94*rtAudioDelta
	if at2.TFDT != wantATfdt2 || at2.SampleCount != 94 || at2.DataOffset != int32(moofSize2+8+60*rtVideoSampleSize) {
		t.Fatalf("segment2 音频 traf 错误: tfdt=%d（想要 %d）count=%d off=%d", at2.TFDT, wantATfdt2, at2.SampleCount, at2.DataOffset)
	}

	// 4) 超出本集末尾 → 204 空 body，仍带 timescale 头。
	eofReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&hevc=0&start=4&dur=2&base=20", nil)
	eofRec := httptest.NewRecorder()
	handler(eofRec, eofReq)
	if eofRec.Code != http.StatusNoContent || eofRec.Body.Len() != 0 {
		t.Fatalf("末尾 segment 应 204 空 body，实际 status=%d len=%d", eofRec.Code, eofRec.Body.Len())
	}
	if got := eofRec.Header().Get("X-Drama-Video-Timescale"); got != strconv.Itoa(rtVideoTimescale) {
		t.Fatalf("204 响应缺少 X-Drama-Video-Timescale: %q", got)
	}
	if got := eofRec.Header().Get("X-Drama-Episode-End"); got != "1" {
		t.Fatalf("204 响应必须带 X-Drama-Episode-End: 1，得到 %q", got)
	}

	// 3.5) 最后一个 GOP 内但未到片尾（start=3 < 4s）：必须 200 返回尾段并标集尾，不能 204。
	tailReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&hevc=0&start=3&dur=2&base=0", nil)
	tailRec := httptest.NewRecorder()
	handler(tailRec, tailReq)
	if tailRec.Code != http.StatusOK {
		t.Fatalf("尾段应 200，实际 status=%d body=%s", tailRec.Code, tailRec.Body.String())
	}
	if got := tailRec.Header().Get("X-Drama-Episode-End"); got != "1" {
		t.Fatalf("尾段应带 X-Drama-Episode-End: 1，得到 %q", got)
	}
	if got := tailRec.Header().Get("X-Drama-Segment-Start"); got != "2.000000" {
		t.Fatalf("尾段 X-Drama-Segment-Start=%q，想要 2.000000（起点<=start 的最后关键帧）", got)
	}
	if got := tailRec.Header().Get("X-Drama-Segment-End"); got != "4.000000" {
		t.Fatalf("尾段 X-Drama-Segment-End=%q，想要 4.000000", got)
	}
	_, tailTrafs := rtParseFragment(t, tailRec.Body.Bytes())
	if len(tailTrafs) != 2 || tailTrafs[0].TrackID != 1 || tailTrafs[0].SampleCount != 60 {
		t.Fatalf("尾段 fragment 异常: %+v", tailTrafs)
	}
	if tailTrafs[0].TFDT != 60*rtVideoDelta {
		t.Fatalf("尾段首帧 tfdt=%d，想要 %d（关键帧 2s）", tailTrafs[0].TFDT, 60*rtVideoDelta)
	}

	// 5) end 参数兼容：start=0&end=2 等价于 dur=2。
	endReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&hevc=0&start=0&end=2&base=0", nil)
	endRec := httptest.NewRecorder()
	handler(endRec, endReq)
	if endRec.Code != http.StatusOK {
		t.Fatalf("end 参数 segment status=%d", endRec.Code)
	}
	_, endTrafs := rtParseFragment(t, endRec.Body.Bytes())
	if len(endTrafs) != 2 || endTrafs[0].TFDT != 0 || endTrafs[0].SampleCount != 60 {
		t.Fatalf("end 参数切片结果错误: %+v", endTrafs)
	}

	// 6) 参数/方法校验。
	badReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?start=-1&dur=2", nil)
	badRec := httptest.NewRecorder()
	handler(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("start<0 应返回 400，实际 %d", badRec.Code)
	}
	postReq := httptest.NewRequest(http.MethodPost, "/drama-remux/"+videoID+"/init", nil)
	postRec := httptest.NewRecorder()
	handler(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应返回 405，实际 %d", postRec.Code)
	}
	if sourceCalls.Load() < 1 {
		t.Fatalf("应调用片源解析")
	}
}

func TestDramaRemuxHTTPRefreshOnForbidden(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	fix := buildRemuxHTTPFixture()
	var denyOld atomic.Bool
	oldPath := "/" + t.Name() + "-old.mp4"
	newPath := "/" + t.Name() + "-new.mp4"
	upstream := serveRemuxFixture(t, fix.data, func(r *http.Request) bool {
		return denyOld.Load() && r.URL.Path == oldPath
	})
	var sourceCalls atomic.Int32
	videoID := "7000000000000000002"
	g := &gateway{remuxSource: func(vid, quality string, hevcNative bool) (webapi.DramaSource, error) {
		n := sourceCalls.Add(1)
		path := oldPath
		if n > 1 {
			path = newPath
		}
		return webapi.DramaSource{VideoID: vid, Quality: quality, URL: upstream.URL + path, Direct: true, Codec: "h264"}, nil
	}}
	handler := g.handleDramaRemux()

	initReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/init?q=720p", nil)
	initRec := httptest.NewRecorder()
	handler(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("init status=%d body=%s", initRec.Code, initRec.Body.String())
	}

	// 旧直链开始 403：handler 应 ForgetDramaModel + 重新解析片源并重试成功。
	denyOld.Store(true)
	segReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&start=0&dur=2&base=0", nil)
	segRec := httptest.NewRecorder()
	handler(segRec, segReq)
	if segRec.Code != http.StatusOK {
		t.Fatalf("403 刷新后 segment status=%d body=%s", segRec.Code, segRec.Body.String())
	}
	if sourceCalls.Load() != 2 {
		t.Fatalf("片源解析调用次数=%d，想要 2（首次 + 403 刷新）", sourceCalls.Load())
	}
	_, trafs := rtParseFragment(t, segRec.Body.Bytes())
	if len(trafs) != 2 || trafs[0].TrackID != 1 || trafs[0].SampleCount != 60 {
		t.Fatalf("刷新后 fragment 异常: %+v", trafs)
	}
	if !strings.Contains(segRec.Header().Get("X-Drama-Mime"), "avc1.640028") {
		t.Fatalf("刷新后响应头缺少 X-Drama-Mime")
	}
}
