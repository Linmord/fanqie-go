package dramavid

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

// 纯 Go 的 MP4 → fMP4 无损重封装（remux）。
//
// 这里只做容器层拆装，不重编码任何像素或音频：
//   - ParseMP4Moov 解析 moov（含 stsd / stts / ctts / stss / stsc / stsz / stco /
//     co64 / edts elst），得到每个样本的文件偏移、解码时间、合成时间、关键帧标记；
//   - BuildInit 重建 ftyp + moov（含 mvex/trex），并把 CENC 加密样本描述
//     （encv/enca + sinf）剥成原始格式（avc1/hvc1/mp4a）；
//   - BuildSegment 按时间窗口切出一个 moof + mdat，样本字节通过 RangeFetcher
//     回调读取（本地文件 / 明文 CDN / CENC 解密后的区间都可以）。

// MP4Sample 是 demux 后的一个样本。
type MP4Sample struct {
	Offset   uint64 // 文件内绝对偏移
	Size     uint32
	DTS      int64 // 以 track timescale 为单位的解码时间（媒体时间轴，从 0 开始）
	CTS      int64 // composition time offset（ctts，可为负）
	Duration uint32
	IsKey    bool
}

// MP4Track 是一条轨道及其样本表。
type MP4Track struct {
	ID        uint32
	Handler   string // vide / soun ...
	Timescale uint32
	Duration  uint64 // mdhd duration，单位 Timescale

	Width  uint32 // tkhd width，16.16 定点原值
	Height uint32 // tkhd height，16.16 定点原值

	Codec       string // 清理后的样本格式，如 avc1 / hvc1 / mp4a
	CodecString string // MSE codec 串，如 avc1.640028 / mp4a.40.2
	Encrypted   bool
	EntryClean  []byte // 去掉 sinf 并改正格式后的 stsd entry（含 box 头，size 已更新）

	EditMediaTime int64   // elst 首项 media_time（>=0 时有效，否则 0）
	EditDuration  float64 // elst 首项 segment_duration 换算成秒（0 表示未知）
	elstPresent   bool

	// decodeBias 是 tfdt 相对原始 decode 时间轴允许减掉的偏移（<= EditMediaTime）。
	// 带 B 帧的视频首样本 DTS 可能小于 elst.media_time（因为 media_time 对齐的是
	// presentation），此时不能把 tfdt 减成负数，只能保留 decode 时间轴、把
	// EditMediaTime 换到 trun 的 cts 偏移里扣；音频 priming 样本被裁掉后首样本
	// DTS 已 >= EditMediaTime，可以直接按 elst 对齐到 0。
	decodeBias int64

	Samples []MP4Sample
}

// MP4Info 是一集视频的容器信息。
type MP4Info struct {
	Moov []byte

	MVHDTimescale uint32
	MVHDDuration  float64 // 秒

	Duration float64 // 本集时长（秒），优先 mvhd
	Mime     string  // 完整的 MSE mime，如 video/mp4; codecs="avc1.640028, mp4a.40.2"

	Video  *MP4Track
	Audio  *MP4Track
	Tracks []*MP4Track
}

// RemuxFetcher 读取文件 [start, end) 区间的字节。返回值必须恰好是 end-start 字节。
type RemuxFetcher func(ctx context.Context, start, end uint64) ([]byte, error)

// RemuxSegment 是 BuildSegment 的结果。
type RemuxSegment struct {
	Data            []byte
	Empty           bool
	VideoSamples    int
	AudioSamples    int
	VideoTFDT       uint64
	AudioTFDT       uint64
	VideoTimescale  uint32
	AudioTimescale  uint32
	VideoStartIndex int
	VideoEndIndex   int
	AudioStartIndex int
	AudioEndIndex   int
	// WindowStart/WindowEnd 是实际切出的片段在本集媒体时间轴上的起止秒（含关键帧对齐）。
	// 前端按 WindowEnd 推进拉流游标，避免关键帧间隔大于请求窗口时被误判为集尾。
	WindowStart float64
	WindowEnd   float64
	// EpisodeEnd 为 true 表示本片段已包含该集最后一个视频样本（或请求已到片尾）。
	EpisodeEnd bool
}

type mp4Box struct {
	kind  string
	start int
	body  int
	end   int
}

func mp4ReadBoxAt(b []byte, at, limit int) (mp4Box, error) {
	kind, hdr, size, err := cencHeader(b, at, uint64(limit-at))
	if err != nil {
		return mp4Box{}, err
	}
	return mp4Box{kind: string(kind[:]), start: at, body: at + int(hdr), end: at + int(size)}, nil
}

func mp4ChildBoxes(b []byte, start, end int) ([]mp4Box, error) {
	if start < 0 || end > len(b) || start > end {
		return nil, errors.New("MP4 盒子越界")
	}
	var out []mp4Box
	at := start
	for at+8 <= end {
		box, err := mp4ReadBoxAt(b, at, end)
		if err != nil {
			return nil, err
		}
		out = append(out, box)
		at = box.end
	}
	if at != end {
		return nil, errors.New("MP4 子盒子没有对齐到父盒子末尾")
	}
	return out, nil
}

func mp4FindChild(b []byte, parent mp4Box, kind string) (mp4Box, bool, error) {
	list, err := mp4ChildBoxes(b, parent.body, parent.end)
	if err != nil {
		return mp4Box{}, false, err
	}
	for _, c := range list {
		if c.kind == kind {
			return c, true, nil
		}
	}
	return mp4Box{}, false, nil
}

func mp4Descend(b []byte, parent mp4Box, kinds ...string) (mp4Box, bool, error) {
	cur := parent
	for _, kind := range kinds {
		next, ok, err := mp4FindChild(b, cur, kind)
		if err != nil || !ok {
			return mp4Box{}, ok, err
		}
		cur = next
	}
	return cur, true, nil
}

func mp4U16(b []byte, at int) (uint16, error) {
	if at < 0 || at+2 > len(b) {
		return 0, errors.New("MP4 结构被截断")
	}
	return binary.BigEndian.Uint16(b[at : at+2]), nil
}

func mp4U32(b []byte, at int) (uint32, error) {
	if at < 0 || at+4 > len(b) {
		return 0, errors.New("MP4 结构被截断")
	}
	return binary.BigEndian.Uint32(b[at : at+4]), nil
}

func mp4I32(b []byte, at int) (int32, error) {
	v, err := mp4U32(b, at)
	return int32(v), err
}

func mp4U64(b []byte, at int) (uint64, error) {
	if at < 0 || at+8 > len(b) {
		return 0, errors.New("MP4 结构被截断")
	}
	return binary.BigEndian.Uint64(b[at : at+8]), nil
}

func mp4I64(b []byte, at int) (int64, error) {
	v, err := mp4U64(b, at)
	return int64(v), err
}

// mp4CheckCountFits 在按 count 分配切片前校验盒子剩余字节是否装得下，
// 防止畸形 stsc/stsz/stco 等 count=0xffffffff 导致先分配数十 GB 内存。
func mp4CheckCountFits(b []byte, body, count int, entrySize int, start int) error {
	if count < 0 || entrySize <= 0 || start < body || start > len(b) {
		return errors.New("MP4 表 count 参数非法")
	}
	avail := len(b) - start
	if count > avail/entrySize {
		return errors.New("MP4 表 count 超出盒子剩余长度")
	}
	return nil
}

