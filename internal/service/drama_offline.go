package service

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/webapi"
)

var errDramaEpisodeOfflineMissing = errors.New("这一集还没有离线缓存，切回已下载的集或联网后再试")

func dramaOfflineFileExists(dir, videoID, quality string) bool {
	if !dramavid.ValidID(strings.TrimSpace(videoID)) {
		return false
	}
	if _, ok := webapi.CachedDramaH264Path(dir, videoID, quality); ok {
		return true
	}
	_, ok := webapi.CachedDramaVariantPath(dir, videoID, quality)
	return ok
}

// offlineDramaResolutionChoices 只列出这一集本地真实存在的清晰度档位。
// 没有侧车元数据时按常见档位探测实际文件，避免菜单里出现没下载的档位。
func offlineDramaResolutionChoices(dir, videoID, preferred string) (
	list []any, chosenLabel string, width, height int, codec string,
) {
	type item struct {
		label         string
		width, height int
		bitrate       int64
		codec         string
	}
	items := make([]item, 0, 5)
	seen := map[string]bool{}
	for _, m := range webapi.LocalDramaResolutionMeta(videoID) {
		label := strings.TrimSpace(m.Label)
		key := strings.ToLower(label)
		if label == "" || seen[key] {
			continue
		}
		if !dramaOfflineFileExists(dir, videoID, label) {
			continue
		}
		seen[key] = true
		items = append(items, item{label: label, width: m.Width, height: m.Height, bitrate: m.Bitrate, codec: m.Codec})
	}
	if len(items) == 0 {
		defaults := []item{
			{label: "1080p", width: 1920, height: 1080},
			{label: "720p", width: 1280, height: 720},
			{label: "540p", width: 960, height: 540},
			{label: "480p", width: 854, height: 480},
			{label: "360p", width: 640, height: 360},
		}
		for _, it := range defaults {
			if dramaOfflineFileExists(dir, videoID, it.label) {
				items = append(items, it)
			}
		}
	}
	if len(items) == 0 {
		return nil, "", 0, 0, ""
	}
	pickIdx := -1
	want := strings.ToLower(strings.TrimSpace(preferred))
	if want != "" {
		for i, it := range items {
			if strings.ToLower(it.label) == want {
				pickIdx = i
				break
			}
		}
	}
	if pickIdx < 0 {
		for i, it := range items {
			if strings.ToLower(it.label) == "720p" {
				pickIdx = i
				break
			}
		}
	}
	if pickIdx < 0 {
		for i, it := range items {
			if pickIdx < 0 ||
				it.height > items[pickIdx].height ||
				(it.height == items[pickIdx].height && it.bitrate > items[pickIdx].bitrate) {
				pickIdx = i
			}
		}
	}
	chosen := items[pickIdx]
	list = make([]any, 0, len(items))
	for i, it := range items {
		list = append(list, map[string]any{
			"label":   it.label,
			"width":   it.width,
			"height":  it.height,
			"bitrate": it.bitrate,
			"codec":   it.codec,
			"default": i == pickIdx,
			"url":     "/drama-stream/" + videoID + "?q=" + url.QueryEscape(it.label),
		})
	}
	return list, chosen.label, chosen.width, chosen.height, chosen.codec
}

func (s *Service) offlineDramaResolutionsResult(videoID string) (any, bool) {
	dir := dramaCacheDir()
	if !dramaOfflineFileExists(dir, videoID, "") {
		return nil, false
	}
	list, defaultLabel, _, _, _ := offlineDramaResolutionChoices(dir, videoID, "")
	return map[string]any{
		"resolutions":       list,
		"defaultResolution": defaultLabel,
	}, true
}

// offlineDramaPlay 完全基于本地 manifest、清晰度侧车与磁盘成品重建短剧播放数据。
// videoID 非空时只接受这一集确实已缓存的请求，避免点未下载集时静默跳到别的集。
func (s *Service) offlineDramaPlay(seriesID, videoID, preferredQuality string) (any, bool) {
	seriesID = strings.TrimSpace(seriesID)
	videoID = strings.TrimSpace(videoID)
	if !dramavid.ValidID(seriesID) {
		return nil, false
	}
	data, ok := offline.DramaSeriesEpisodes(seriesID)
	if !ok {
		return nil, false
	}
	dir := dramaCacheDir()
	type cachedEpisode struct {
		videoID string
		index   int
	}
	cached := make([]cachedEpisode, 0, len(data.Episodes))
	for _, ep := range data.Episodes {
		if !dramaOfflineFileExists(dir, ep.VideoID, "") {
			continue
		}
		cached = append(cached, cachedEpisode{videoID: ep.VideoID, index: ep.Index})
	}
	if len(cached) == 0 {
		return nil, false
	}
	pick, pickIndex := "", 0
	if videoID != "" {
		for _, ep := range cached {
			if ep.videoID == videoID {
				pick, pickIndex = ep.videoID, ep.index
				break
			}
		}
		if pick == "" {
			return nil, false
		}
	} else {
		pick, pickIndex = cached[0].videoID, cached[0].index
	}
	resolutions, defaultLabel, width, height, codec := offlineDramaResolutionChoices(dir, pick, preferredQuality)
	total := data.EpisodeCount
	if total < len(data.Episodes) {
		total = len(data.Episodes)
	}
	if last := cached[len(cached)-1].index; last > total {
		total = last
	}
	episodes := make([]any, 0, len(cached))
	for _, ep := range cached {
		episodes = append(episodes, map[string]any{
			"videoId":    ep.videoID,
			"index":      ep.index,
			"title":      fmt.Sprintf("第 %d 集", ep.index),
			"duration":   0,
			"needUnlock": false,
			"cover":      data.Cover,
		})
	}
	title := strings.TrimSpace(data.Title)
	if title == "" {
		title = seriesID
	}
	rightText := ""
	if len(cached) < total {
		rightText = fmt.Sprintf("已缓存 %d/%d 集", len(cached), total)
	}
	return map[string]any{
		"seriesId":          seriesID,
		"title":             title,
		"intro":             "",
		"cover":             data.Cover,
		"status":            "离线缓存",
		"episodeCount":      total,
		"playCount":         0,
		"followCount":       0,
		"rightText":         rightText,
		"episodes":          episodes,
		"index":             pickIndex,
		"videoId":           pick,
		"playUrl":           "/drama-stream/" + pick,
		"backupUrl":         "",
		"expireAt":          0,
		"width":             width,
		"height":            height,
		"drm":               false,
		"codec":             codec,
		"direct":            false,
		"contentType":       0,
		"videoCategory":     "",
		"dramaType":         "短剧",
		"defaultResolution": defaultLabel,
		"resolutions":       resolutions,
		"offline":           true,
	}, true
}
