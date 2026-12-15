// Package webapi 番茄网页端（fanqienovel.com）接口：搜索兜底、详情、目录、正文、
// 分类、排行、首页推荐、段评表情。从 fanqie-desktop 的 webapi.rs（Rust）逐函数移植。
//
// 与 Rust 一致：这些导出函数在内部失败时打印到 stderr 并回退为空结果，error 恒为 nil；
// 返回值统一为 any（JSON 语义，数字为 json.Number），序列化即等价的 JSON。
package webapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

const webHost = "https://fanqienovel.com"

// at 取对象字段（非对象或缺失返回 nil，对应 serde_json 的 v["k"] → Null）
func at(v any, key string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m[key]
}

// atIdx 取数组元素（越界或非数组返回 nil，对应 serde_json 的 v[i] → Null）
func atIdx(v any, i int) any {
	a, ok := v.([]any)
	if !ok || i >= len(a) {
		return nil
	}
	return a[i]
}

// decodeStrict 对应 serde_json::from_str / from_slice：整段必须是一个合法 JSON 值，
// 数字保留为 json.Number（配合 fcutil 的 JS 语义取值）
func decodeStrict(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("JSON 含尾随数据")
	}
	return v, nil
}

// encodeURI 对应 JS 的 encodeURI：保留 URL 保留字符，其余非 ASCII 和不安全字符转 %XX
func encodeURI(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		keep := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("-_.!~*'();/?:@&=+$,#[]%", c) >= 0
		if keep {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func webRequest(path string) (string, http.Header, error) {
	cookie := "novel_web_id=" + strconv.FormatUint(rand.Uint64(), 10)
	res, err := fcutil.Get(webHost+encodeURI(path)).
		Header("User-Agent", fcutil.WEB_UA).
		Header("Accept", "text/html,application/xhtml+xml").
		Header("Accept-Language", "zh-CN,zh;q=0.9").
		Header("Cookie", cookie).
		Timeout(15).
		Compress().
		Send()
	if err != nil {
		return "", nil, err
	}
	return res.Text(), res.Header, nil
}

var undefRe = regexp.MustCompile("\\bundefined\\b")

// extractState 取页面里的 window.__INITIAL_STATE__，按花括号配对截出 JSON
func extractState(html string) (any, bool) {
	const marker = "window.__INITIAL_STATE__="
	idx := strings.Index(html, marker)
	if idx < 0 {
		return nil, false
	}
	start := idx + len(marker)
	depth := 0
	end := start
	for i := start; i < len(html); i++ {
		switch html[i] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 {
			end = i + 1
			break
		}
	}
	raw := undefRe.ReplaceAllString(html[start:end], "null")
	v, err := decodeStrict([]byte(raw))
	if err != nil {
		return nil, false
	}
	return v, true
}

func normalizeWebBook(raw any) (any, bool) {
	if !fcutil.Truthy(raw) {
		return nil, false
	}
	// 实测（fanqienovel.com/page/<id> 的 __INITIAL_STATE__.page）：creationStatus == 0
	// 表示已完结，页面正文里渲染的标签也是「已完结」；1 才是连载中。与 App 接口
	// creation_status 的语义一致，也跟 Rust 原版判断方向相反——原版把 0 当成连载中，
	// 于是所有书详情页都显示「已完结」。
	status := "连载中"
	if isFinishedStatus(at(raw, "creationStatus")) || isFinishedStatus(at(raw, "creation_status")) {
		status = "已完结"
	}
	out := map[string]any{
		"id":            fcutil.StrOf(fcutil.Or(at(raw, "bookId"), at(raw, "book_id"), nil)),
		"title":         fcutil.StrOf(fcutil.Or(at(raw, "bookName"), at(raw, "book_name"), nil)),
		"author":        fcutil.StrOf(at(raw, "author")),
		"cover":         fcutil.StrOf(fcutil.Or(at(raw, "thumbUri"), at(raw, "thumbUrl"), at(raw, "thumb_url"), nil)),
		"description":   fcutil.StrOf(at(raw, "abstract")),
		"category":      fcutil.StrOf(at(raw, "category")),
		"wordCount":     fcutil.Or(at(raw, "wordNumber"), at(raw, "word_number"), at(raw, "word_count"), json.Number("0")),
		"status":        status,
		"latestChapter": fcutil.StrOf(fcutil.Or(at(raw, "lastChapterTitle"), at(raw, "last_chapter_title"), nil)),
	}
	if m, ok := raw.(map[string]any); ok && appapi.IsComicInfoStrict(m) {
		out["comic"] = true
		if layout := appapi.ComicLayout(m); layout != "" {
			out["comicLayout"] = layout
		}
	}
	if bt := strings.TrimSpace(fcutil.StrOf(fcutil.Or(at(raw, "bookType"), at(raw, "book_type"), nil))); bt != "" {
		out["bookType"] = bt
		if bt == "1" {
			out["audio"] = true
		}
	}
	return out, true
}

// isFinishedStatus 判断创建状态字段是否表示「已完结」：接口里既可能是 number，
// 也可能是字符串（"0" / "1"），两者都当 0 = 已完结处理。
func isFinishedStatus(v any) bool {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i == 0
		}
		if f, err := t.Float64(); err == nil {
			return f == 0
		}
	case string:
		return strings.TrimSpace(t) == "0"
	case float64:
		return t == 0
	case bool:
		// 布尔字段出现时说明是别的含义，不参与判定
		return false
	}
	return false
}