// ParseMP4Moov 解析一个完整的 moov 盒子（从 box 头开始，到盒子末尾结束）。
func ParseMP4Moov(moov []byte) (*MP4Info, error) {
	if len(moov) > 32<<20 {
		return nil, errors.New("moov 盒子过大")
	}
	root, err := mp4ReadBoxAt(moov, 0, len(moov))
	if err != nil {
		return nil, err
	}
	if root.kind != "moov" || root.end != len(moov) {
		return nil, errors.New("不是完整的 moov 盒子")
	}
	info := &MP4Info{Moov: append([]byte(nil), moov...)}

	children, err := mp4ChildBoxes(moov, root.body, root.end)
	if err != nil {
		return nil, err
	}
	var mvhd *mp4Box
	var traks []mp4Box
	for i := range children {
		c := children[i]
		switch c.kind {
		case "mvhd":
			if mvhd == nil {
				cp := c
				mvhd = &cp
			}
		case "trak":
			traks = append(traks, c)
		}
	}
	if mvhd != nil {
		v := moov[mvhd.body]
		var ts uint32
		var dur uint64
		if v == 1 {
			ts, err = mp4U32(moov, mvhd.body+20)
			if err != nil {
				return nil, err
			}
			dur, err = mp4U64(moov, mvhd.body+24)
			if err != nil {
				return nil, err
			}
		} else {
			ts, err = mp4U32(moov, mvhd.body+12)
			if err != nil {
				return nil, err
			}
			d32, derr := mp4U32(moov, mvhd.body+16)
			if derr != nil {
				return nil, derr
			}
			dur = uint64(d32)
		}
		info.MVHDTimescale = ts
		if ts > 0 && dur > 0 {
			info.MVHDDuration = float64(dur) / float64(ts)
		}
	}

	for _, trak := range traks {
		track, err := parseMP4Track(moov, trak, info.MVHDTimescale)
		if err != nil {
			return nil, err
		}
		if track == nil {
			continue
		}
		info.Tracks = append(info.Tracks, track)
		switch track.Handler {
		case "vide":
			if info.Video == nil {
				info.Video = track
			}
		case "soun":
			if info.Audio == nil && strings.HasPrefix(track.Codec, "mp4a") {
				info.Audio = track
			}
		}
	}
	if info.Video == nil {
		return nil, errors.New("MP4 里没有视频轨")
	}
	if info.MVHDDuration > 0 {
		info.Duration = info.MVHDDuration
	} else if info.Video.EditDuration > 0 {
		info.Duration = info.Video.EditDuration
	} else if info.Video.Timescale > 0 && info.Video.Duration > 0 {
		info.Duration = float64(info.Video.Duration) / float64(info.Video.Timescale)
	}
	if info.Duration <= 0 {
		// 兜底：取视频最后一个样本的 decode 结束时间。
		if n := len(info.Video.Samples); n > 0 && info.Video.Timescale > 0 {
			last := info.Video.Samples[n-1]
			info.Duration = float64(last.DTS+int64(last.Duration)-info.Video.EditMediaTime) / float64(info.Video.Timescale)
		}
	}
	parts := []string{info.Video.CodecString}
	if info.Audio != nil && info.Audio.CodecString != "" {
		parts = append(parts, info.Audio.CodecString)
	}
	info.Mime = `video/mp4; codecs="` + strings.Join(parts, ", ") + `"`
	return info, nil
}

// ParseMP4Bytes 从完整 MP4 字节里找出 moov 并解析。
func ParseMP4Bytes(data []byte) (*MP4Info, error) {
	moov, err := findMoovInBytes(data)
	if err != nil {
		return nil, err
	}
	return ParseMP4Moov(moov)
}

func findMoovInBytes(data []byte) ([]byte, error) {
	for at := 0; at+8 <= len(data); {
		box, err := mp4ReadBoxAt(data, at, len(data))
		if err != nil {
			return nil, err
		}
		if box.kind == "moov" {
			return append([]byte(nil), data[box.start:box.end]...), nil
		}
		at = box.end
	}
	return nil, errors.New("视频文件里没有 moov")
}

// ReadMP4MoovFile 用 ReadAt 扫描顶层盒子并读出 moov（同时支持 faststart 与尾部 moov）。
func ReadMP4MoovFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return readMoovFromReaderAt(f, st.Size())
}

