package appapi

import (
	"errors"
	"regexp"
	"strings"

	"fanqie-go/internal/fcutil"
)

var (
	narrationNumberedChapter = regexp.MustCompile(`^第[0-9一二三四五六七八九十百千零两]+[章节回卷集部篇]`)
	narrationVolumeHeading   = regexp.MustCompile(`^[0-9]{2,4}\s*\p{Han}`)
	narrationSpecialTitle    = regexp.MustCompile(`^(?:序章|序幕|引子|前言|尾声|终章|后记|番外|幕间|断章|间章)\s*[:：、.．\-—]*\s*`)
	narrationSpecialPrefix   = regexp.MustCompile(`^(序章|序幕|引子|前言|尾声|终章|后记|番外|幕间|断章|间章)`)
)

func narrationStripSpecialTitle(title string) string {
	s := strings.TrimSpace(title)
	t := strings.TrimSpace(narrationSpecialTitle.ReplaceAllString(s, ""))
	if t == "" {
		return s
	}
	return t
}

func narrationSpecialOf(title string) string {
	return narrationSpecialPrefix.FindString(strings.TrimSpace(title))
}

func narrationPartTitle(title string) bool {
	s := strings.TrimSpace(title)
	for {
		t := strings.TrimSpace(narrationLeading.ReplaceAllString(s, ""))
		if t == s {
			break
		}
		s = t
	}
	return narrationPart.MatchString(s)
}

func narrationLooseBaseKey(title string) string {
	s := strings.TrimSpace(title)
	for {
		before := s
		s = strings.TrimSpace(narrationLeading.ReplaceAllString(s, ""))
		s = narrationStripSpecialTitle(s)
		s = strings.TrimSpace(narrationPart.ReplaceAllString(s, ""))
		if s == before {
			break
		}
	}
	return narrationPunct.ReplaceAllString(strings.ToLower(s), "")
}

func narrationTitlePriority(title string) int {
	s := strings.TrimSpace(title)
	switch {
	case narrationNumberedChapter.MatchString(s):
		return 2
	case narrationSpecialTitle.MatchString(s):
		return 2
	case narrationVolumeHeading.MatchString(s):
		return 0
	default:
		return 1
	}
}

func narrationBodyTitleConflict(body narrationChapter, bodyAll []narrationChapter) bool {
	base := narrationLooseBaseKey(body.title)
	if base == "" {
		return false
	}
	priority := narrationTitlePriority(body.title)
	special := narrationSpecialOf(body.title)
	for _, other := range bodyAll {
		if other.id == body.id || narrationLooseBaseKey(other.title) != base {
			continue
		}
		otherPriority := narrationTitlePriority(other.title)
		if priority == 0 && otherPriority > priority {
			return true
		}
		if priority == otherPriority && special != narrationSpecialOf(other.title) {
			return true
		}
	}
	return false
}

// matchNarrationParts 处理有声版把一个正文章节拆成多集的口播音频。
// 对齐表缺失时，只有标题主体唯一、分集连续且没有同优先级正文标题争用时才匹配。
func matchNarrationParts(body narrationChapter, bodyAll, audio []narrationChapter) ([]narrationChapter, bool) {
	if narrationPartTitle(body.title) {
		return nil, false
	}
	base := narrationLooseBaseKey(body.title)
	if base == "" {
		return nil, false
	}
	priority := narrationTitlePriority(body.title)
	for _, other := range bodyAll {
		if other.id == body.id || narrationPartTitle(other.title) || narrationLooseBaseKey(other.title) != base {
			continue
		}
		otherPriority := narrationTitlePriority(other.title)
		if otherPriority > priority || otherPriority == priority {
			return nil, false
		}
	}
	hits := make([]narrationChapter, 0, 4)
	first, last := -1, -1
	for i, item := range audio {
		if !narrationPartTitle(item.title) || narrationLooseBaseKey(item.title) != base {
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
		hits = append(hits, item)
	}
	if len(hits) < 1 || last-first+1 != len(hits) {
		return nil, false
	}
	return hits, true
}

type narrationCatalogClip struct {
	episode narrationChapter
	startMs int64
	endMs   int64
}

func (a *AppApi) narrationFromCatalogParts(episodes []narrationChapter) (map[string]any, error) {
	clips := make([]narrationCatalogClip, 0, len(episodes))
	for _, ep := range episodes {
		clips = append(clips, narrationCatalogClip{episode: ep})
	}
	return narrationFromCatalogClips(clips)
}

func narrationFromCatalogClips(clips []narrationCatalogClip) (map[string]any, error) {
	if len(clips) == 0 {
		return nil, errors.New("有声分集为空")
	}
	segments := make([]any, 0, len(clips))
	for _, clip := range clips {
		ep := clip.episode
		seg := map[string]any{
			"itemId": ep.id, "title": ep.title, "index": fcutil.NumJSON(float64(ep.index)),
			"url": "", "backupUrl": "", "encrypted": false, "duration": fcutil.NumJSON(0),
			"points": []any{},
		}
		if clip.startMs > 0 {
			seg["startMs"] = fcutil.NumJSON(float64(clip.startMs))
		}
		if clip.endMs > 0 {
			seg["endMs"] = fcutil.NumJSON(float64(clip.endMs))
		}
		segments = append(segments, seg)
	}
	first := clips[0]
	out := map[string]any{
		"audioItemId": first.episode.id,
		"title":       first.episode.title,
		"index":       fcutil.NumJSON(float64(first.episode.index)),
		"url":         "", "backupUrl": "", "encrypted": false, "duration": fcutil.NumJSON(0),
		"points": []any{}, "segments": segments, "allPoints": []any{},
	}
	if first.startMs > 0 {
		out["startMs"] = fcutil.NumJSON(float64(first.startMs))
	}
	if first.endMs > 0 {
		out["endMs"] = fcutil.NumJSON(float64(first.endMs))
	}
	return out, nil
}