func emptyResult() any {
	return map[string]any{"books": []any{}, "total": json.Number("0"), "hasMore": false}
}

var (
	reImg   = regexp.MustCompile("<img[^>]*>")
	reBlock = regexp.MustCompile("(?i)</?(p|div|br|header|footer|section)[^>]*>")
	reTag   = regexp.MustCompile("<[^>]+>")
	reNL    = regexp.MustCompile("\\n{3,}")
)

func cleanContent(html string) string {
	s := reImg.ReplaceAllString(html, "")
	s = reBlock.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	return strings.TrimSpace(reNL.ReplaceAllString(s, "\n\n"))
}

// Search 网页搜索：搜索页是客户端渲染，SSR 常拿不到结果，退而在首页推荐里按书名/作者过滤。
// page 为保留参数（网页搜索不分页，与 Rust 一致忽略）。
func Search(query string, page int64) (any, error) {
	v, err := runSearch(query)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Search error: %v\n", err)
		return emptyResult(), nil
	}
	return v, nil
}

func runSearch(query string) (any, error) {
	html, _, err := webRequest("/search/" + query)
	if err != nil {
		return nil, err
	}
	state, ok := extractState(html)
	if !ok {
		return emptyResult(), nil
	}
	list, _ := at(at(state, "search"), "searchBookList").([]any)
	if len(list) > 0 {
		books := []any{}
		for _, it := range list {
			if b, ok := normalizeWebBook(it); ok {
				books = append(books, b)
			}
		}
		total := any(json.Number(strconv.Itoa(len(books))))
		if tv := at(at(state, "search"), "total"); fcutil.Truthy(tv) {
			total = tv
		}
		return map[string]any{"books": books, "total": total, "hasMore": len(books) >= 10}, nil
	}

	// 搜索页面可能没有 SSR 数据，从首页推荐里搜索
	homeHTML, _, err := webRequest("/")
	if err != nil {
		return nil, err
	}
	homeState, ok := extractState(homeHTML)
	if !ok {
		return emptyResult(), nil
	}
	home := at(homeState, "home")
	q := strings.ToLower(query)
	seen := map[string]bool{}
	unique := []any{}
	for _, key := range [...]string{"boyList", "girlList", "readRankList", "newRankList", "topRankList", "weekList"} {
		arr, _ := at(home, key).([]any)
		for _, b := range arr {
			name := strings.ToLower(fcutil.StrOf(fcutil.Or(at(b, "bookName"), at(b, "book_name"), nil)))
			author := strings.ToLower(fcutil.StrOf(at(b, "author")))
			if !strings.Contains(name, q) && !strings.Contains(author, q) {
				continue
			}
			book, ok := normalizeWebBook(b)
			if !ok {
				continue
			}
			id := fcutil.StrOf(at(book, "id"))
			if !seen[id] {
				seen[id] = true
				unique = append(unique, book)
			}
		}
	}
	return map[string]any{"books": unique, "total": json.Number(strconv.Itoa(len(unique))), "hasMore": false}, nil
}

// 同一本书 10 分钟内共用一次请求
const pageTTL = 10 * time.Minute

// pageEntry 对应 Rust 的 OnceCell<Result<Value, String>> 单飞单元
type pageEntry struct {
	at    time.Time
	once  sync.Once
	state any
	err   error
}

var (
	pageMu    sync.Mutex
	pageCache = map[string]*pageEntry{}
)