func readMoovFromReaderAt(r io.ReaderAt, size int64) ([]byte, error) {
	if size < 16 {
		return nil, errors.New("MP4 文件太小")
	}
	var hdr [16]byte
	for pos := int64(0); pos+8 <= size; {
		n, rerr := r.ReadAt(hdr[:8], pos)
		if (rerr != nil && rerr != io.EOF) || n < 8 {
			return nil, errors.New("MP4 顶层盒子读取失败")
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		hdrLen := int64(8)
		if boxSize == 1 {
			n, rerr = r.ReadAt(hdr[8:16], pos+8)
			if (rerr != nil && rerr != io.EOF) || n < 8 {
				return nil, errors.New("MP4 大盒子头被截断")
			}
			v := binary.BigEndian.Uint64(hdr[8:16])
			if v > math.MaxInt64 {
				return nil, errors.New("MP4 盒子长度无效")
			}
			boxSize = int64(v)
			hdrLen = 16
		} else if boxSize == 0 {
			boxSize = size - pos
		}
		if boxSize < hdrLen || boxSize > size-pos {
			return nil, errors.New("MP4 盒子长度无效")
		}
		if kind == "moov" {
			if boxSize > 128<<20 {
				return nil, errors.New("moov 异常大")
			}
			buf := make([]byte, int(boxSize))
			if _, rerr = r.ReadAt(buf, pos); rerr != nil && rerr != io.EOF {
				return nil, rerr
			}
			return buf, nil
		}
		pos += boxSize
	}
	return nil, errors.New("视频文件里没有 moov")
}

// ParseMP4File 解析本地 MP4 文件的 moov。
func ParseMP4File(path string) (*MP4Info, error) {
	moov, err := ReadMP4MoovFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMP4Moov(moov)
}

func parseMP4Track(b []byte, trak mp4Box, mvhdTimescale uint32) (*MP4Track, error) {
	track := &MP4Track{}
	kids, err := mp4ChildBoxes(b, trak.body, trak.end)
	if err != nil {
		return nil, err
	}
	var mdia, edts *mp4Box
	for i := range kids {
		c := kids[i]
		switch c.kind {
		case "tkhd":
			ver := b[c.body]
			if ver == 1 {
				track.ID, err = mp4U32(b, c.body+20)
				if err != nil {
					return nil, err
				}
				track.Width, err = mp4U32(b, c.body+88)
				if err != nil {
					return nil, err
				}
				track.Height, err = mp4U32(b, c.body+92)
				if err != nil {
					return nil, err
				}
			} else {
				track.ID, err = mp4U32(b, c.body+12)
				if err != nil {
					return nil, err
				}
				track.Width, err = mp4U32(b, c.body+76)
				if err != nil {
					return nil, err
				}
				track.Height, err = mp4U32(b, c.body+80)
				if err != nil {
					return nil, err
				}
			}
		case "edts":
			cp := c
			edts = &cp
		case "mdia":
			cp := c
			mdia = &cp
		}
	}
	if mdia == nil {
		return nil, nil
	}
	if edts != nil {
		elst, ok, err := mp4FindChild(b, *edts, "elst")
		if err != nil {
			return nil, err
		}
		if ok && elst.body+8 <= elst.end {
			ver := b[elst.body]
			count, err := mp4U32(b, elst.body+4)
			if err != nil {
				return nil, err
			}
			if count > 0 {
				track.elstPresent = true
				entrySize := 12
				if ver == 1 {
					entrySize = 20
				}
				// elst 可能以 media_time == -1 的空编辑（dwell/empty edit）开头，
				// 这类条目不改变媒体时间起点；跳过它们，取第一个 media_time >= 0 的有效 edit。
				for i := uint32(0); i < count; i++ {
					entry := elst.body + 8 + int(i)*entrySize
					if entry+entrySize > elst.end {
						break
					}
					var segDur int64
					var mtime int64
					if ver == 1 {
						dur, derr := mp4U64(b, entry)
						if derr != nil {
							return nil, derr
						}
						mt, merr := mp4I64(b, entry+8)
						if merr != nil {
							return nil, merr
						}
						if dur <= math.MaxInt64 {
							segDur = int64(dur)
						}
						mtime = mt
					} else {
						dur, derr := mp4U32(b, entry)
						if derr != nil {
							return nil, derr
						}
						mt, merr := mp4I32(b, entry+4)
						if merr != nil {
							return nil, merr
						}
						segDur = int64(dur)
						mtime = int64(mt)
					}
					if mtime < 0 {
						continue
					}
					track.EditMediaTime = mtime
					if mvhdTimescale > 0 && segDur > 0 {
						track.EditDuration = float64(segDur) / float64(mvhdTimescale)
					}
					break
				}
			}
		}
	}

	mdiaKids, err := mp4ChildBoxes(b, mdia.body, mdia.end)
	if err != nil {
		return nil, err
	}
	var minf *mp4Box
	for i := range mdiaKids {
		c := mdiaKids[i]
		switch c.kind {
		case "mdhd":
			ver := b[c.body]
			if ver == 1 {
				track.Timescale, err = mp4U32(b, c.body+20)
				if err != nil {
					return nil, err
				}
				track.Duration, err = mp4U64(b, c.body+24)
				if err != nil {
					return nil, err
				}
			} else {
				track.Timescale, err = mp4U32(b, c.body+12)
				if err != nil {
					return nil, err
				}
				d, derr := mp4U32(b, c.body+16)
				if derr != nil {
					return nil, derr
				}
				track.Duration = uint64(d)
			}
		case "hdlr":
			if c.body+12 <= c.end {
				track.Handler = string(b[c.body+8 : c.body+12])
			}
		case "minf":
			cp := c
			minf = &cp
		}
	}
	if track.Timescale == 0 {
		return nil, errors.New("轨道 timescale 为 0")
	}
	if minf == nil {
		return nil, nil
	}
	stbl, ok, err := mp4Descend(b, *minf, "stbl")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("轨道缺少 stbl")
	}
	if err := parseMP4Stbl(b, stbl, track); err != nil {
		return nil, err
	}
	track.decodeBias = computeDecodeBias(track)
	return track, nil
}

// computeDecodeBias 选择本轨 tfdt 的解码时间基准：
// 若所有“有效样本”（presentation 终点落在 elst.media_time 之后的样本）的 DTS
// 都 >= EditMediaTime，就可以把 media_time 直接从 tfdt 里减掉（音频常态）；
// 否则（典型是带 B 帧的 H.264 视频首样本 DTS=0 < media_time=2 帧）只能保留
// decode 时间轴，改从 trun 的 cts 偏移里减 media_time。
func computeDecodeBias(track *MP4Track) int64 {
	edit := track.EditMediaTime
	if edit <= 0 {
		return 0
	}
	sawUsable := false
	for _, s := range track.Samples {
		if s.DTS+s.CTS+int64(s.Duration) <= edit {
			continue
		}
		sawUsable = true
		if s.DTS < edit {
			return 0
		}
	}
	if !sawUsable {
		return 0
	}
	return edit
}

