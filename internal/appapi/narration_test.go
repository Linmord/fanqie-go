package appapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
)

func TestNarrationScriptPendingDetection(t *testing.T) {
	err := fmt.Errorf("取主播剧本失败: %w", NarrationScriptPendingError{})
	if !IsNarrationScriptPending(err) {
		t.Fatal("应识别包装后的文稿制作中错误")
	}
	if IsNarrationScriptPending(errors.New("code 110")) {
		t.Fatal("设备错误不能误判为制作中")
	}
}

func TestNarrationScriptCacheRoundTrip(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	want := Chapter{Paragraphs: []string{"第一段", "第二段"}, ParaIdx: []int64{1, 2}}
	saveNarrationScriptCache("7699833705317125144", "7702119667120407102", want)
	got, ok := loadNarrationScriptCache("7699833705317125144", "7702119667120407102")
	if !ok || !reflect.DeepEqual(got.Paragraphs, want.Paragraphs) || !reflect.DeepEqual(got.ParaIdx, want.ParaIdx) {
		t.Fatalf("缓存往返不符：ok=%v got=%+v", ok, got)
	}
	if _, ok := loadNarrationScriptCache("../bad", "7702119667120407102"); ok {
		t.Fatal("非法目录 id 不应读缓存")
	}
	wantCues := []NarrationCue{{Para: 1, Start: 1000, End: 2000}}
	saveNarrationCuesCache("7699833705317125144", "7702119667120407102", wantCues)
	saveNarrationTextState("7699833705317125144", "7702119667120407102", true, true)
	gotCues, ok := loadNarrationCuesCache("7699833705317125144", "7702119667120407102")
	if !ok || !reflect.DeepEqual(gotCues, wantCues) {
		t.Fatalf("字幕缓存往返不符：ok=%v got=%+v", ok, gotCues)
	}
	scriptExists, cuesExist, updatedAt := NarrationTextState("7699833705317125144", "7702119667120407102")
	if !scriptExists || !cuesExist || updatedAt <= 0 {
		t.Fatalf("字幕落盘状态不符：script=%v cues=%v updatedAt=%d", scriptExists, cuesExist, updatedAt)
	}
}

func TestNarrationCatalogCacheRoundTrip(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	want := []narrationChapter{
		{id: "1001", title: "第1集", index: 0},
		{id: "1002", title: "第2集", index: 1},
	}
	saveNarrationCatalogCache("7699833705317125144", want)
	got, ok := loadNarrationCatalogCache("7699833705317125144")
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("目录落盘往返不符：ok=%v got=%+v", ok, got)
	}
	if _, ok := loadNarrationCatalogCache("../bad"); ok {
		t.Fatal("非法目录 id 不应读缓存")
	}
}

func TestNarrationCatalogOnlineRefreshesStaleDisk(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	netstate.MarkOnline()
	defer netstate.MarkOnline()
	old := []narrationChapter{{id: "1001", title: "第1集", index: 0}}
	saveNarrationCatalogCache("7699833705317125144", old)
	fresh := []narrationChapter{
		{id: "1001", title: "第1集", index: 0},
		{id: "1002", title: "新增第2集", index: 1},
	}
	calls := 0
	got, err := (&AppApi{}).cachedNarrationCatalogWithFetcher("7699833705317125144", func() ([]narrationChapter, error) {
		calls++
		return fresh, nil
	})
	if err != nil || !reflect.DeepEqual(got, fresh) || calls != 1 {
		t.Fatalf("在线应优先刷新上游：calls=%d got=%+v err=%v", calls, got, err)
	}
	if cached, ok := loadNarrationCatalogCache("7699833705317125144"); !ok || !reflect.DeepEqual(cached, fresh) {
		t.Fatalf("刷新后的目录应覆盖磁盘：ok=%v cached=%+v", ok, cached)
	}
}

func TestNarrationCatalogFallsBackToDiskOnlyWhenNeeded(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	disk := []narrationChapter{{id: "1001", title: "离线第1集", index: 0}}
	saveNarrationCatalogCache("7699833705317125145", disk)
	app := &AppApi{}

	netstate.MarkOffline()
	defer netstate.MarkOnline()
	calls := 0
	got, err := app.cachedNarrationCatalogWithFetcher("7699833705317125145", func() ([]narrationChapter, error) {
		calls++
		return nil, errors.New("离线不应调用上游")
	})
	if err != nil || !reflect.DeepEqual(got, disk) || calls != 0 {
		t.Fatalf("离线应直接回退磁盘：calls=%d got=%+v err=%v", calls, got, err)
	}

	netstate.MarkOnline()
	got, err = app.cachedNarrationCatalogWithFetcher("7699833705317125145", func() ([]narrationChapter, error) {
		calls++
		return nil, errors.New("上游暂时失败")
	})
	if err != nil || !reflect.DeepEqual(got, disk) || calls != 1 {
		t.Fatalf("在线请求失败应回退磁盘：calls=%d got=%+v err=%v", calls, got, err)
	}

	fresh := []narrationChapter{{id: "1002", title: "网络恢复后的新分集", index: 0}}
	got, err = app.cachedNarrationCatalogWithFetcher("7699833705317125145", func() ([]narrationChapter, error) {
		calls++
		return fresh, nil
	})
	if err != nil || !reflect.DeepEqual(got, fresh) || calls != 2 {
		t.Fatalf("磁盘兜底不应写入内存并遮住恢复后的上游刷新：calls=%d got=%+v err=%v", calls, got, err)
	}
}