func getPageState(bookID string) (any, error) {
	pageMu.Lock()
	for k, e := range pageCache {
		if time.Since(e.at) >= pageTTL {
			delete(pageCache, k)
		}
	}
	e, ok := pageCache[bookID]
	if !ok {
		e = &pageEntry{at: time.Now()}
		pageCache[bookID] = e
	}
	pageMu.Unlock()
	e.once.Do(func() {
		html, _, err := webRequest("/page/" + bookID)
		if err != nil {
			e.err = err
			return
		}
		state, ok := extractState(html)
		if !ok || !fcutil.Truthy(at(state, "page")) {
			e.err = errors.New("书页解析失败")
			return
		}
		e.state = state
	})
	if e.err != nil {
		// 失败的不留，下次重新请求
		pageMu.Lock()
		delete(pageCache, bookID)
		pageMu.Unlock()
		return nil, e.err
	}
	return e.state, nil
}

// GetBookDetail 从网页详情页解析书目。
//
// Deprecated: 2026-11-30 起 fanqienovel.com/page/<id> 返回 200 但正文 0 字节，
// 这个函数恒返回 (nil, nil)。详情与目录已改走 internal/appapi（BookInfo / Catalog）。
// 保留是因为站点若恢复还要用，切勿再在业务层调用。
func GetBookDetail(bookID string) (any, error) {
	state, err := getPageState(bookID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "BookDetail error: %v\n", err)
		return nil, nil
	}
	if book, ok := normalizeWebBook(at(state, "page")); ok {
		return book, nil
	}
	return nil, nil
}

// GetChapters 从网页详情页解析目录。
//
// Deprecated: 同 GetBookDetail，依赖的 /page/<id> 已失效，恒返回空数组。
func GetChapters(bookID string) (any, error) {
	state, err := getPageState(bookID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Chapters error: %v\n", err)
		return []any{}, nil
	}
	page := at(state, "page")
	chapters := []any{}
	index := 0
	vols, _ := at(page, "chapterListWithVolume").([]any)
	for _, vol := range vols {
		chs, _ := vol.([]any)
		for _, ch := range chs {
			if !fcutil.Truthy(at(ch, "itemId")) {
				continue
			}
			title := fmt.Sprintf("第%d章", index+1)
			if tv := at(ch, "title"); fcutil.Truthy(tv) {
				title = fcutil.StrOf(tv)
			}
			chapters = append(chapters, map[string]any{
				"id":     fcutil.StrOf(at(ch, "itemId")),
				"title":  title,
				"bookId": bookID,
				"index":  json.Number(strconv.Itoa(index)),
				"isVip":  fcutil.Truthy(at(ch, "needPay")),
			})
			index++
		}
	}
	if len(chapters) == 0 {
		ids, _ := at(page, "itemIds").([]any)
		for i, id := range ids {
			chapters = append(chapters, map[string]any{
				"id":     fcutil.StrOf(id),
				"title":  fmt.Sprintf("第%d章", i+1),
				"bookId": bookID,
				"index":  json.Number(strconv.Itoa(i)),
				"isVip":  false,
			})
		}
	}
	return chapters, nil
}

func fetchBuffer(rawURL string) ([]byte, error) {
	res, err := fcutil.Get(rawURL).Header("User-Agent", fcutil.WEB_UA).Timeout(15).Send()
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

var fontURLRe = regexp.MustCompile("url\\([\"']?(https?://[^\"')]+\\.(?:woff2?|otf|ttf))[\"']?\\)")

func inlineFontCSS(css string) string {
	if css == "" {
		return ""
	}
	result := css
	for _, m := range fontURLRe.FindAllStringSubmatch(css, -1) {
		whole, u := m[0], m[1]
		buf, err := fetchBuffer(u)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Font fetch failed: %v\n", err)
			continue
		}
		ext := u
		if i := strings.LastIndexByte(u, '.'); i >= 0 {
			ext = u[i+1:]
		}
		mime := "font/" + ext
		switch ext {
		case "otf":
			mime = "font/otf"
		case "ttf":
			mime = "font/ttf"
		}
		dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(buf)
		result = strings.Replace(result, whole, "url(\""+dataURL+"\")", 1)
	}
	return result
}

// GetChapterContent 网页正文（App 接口失败时的兜底）：带字体加密，由前端按返回的 fontCss 解码
func GetChapterContent(itemID string) (any, error) {
	v, err := runChapterContent(itemID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ChapterContent error: %v\n", err)
		return map[string]any{"content": "", "fontCss": ""}, nil
	}
	return v, nil
}