func parseMP4Stbl(b []byte, stbl mp4Box, track *MP4Track) error {
	kids, err := mp4ChildBoxes(b, stbl.body, stbl.end)
	if err != nil {
		return err
	}
	var stsd, stts, ctts, stss, stsc, stsz, stco, co64 *mp4Box
	for i := range kids {
		c := kids[i]
		switch c.kind {
		case "stsd":
			cp := c
			stsd = &cp
		case "stts":
			cp := c
			stts = &cp
		case "ctts":
			cp := c
			ctts = &cp
		case "stss":
			cp := c
			stss = &cp
		case "stsc":
			cp := c
			stsc = &cp
		case "stsz":
			cp := c
			stsz = &cp
		case "stco":
			cp := c
			stco = &cp
		case "co64":
			cp := c
			co64 = &cp
		}
	}
	if stsd == nil {
		return errors.New("stbl 缺少 stsd")
	}
	if err := parseMP4Stsd(b, *stsd, track); err != nil {
		return err
	}
	if stsz == nil {
		return errors.New("stbl 缺少 stsz")
	}
	fixedSize, err := mp4U32(b, stsz.body+4)
	if err != nil {
		return err
	}
	count, err := mp4U32(b, stsz.body+8)
	if err != nil {
		return err
	}
	if fixedSize == 0 {
		if err := mp4CheckCountFits(b, stsz.body, int(count), 4, stsz.body+12); err != nil {
			return err
		}
	} else if fixedSize > 1<<24 || count > 10000000 {
		// 固定大小 stsz 无需逐个表项，但也限制极端伪造值防止 OOM
		return errors.New("stsz count 异常")
	}
	sizes := make([]uint32, count)
	for i := uint32(0); i < count; i++ {
		if fixedSize != 0 {
			sizes[i] = fixedSize
		} else {
			v, err := mp4U32(b, stsz.body+12+int(i)*4)
			if err != nil {
				return err
			}
			sizes[i] = v
		}
	}
	durations := make([]uint32, 0, count)
	if stts != nil {
		entryCount, err := mp4U32(b, stts.body+4)
		if err != nil {
			return err
		}
		if err := mp4CheckCountFits(b, stts.body, int(entryCount), 8, stts.body+8); err != nil {
			return err
		}
		for i := uint32(0); i < entryCount; i++ {
			n, err := mp4U32(b, stts.body+8+int(i)*8)
			if err != nil {
				return err
			}
			delta, err := mp4U32(b, stts.body+12+int(i)*8)
			if err != nil {
				return err
			}
			for j := uint32(0); j < n && uint32(len(durations)) < count; j++ {
				durations = append(durations, delta)
			}
		}
	}
	if uint32(len(durations)) != count {
		return errors.New("stts 与样本数不一致")
	}
	ctsOffsets := make([]int64, count)
	if ctts != nil {
		if ctts.body+4 > len(b) {
			return errors.New("ctts 被截断")
		}
		ver := b[ctts.body]
		entryCount, err := mp4U32(b, ctts.body+4)
		if err != nil {
			return err
		}
		if err := mp4CheckCountFits(b, ctts.body, int(entryCount), 8, ctts.body+8); err != nil {
			return err
		}
		pos := ctts.body + 8
		filled := uint32(0)
		for i := uint32(0); i < entryCount && filled < count; i++ {
			n, err := mp4U32(b, pos)
			if err != nil {
				return err
			}
			var val int64
			if ver == 1 {
				v, err := mp4I32(b, pos+4)
				if err != nil {
					return err
				}
				val = int64(v)
			} else {
				v, err := mp4U32(b, pos+4)
				if err != nil {
					return err
				}
				val = int64(v)
			}
			pos += 8
			for j := uint32(0); j < n && filled < count; j++ {
				ctsOffsets[filled] = val
				filled++
			}
		}
		if filled != count {
			return errors.New("ctts 与样本数不一致")
		}
	}
	isKey := make([]bool, count)
	if stss == nil {
		for i := range isKey {
			isKey[i] = true
		}
	} else {
		entryCount, err := mp4U32(b, stss.body+4)
		if err != nil {
			return err
		}
		if err := mp4CheckCountFits(b, stss.body, int(entryCount), 4, stss.body+8); err != nil {
			return err
		}
		for i := uint32(0); i < entryCount; i++ {
			num, err := mp4U32(b, stss.body+8+int(i)*4)
			if err != nil {
				return err
			}
			if num >= 1 && num <= count {
				isKey[num-1] = true
			}
		}
	}

	var chunks []uint64
	if stco != nil {
		n, err := mp4U32(b, stco.body+4)
		if err != nil {
			return err
		}
		if err := mp4CheckCountFits(b, stco.body, int(n), 4, stco.body+8); err != nil {
			return err
		}
		chunks = make([]uint64, n)
		for i := uint32(0); i < n; i++ {
			v, err := mp4U32(b, stco.body+8+int(i)*4)
			if err != nil {
				return err
			}
			chunks[i] = uint64(v)
		}
	} else if co64 != nil {
		n, err := mp4U32(b, co64.body+4)
		if err != nil {
			return err
		}
		if err := mp4CheckCountFits(b, co64.body, int(n), 8, co64.body+8); err != nil {
			return err
		}
		chunks = make([]uint64, n)
		for i := uint32(0); i < n; i++ {
			v, err := mp4U64(b, co64.body+8+int(i)*8)
			if err != nil {
				return err
			}
			chunks[i] = v
		}
	} else {
		return errors.New("stbl 缺少 stco/co64")
	}
	if stsc == nil {
		return errors.New("stbl 缺少 stsc")
	}
	runCount, err := mp4U32(b, stsc.body+4)
	if err != nil {
		return err
	}
	if err := mp4CheckCountFits(b, stsc.body, int(runCount), 12, stsc.body+8); err != nil {
		return err
	}
	type stscEntry struct {
		firstChunk uint32
		perChunk   uint32
	}
	runs := make([]stscEntry, runCount)
	for i := uint32(0); i < runCount; i++ {
		first, err := mp4U32(b, stsc.body+8+int(i)*12)
		if err != nil {
			return err
		}
		per, err := mp4U32(b, stsc.body+12+int(i)*12)
		if err != nil {
			return err
		}
		runs[i] = stscEntry{firstChunk: first, perChunk: per}
	}

	samples := make([]MP4Sample, 0, count)
	for ci, chunkOffset := range chunks {
		perChunk := uint32(0)
		for _, r := range runs {
			if r.firstChunk <= uint32(ci)+1 {
				perChunk = r.perChunk
			} else {
				break
			}
		}
		at := chunkOffset
		for j := uint32(0); j < perChunk && uint32(len(samples)) < count; j++ {
			idx := len(samples)
			size := sizes[idx]
			samples = append(samples, MP4Sample{
				Offset:   at,
				Size:     size,
				CTS:      ctsOffsets[idx],
				Duration: durations[idx],
				IsKey:    isKey[idx],
			})
			at += uint64(size)
		}
	}
	if uint32(len(samples)) != count {
		return errors.New("样本表不完整")
	}
	var dts int64
	for i := range samples {
		samples[i].DTS = dts
		dts += int64(samples[i].Duration)
	}
	track.Samples = samples
	return nil
}

func entryClass(kind string) (visual, audio bool) {
	switch kind {
	case "encv", "avc1", "avc3", "hvc1", "hev1", "vvc1", "vvcC", "vp09", "av01":
		return true, false
	case "enca", "mp4a", "ac-3", "ec-3", "Opus":
		return false, true
	}
	return false, false
}

func entryChildrenStart(b []byte, entry mp4Box, kind string) (int, bool, error) {
	visual, audio := entryClass(kind)
	if visual {
		return entry.body + 78, true, nil
	}
	if audio {
		if entry.body+10 > entry.end {
			return 0, false, errors.New("音频样本描述被截断")
		}
		ver, err := mp4U16(b, entry.body+8)
		if err != nil {
			return 0, false, err
		}
		extra := 0
		if ver == 1 {
			extra = 16
		} else if ver == 2 {
			extra = 36
		}
		return entry.body + 28 + extra, true, nil
	}
	return 0, false, nil
}

