package appapi

import (
	"strconv"

	"fanqie-go/internal/fcutil"
)

// BookstoreTabTypeComic 书城「漫画」tab（对齐 App 端 BookstoreTabType.comic(9)）。
const BookstoreTabTypeComic = 9

// BookmallTabPath 书城 tab 流接口。App 侧 RpcOperation 为
// "$GET /reading/bookapi/bookmall/tab/v:version/"，版本段由服务端忽略，固定 v1/。
const BookmallTabPath = "/bookapi/bookmall/tab/v1/"

// TabBrief 书城 tab 的摘要：够判断「有没有漫画」以及里面有几个 cell。
type TabBrief struct {
	TabType       int    `json:"tab_type"`
	ClientTabType int    `json:"client_tab_type"`
	Title         string `json:"title"`
	CellCount     int    `json:"cell_count"`
	ShowTypes     []int  `json:"show_types"`
	SampleBook    string `json:"sample_book"`
}

// BookmallTab 拉取书城某个 tab 的流数据，返回原始 JSON 文本。
//
// cookie 为空即匿名请求；非空时服务端按账号下发（漫画 tab 只在登录态/白名单出现）。
// 必须走 CellChange：只有这条通道允许携带 Cookie，signedGet 带 Cookie 会让正文异常。
// tabIndex 是目标 tab 在服务端 tab_item 列表中的下标；传错服务端会静默回退到 0。
func (a *AppApi) BookmallTab(tabType, tabIndex, offset, streamCount int, cookie string) (string, error) {
	if streamCount <= 0 {
		streamCount = 10
	}
	extra := [][2]string{
		{"tab_type", strconv.Itoa(tabType)},
		{"tab_index", strconv.Itoa(tabIndex)},
		{"offset", strconv.Itoa(offset)},
		{"stream_count", strconv.Itoa(streamCount)},
		{"client_req_type", "2"},
		{"ecom_page_name", "bookmall"},
		// 对齐 App 7.3.9.32 的真实请求，尽量贴近手机上那份流量
		{"version_code", "73932"},
		{"version_name", "7.3.9.32"},
		{"os_version", "15"},
		{"resolution", "1080*2460"},
		{"dpi", "440"},
		{"language", "zh"},
		{"region", "CN"},
	}
	return a.CellChange(BookmallTabPath, extra, cookie)
}

// ParseBookmallTabs 解析响应里的 tab_item 摘要，并返回服务端本次选中的 tab_index。
func ParseBookmallTabs(raw string) ([]TabBrief, int, error) {
	payload, err := parseJSON([]byte(raw))
	if err != nil {
		return nil, 0, err
	}
	items, _ := at(payload, "data", "tab_item").([]any)
	out := make([]TabBrief, 0, len(items))
	for _, it := range items {
		b := TabBrief{
			TabType:       int(fcutil.Num(at(it, "tab_type"))),
			ClientTabType: int(fcutil.Num(at(it, "client_tab_type"))),
			Title:         fcutil.StrOf(at(it, "title")),
		}
		cells, _ := at(it, "cell_data").([]any)
		b.CellCount = len(cells)
		for _, c := range cells {
			b.ShowTypes = append(b.ShowTypes, int(fcutil.Num(at(c, "show_type"))))
			if b.SampleBook != "" {
				continue
			}
			// 不同 cell 的书籍数组字段名不一致：普通 tab 用 books，
			// 漫画 tab（show_type=187）用 book_data，另有历史 cell 用 book_list。
			for _, key := range []string{"books", "book_data", "book_list"} {
				if books, _ := at(c, key).([]any); len(books) > 0 {
					b.SampleBook = bookName(books[0])
					break
				}
			}
		}
		out = append(out, b)
	}
	return out, int(fcutil.Num(at(payload, "data", "tab_index"))), nil
}

// bookName 从一本书里尽力取书名（不同 cell 的字段层级不完全一致）
func bookName(book any) string {
	for _, keys := range [][]string{
		{"book_name"}, {"name"}, {"title"},
		{"book_data", "book_name"}, {"book_data", "name"},
		{"book_info", "book_name"},
	} {
		if s := fcutil.StrOf(at(book, keys...)); s != "" {
			return s
		}
	}
	return ""
}
