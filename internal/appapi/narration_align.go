package appapi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"fanqie-go/internal/fcutil"
)

const (
	narrationAlignCacheSchema   = "fanqie-narration-align-v1"
	narrationContentMinBody     = 80
	narrationContentStartRunes  = 240
	narrationContentLeadRunes   = 400
	narrationContentGateRunes   = 60
	narrationContentStartWindow = 320
	narrationContentEndRunes    = 240
	narrationContentEndWindow   = 300
	narrationContentMinScore    = 0.40
	narrationContentShortScore  = 0.60
	narrationContentMinMargin   = 0.12
	narrationContentMaxEpisodes = 12
)

var (
	narrationEpisodeIntro = regexp.MustCompile(`^第[0-9零一二三四五六七八九十百千两]+集`)
	narrationAlignMu      sync.Mutex
)

type narrationContentSegment struct {
	AudioItemID string `json:"audioItemId"`
	StartMs     int64  `json:"startMs,omitempty"`
	EndMs       int64  `json:"endMs,omitempty"`
}

type narrationAlignmentEntry struct {
	BookID    string                    `json:"bookId"`
	ItemID    string                    `json:"itemId"`
	ABookID   string                    `json:"abookId"`
	Segments  []narrationContentSegment `json:"segments"`
	Score     float64                   `json:"score"`
	UpdatedAt int64                     `json:"updatedAt"`
}

type narrationAlignmentCache struct {
	Schema string                             `json:"schema"`
	Items  map[string]narrationAlignmentEntry `json:"items"`
}

func validNarrationMappingID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 80 {
		return false
	}
	for _, c := range id {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func narrationAlignmentKey(bookID, itemID, abookID string) string {
	return strings.TrimSpace(bookID) + "/" + strings.TrimSpace(itemID) + "/" + strings.TrimSpace(abookID)
}

func narrationAlignmentCachePath(abookID string) (string, bool) {
	if !validNarrationMappingID(abookID) {
		return "", false
	}
	return filepath.Join(fcutil.DataDir(), "narration", "alignments", strings.TrimSpace(abookID)+".json"), true
}

func validNarrationAlignmentEntry(entry narrationAlignmentEntry) bool {
	if strings.TrimSpace(entry.BookID) == "" || strings.TrimSpace(entry.ItemID) == "" || strings.TrimSpace(entry.ABookID) == "" || len(entry.Segments) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, seg := range entry.Segments {
		id := strings.TrimSpace(seg.AudioItemID)
		if id == "" || seen[id] || seg.StartMs < 0 || (seg.EndMs > 0 && seg.EndMs <= seg.StartMs) {
			return false
		}
		seen[id] = true
	}
	return true
}

func loadNarrationAlignment(bookID, itemID, abookID string) (narrationAlignmentEntry, bool) {
	path, ok := narrationAlignmentCachePath(abookID)
	if !ok {
		return narrationAlignmentEntry{}, false
	}
	narrationAlignMu.Lock()
	defer narrationAlignMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return narrationAlignmentEntry{}, false
	}
	var cache narrationAlignmentCache
	if json.Unmarshal(raw, &cache) != nil || cache.Schema != narrationAlignCacheSchema {
		return narrationAlignmentEntry{}, false
	}
	entry, ok := cache.Items[narrationAlignmentKey(bookID, itemID, abookID)]
	if !ok || !validNarrationAlignmentEntry(entry) {
		return narrationAlignmentEntry{}, false
	}
	return entry, true
}

func saveNarrationAlignment(entry narrationAlignmentEntry) error {
	if !validNarrationAlignmentEntry(entry) {
		return errors.New("主播内容映射无效")
	}
	path, ok := narrationAlignmentCachePath(entry.ABookID)
	if !ok {
		return errors.New("有声书 id 无法用于映射缓存")
	}
	narrationAlignMu.Lock()
	defer narrationAlignMu.Unlock()

	cache := narrationAlignmentCache{Schema: narrationAlignCacheSchema, Items: map[string]narrationAlignmentEntry{}}
	if raw, err := os.ReadFile(path); err == nil {
		var old narrationAlignmentCache
		if json.Unmarshal(raw, &old) == nil && old.Schema == narrationAlignCacheSchema && old.Items != nil {
			cache.Items = old.Items
		}
	}
	cache.Items[narrationAlignmentKey(entry.BookID, entry.ItemID, entry.ABookID)] = entry
	raw, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "narration-align-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(path)
		if err := os.Rename(tmpName, path); err != nil {
			return err
		}
	}
	return nil
}