func parseMP4Stsd(b []byte, stsd mp4Box, track *MP4Track) error {
	count, err := mp4U32(b, stsd.body+4)
	if err != nil {
		return err
	}
	if count < 1 {
		return errors.New("stsd 没有样本描述")
	}
	entryAt := stsd.body + 8
	entry, err := mp4ReadBoxAt(b, entryAt, stsd.end)
	if err != nil {
		return err
	}
	raw := append([]byte(nil), b[entry.start:entry.end]...)
	kind := entry.kind
	var origKind string
	var sinf *mp4Box
	childrenStart, known, err := entryChildrenStart(b, entry, kind)
	if err != nil {
		return err
	}
	if known {
		kids, err := mp4ChildBoxes(b, childrenStart, entry.end)
		if err != nil {
			return err
		}
		for i := range kids {
			if kids[i].kind == "sinf" && sinf == nil {
				cp := kids[i]
				sinf = &cp
			}
		}
	}
	origKind = kind
	if kind == "encv" || kind == "enca" {
		track.Encrypted = true
		if sinf == nil {
			return errors.New("加密样本描述缺少 sinf")
		}
		frma, ok, err := mp4FindChild(b, *sinf, "frma")
		if err != nil {
			return err
		}
		if !ok || frma.body+4 > frma.end {
			return errors.New("加密样本描述缺少 frma")
		}
		origKind = string(b[frma.body : frma.body+4])
	}
	track.Codec = origKind

	// 解析编码配置（avcC / hvcC / esds）。
	var avcC, hvcC, esds []byte
	if known {
		kids, err := mp4ChildBoxes(b, childrenStart, entry.end)
		if err != nil {
			return err
		}
		for _, k := range kids {
			switch k.kind {
			case "avcC":
				avcC = append([]byte(nil), b[k.body:k.end]...)
			case "hvcC":
				hvcC = append([]byte(nil), b[k.body:k.end]...)
			case "esds":
				esds = append([]byte(nil), b[k.body:k.end]...)
			}
		}
	}
	track.CodecString = buildCodecString(origKind, avcC, hvcC, esds)

	// 清理 entry：若是 encv/enca，改成 frma 原始格式并从 sinf 处摘掉 sinf。
	clean := append([]byte(nil), raw...)
	if kind == "encv" || kind == "enca" {
		relStart := sinf.start - entry.start
		relEnd := sinf.end - entry.start
		clean = append(append([]byte(nil), raw[:relStart]...), raw[relEnd:]...)
		hdrLen := entry.body - entry.start
		// 无论 32 位还是 64 位盒子头，type 字段始终位于 [4:8]：
		// 8 字节头是 size(4)+type(4)，16 字节头是 size=1(4)+type(4)+largesize(8)。
		const kindOff = 4
		if hdrLen+4 > len(clean) {
			return errors.New("样本描述头无效")
		}
		copy(clean[kindOff:kindOff+4], origKind)
		newSize := uint64(len(clean))
		if hdrLen == 16 {
			binary.BigEndian.PutUint64(clean[8:16], newSize)
		} else {
			if newSize > math.MaxUint32 {
				return errors.New("样本描述过大")
			}
			binary.BigEndian.PutUint32(clean[0:4], uint32(newSize))
		}
	}
	track.EntryClean = clean
	return nil
}

func reverseBits32(v uint32) uint32 {
	var out uint32
	for i := 0; i < 32; i++ {
		out = (out << 1) | (v & 1)
		v >>= 1
	}
	return out
}

func buildCodecString(kind string, avcC, hvcC, esds []byte) string {
	switch kind {
	case "avc1", "avc3":
		if len(avcC) >= 4 {
			return fmt.Sprintf("%s.%02x%02x%02x", kind, avcC[1], avcC[2], avcC[3])
		}
		return kind
	case "hvc1", "hev1":
		return hevcCodecString(kind, hvcC)
	case "mp4a":
		oti, aot, ok := parseESDS(esds)
		if ok {
			if oti == 0x40 {
				if aot > 0 {
					return fmt.Sprintf("mp4a.40.%d", aot)
				}
				return "mp4a.40.2"
			}
			return fmt.Sprintf("mp4a.%02X", oti)
		}
		return "mp4a.40.2"
	}
	return kind
}

func hevcCodecString(prefix string, hvcC []byte) string {
	if len(hvcC) < 13 {
		return prefix
	}
	b1 := hvcC[1]
	profileSpace := b1 >> 6
	tierFlag := (b1 >> 5) & 1
	profileIdc := int(b1 & 0x1f)
	compat := binary.BigEndian.Uint32(hvcC[2:6])
	reversed := reverseBits32(compat)
	var sb strings.Builder
	sb.WriteString(prefix)
	if profileSpace > 0 {
		sb.WriteByte("ABCD"[profileSpace-1])
	}
	sb.WriteByte('.')
	sb.WriteString(strconv.Itoa(profileIdc))
	sb.WriteByte('.')
	sb.WriteString(strings.ToUpper(strconv.FormatUint(uint64(reversed), 16)))
	if tierFlag == 1 {
		sb.WriteString(".H")
	} else {
		sb.WriteString(".L")
	}
	sb.WriteString(strconv.Itoa(int(hvcC[12])))
	last := -1
	for i := 0; i < 6 && 6+i < len(hvcC); i++ {
		if hvcC[6+i] != 0 {
			last = i
		}
	}
	for i := 0; i <= last; i++ {
		sb.WriteByte('.')
		sb.WriteString(fmt.Sprintf("%02X", hvcC[6+i]))
	}
	return sb.String()
}

// parseESDS 从 esds payload 里取 objectTypeIndication 与 AAC audioObjectType。
func parseESDS(payload []byte) (oti byte, aot int, ok bool) {
	if len(payload) < 8 {
		return 0, 0, false
	}
	readDescLen := func(p []byte, at int) (int, int, bool) {
		length := 0
		for i := 0; i < 4; i++ {
			if at+i >= len(p) {
				return 0, 0, false
			}
			b := p[at+i]
			length = (length << 7) | int(b&0x7f)
			if b&0x80 == 0 {
				return length, at + i + 1, true
			}
		}
		return 0, 0, false
	}
	// esds 从一个 4 字节 FullBox 头开始。
	pos := 4
	if pos+2 > len(payload) {
		return 0, 0, false
	}
	tag := payload[pos]
	if tag != 0x03 {
		return 0, 0, false
	}
	_ = tag
	_, next, okLen := readDescLen(payload, pos+1)
	if !okLen || next > len(payload) {
		return 0, 0, false
	}
	p := payload[next:]
	if len(p) < 3 {
		return 0, 0, false
	}
	flags := p[2]
	skip := 3
	if flags&0x80 != 0 {
		skip += 2
	}
	if flags&0x40 != 0 {
		if skip >= len(p) {
			return 0, 0, false
		}
		skip += 1 + int(p[skip])
	}
	if flags&0x20 != 0 {
		skip += 2
	}
	if skip+2 > len(p) {
		return 0, 0, false
	}
	if p[skip] != 0x04 {
		return 0, 0, false
	}
	dlen, next, okLen := readDescLen(p, skip+1)
	if !okLen || next > len(p) || dlen > len(p)-next {
		return 0, 0, false
	}
	dec := p[next:]
	if len(dec) < 13 {
		return 0, 0, false
	}
	oti = dec[0]
	sub := dec[13:]
	if len(sub) >= 2 && sub[0] == 0x05 {
		l, n2, okLen2 := readDescLen(sub, 1)
		if okLen2 && n2 <= len(sub) {
			asc := sub[n2:]
			if l < len(asc) {
				asc = asc[:l]
			}
			if len(asc) >= 1 {
				aot = int(asc[0] >> 3)
				if aot == 31 && len(asc) >= 2 {
					aot = 32 + ((int(asc[0]&0x7) << 3) | int(asc[1]>>5))
				}
			}
		}
	}
	return oti, aot, true
}

// ---- fMP4 init / fragment 构建 ----

func remuxBox(kind string, payload ...[]byte) []byte {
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

func remuxU16(v uint16) []byte {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return b[:]
}

func remuxU32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func remuxU64(v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return b[:]
}

func remuxFullBox(kind string, version byte, flags uint32, payload ...[]byte) []byte {
	vf := []byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}
	return remuxBox(kind, append([][]byte{vf}, payload...)...)
}

var remuxMatrix = []byte{
	0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x40, 0x00, 0x00, 0x00,
}

func remuxZeros(n int) []byte { return make([]byte, n) }