func runChapterContent(itemID string) (any, error) {
	body, headers, err := webRequest("/reader/" + itemID)
	if err != nil {
		return nil, err
	}
	state, _ := extractState(body)
	var chapter any
	if state != nil {
		chapter = at(at(state, "reader"), "chapterData")
	}
	if !fcutil.Truthy(chapter) {
		return map[string]any{"content": "", "fontCss": ""}, nil
	}
	content := cleanContent(fcutil.StrOf(at(chapter, "content")))
	headerCSS := headers.Get("X-Tt-Zhal")
	rawCSS := headerCSS
	if rawCSS == "" {
		rawCSS = fcutil.StrOf(at(at(state, "common"), "css"))
	}
	return map[string]any{"content": content, "fontCss": inlineFontCSS(rawCSS)}, nil
}

// ------------------------------------------------------------------ 分类与排行

// rankMale / rankFemale 排行榜分类（取自 fanqienovel.com/rank 的 rankCategoryTypeList）
var rankMale = [][2]string{
	{"1141", "西方奇幻"}, {"1140", "东方仙侠"}, {"8", "科幻末世"}, {"261", "都市日常"},
	{"124", "都市修真"}, {"1014", "都市高武"}, {"273", "历史古代"}, {"27", "战神赘婿"},
	{"263", "都市种田"}, {"258", "传统玄幻"}, {"272", "历史脑洞"}, {"539", "悬疑脑洞"},
	{"262", "都市脑洞"}, {"257", "玄幻脑洞"}, {"751", "悬疑灵异"}, {"504", "抗战谍战"},
	{"746", "游戏体育"}, {"718", "动漫衍生"}, {"1016", "男频衍生"},
}

var rankFemale = [][2]string{
	{"1139", "古风世情"}, {"8", "科幻末世"}, {"746", "游戏体育"}, {"1015", "女频衍生"},
	{"248", "玄幻言情"}, {"23", "种田"}, {"79", "年代"}, {"267", "现言脑洞"},
	{"246", "宫斗宅斗"}, {"539", "悬疑脑洞"}, {"253", "古言脑洞"}, {"24", "快穿"},
	{"749", "青春甜宠"}, {"745", "星光璀璨"}, {"747", "女频悬疑"}, {"750", "职场婚恋"},
	{"748", "豪门总裁"}, {"1017", "民国言情"},
}

// GetCategories 分组 id 即性别参数（1 男频 / 0 女频）；同一分类号在男女频下是不同的榜单
func GetCategories() (any, error) {
	children := func(list [][2]string) []any {
		out := make([]any, 0, len(list))
		for _, p := range list {
			out = append(out, map[string]any{"id": p[0], "name": p[1]})
		}
		return out
	}
	return []any{
		map[string]any{"id": "1", "name": "男频", "children": children(rankMale)},
		map[string]any{"id": "0", "name": "女频", "children": children(rankFemale)},
	}, nil
}

const rankPageSize = 30

// GetRanking rank_id 与官网排行页路径一致：性别_榜单_分类，如 "1_2_1141"（榜单 2 阅读榜 / 1 新书榜）；
// "top" 是官网首页的番茄巅峰榜（综合得分排行，共 30 本、不分页，文字是明文）
func GetRanking(rankID string, page int64) (any, error) {
	v, err := runRanking(rankID, page)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Ranking error: %v\n", err)
		return emptyResult(), nil
	}
	return v, nil
}

func runRanking(rankID string, page int64) (any, error) {
	if rankID == "top" {
		v, err := fetchTopRank()
		if err != nil {
			return nil, err
		}
		books, _ := at(v, "books").([]any)
		return map[string]any{
			"books":   books,
			"total":   json.Number(strconv.Itoa(len(books))),
			"hasMore": false,
		}, nil
	}

	parts := strings.Split(rankID, "_")
	part := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	gender, mold, cid := part(0), part(1), part(2)
	offset := page * rankPageSize
	text, _, err := webRequest(fmt.Sprintf("/api/rank/category/list?app_id=2503&rank_list_type=3&offset=%d&limit=%d&category_id=%s&rank_version=&gender=%s&rankMold=%s",
		offset, rankPageSize, cid, gender, mold))
	if err != nil {
		return nil, err
	}
	v, err := decodeStrict([]byte(text))
	if err != nil {
		return nil, err
	}
	data := at(v, "data")
	list, _ := at(data, "book_list").([]any)
	books := []any{}
	for _, raw := range list {
		r := raw
		if m, ok := raw.(map[string]any); ok {
			m2 := make(map[string]any, len(m))
			for k, v2 := range m {
				m2[k] = v2
			}
			for _, k := range [...]string{"bookName", "author", "abstract", "lastChapterTitle"} {
				if s, ok := m2[k].(string); ok {
					m2[k] = DecodeText(s)
				}
			}
			r = m2
		}
		if b, ok := normalizeWebBook(r); ok {
			books = append(books, b)
		}
	}
	total := int64(fcutil.Num(at(data, "total_num")))
	return map[string]any{
		"books":   books,
		"total":   json.Number(strconv.FormatInt(total, 10)),
		"hasMore": offset+int64(len(list)) < total,
	}, nil
}