type narrationContentDoc struct {
	Index      int
	Episode    narrationChapter
	Paragraphs []string
	Cues       []NarrationCue
}

func newNarrationContentDoc(index int, episode narrationChapter, paragraphs []string, cues []NarrationCue) narrationContentDoc {
	normalized := make([]string, len(paragraphs))
	for i, paragraph := range paragraphs {
		text := narrationNormalizeForAlign(paragraph)
		normalized[i] = narrationEpisodeIntro.ReplaceAllString(text, "")
	}
	return narrationContentDoc{Index: index, Episode: episode, Paragraphs: normalized, Cues: cues}
}

func narrationNormalizeForAlign(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func narrationGramSet(runes []rune) map[string]struct{} {
	if len(runes) == 0 {
		return map[string]struct{}{}
	}
	if len(runes) < 4 {
		return map[string]struct{}{string(runes): {}}
	}
	out := make(map[string]struct{}, len(runes)-3)
	for i := 0; i+4 <= len(runes); i++ {
		out[string(runes[i:i+4])] = struct{}{}
	}
	return out
}

func narrationCoverage(needle, haystack []rune) float64 {
	ng := narrationGramSet(needle)
	if len(ng) == 0 {
		return 0
	}
	hg := narrationGramSet(haystack)
	hit := 0
	for gram := range ng {
		if _, ok := hg[gram]; ok {
			hit++
		}
	}
	return float64(hit) / float64(len(ng))
}

func narrationDice(a, b []rune) float64 {
	ag := narrationGramSet(a)
	bg := narrationGramSet(b)
	if len(ag) == 0 || len(bg) == 0 {
		return 0
	}
	hit := 0
	for gram := range ag {
		if _, ok := bg[gram]; ok {
			hit++
		}
	}
	return 2 * float64(hit) / float64(len(ag)+len(bg))
}

func narrationForwardWindow(paragraphs []string, start, maxParagraphs, maxRunes int) []rune {
	out := make([]rune, 0, maxRunes)
	for i := start; i < len(paragraphs) && i < start+maxParagraphs && len(out) < maxRunes; i++ {
		part := []rune(paragraphs[i])
		if len(out)+len(part) > maxRunes {
			part = part[:maxRunes-len(out)]
		}
		out = append(out, part...)
	}
	return out
}

func narrationBackWindow(paragraphs []string, start, last, maxParagraphs, maxRunes int) []rune {
	chunks := make([][]rune, 0, maxParagraphs)
	remaining := maxRunes
	for i := last; i >= start && i > last-maxParagraphs && remaining > 0; i-- {
		part := []rune(paragraphs[i])
		if len(part) > remaining {
			part = part[len(part)-remaining:]
		}
		if len(part) == 0 {
			continue
		}
		chunks = append(chunks, part)
		remaining -= len(part)
	}
	out := make([]rune, 0, maxRunes-remaining)
	for i := len(chunks) - 1; i >= 0; i-- {
		out = append(out, chunks[i]...)
	}
	return out
}

func narrationAdjustLeadStart(paragraphs []string, start int) int {
	if start <= 0 {
		return 0
	}
	total := 0
	first := start
	for i := start - 1; i >= 0; i-- {
		n := utf8.RuneCountInString(paragraphs[i])
		if n == 0 {
			continue
		}
		total += n
		if total > 12 {
			return start
		}
		first = i
	}
	if first <= 2 {
		return first
	}
	return start
}

type narrationStartMatch struct {
	StartPara int
	Score     float64
	OK        bool
}

func narrationBestContentStart(body []rune, paragraphs []string) narrationStartMatch {
	if len(body) < narrationContentMinBody {
		return narrationStartMatch{}
	}
	prefixLen := narrationContentStartRunes
	if len(body) < prefixLen {
		prefixLen = len(body)
	}
	prefix := body[:prefixLen]
	leadLen := narrationContentLeadRunes
	if len(body) < leadLen {
		leadLen = len(body)
	}
	if leadLen > 160 {
		leadLen = 160
	}
	leadAnchor := body[:leadLen]
	gateLen := narrationContentGateRunes
	if len(body) < gateLen {
		gateLen = len(body)
	}
	gate := body[:gateLen]
	bestScore := 0.0
	bestStart := -1
	for i := 0; i < len(paragraphs); i++ {
		part := []rune(paragraphs[i])
		if len(part) == 0 || narrationCoverage(part, leadAnchor) < 0.20 {
			continue
		}
		window := narrationForwardWindow(paragraphs, i, 8, narrationContentStartWindow)
		if narrationCoverage(gate, window) < 0.22 {
			continue
		}
		score := narrationDice(prefix, window)
		if score > bestScore {
			bestScore = score
			bestStart = i
		}
	}
	if bestStart < 0 || bestScore < narrationContentMinScore {
		return narrationStartMatch{}
	}
	return narrationStartMatch{
		StartPara: narrationAdjustLeadStart(paragraphs, bestStart),
		Score:     bestScore,
		OK:        true,
	}
}

func narrationBestContentEnd(body []rune, paragraphs []string, startPara int) (int, float64, bool) {
	if len(body) < narrationContentMinBody || startPara < 0 || startPara >= len(paragraphs) {
		return 0, 0, false
	}
	endLen := narrationContentEndRunes
	if len(body) < endLen*2 {
		endLen = len(body) / 2
	}
	if endLen < 60 {
		endLen = 60
	}
	start := len(body) - endLen
	if start < 0 {
		start = 0
	}
	suffix := body[start:]
	bestScore := 0.0
	bestPara := -1
	for i := startPara; i < len(paragraphs); i++ {
		if len(paragraphs[i]) == 0 {
			continue
		}
		window := narrationBackWindow(paragraphs, startPara, i, 10, narrationContentEndWindow)
		score := narrationDice(suffix, window)
		if score > bestScore {
			bestScore = score
			bestPara = i
		}
	}
	if bestPara < 0 || bestScore < narrationContentMinScore {
		return 0, 0, false
	}
	return bestPara, bestScore, true
}

func narrationCueStart(cues []NarrationCue, paragraph int) (int64, bool) {
	if paragraph <= 0 {
		return 0, true
	}
	var start int64
	found := false
	for _, cue := range cues {
		if cue.Para != paragraph {
			continue
		}
		if !found || int64(cue.Start) < start {
			start = int64(cue.Start)
			found = true
		}
	}
	return start, found
}

func narrationCueEnd(cues []NarrationCue, lastParagraph, paragraphCount int) (int64, bool) {
	var next int64
	found := false
	for _, cue := range cues {
		if cue.Para <= lastParagraph {
			continue
		}
		if !found || int64(cue.Start) < next {
			next = int64(cue.Start)
			found = true
		}
	}
	if found {
		return next, true
	}
	if lastParagraph >= paragraphCount-1 {
		return 0, true
	}
	return 0, false
}

type narrationContentChoice struct {
	Doc       int
	StartPara int
	Score     float64
}

func narrationFindContentStart(bodyText string, docs []narrationContentDoc) (narrationContentChoice, bool) {
	body := []rune(narrationNormalizeForAlign(bodyText))
	if len(body) < narrationContentMinBody {
		return narrationContentChoice{}, false
	}
	minScore := narrationContentMinScore
	if len(body) < 160 {
		minScore = narrationContentShortScore
	}
	matches := make([]narrationContentChoice, 0, len(docs))
	for i := range docs {
		match := narrationBestContentStart(body, docs[i].Paragraphs)
		if match.OK {
			matches = append(matches, narrationContentChoice{Doc: i, StartPara: match.StartPara, Score: match.Score})
		}
	}
	if len(matches) == 0 {
		return narrationContentChoice{}, false
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].Score > matches[j].Score })
	top := matches[0]
	if top.Score < minScore {
		return narrationContentChoice{}, false
	}
	if len(matches) > 1 && top.Score-matches[1].Score < narrationContentMinMargin {
		return narrationContentChoice{}, false
	}
	return top, true
}