// VideoSeamDuration 返回视频轨输出 presentation 时间轴（已扣 elst.media_time）的
// 结束点（秒），与 BuildInit / effPresentationSec 口径一致：
// max(DTS + CTS + Duration - EditMediaTime) / Timescale。
// 跨集拼接时下一集应按视频呈现结束点对齐，而不是音频/MVHD 时长或裸 DTS；
// 否则 B 帧 CTS 偏移会造成两集呈现时间戳缺口，Chromium MSE 会把新集开头视为
// 不连续并停住画面直到下一个关键帧。
func (info *MP4Info) VideoSeamDuration() float64 {
	if info == nil {
		return 0
	}
	if info.Video == nil || info.Video.Timescale == 0 || len(info.Video.Samples) == 0 {
		return info.Duration
	}
	var maxEnd int64
	for _, s := range info.Video.Samples {
		end := s.DTS + s.CTS + int64(s.Duration) - info.Video.EditMediaTime
		if end > maxEnd {
			maxEnd = end
		}
	}
	if maxEnd > 0 {
		return float64(maxEnd) / float64(info.Video.Timescale)
	}
	if info.Video.Duration > 0 {
		return float64(info.Video.Duration) / float64(info.Video.Timescale)
	}
	return info.Duration
}

// BuildInit 生成 ftyp + moov 的 fMP4 init segment。
func (info *MP4Info) BuildInit() ([]byte, error) {
	if info.Video == nil {
		return nil, errors.New("没有视频轨")
	}
	tracks := []*MP4Track{info.Video}
	if info.Audio != nil {
		tracks = append(tracks, info.Audio)
	}
	durationMs := uint32(0)
	if info.Duration > 0 {
		d := math.Round(info.Duration * 1000)
		if d > math.MaxUint32 {
			d = math.MaxUint32
		}
		durationMs = uint32(d)
	}
	nextTrackID := uint32(1)
	for _, t := range tracks {
		if t.ID >= nextTrackID {
			nextTrackID = t.ID + 1
		}
	}
	mvhdPayload := [][]byte{
		remuxU32(0), remuxU32(0), remuxU32(1000), remuxU32(durationMs),
		remuxU32(0x00010000), remuxU16(0x0100), remuxU16(0), remuxZeros(8),
		remuxMatrix, remuxZeros(24), remuxU32(nextTrackID),
	}
	mvhd := remuxFullBox("mvhd", 0, 0, mvhdPayload...)

	ftyp := remuxBox("ftyp", []byte("isom"), remuxU32(0x200), []byte("isomiso6mp41"))

	var moovKids [][]byte
	moovKids = append(moovKids, mvhd)
	var trexes [][]byte
	for _, t := range tracks {
		trak, err := buildInitTrak(t, durationMs)
		if err != nil {
			return nil, err
		}
		moovKids = append(moovKids, trak)
		trex := remuxFullBox("trex", 0, 0,
			remuxU32(t.ID), remuxU32(1), remuxU32(0), remuxU32(0), remuxU32(0))
		trexes = append(trexes, trex)
	}
	moovKids = append(moovKids, remuxBox("mvex", trexes...))
	moov := remuxBox("moov", moovKids...)
	return append(ftyp, moov...), nil
}

func buildInitTrak(t *MP4Track, movieDurationMs uint32) ([]byte, error) {
	if len(t.EntryClean) == 0 {
		return nil, errors.New("样本描述为空")
	}
	isAudio := t.Handler == "soun"
	volume := uint16(0)
	if isAudio {
		volume = 0x0100
	}
	flags := uint32(3) // enabled | in_movie
	tkhdPayload := [][]byte{
		remuxU32(0), remuxU32(0), remuxU32(t.ID), remuxU32(0), remuxU32(movieDurationMs),
		remuxZeros(8), remuxU16(0), remuxU16(0), remuxU16(volume), remuxU16(0),
		remuxMatrix, remuxU32(0), remuxU32(0),
	}
	tkhdPayload[11] = remuxU32(t.Width)
	tkhdPayload[12] = remuxU32(t.Height)
	tkhd := remuxFullBox("tkhd", 0, flags, tkhdPayload...)

	mdhd := remuxFullBox("mdhd", 0, 0,
		remuxU32(0), remuxU32(0), remuxU32(t.Timescale), remuxU32(uint32(t.Duration)),
		remuxU16(0x55c4), remuxU16(0))
	handler := "vide"
	name := "VideoHandler\x00"
	if isAudio {
		handler = "soun"
		name = "SoundHandler\x00"
	}
	hdlr := remuxFullBox("hdlr", 0, 0,
		remuxU32(0), []byte(handler), remuxZeros(12), []byte(name))

	dref := remuxFullBox("dref", 0, 0, remuxU32(1), remuxBox("url ", remuxU32(1)))
	dinf := remuxBox("dinf", dref)

	stsd := remuxFullBox("stsd", 0, 0, remuxU32(1), t.EntryClean)
	stts := remuxFullBox("stts", 0, 0, remuxU32(0))
	stsc := remuxFullBox("stsc", 0, 0, remuxU32(0))
	stsz := remuxFullBox("stsz", 0, 0, remuxU32(0), remuxU32(0))
	stco := remuxFullBox("stco", 0, 0, remuxU32(0))
	stbl := remuxBox("stbl", stsd, stts, stsc, stsz, stco)

	var minfKids [][]byte
	if isAudio {
		minfKids = append(minfKids, remuxFullBox("smhd", 0, 0, remuxU16(0), remuxU16(0)))
	} else {
		minfKids = append(minfKids, remuxFullBox("vmhd", 0, 1, remuxU16(0), remuxU16(0), remuxU16(0), remuxU16(0)))
	}
	minfKids = append(minfKids, dinf, stbl)
	minf := remuxBox("minf", minfKids...)
	mdia := remuxBox("mdia", mdhd, hdlr, minf)

	// 输出片段的 presentation 时间已通过 tfdt/ctsShift 扣掉原始 elst.media_time，
	// 这里显式写一条 media_time=0 的 edit，声明 init 与 segment 的起始时间轴一致。
	// segment_duration 取本轨输出时间轴（已扣 elst.media_time）的实际时长，
	// 优先按样本结束时机计算，避免媒体时长与首帧偏移不一致时截掉尾帧。
	editSegDurMs := uint32(0)
	if t.Timescale > 0 {
		maxEnd := 0.0
		for _, s := range t.Samples {
			end := float64(s.DTS+s.CTS+int64(s.Duration)-t.EditMediaTime) / float64(t.Timescale)
			if end > maxEnd {
				maxEnd = end
			}
		}
		if maxEnd <= 0 && t.Duration > 0 {
			maxEnd = float64(t.Duration) / float64(t.Timescale)
		}
		if maxEnd > 0 {
			editSegDurMs = uint32(math.Round(maxEnd * 1000))
		}
	}
	if editSegDurMs == 0 {
		editSegDurMs = movieDurationMs
	}
	elst := remuxFullBox("elst", 0, 0,
		remuxU32(1),
		remuxU32(editSegDurMs), remuxU32(0), remuxU16(1), remuxU16(0))
	edts := remuxBox("edts", elst)
	return remuxBox("trak", tkhd, edts, mdia), nil
}

