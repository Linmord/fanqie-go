package account

import (
	"encoding/json"
	"math"
	"testing"

	"fanqie-go/internal/fcutil"
)

// progress 里 read_timestamp 是秒级字符串，read_progress 是万分比；
// 历史条目必须把它换算成 RFC3339 毫秒时间与 0..1 的进度，否则前端排序和进度条都错。
func TestBuildShelfItem(t *testing.T) {
	item := map[string]any{
		"book_name":       "灰蛊小姐，请你尊重星际法",
		"thumb_url":       "https://img.example/a.jpg",
		"abstract":        "简介",
		"creation_status": "1",
		"item_show_title": "第1章 岁月史书",
	}
	progress := map[string]any{
		"book_id":        "1",
		"item_id":        "9",
		"read_progress":  json.Number("2430"),
		"read_timestamp": json.Number("1795981263"),
	}
	got := buildShelfItem("1", item, progress, 0)

	if got["lastReadChapterId"] != "9" {
		t.Fatalf("lastReadChapterId = %v", got["lastReadChapterId"])
	}
	if got["lastReadChapterTitle"] != "第1章 岁月史书" {
		t.Fatalf("lastReadChapterTitle = %v", got["lastReadChapterTitle"])
	}
	if got["progress"] != json.Number("0.243") {
		t.Fatalf("progress = %v", got["progress"])
	}
	if got["updatedAt"] != "2026-11-29T19:41:03.000Z" {
		t.Fatalf("updatedAt = %v", got["updatedAt"])
	}
	// 历史记录没有加入书架时间，addedAt 用阅读时间兜底，不能是 1970 年
	if got["addedAt"] != got["updatedAt"] {
		t.Fatalf("addedAt = %v", got["addedAt"])
	}
	book, _ := got["book"].(map[string]any)
	if book["status"] != "连载中" || book["title"] != "灰蛊小姐，请你尊重星际法" {
		t.Fatalf("book = %v", book)
	}
}

// 缺详情时不能崩，标题留空由上层补；有 addedMs 时优先用它。
func TestBuildShelfItemWithoutDetail(t *testing.T) {
	got := buildShelfItem("2", nil, nil, 1700000000000)
	if got["progress"] != json.Number("0") {
		t.Fatalf("progress = %v", got["progress"])
	}
	if got["lastReadChapterId"] != "" {
		t.Fatalf("lastReadChapterId = %v", got["lastReadChapterId"])
	}
	book, _ := got["book"].(map[string]any)
	if book["status"] != "连载中" {
		t.Fatalf("status = %v", book["status"])
	}
	if got["updatedAt"] != got["addedAt"] {
		t.Fatalf("updatedAt = %v addedAt = %v", got["updatedAt"], got["addedAt"])
	}
}

func TestBuildShelfItemChapterStatus(t *testing.T) {
	item := map[string]any{
		"book_name":                "章节状态测试",
		"item_show_title":          "第 43 章 新章",
		"real_chapter_order":       json.Number("43"),
		"serial_count":             json.Number("120"),
		"last_chapter_update_time": json.Number("1797690000"),
	}
	progress := map[string]any{
		"book_id":        "8",
		"item_id":        "4301",
		"read_progress":  json.Number("3500"),
		"read_timestamp": json.Number("1797000000"),
	}
	got := buildShelfItem("8", item, progress, 0)
	if got["lastReadIndex"] != json.Number("42") {
		t.Fatalf("lastReadIndex = %v", got["lastReadIndex"])
	}
	if got["chapterCount"] != json.Number("120") {
		t.Fatalf("chapterCount = %v", got["chapterCount"])
	}
	if got["lastChapterAt"] != iso(1797690000000) {
		t.Fatalf("lastChapterAt = %v", got["lastChapterAt"])
	}

	// 没有阅读进度时 item_id 传 0，详情会拿第 1 章填 real_chapter_order，不能当成已读。
	unread := buildShelfItem("9", map[string]any{
		"real_chapter_order":       json.Number("1"),
		"serial_count":             json.Number("50"),
		"last_chapter_update_time": json.Number("1797690000"),
	}, nil, 1797690000000)
	if unread["lastReadIndex"] != nil {
		t.Fatalf("未读书不应带 lastReadIndex：%#v", unread)
	}
	if unread["chapterCount"] != json.Number("50") {
		t.Fatalf("未读书仍应带总章数：%#v", unread)
	}
}

// creation_status 为 "0" 是已完结（与 App 接口语义一致）。
func TestBuildShelfItemFinished(t *testing.T) {
	got := buildShelfItem("3", map[string]any{"creation_status": "0", "book_name": "十日终焉"}, nil, 0)
	book, _ := got["book"].(map[string]any)
	if book["status"] != "已完结" {
		t.Fatalf("status = %v", book["status"])
	}
}

