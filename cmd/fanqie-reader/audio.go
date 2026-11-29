package main

import (
	"fmt"
	"sort"

	"github.com/egoist/mygo/audio"

	"fanqie-go/internal/fcutil"
)

// audioPoint 是一段朗读在音轨上的时间范围（毫秒）与它对应的段落 idx。
// 服务端 /reading/bookapi/reading/chapter/timepoint 返回的就是这个结构。
type audioPoint struct {
	startMS int64
	endMS   int64
	para    int
}

// toPoints 把服务端时间轴转成结构并按起点排序，跳过不合法项。
func toPoints(v any) []audioPoint {
	arr, _ := v.([]any)
	out := make([]audioPoint, 0, len(arr))
	for _, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		p := audioPoint{
			startMS: int64(fcutil.Num(m["start"])),
			endMS:   int64(fcutil.Num(m["end"])),
			para:    int(fcutil.Num(m["para"])),
		}
		if p.endMS <= p.startMS {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].startMS < out[j].startMS })
	return out
}

// paragraphAt 返回音频播放到 ms 毫秒时正在朗读的段落 idx；不在任何段内返回 -1。
func paragraphAt(points []audioPoint, ms int64) int {
	for _, p := range points {
		if ms >= p.startMS && ms < p.endMS {
			return p.para
		}
	}
	return -1
}

// toneChoice 是一个候选音色。
type toneChoice struct {
	id   string
	name string
}

// orderTones 排出尝试顺序：用户选中的排最前，其余按接口返回顺序跟在后面。
// 音色是按章支持的，某一章不支持某个音色时，要能自动退到下一个。
func orderTones(list []map[string]any, preferred string) []toneChoice {
	out := make([]toneChoice, 0, len(list))
	for _, t := range list {
		id := str(t, "key")
		if id == "" {
			continue
		}
		c := toneChoice{id: id, name: str(t, "title")}
		if id == preferred {
			out = append([]toneChoice{c}, out...)
			continue
		}
		out = append(out, c)
	}
	return out
}

// pointStart 返回某段落 idx 对应的起始毫秒；该段没有时间点返回 false。
func pointStart(points []audioPoint, para int) (int64, bool) {
	for _, p := range points {
		if p.para == para {
			return p.startMS, true
		}
	}
	return 0, false
}

// pickTone 从音色列表里取第一个，返回 key 与显示名。
func pickTone(v any) (string, string) {
	arr, _ := v.([]any)
	if len(arr) == 0 {
		return "", ""
	}
	m, _ := arr[0].(map[string]any)
	return str(m, "key"), str(m, "title")
}

// fetchAudio 下载整章音频到内存：OpenStream 需要可 Seek 的源，而 HTTP 响应体不可 Seek。
func fetchAudio(url string) ([]byte, error) {
	res, err := fcutil.Get(url).Timeout(90).Send()
	if err != nil {
		return nil, err
	}
	if res.Status != 200 || len(res.Body) == 0 {
		return nil, fmt.Errorf("HTTP %d", res.Status)
	}
	return res.Body, nil
}

// startAudio 首次点「听书」时拉音色、音频与时间轴并播放；已在播放则暂停/继续。
func (a *reader) startAudio() {
	if a.player != nil {
		if a.player.Playing() {
			a.player.Pause()
			a.status = "已暂停"
		} else {
			a.player.Play()
			a.status = "朗读中 · " + a.toneName
		}
		a.refresh()
		return
	}
	if a.audioBusy || a.bookID == "" || a.chapIdx < 0 || a.chapIdx >= len(a.chapters) {
		return
	}
	itemID := str(a.chapters[a.chapIdx], "id")
	if itemID == "" {
		return
	}
	bookID := a.bookID
	a.audioBusy = true
	a.status = "准备朗读…"
	a.refresh()
	go func() {
		a.send(event{kind: "audiostatus", msg: "获取音色与音频地址…"})
		tones, err := a.svc.AudioTones(bookID)
		if err != nil {
			a.send(event{kind: "audiofail", msg: "取音色失败: " + err.Error()})
			return
		}
		toneList := toMaps(asSliceAny(tones))
		preferred := a.toneID
		cands := orderTones(toneList, preferred)
		if len(cands) == 0 {
			a.send(event{kind: "audiofail", msg: "这本书没有可用音色"})
			return
		}
		// 音色按章支持，逐个试：选中的优先，失败自动退到下一个
		var (
			player  *audio.Player
			src     *streamAudio
			usedID  string
			usedNam string
			lastErr error
		)
		for _, c := range cands {
			info, err := a.svc.AudioPlay(itemID, c.id)
			if err != nil {
				lastErr = err
				continue
			}
			m, _ := info.(map[string]any)
			url := str(m, "url")
			if url == "" {
				url = str(m, "backupUrl")
			}
			if url == "" {
				lastErr = fmt.Errorf("%s 没有音频地址", c.name)
				continue
			}
			s := newStreamAudio(url)
			p, err := audio.OpenStream(s)
			if err != nil {
				lastErr = err
				continue
			}
			player, src, usedID, usedNam = p, s, c.id, c.name
			break
		}
		if player == nil {
			msg := "没有可用音色"
			if lastErr != nil {
				msg = lastErr.Error()
			}
			a.send(event{kind: "audiofail", msg: msg})
			return
		}
		a.send(event{kind: "audiostatus", msg: "连接音频…"})
		points := []audioPoint{}
		if tl, err := a.svc.AudioTimeline(bookID, itemID, usedID); err == nil {
			points = toPoints(tl)
		}
		if usedID != preferred && preferred != "" {
			a.send(event{kind: "audiostatus", msg: "所选音色不支持本章，已改用 " + usedNam})
		}
		a.send(event{kind: "audio", player: player, stream: src, points: points, toneID: usedID, toneName: usedNam, tones: toneList})
	}()
}

// stopAudio 切章或关闭时停掉朗读。
func (a *reader) stopAudio() {
	if a.player != nil {
		a.player.Close()
		a.player = nil
	}
	a.points = nil
	a.stream = nil
	a.audioParaID = -1
	a.audioBusy = false
}