func narrationAlignContentFromStart(bodyText string, docs []narrationContentDoc, choice narrationContentChoice) ([]narrationContentSegment, bool) {
	body := []rune(narrationNormalizeForAlign(bodyText))
	if len(body) < narrationContentMinBody || choice.Doc < 0 || choice.Doc >= len(docs) {
		return nil, false
	}
	segments := make([]narrationContentSegment, 0, 2)
	for pos := choice.Doc; pos < len(docs) && len(segments) < narrationContentMaxEpisodes; pos++ {
		if pos > choice.Doc && docs[pos].Index != docs[pos-1].Index+1 {
			return nil, false
		}
		doc := docs[pos]
		startPara := 0
		if pos == choice.Doc {
			startPara = choice.StartPara
		}
		startMs, ok := narrationCueStart(doc.Cues, startPara)
		if !ok {
			return nil, false
		}
		endPara, _, endsHere := narrationBestContentEnd(body, doc.Paragraphs, startPara)
		if !endsHere {
			segments = append(segments, narrationContentSegment{AudioItemID: doc.Episode.id, StartMs: startMs})
			continue
		}
		endMs, ok := narrationCueEnd(doc.Cues, endPara, len(doc.Paragraphs))
		if !ok || (endMs > 0 && endMs <= startMs) {
			return nil, false
		}
		segments = append(segments, narrationContentSegment{AudioItemID: doc.Episode.id, StartMs: startMs, EndMs: endMs})
		return segments, len(segments) > 0
	}
	return nil, false
}

