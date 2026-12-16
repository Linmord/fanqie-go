package appapi

// 书目详情与目录：走 APP 签名通道。
//
// 2026-11-30 起网页详情页 https://fanqienovel.com/page/<book_id> 整站失效——
// 返回 HTTP 200、Content-Length 0、content-type application/json，页面里既没有
// __INITIAL_STATE__ 也没有 chapterListWithVolume。只影响详情页，首页 / 搜索页 /
// 正文页 /reader/<item_id> 仍正常。原先详情与目录全靠解析该页，于是整条阅读链路
// 卡在「目录为空 → 没有章节可加载」。
//
// 改由 App 接口取，两者都是 GET + 签名，不需要 Cookie：
//   - /bookapi/multi-detail/v1/?book_id=<id>        data[0] 是一本书的 197 个字段
//     （book_name / author / abstract / thumb_url / category / word_number /
//     creation_status / last_chapter_title / read_count / content_chapter_number）
//   - /bookapi/directory/all_items/v1/?book_id=<id>  data.item_data_list 是全量目录，
//     582 章一次返回，每项含 item_id / title / volume_name / chapter_word_number。
//
// book_ids 只能给一个：重复 book_id 键服务端只认最后一个，逗号或 JSON 数组都会
// 报 100103 book_id无效，所以不做批量合并。

import (
	"errors"
	"fmt"
	"strings"

	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/netstate"
)

// BookInfo 取一本书的 App 侧详情（未整形，字段名与接口一致）。
func (a *AppApi) BookInfo(bookID string) (map[string]any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	text, err := a.CellChange("/bookapi/multi-detail/v1/", [][2]string{{"book_id", id}}, "")
	if err != nil {
		return nil, err
	}
	v, err := parseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	arr, _ := at(v, "data").([]any)
	if len(arr) == 0 {
		return nil, fmt.Errorf("App 详情接口没有返回 book_id=%s", id)
	}
	m, ok := arr[0].(map[string]any)
	if !ok || len(m) == 0 {
		return nil, fmt.Errorf("App 详情接口返回了空书目：book_id=%s", id)
	}
	return m, nil
}

// Catalog 取一本书的全量目录，按接口顺序（卷一 → 卷 N）返回 item_data_list 原样。
func (a *AppApi) Catalog(bookID string) ([]any, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return nil, errors.New("book_id 不能为空")
	}
	if netstate.Offline() {
		return nil, errors.New("离线状态下无法请求在线目录")
	}
	text, err := a.CellChange("/bookapi/directory/all_items/v1/", [][2]string{{"book_id", id}}, "")
	if err != nil {
		return nil, err
	}
	v, err := parseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	data, _ := at(v, "data").(map[string]any)
	if len(data) == 0 {
		return nil, fmt.Errorf("App 目录接口没有返回 book_id=%s", id)
	}
	arr, _ := data["item_data_list"].([]any)
	return arr, nil
}

// NormalizeBook 把 App 书目整形为前端统一的 Book 形状（与网页通道、榜单通道的字段名一致）。
// read_count / all_bookshelf_count 是 App 独有字段，网页通道没有。
func NormalizeBook(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	status := "连载中"
	if fcutil.StrOf(at(m, "creation_status")) == "0" {
		status = "已完结"
	}
	out := map[string]any{
		"id":            fcutil.StrOf(at(m, "book_id")),
		"title":         fcutil.StrOf(at(m, "book_name")),
		"author":        fcutil.StrOf(at(m, "author")),
		"cover":         fcutil.StrOf(at(m, "thumb_url")),
		"description":   fcutil.StrOf(at(m, "abstract")),
		"category":      fcutil.StrOf(at(m, "category")),
		"wordCount":     fcutil.NumJSON(fcutil.Num(at(m, "word_number"))),
		"status":        status,
		"latestChapter": fcutil.StrOf(at(m, "last_chapter_title")),
	}
	if rc := fcutil.Num(at(m, "read_count")); rc > 0 {
		out["readCount"] = fcutil.NumJSON(rc)
	}
	if sc := fcutil.Num(at(m, "all_bookshelf_count")); sc > 0 {
		out["shelfCount"] = fcutil.NumJSON(sc)
	}
	if n := fcutil.Num(at(m, "content_chapter_number")); n > 0 {
		out["chapterCount"] = fcutil.NumJSON(n)
	}
	if bookType := fcutil.StrOf(at(m, "book_type")); bookType != "" {
		out["bookType"] = bookType
		if bookType == "1" {
			out["audio"] = true
		}
	}
	if genre := strings.TrimSpace(fcutil.StrOf(at(m, "genre"))); genre != "" {
		out["genre"] = genre
	}
	if sc := fcutil.Num(at(m, "serial_count")); sc > 0 {
		out["episodeCount"] = fcutil.NumJSON(sc)
	}
	// 短剧误进详情/阅读链路时，前端要能立刻改走播放器，而不是把视频 JSON 当正文。
	if IsDramaInfo(m) {
		out["drama"] = true
		out["seriesId"] = out["id"]
		delete(out, "comic")
		delete(out, "comicLayout")
	} else if IsComicInfoStrict(m) {
		// 漫画标记：书架 / 历史 / 离线三处靠它显示封面角标。
		// comicLayout 决定客户端允不允许左右翻页（空串＝交给前端按图片高宽比判断）。
		out["comic"] = true
		if layout := ComicLayout(m); layout != "" {
			out["comicLayout"] = layout
		}
	}
	return out
}

// NormalizeCatalog 把目录项整形为 Chapter[]（id/title/index/isVip/volumeName/wordCount）。
func NormalizeCatalog(bookID string, items []any) []any {
	out := make([]any, 0, len(items))
	index := 0
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id := fcutil.StrOf(at(m, "item_id"))
		if id == "" {
			continue
		}
		title := fcutil.StrOf(at(m, "title"))
		if title == "" {
			title = fmt.Sprintf("第%d章", index+1)
		}
		out = append(out, map[string]any{
			"id":         id,
			"title":      title,
			"bookId":     bookID,
			"index":      fcutil.NumJSON(float64(index)),
			"isVip":      false,
			"volumeName": fcutil.StrOf(at(m, "volume_name")),
			"wordCount":  fcutil.NumJSON(fcutil.Num(at(m, "chapter_word_number"))),
		})
		index++
	}
	return out
}