func TestBuildShelfItemBookTypeAndComic(t *testing.T) {
	comic := buildShelfItem("4", map[string]any{
		"book_name": "我的微信连三界", "comic_book_type": json.Number("2"),
	}, nil, 0)
	comicBook, _ := comic["book"].(map[string]any)
	if comicBook["comic"] != true || comicBook["comicLayout"] != "all" {
		t.Fatalf("漫画字段不符：%#v", comicBook)
	}

	vertical := buildShelfItem("5", map[string]any{
		"book_name": "晚上才是女孩子", "comic_book_type": json.Number("1"),
	}, nil, 0)
	verticalBook, _ := vertical["book"].(map[string]any)
	if verticalBook["comic"] != true || verticalBook["comicLayout"] != "vertical" {
		t.Fatalf("条漫字段不符：%#v", verticalBook)
	}
}

func TestBuildShelfItemAudiobookAndIllustratedNovel(t *testing.T) {
	audio := buildShelfItem("6", map[string]any{
		"book_name": "白鹿原", "book_type": json.Number("1"),
		"genre": json.Number("1"), "img_number": json.Number("4"),
		"word_number": json.Number("100"), "serial_count": json.Number("10"),
	}, nil, 0)
	audioBook, _ := audio["book"].(map[string]any)
	if audioBook["audio"] != true || audioBook["bookType"] != "1" {
		t.Fatalf("有声书字段不符：%#v", audioBook)
	}
	if audioBook["comic"] == true {
		t.Fatalf("有声书不能标漫画：%#v", audioBook)
	}
	if _, ok := audioBook["comicLayout"]; ok {
		t.Fatalf("有声书不能带漫画排版：%#v", audioBook)
	}

	illustrated := buildShelfItem("7", map[string]any{
		"book_name": "不白吃漫画这就是世界美食", "genre": json.Number("1"),
		"img_number": json.Number("4"), "word_number": json.Number("140"),
		"serial_count": json.Number("10"),
	}, nil, 0)
	illustratedBook, _ := illustrated["book"].(map[string]any)
	if illustratedBook["comic"] == true {
		t.Fatalf("图文读物不能标漫画：%#v", illustratedBook)
	}
	if illustratedBook["comicCandidate"] != true {
		t.Fatalf("genre=1 应交给详情复核：%#v", illustratedBook)
	}
	if _, ok := illustratedBook["comicLayout"]; ok {
		t.Fatalf("图文读物不能带漫画排版：%#v", illustratedBook)
	}
}

func TestBuildVideoHistoryItem(t *testing.T) {
	raw := map[string]any{
		"book_id_str":                  json.Number("714303354372669750"),
		"vid":                          json.Number("730123456789012345"),
		"vid_index":                    json.Number("7"),
		"episode_cnt":                  json.Number("80"),
		"current_play_position":        json.Number("123456"),
		"player_accumulate_total_time": json.Number("9999999"),
		"duration":                     json.Number("7200000"),
		"read_timestamp_ms":            json.Number("1797000000000"),
		"book_name":                    "穿越大唐成了太上皇",
		"thumb_url":                    "https://p6-novel.byteimg.com/novel-pic/abc~tplv-x.image",
	}
	got, ok := buildVideoHistoryItem(raw)
	if !ok {
		t.Fatal("短剧历史条目被丢弃")
	}
	if got["lastReadChapterId"] != "730123456789012345" {
		t.Fatalf("lastReadChapterId = %v", got["lastReadChapterId"])
	}
	if got["lastReadChapterTitle"] != "第7集" {
		t.Fatalf("lastReadChapterTitle = %v", got["lastReadChapterTitle"])
	}
	if got["videoIndex"] != json.Number("7") || got["videoPositionMs"] != json.Number("123456") {
		t.Fatalf("视频进度字段不符：%#v", got)
	}
	if got["videoDurationMs"] != json.Number("7200000") || got["videoCumulativeMs"] != json.Number("9999999") {
		t.Fatalf("视频时长字段不符：%#v", got)
	}
	if progress, _ := got["progress"].(float64); math.Abs(progress-7.0/80.0) > 1e-9 {
		t.Fatalf("progress = %v", got["progress"])
	}
	book, _ := got["book"].(map[string]any)
	if book["drama"] != true || book["seriesId"] != "714303354372669750" {
		t.Fatalf("book = %#v", book)
	}
	if book["episodeCount"] != json.Number("80") {
		t.Fatalf("episodeCount = %v", book["episodeCount"])
	}
	if got["updatedAt"] != iso(1797000000000) {
		t.Fatalf("updatedAt = %v", got["updatedAt"])
	}
}