// BuildSegment 按窗口 [start, start+dur) 切出 fMP4 fragment。
//
// 切片不变量（保证前端顺序请求 start=0,4,8... 时无缝拼接、不重不漏、每段首样本都是关键帧）：
//
//	prevKeyframeAtOrBefore(t) = 最后一个关键帧，其 presentation 时间 <= t + 0.05；
//	nextKeyframeAtOrAfter(t)  = 第一个关键帧，其 presentation 时间 >= t；
//	视频样本范围 = [prevKeyframeAtOrBefore(start), nextKeyframeAtOrAfter(start+dur))
//	              （找不到后一个关键帧时取到 EOF；起点找不到时回退 next/0）
//	仅当 start >= Duration 或本集无样本时返回 Empty（204）；只要请求还没到片尾，
//	即使最后一个 GOP 不足 dur 也返回 200 完整 GOP 到片尾并标记 EpisodeEnd。
//
// 使用关键帧的 presentation 时间而不是裸 decode 时间，是因为 libx264 带 B 帧时
// ffmpeg 会写 elst.media_time = 首帧 ctts（如 2 帧），此时关键帧的 decode 时间比
// 实际展示时间早 2 帧；用 (DTS+CTS-elst) 才能让 0/4/8/12/16s 这些关键帧精确对齐窗口。
//
// tfdt 自洽公式：
//
//	presentationTime(sample j) = base + (sample_j.DTS - elst.media_time + sample_j.CTS)/ts
//	raw = round(base*ts) + firstSampleDTS - elst.media_time
//	tfdt = raw（raw>=0）或 0（raw<0，同时把 raw 加进 trun 的每个 cts 偏移，trun v1 有符号）
//
// trun 使用 version 1 + flags 0x000B01（data-offset | duration | size | cts-offset）。
func (info *MP4Info) BuildSegment(ctx context.Context, start, dur, base float64, seq uint32, fetch RemuxFetcher) (*RemuxSegment, error) {
	if info == nil || info.Video == nil {
		return nil, errors.New("没有视频轨")
	}
	video := info.Video
	out := &RemuxSegment{
		VideoTimescale:  video.Timescale,
		VideoStartIndex: -1,
		VideoEndIndex:   -1,
		AudioStartIndex: -1,
		AudioEndIndex:   -1,
	}
	if info.Audio != nil {
		out.AudioTimescale = info.Audio.Timescale
	}
	const eps = 1e-9
	if dur <= 0 || math.IsNaN(start) || math.IsNaN(dur) || math.IsNaN(base) ||
		math.IsInf(start, 0) || math.IsInf(dur, 0) || math.IsInf(base, 0) {
		return nil, errors.New("分段参数无效")
	}
	if info.Duration > 0 && start >= info.Duration-eps {
		out.Empty = true
		out.EpisodeEnd = true
		return out, nil
	}
	if len(video.Samples) == 0 {
		out.Empty = true
		out.EpisodeEnd = true
		return out, nil
	}
	// 窗口起点取「不超过 start 的最后一个关键帧」：seek 落在 GOP 中间时也会带上
	// 该 GOP 的关键帧和完整参考帧，配合 tfdt/cts 放到正确时间轴，不跳片。
	i0 := video.prevKeyframeAtOrBefore(start)
	if i0 < 0 {
		i0 = video.nextKeyframeAtOrAfter(start)
	}
	if i0 < 0 || i0 >= len(video.Samples) {
		i0 = 0
	}
	i1 := video.nextKeyframeAtOrAfter(start + dur)
	if i1 < 0 {
		i1 = len(video.Samples)
	}
	if i1 <= i0 {
		// start+dur 落在下一个关键帧之前（关键帧间隔大于窗口，或 seek 落到 GOP 中间）：
		// 取 i0 之后的第一个关键帧作为窗口尾，返回一个完整 GOP，不能误报 204 让前端以为本集结束。
		i1 = len(video.Samples)
		for j := i0 + 1; j < len(video.Samples); j++ {
			if video.Samples[j].IsKey {
				i1 = j
				break
			}
		}
	}
	windowStart := video.effPresentationSec(i0)
	windowEnd := info.Duration
	if i1 < len(video.Samples) {
		windowEnd = video.effPresentationSec(i1)
	}
	if windowEnd <= windowStart {
		windowEnd = info.Duration
	}
	if windowEnd <= windowStart {
		windowEnd = windowStart + dur
	}
	out.WindowStart = windowStart
	out.WindowEnd = windowEnd
	out.EpisodeEnd = i1 >= len(video.Samples)

	videoSamples := video.Samples[i0:i1]
	out.VideoStartIndex = i0
	out.VideoEndIndex = i1
	out.VideoSamples = len(videoSamples)

	var audioSamples []MP4Sample
	a0, a1 := -1, -1
	if info.Audio != nil {
		at := info.Audio
		// 音频样本按时间单调递增：先二分定位起点，再在越过窗口尾时立刻 break。
		startIdx := sort.Search(len(at.Samples), func(i int) bool {
			return at.effPresentationSec(i) >= windowStart-eps
		})
		for idx := startIdx; idx < len(at.Samples); idx++ {
			t := at.effPresentationSec(idx)
			if t >= windowEnd-eps {
				break
			}
			if a0 < 0 {
				a0 = idx
			}
			a1 = idx + 1
			audioSamples = append(audioSamples, at.Samples[idx])
		}
		if a0 >= 0 {
			out.AudioStartIndex = a0
			out.AudioEndIndex = a1
			out.AudioSamples = len(audioSamples)
		}
	}

	// 收集需要的样本字节区间并合并成尽量少的 Range 请求。
	type sampleRef struct {
		offset uint64
		size   uint32
		video  bool
		index  int // videoSamples 或 audioSamples 的下标
	}
	refs := make([]sampleRef, 0, len(videoSamples)+len(audioSamples))
	for i, s := range videoSamples {
		refs = append(refs, sampleRef{offset: s.Offset, size: s.Size, video: true, index: i})
	}
	for i, s := range audioSamples {
		refs = append(refs, sampleRef{offset: s.Offset, size: s.Size, video: false, index: i})
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].offset == refs[j].offset {
			return refs[i].video && !refs[j].video
		}
		return refs[i].offset < refs[j].offset
	})

	type span struct {
		start, end uint64
	}
	const (
		maxMergeGap uint64 = 256 << 10
		maxSpanSize uint64 = 4 << 20
	)
	var spans []span
	assigned := make([]int, len(refs))
	for i, r := range refs {
		if r.size == 0 {
			assigned[i] = -1
			continue
		}
		rEnd := r.offset + uint64(r.size)
		if len(spans) > 0 {
			last := &spans[len(spans)-1]
			if r.offset <= last.end+maxMergeGap && rEnd-last.start <= maxSpanSize {
				if rEnd > last.end {
					last.end = rEnd
				}
				assigned[i] = len(spans) - 1
				continue
			}
		}
		spans = append(spans, span{start: r.offset, end: rEnd})
		assigned[i] = len(spans) - 1
	}
	spanData := make([][]byte, len(spans))
	for si, sp := range spans {
		data, err := fetch(ctx, sp.start, sp.end)
		if err != nil {
			return nil, err
		}
		if uint64(len(data)) != sp.end-sp.start {
			return nil, fmt.Errorf("Range 读取长度不符：期望 %d，实际 %d", sp.end-sp.start, len(data))
		}
		spanData[si] = data
	}
	videoBytes := make([][]byte, len(videoSamples))
	audioBytes := make([][]byte, len(audioSamples))
	for i, r := range refs {
		if r.size == 0 {
			continue
		}
		si := assigned[i]
		if si < 0 {
			continue
		}
		sp := spans[si]
		rel := r.offset - sp.start
		piece := spanData[si][rel : rel+uint64(r.size)]
		if r.video {
			videoBytes[r.index] = piece
		} else {
			audioBytes[r.index] = piece
		}
	}

	videoTFDT, videoShift := calcTfdt(video, videoSamples[0].DTS, base)
	out.VideoTFDT = videoTFDT
	var audioTFDT uint64
	var audioShift int64
	if len(audioSamples) > 0 {
		audioTFDT, audioShift = calcTfdt(info.Audio, audioSamples[0].DTS, base)
	}
	out.AudioTFDT = audioTFDT

	var videoDataSize uint64
	for _, s := range videoSamples {
		videoDataSize += uint64(s.Size)
	}
	for i := range videoSamples {
		if len(videoBytes[i]) != int(videoSamples[i].Size) {
			return nil, errors.New("视频样本字节缺失")
		}
	}
	for i := range audioSamples {
		if len(audioBytes[i]) != int(audioSamples[i].Size) {
			return nil, errors.New("音频样本字节缺失")
		}
	}

	buildMoof := func(videoDataOff, audioDataOff uint32) []byte {
		mfhd := remuxFullBox("mfhd", 0, 0, remuxU32(seq))
		var parts [][]byte
		parts = append(parts, mfhd)
		parts = append(parts, buildRemuxTraf(video, videoSamples, videoBytes, videoTFDT, videoShift, videoDataOff))
		if info.Audio != nil && len(audioSamples) > 0 {
			parts = append(parts, buildRemuxTraf(info.Audio, audioSamples, audioBytes, audioTFDT, audioShift, audioDataOff))
		}
		return remuxBox("moof", parts...)
	}
	moof := buildMoof(0, 0)
	videoDataOff := uint32(len(moof) + 8)
	audioDataOff := uint32(uint64(videoDataOff) + videoDataSize)
	moof = buildMoof(videoDataOff, audioDataOff)

	totalPayload := videoDataSize
	for _, s := range audioSamples {
		totalPayload += uint64(s.Size)
	}
	if totalPayload+8 > math.MaxUint32 {
		return nil, errors.New("fragment 过大，暂不支持 mdat 64 位长度")
	}
	mdat := make([]byte, 8+int(totalPayload))
	binary.BigEndian.PutUint32(mdat[:4], uint32(len(mdat)))
	copy(mdat[4:8], "mdat")
	pos := 8
	for _, b := range videoBytes {
		pos += copy(mdat[pos:], b)
	}
	for _, b := range audioBytes {
		pos += copy(mdat[pos:], b)
	}
	out.Data = append(moof, mdat...)
	return out, nil
}