func TestBuildNarrationFromLinkPreservesEverySegment(t *testing.T) {
	episodes := []NarrationEpisode{{ID: "audio-1", Index: 0}, {ID: "audio-2", Index: 1}}
	rows := []NarrationRow{
		{Container: 1, AudioItem: "audio-1", Start: 0},
		{Container: 2, AudioItem: "audio-1", Start: 60000},
		{Container: 3, AudioItem: "audio-2", Start: 0},
	}
	catalog := []narrationChapter{{id: "audio-1", title: "001", index: 0}, {id: "audio-2", title: "002", index: 1}}
	playCalls := []string{}
	infoValue, err := buildNarrationFromLink(episodes, rows, catalog, func(itemID string) (any, error) {
		playCalls = append(playCalls, itemID)
		duration := 120.0
		if itemID == "audio-2" {
			duration = 90
		}
		return map[string]any{
			"url": "https://cdn.example/" + itemID, "backupUrl": "https://backup.example/" + itemID,
			"encrypted": true, "encryptionKey": "secret-" + itemID, "duration": duration,
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(playCalls) != 2 || playCalls[0] != "audio-1" || playCalls[1] != "audio-2" {
		t.Fatalf("应逐集取 playinfo：%v", playCalls)
	}
	segments := infoValue["segments"].([]any)
	if len(segments) != 2 {
		t.Fatalf("segments 数量 = %d", len(segments))
	}
	allPoints := infoValue["allPoints"].([]any)
	if len(allPoints) != 3 {
		t.Fatalf("allPoints 数量 = %d", len(allPoints))
	}
	wantIDs := []string{"audio-1", "audio-2"}
	wantTitles := []string{"001", "002"}
	wantIndexes := []int{0, 1}
	wantDurations := []string{"120", "90"}
	for i, raw := range segments {
		seg := raw.(map[string]any)
		if seg["itemId"] != wantIDs[i] || seg["title"] != wantTitles[i] {
			t.Fatalf("第 %d 集身份/标题不符：%#v", i, seg)
		}
		if int(fcutil.Num(seg["index"])) != wantIndexes[i] {
			t.Fatalf("第 %d 集 index 不符：%#v", i, seg["index"])
		}
		if seg["duration"].(json.Number).String() != wantDurations[i] {
			t.Fatalf("第 %d 集 duration 不符：%#v", i, seg["duration"])
		}
		if seg["url"] == "" || seg["backupUrl"] == "" || seg["encryptionKey"] == "" {
			t.Fatalf("第 %d 集播放信息不完整：%#v", i, seg)
		}
		points := seg["points"].([]any)
		if len(points) == 0 {
			t.Fatalf("第 %d 集 points 为空", i)
		}
		for _, rawPoint := range points {
			point := rawPoint.(map[string]any)
			if _, ok := point["segment"]; ok {
				t.Fatalf("分段内 points 不应带全局 segment：%#v", point)
			}
			if _, ok := point["audioItemId"]; ok {
				t.Fatalf("分段内 points 不应带全局 audioItemId：%#v", point)
			}
		}
	}
	for i, raw := range allPoints {
		point := raw.(map[string]any)
		wantSegment := 0
		wantID := "audio-1"
		if i == 2 {
			wantSegment = 1
			wantID = "audio-2"
		}
		if point["segment"] != wantSegment || point["audioItemId"] != wantID {
			t.Fatalf("allPoint %d 归属错误：%#v", i, point)
		}
		if point["para"] == nil || point["start"] == nil || point["end"] == nil {
			t.Fatalf("allPoint %d 时间字段不完整：%#v", i, point)
		}
	}
	if infoValue["audioItemId"] != "audio-1" || infoValue["points"] == nil {
		t.Fatalf("顶层首集兼容字段缺失：%#v", infoValue)
	}
}

func TestNarrationLinkResponseShapes(t *testing.T) {
	payload := map[string]any{
		"data": map[string]any{
			"para_match_data": map[string]any{
				"item_ids": map[string]any{
					"abook-1": []any{
						map[string]any{"item_id": "audio-1", "title": "001"},
						"audio-2",
					},
				},
			},
		},
	}
	pm := narrationParaMatch(payload)
	episodes := parseNarrationEpisodes(at(pm, "item_ids"), "abook-1")
	if len(episodes) != 2 || episodes[0].ID != "audio-1" || episodes[0].Title != "001" || episodes[1].ID != "audio-2" {
		t.Fatalf("对象/数组混合 item_ids 解析错误：%#v", episodes)
	}
}