// 两个上报体的数字字段必须是 json.Number；一旦落成字符串，服务端返回 100103。
func TestVideoProgressBodiesUseNumbers(t *testing.T) {
	up := videoProgressUploadBody("714303354372669750", "730123456789012345", 7, 123456, 9999999, 1797000000000)
	if up["write_mode"] != json.Number("1") {
		t.Fatalf("write_mode = %#v", up["write_mode"])
	}
	books, _ := up["books"].([]any)
	if len(books) != 1 {
		t.Fatalf("books = %#v", up["books"])
	}
	row, _ := books[0].(map[string]any)
	for _, key := range []string{
		"book_type", "read_timestamp_ms", "current_play_time",
		"player_cumulative_total_duration", "vid_index",
	} {
		if _, ok := row[key].(json.Number); !ok {
			t.Errorf("upload %s 不是 json.Number：%#v", key, row[key])
		}
	}
	if row["book_id"] != "714303354372669750" || row["item_id"] != "730123456789012345" {
		t.Errorf("upload id 字段不符：%#v", row)
	}

	hist := videoHistoryUpdateBody(714303354372669750, 730123456789012345, 7, 123456, 9999999, 7200000, 80, 1797000000000)
	datas, _ := hist["update_datas"].([]any)
	if len(datas) != 1 {
		t.Fatalf("update_datas = %#v", hist["update_datas"])
	}
	histRow, _ := datas[0].(map[string]any)
	for _, key := range []string{
		"book_id", "book_type", "read_timestamp_ms", "current_play_position",
		"player_accumulate_total_time", "vid_index", "vid", "episode_cnt", "duration",
	} {
		if _, ok := histRow[key].(json.Number); !ok {
			t.Errorf("history %s 不是 json.Number：%#v", key, histRow[key])
		}
	}
}

func TestBuildShelfItemDramaGenre(t *testing.T) {
	item := buildShelfItem("7686055067232783385", map[string]any{
		"book_name": "我跟大明太子摊牌了", "genre": json.Number("205"),
		"serial_count": json.Number("170"), "book_type": json.Number("0"),
	}, nil, 0)
	book, _ := item["book"].(map[string]any)
	if book["drama"] != true || book["seriesId"] != "7686055067232783385" {
		t.Fatalf("短剧标记不符：%#v", book)
	}
	if book["episodeCount"] != json.Number("170") {
		t.Fatalf("集数不符：%#v", book["episodeCount"])
	}
	if book["comic"] == true {
		t.Fatalf("短剧不能标漫画：%#v", book)
	}
}

// read_history 的条目里 book_id 会以 float64 出现（数值型 JSON），
// book_id_str 才是精确字符串——18 位数字用 float64 会丢精度，必须优先取它。
func TestReadHistoryBookIDPrecision(t *testing.T) {
	raw := `{"book_id":7703126103430270000,"book_id_str":"7703126103430269976","read_timestamp_ms":1795984026580,"is_delete":false}`
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	id := fcutil.StrOf(at(v, "book_id_str"))
	if id != "7703126103430269976" {
		t.Fatalf("book_id_str = %s", id)
	}
	// 反过来：直接取 book_id 会失真，这条断言是提醒别退回去用它
	if fcutil.StrOf(at(v, "book_id")) == id {
		t.Fatalf("book_id 精度已经够用？那 book_id_str 的存在意义需要重新确认")
	}
}

// 书封页书没有 progress 记录，buildShelfItem 算出的 updatedAt 是 1970；
// GetReadHistory 必须用 read_history 的 read_timestamp_ms 覆盖它。
func TestBuildShelfItemCoverOnlyBook(t *testing.T) {
	item := map[string]any{
		"book_name":       "名义：同伟他死了！你选的嘛瑞金",
		"creation_status": "1",
		"abstract":        "穿越成高育良",
	}
	got := buildShelfItem("7654510742967684120", item, nil, 0)
	if got["lastReadChapterId"] != "" {
		t.Fatalf("书封页书不该有章节: %v", got["lastReadChapterId"])
	}
	book, _ := got["book"].(map[string]any)
	if book["title"] != "名义：同伟他死了！你选的嘛瑞金" {
		t.Fatalf("title = %v", book["title"])
	}
	if got["updatedAt"] != "1970-01-01T00:00:00.000Z" {
		t.Fatalf("无 progress 时应为 1970（由上层用 read_history 时间覆盖），实际 %v", got["updatedAt"])
	}
}