// calcTfdt 返回 tfdt 与 trun 的 cts 统一偏移，保证每个样本满足：
//
//	presentation_j = base + (DTS_j - EditMediaTime + CTS_j) / timescale
//
// 且相邻 fragment 的 decode 时间轴连续（tfdt 使用固定 track.decodeBias，不随窗口变化）。
func calcTfdt(track *MP4Track, firstDTS int64, base float64) (tfdt uint64, ctsShift int64) {
	baseTicks := int64(math.Round(base * float64(track.Timescale)))
	raw := baseTicks + firstDTS - track.decodeBias
	if raw < 0 {
		// 保险兜底：钳到 0，并把差额放进 cts 偏移保持 presentation 自洽。
		return 0, baseTicks + firstDTS - track.EditMediaTime
	}
	return uint64(raw), track.decodeBias - track.EditMediaTime
}

func buildRemuxTraf(track *MP4Track, samples []MP4Sample, data [][]byte, tfdt uint64, ctsShift int64, dataOff uint32) []byte {
	tfhd := remuxFullBox("tfhd", 0, 0x020000, remuxU32(track.ID))
	tfdtBox := remuxFullBox("tfdt", 1, 0, remuxU64(tfdt))
	const trunFlags = uint32(0x000001 | 0x000100 | 0x000200 | 0x000800) // data-offset | duration | size | cts-offset
	payload := make([]byte, 0, 12+len(samples)*12)
	payload = append(payload, remuxU32((1<<24)|trunFlags)...)
	payload = append(payload, remuxU32(uint32(len(samples)))...)
	payload = append(payload, remuxU32(dataOff)...)
	for i, s := range samples {
		size := s.Size
		if i < len(data) && len(data[i]) > 0 {
			size = uint32(len(data[i]))
		}
		cts := s.CTS + ctsShift
		payload = append(payload, remuxU32(s.Duration)...)
		payload = append(payload, remuxU32(size)...)
		payload = append(payload, remuxU32(uint32(int32(cts)))...)
	}
	trun := remuxBox("trun", payload)
	return remuxBox("traf", tfhd, tfdtBox, trun)
}

// effPresentationSec 返回样本相对媒体起点（已扣 elst media_time）的 presentation 时间（秒）。
func (t *MP4Track) effPresentationSec(i int) float64 {
	if i < 0 || i >= len(t.Samples) || t.Timescale == 0 {
		return 0
	}
	s := t.Samples[i]
	return float64(s.DTS+s.CTS-t.EditMediaTime) / float64(t.Timescale)
}

// nextKeyframeAtOrAfter 返回第一个 presentation 时间 >= sec 的关键帧下标；找不到返回 -1。
// 容差 1.5ms：前端把秒数按毫秒四舍五入后再传回 start，关键帧时间 20.666667 会变成 20.667，
// 没有容差会跳过这个关键帧，造成整段 GOP 缺失。
func (t *MP4Track) nextKeyframeAtOrAfter(sec float64) int {
	const eps = 0.0015
	for i, s := range t.Samples {
		if !s.IsKey {
			continue
		}
		if t.effPresentationSec(i) >= sec-eps {
			return i
		}
	}
	return -1
}

// prevKeyframeAtOrBefore 返回 presentation 时间 <= sec+0.05 的最后一个关键帧下标；找不到返回 -1。
// 50ms 容差吸收前端秒数按毫秒四舍五入带来的浮点抖动，确保刚好落在关键帧上的 start 不被跳过。
func (t *MP4Track) prevKeyframeAtOrBefore(sec float64) int {
	const tol = 0.05
	best := -1
	for i, s := range t.Samples {
		if !s.IsKey {
			continue
		}
		if t.effPresentationSec(i) <= sec+tol {
			best = i
		}
	}
	return best
}