// ------------------------------------------------------------------ 首页推荐

// recommendSections 官网首页的推荐模块（服务端渲染，文字是明文）
var recommendSections = [][2]string{
	{"weekList", "本周推荐"}, {"editorList", "编辑推荐"}, {"boyList", "男频精选"}, {"girlList", "女频精选"},
}

const recommendTTL = 10 * time.Minute

var (
	recommendMu  sync.Mutex
	recommendAt  time.Time
	recommendVal any
	recommendSet bool
)

// GetRecommend 首页推荐的内存缓存：启动时预取，前端进首页时直接命中；10 分钟后重新抓取。
// 互斥锁把抓取期间的并发请求排在一起，前端来得比预取快时等同一次结果，不重复抓。
func GetRecommend() (any, error) {
	recommendMu.Lock()
	defer recommendMu.Unlock()
	if recommendSet && time.Since(recommendAt) < recommendTTL {
		return recommendVal, nil
	}
	fresh := fetchRecommend()
	if len(fresh) > 0 {
		recommendAt = time.Now()
		recommendVal = fresh
		recommendSet = true
	}
	return fresh, nil
}

func fetchRecommend() []any {
	sections, err := func() ([]any, error) {
		html, _, err := webRequest("/")
		if err != nil {
			return nil, err
		}
		state, _ := extractState(html)
		home := at(state, "home")
		out := []any{}
		for _, s := range recommendSections {
			arr, _ := at(home, s[0]).([]any)
			books := []any{}
			for _, b := range arr {
				if n, ok := normalizeWebBook(b); ok {
					books = append(books, n)
				}
			}
			if len(books) > 0 {
				out = append(out, map[string]any{"title": s[1], "books": books})
			}
		}
		return out, nil
	}()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Recommend error: %v\n", err)
		return []any{}
	}
	return sections
}

// ------------------------------------------------------------------ 段评表情
// 番茄没有公开的表情接口，借用抖音网页版的表情图（同属字节，名称大多一致）

var emojiAliases = [][2]string{
	{"[吃瓜]", "[吃瓜群众]"}, {"[酷]", "[酷拽]"}, {"[哭]", "[流泪]"},
	{"[笑]", "[微笑]"}, {"[爱慕]", "[色]"}, {"[盯]", "[看]"},
	// 评论里实际出现、但抖音表情表里只有全名的两个
	{"[什么]", "[疑问]"}, {"[怒]", "[发怒]"},
}

var (
	emojiMu  sync.Mutex
	emojiVal any
	emojiSet bool
)

// GetEmojis { '[偷笑]': 图片地址 }；拉取失败返回空表，下次再试
func GetEmojis() (any, error) {
	emojiMu.Lock()
	defer emojiMu.Unlock()
	if emojiSet {
		return emojiVal, nil
	}
	buf, err := fetchBuffer("https://www.douyin.com/aweme/v1/web/emoji/list")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Emoji error: %v\n", err)
		return map[string]any{}, nil
	}
	v, perr := decodeStrict(buf)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "Emoji error: %v\n", perr)
		return map[string]any{}, nil
	}
	m := map[string]any{}
	if arr, ok := at(v, "emoji_list").([]any); ok {
		for _, e := range arr {
			u := atIdx(at(at(e, "emoji_url"), "url_list"), 0)
			if fcutil.Truthy(at(e, "display_name")) && fcutil.Truthy(u) {
				m[fcutil.StrOf(at(e, "display_name"))] = u
			}
		}
	}
	for _, al := range emojiAliases {
		if _, ok := m[al[0]]; !ok {
			if u, ok2 := m[al[1]]; ok2 {
				m[al[0]] = u
			}
		}
	}
	if len(m) == 0 {
		empty := errors.New("表情列表为空")
		fmt.Fprintf(os.Stderr, "Emoji error: %v\n", empty)
		return map[string]any{}, nil
	}
	emojiVal = m
	emojiSet = true
	return emojiVal, nil
}