func alignNarrationContent(bodyText string, docs []narrationContentDoc) ([]narrationContentSegment, float64, bool) {
	choice, ok := narrationFindContentStart(bodyText, docs)
	if !ok {
		return nil, 0, false
	}
	segments, ok := narrationAlignContentFromStart(bodyText, docs, choice)
	return segments, choice.Score, ok
}

func narrationAlignmentMatchesCatalog(entry narrationAlignmentEntry, audio []narrationChapter) bool {
	if !validNarrationAlignmentEntry(entry) {
		return false
	}
	known := make(map[string]bool, len(audio))
	for _, item := range audio {
		known[item.id] = true
	}
	for _, segment := range entry.Segments {
		if !known[segment.AudioItemID] {
			return false
		}
	}
	return true
}

func narrationTitleEpisodes(body narrationChapter, bodyAll, audio []narrationChapter) ([]narrationChapter, bool) {
	if hit, ok := matchNarrationChapter(body, bodyAll, audio); ok {
		return []narrationChapter{hit}, true
	}
	if hits, ok := matchNarrationParts(body, bodyAll, audio); ok {
		return hits, true
	}
	return nil, false
}

func narrationContentCandidateBounds(bodyItem narrationChapter, body, audio []narrationChapter, bodyRunes int) (int, int) {
	if len(audio) == 0 {
		return 0, -1
	}
	position := make(map[string]int, len(audio))
	for i, item := range audio {
		position[item.id] = i
	}
	bodyPos := -1
	for i := range body {
		if body[i].id == bodyItem.id {
			bodyPos = i
			break
		}
	}
	prevLast := -1
	nextFirst := -1
	if bodyPos >= 0 {
		for i := bodyPos - 1; i >= 0; i-- {
			episodes, ok := narrationTitleEpisodes(body[i], body, audio)
			if !ok || len(episodes) == 0 {
				continue
			}
			if pos, exists := position[episodes[len(episodes)-1].id]; exists {
				prevLast = pos
				break
			}
		}
		for i := bodyPos + 1; i < len(body); i++ {
			episodes, ok := narrationTitleEpisodes(body[i], body, audio)
			if !ok || len(episodes) == 0 {
				continue
			}
			if pos, exists := position[episodes[0].id]; exists {
				nextFirst = pos
				break
			}
		}
	}
	span := bodyRunes/2200 + 3
	if span < 3 {
		span = 3
	}
	if span > narrationContentMaxEpisodes {
		span = narrationContentMaxEpisodes
	}
	var lo, hi int
	switch {
	case prevLast >= 0 && nextFirst >= 0:
		lo = prevLast - 1
		if nextFirst-1 < lo {
			lo = nextFirst - 1
		}
		hi = lo + span
		if nextFirst+1 > hi {
			hi = nextFirst + 1
		}
	case prevLast >= 0:
		lo = prevLast - 1
		hi = lo + span
	case nextFirst >= 0:
		lo = nextFirst - 2
		hi = lo + span
		if nextFirst+1 > hi {
			hi = nextFirst + 1
		}
	default:
		lo = 0
		hi = span - 1
	}
	if lo < 0 {
		lo = 0
	}
	if hi >= len(audio) {
		hi = len(audio) - 1
	}
	if hi-lo+1 > 16 {
		hi = lo + 15
	}
	return lo, hi
}

func (a *AppApi) resolveNarrationContentAlignment(bookID, itemID, abookID string, bodyItem narrationChapter, body, audio []narrationChapter) (narrationAlignmentEntry, bool) {
	if cached, ok := loadNarrationAlignment(bookID, itemID, abookID); ok && narrationAlignmentMatchesCatalog(cached, audio) {
		return cached, true
	}
	raw, err := a.FetchChapters([]string{itemID}, bookID, 2)
	if err != nil {
		return narrationAlignmentEntry{}, false
	}
	chapter := ParseChapterXhtml(raw[itemID])
	if len(chapter.Paragraphs) == 0 {
		return narrationAlignmentEntry{}, false
	}
	bodyText := strings.Join(chapter.Paragraphs, "\n")
	bodyRunes := len([]rune(narrationNormalizeForAlign(bodyText)))
	if bodyRunes < narrationContentMinBody {
		return narrationAlignmentEntry{}, false
	}
	lo, hi := narrationContentCandidateBounds(bodyItem, body, audio, bodyRunes)
	if lo < 0 || hi < lo || hi >= len(audio) {
		return narrationAlignmentEntry{}, false
	}
	docs := make([]narrationContentDoc, 0, hi-lo+1)
	for index := lo; index <= hi; index++ {
		script, scriptErr := a.NarrationScript(abookID, audio[index].id)
		if scriptErr != nil || len(script.Paragraphs) == 0 {
			continue
		}
		docs = append(docs, newNarrationContentDoc(index, audio[index], script.Paragraphs, nil))
	}
	if len(docs) == 0 {
		return narrationAlignmentEntry{}, false
	}
	choice, ok := narrationFindContentStart(bodyText, docs)
	if !ok {
		return narrationAlignmentEntry{}, false
	}
	for pos := choice.Doc; pos < len(docs); pos++ {
		if pos > choice.Doc && docs[pos].Index != docs[pos-1].Index+1 {
			break
		}
		cues, cueErr := a.NarrationCues(abookID, docs[pos].Episode.id)
		if cueErr != nil {
			break
		}
		docs[pos].Cues = cues
		segments, aligned := narrationAlignContentFromStart(bodyText, docs[:pos+1], choice)
		if !aligned {
			continue
		}
		entry := narrationAlignmentEntry{
			BookID: bookID, ItemID: itemID, ABookID: abookID,
			Segments: segments, Score: choice.Score, UpdatedAt: time.Now().Unix(),
		}
		_ = saveNarrationAlignment(entry)
		return entry, true
	}
	return narrationAlignmentEntry{}, false
}

func narrationClipsFromAlignment(entry narrationAlignmentEntry, audio []narrationChapter) ([]narrationCatalogClip, bool) {
	byID := make(map[string]narrationChapter, len(audio))
	for _, item := range audio {
		byID[item.id] = item
	}
	clips := make([]narrationCatalogClip, 0, len(entry.Segments))
	for _, segment := range entry.Segments {
		episode, ok := byID[segment.AudioItemID]
		if !ok {
			return nil, false
		}
		clips = append(clips, narrationCatalogClip{episode: episode, startMs: segment.StartMs, endMs: segment.EndMs})
	}
	return clips, len(clips) > 0
}

func (a *AppApi) applyNeighborAlignmentClips(bookID, abookID string, body []narrationChapter, bodyItem narrationChapter, episodes []narrationChapter) []narrationCatalogClip {
	clips := make([]narrationCatalogClip, 0, len(episodes))
	for _, episode := range episodes {
		clips = append(clips, narrationCatalogClip{episode: episode})
	}
	bodyPos := -1
	for i := range body {
		if body[i].id == bodyItem.id {
			bodyPos = i
			break
		}
	}
	if bodyPos < 0 {
		return clips
	}
	if bodyPos > 0 {
		if previous, ok := loadNarrationAlignment(bookID, body[bodyPos-1].id, abookID); ok && len(previous.Segments) > 0 {
			last := previous.Segments[len(previous.Segments)-1]
			if len(clips) > 0 && clips[0].episode.id == last.AudioItemID && last.EndMs > clips[0].startMs {
				clips[0].startMs = last.EndMs
			}
		}
	}
	if bodyPos+1 < len(body) {
		if next, ok := loadNarrationAlignment(bookID, body[bodyPos+1].id, abookID); ok && len(next.Segments) > 0 {
			first := next.Segments[0]
			for i := range clips {
				if clips[i].episode.id != first.AudioItemID {
					continue
				}
				if first.StartMs > clips[i].startMs && (clips[i].endMs == 0 || first.StartMs < clips[i].endMs) {
					clips[i].endMs = first.StartMs
				}
				clips = clips[:i+1]
				break
			}
		}
	}
	return clips
}
