// fanqie-reader 是一个用 MyGo 原生 UI 写的番茄小说阅读器。
// 它直接 import internal/service，和 MCP、WebSocket 两条通道共用同一份业务实现，
// 因此不需要 IPC、不需要前端构建、也不需要 webview。
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	// 音频格式靠 init() 注册，不导入就认不出 MP3（会报 unknown format）
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/mp3"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"fanqie-go/internal/account"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/service"
	"fanqie-go/internal/store"
	"fanqie-go/internal/webviewdata"
)

const (
	modeSearch = iota
	modeShelf
	modeChapters
	modeRead
	modeLogin
	modeDetail
	modeHome
	modeHistory
)

// homeItem 是书架网格里的一本书，带云端进度。
type homeItem struct {
	book             map[string]any
	lastChapterID    string
	lastChapterTitle string
	progress         float64
}

// event 是后台任务回到 UI 线程的唯一通道：只有 view 会改状态，避免数据竞争。
type event struct {
	kind     string
	books    []map[string]any
	chapters []map[string]any
	paras    []string
	bookID   string
	bookName string
	chapIdx  int
	msg      string
	detail   map[string]any
	home     []homeItem

	// 听书相关
	paraIDs  []int64
	player   *audio.Player
	stream   *streamAudio
	points   []audioPoint
	tones    []map[string]any
	toneID   string
	toneName string
}

type reader struct {
	win *mygo.Window
	svc *service.Service
	out chan event

	mode   int
	status string
	busy   bool

	query    string
	books    []map[string]any
	bookList ui.ListState

	shelf []map[string]any

	history []map[string]any

	bookID   string
	bookName string
	detail   map[string]any
	backMode int // 进详情页前的模式，供「返回」使用
	scroll   ui.ScrollState

	home     []homeItem
	resume   *homeItem
	chapters []map[string]any
	chList   ui.ListState

	chapIdx    int
	paras      []string
	fontSize   float32
	fontFamily string
	dark       bool

	// 目录加载完后自动打开这一章（-1 表示不自动打开）
	pendingChapter int

	showToc       bool
	showSettings  bool
	showBookmarks bool
	tocList       ui.ListState
	bmList        ui.ListState

	bookmarks []any
	paraIDs   []int64

	// 听书
	showTones   bool
	tones       []map[string]any
	speed       float64
	toneID      string
	toneName    string
	points      []audioPoint
	player      *audio.Player
	stream      *streamAudio
	audioParaID int
	audioBusy   bool
	// pendingItemID 云端记录的「读到哪一章」，目录加载后据此跳转
	pendingItemID string

	loggedIn bool
	userName string
	qrImg    *ui.Bitmap
	qrToken  string
	loginMsg string
}

func main() {
	width := flag.Int("width", 1400, "窗口宽度；高 DPI 屏需要调大")
	height := flag.Int("height", 860, "窗口高度")
	bookID := flag.String("book", "", "启动后直接打开这本书（book_id）")
	chapter := flag.Int("chapter", -1, "目录加载后自动打开第几章（从 0 开始）")
	autoLogin := flag.Bool("login", false, "启动后直接进入扫码登录页")
	dataDir := flag.String("data-dir", "", "数据目录")
	flag.Parse()

	root := *dataDir
	if root == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		root = filepath.Join(cfg, "fanqie-go")
	}
	fcutil.InitRoot(root)

	// 固定 WebView2 用户数据目录；MyGO 应用名也固定成同一目录名，避免它按
	// exe 文件名在 LOCALAPPDATA 下另建目录或创建空的旧名字目录。
	webviewdata.Prepare()
	mygo.App.SetName(webviewdata.AppName)

	a := &reader{
		svc:            service.New(),
		out:            make(chan event, 8),
		mode:           modeHome,
		status:         "正在加载书架…",
		fontSize:       float32(fontBodyDefault),
		fontFamily:     familySong,
		dark:           true,
		speed:          1,
		query:          "",
		pendingChapter: *chapter,
	}
	a.loadSettings()

	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:   "番茄阅读器",
			Width:   *width,
			Height:  *height,
			Content: ui.View(a.view),
		})
		a.checkSession()
		a.loadHome()
		if *autoLogin {
			a.startLogin()
		}
		if *bookID != "" {
			a.openBook(*bookID, "")
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// ---- 状态迁移 ----

func (a *reader) refresh() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *reader) send(ev event) {
	a.out <- ev
	a.refresh()
}

// drain 在每次绘制前把后台结果并入状态；只在 UI 线程执行。
func (a *reader) drain() {
	for {
		select {
		case ev := <-a.out:
			a.apply(ev)
		default:
			return
		}
	}
}

func (a *reader) apply(ev event) {
	if os.Getenv("FANQIE_DEBUG") != "" {
		log.Printf("apply kind=%s books=%d chapters=%d paras=%d idx=%d msg=%q", ev.kind, len(ev.books), len(ev.chapters), len(ev.paras), ev.chapIdx, ev.msg)
	}
	a.busy = false
	switch ev.kind {
	case "books":
		a.books = ev.books
		a.mode = modeSearch
		if len(ev.books) == 0 {
			a.status = "没有搜到结果"
		} else {
			a.status = fmt.Sprintf("搜到 %d 本书，点一本打开", len(ev.books))
		}
	case "home":
		a.home = ev.home
		a.resume = nil
		for i := range a.home {
			if a.home[i].lastChapterID != "" || a.home[i].progress > 0 {
				it := a.home[i]
				a.resume = &it
				break
			}
		}
		a.mode = modeHome
		if len(a.home) == 0 {
			a.status = "书架是空的，去搜一本吧"
		} else {
			a.status = fmt.Sprintf("书架 %d 本", len(a.home))
		}
	case "shelf":
		a.shelf = ev.books
		a.mode = modeShelf
		src := ev.msg
		if src == "" {
			src = "本地"
		}
		a.status = fmt.Sprintf("书架 %d 本 · %s", len(ev.books), src)
	case "history":
		a.history = ev.books
		a.mode = modeHistory
		a.status = fmt.Sprintf("云端历史 %d 本", len(ev.books))
	case "chapters":
		a.chapters = ev.chapters
		a.bookID = ev.bookID
		if ev.bookName != "" {
			a.bookName = ev.bookName
		}
		a.mode = modeChapters
		a.status = fmt.Sprintf("《%s》共 %d 章", a.bookName, len(ev.chapters))
		if os.Getenv("FANQIE_DEBUG") != "" && len(a.chapters) > 0 {
			log.Printf("第0章标题=%q id=%q", str(a.chapters[0], "title"), str(a.chapters[0], "id"))
		}
		// 云端进度优先：定位到上次读到的那一章
		if a.pendingItemID != "" {
			if idx := findChapterIndex(a.chapters, a.pendingItemID); idx >= 0 && a.pendingChapter < 0 {
				a.pendingChapter = idx
			}
			a.pendingItemID = ""
		}
		if a.pendingChapter >= 0 {
			idx := a.pendingChapter
			a.pendingChapter = -1
			a.openChapter(idx)
		}
		if list, ok := store.GetBookmarks(a.bookID).([]any); ok {
			a.bookmarks = list
		}
	case "content":
		a.stopAudio()
		a.scroll.Y = 0 // 新章节从顶部开始
		a.paras = ev.paras
		a.paraIDs = ev.paraIDs
		a.chapIdx = ev.chapIdx
		a.mode = modeRead
		title := ""
		if ev.chapIdx >= 0 && ev.chapIdx < len(a.chapters) {
			title = str(a.chapters[ev.chapIdx], "title")
		}
		a.status = fmt.Sprintf("共 %d 段", len(ev.paras))
		_ = title
		a.saveProgress()
	case "detail":
		a.detail = ev.detail
		a.bookID = ev.bookID
		a.bookName = str(ev.detail, "title")
		a.mode = modeDetail
		a.status = ""
	case "qrcode":
		a.mode = modeLogin
		a.qrToken = ev.bookName
		a.loginMsg = "用番茄 App 扫描二维码登录"
		a.qrImg = decodeDataURL(ev.msg)
		a.pollLogin(ev.bookName)
	case "login":
		a.loggedIn = true
		a.userName = ev.bookName
		a.mode = modeSearch
		a.status = "已登录：" + ev.bookName
		a.loadHome()
	case "loginmsg":
		a.loginMsg = ev.msg
	case "user":
		a.loggedIn = true
		a.userName = ev.bookName
	case "audio":
		a.audioBusy = false
		a.player = ev.player
		a.stream = ev.stream
		a.points = ev.points
		a.toneID = ev.toneID
		a.toneName = ev.toneName
		if len(ev.tones) > 0 {
			a.tones = ev.tones
		}
		if a.player != nil {
			a.player.SetPreservesPitch(true)
			a.player.SetSpeed(a.speed)
		}
		a.audioParaID = -1
		if a.player != nil {
			a.player.Play()
		}
		a.status = "朗读中 · " + ev.toneName
	case "audiostatus":
		a.status = ev.msg
	case "audiofail":
		a.audioBusy = false
		a.status = ev.msg
	case "error":
		a.status = ev.msg
	}
}

// loadSettings 读回字号、字体族与主题。
func (a *reader) loadSettings() {
	s, ok := store.GetSettings().(map[string]any)
	if !ok {
		return
	}
	if n := numOf(s, "fontSize"); n > 0 {
		a.fontSize = float32(n)
	}
	switch str(s, "fontFamily") {
	case familyKai, familyHei, familySong:
		a.fontFamily = str(s, "fontFamily")
	}
	if str(s, "theme") == "light" {
		a.dark = false
	}
	if v := numOf(s, "audioSpeed"); v > 0 {
		a.speed = float64(v) / 100
	}
	if v := str(s, "toneID"); v != "" {
		a.toneID = v
		a.toneName = str(s, "toneName")
	}
}

// saveSettings 持久化字号、字体族与主题。
func (a *reader) saveSettings() {
	s, ok := store.GetSettings().(map[string]any)
	if !ok {
		s = map[string]any{}
	}
	s["fontSize"] = json.Number(fmt.Sprint(int(a.fontSize)))
	s["fontFamily"] = a.fontFamily
	themeName := "dark"
	if !a.dark {
		themeName = "light"
	}
	s["theme"] = themeName
	s["audioSpeed"] = json.Number(fmt.Sprint(int(a.speed * 100)))
	if a.toneID != "" {
		s["toneID"] = a.toneID
		s["toneName"] = a.toneName
	}
	store.SaveSettings(s)
}

// saveProgress 把读到第几章记进书架，下次接着读。
func (a *reader) saveProgress() {
	if a.bookID == "" {
		return
	}
	store.AddToBookshelf(map[string]any{"book": map[string]any{
		"id":    a.bookID,
		"title": a.bookName,
	}})
	store.UpdateBookshelfItem(a.bookID, map[string]any{
		"lastChapterIndex": a.chapIdx,
	})
}

// ---- 后台动作 ----

func (a *reader) search() {
	q := strings.TrimSpace(a.query)
	if q == "" {
		a.status = "先输入书名或作者"
		return
	}
	a.busy = true
	a.status = "搜索中…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_ = ctx
		v, err := a.svc.Search(q, 0)
		if err != nil {
			a.send(event{kind: "error", msg: "搜索失败: " + err.Error()})
			return
		}
		a.send(event{kind: "books", books: toMaps(service.BookList(v))})
	}()
}

// localShelf 读本地书架里保存的书。
func localShelf() []map[string]any {
	shelfAny, ok := store.GetBookshelf().([]any)
	if !ok {
		return nil
	}
	items := toMaps(shelfAny)
	books := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if b, ok := it["book"].(map[string]any); ok {
			books = append(books, b)
		}
	}
	return books
}

// openBookResume 打开一本书并直接跳到云端记录的那一章。
func (a *reader) openBookResume(bookID, bookName, itemID string) {
	a.pendingItemID = itemID
	a.openBook(bookID, bookName)
}

// toggleBookmark 给当前章加/去书签并落盘。
func (a *reader) toggleBookmark() {
	if a.bookID == "" || a.chapIdx < 0 || a.chapIdx >= len(a.chapters) {
		return
	}
	ch := a.chapters[a.chapIdx]
	id := str(ch, "id")
	if pos := bookmarkPos(a.bookmarks, id); pos >= 0 {
		a.bookmarks = append(a.bookmarks[:pos], a.bookmarks[pos+1:]...)
		a.status = "已取消书签"
	} else {
		a.bookmarks = append(a.bookmarks, map[string]any{
			"chapterId":    id,
			"chapterIndex": json.Number(fmt.Sprint(a.chapIdx)),
			"chapterTitle": str(ch, "title"),
			"createdAt":    time.Now().UTC().Format(time.RFC3339),
		})
		a.status = "已加书签"
	}
	store.SaveBookmarks(a.bookID, a.bookmarks)
}

// loadHome 读书架并把云端进度一并带回来，供首页网格与「继续阅读」使用。
func (a *reader) loadHome() {
	a.busy = true
	loggedIn := a.loggedIn
	a.status = "读取书架…"
	go func() {
		if loggedIn {
			if v, err := a.svc.CloudShelf(); err == nil {
				if m, ok := v.(map[string]any); ok {
					a.send(event{kind: "home", home: toHomeItems(service.BookList(m["items"]))})
					return
				}
			}
		}
		// 本地兜底：没有云端进度，只有书目
		books := localShelf()
		items := make([]homeItem, 0, len(books))
		for _, b := range books {
			items = append(items, homeItem{book: b})
		}
		a.send(event{kind: "home", home: items})
	}()
}

// findChapterIndex 在目录里按 item_id 找章号，找不到返回 -1。
func findChapterIndex(chapters []map[string]any, itemID string) int {
	if itemID == "" {
		return -1
	}
	for i, ch := range chapters {
		if str(ch, "id") == itemID {
			return i
		}
	}
	return -1
}

// bookmarkPos 返回某章在书签列表里的位置，没有返回 -1。
func bookmarkPos(list []any, chapterID string) int {
	for i, v := range list {
		if m, ok := v.(map[string]any); ok && str(m, "chapterId") == chapterID {
			return i
		}
	}
	return -1
}

// toHomeItems 把云书架返回的 {book, lastReadChapterId, progress} 转成界面用的结构。
func toHomeItems(list []any) []homeItem {
	out := make([]homeItem, 0, len(list))
	for _, v := range list {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		b, ok := m["book"].(map[string]any)
		if !ok || b == nil {
			continue
		}
		out = append(out, homeItem{
			book:             b,
			lastChapterID:    str(m, "lastReadChapterId"),
			lastChapterTitle: str(m, "lastReadChapterTitle"),
			progress:         fcutil.Num(m["progress"]),
		})
	}
	return out
}

// loadShelf 登录后优先读云端书架，拿不到（未登录/接口失败）再退回本地。
func (a *reader) loadShelf() {
	a.busy = true
	loggedIn := a.loggedIn
	a.status = "读取书架…"
	go func() {
		if loggedIn {
			v, err := a.svc.CloudShelf()
			if err == nil {
				if m, ok := v.(map[string]any); ok {
					a.send(event{kind: "shelf", books: toMaps(asSliceAny(m["books"])), msg: "云端"})
					return
				}
			}
			a.send(event{kind: "shelf", books: localShelf(), msg: "本地（云书架不可用：" + err.Error() + "）"})
			return
		}
		a.send(event{kind: "shelf", books: localShelf(), msg: "本地（未登录）"})
	}()
}

// loadHistory 拉云端阅读历史（/api/reader/book/progress 上限 200 条 + 云书架补漏，按 updatedAt 倒序）。
func (a *reader) loadHistory() {
	a.busy = true
	loggedIn := a.loggedIn
	a.status = "读取云端历史…"
	go func() {
		if !loggedIn {
			a.send(event{kind: "history", books: localShelf(), msg: "本地（未登录）"})
			return
		}
		v, err := a.svc.History()
		if err != nil {
			a.send(event{kind: "history", books: localShelf(), msg: "本地（云端不可用：" + err.Error() + "）"})
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			a.send(event{kind: "history", books: localShelf(), msg: "本地（云端数据格式异常）"})
			return
		}
		a.send(event{kind: "history", books: toMaps(asSliceAny(m["items"])), msg: "云端"})
	}()
}

// historyPane 云端阅读历史：最近读过的书 + 进度 + 最近更新时间。
// 点书直接续读；「同步到本地书架」把云端进度写回本地书架。
func (a *reader) historyPane(c *ui.Context, t theme) {
	if len(a.history) == 0 {
		ui.Text(c, "云端还没有阅读历史，去读几章吧").TextColor(t.Muted)
		return
	}
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Gap(12).Children(func() {
			for _, it := range a.history {
				book, _ := it["book"].(map[string]any)
				title := str(it, "title")
				if title == "" && book != nil {
					title = str(book, "title")
				}
				if title == "" {
					title = "（未知书名）"
				}
				author := str(it, "author")
				if author == "" && book != nil {
					author = str(book, "author")
				}
				progress := 0.0
				if v, ok := it["progress"].(float64); ok {
					progress = v
				}
				updated := str(it, "updatedAt")
				label := title
				if author != "" {
					label += "  ·  " + author
				}
				if progress > 0 {
					label += fmt.Sprintf("   %d%%", int(progress*100))
				}
				if updated != "" {
					label += "\n" + updated
				}
				if ui.Button(c, label).Clicked() {
					bookID := str(it, "book_id")
					if bookID == "" && book != nil {
						bookID = str(book, "id")
					}
					if bookID != "" {
						a.openBookResume(bookID, title, str(it, "lastReadChapterId"))
					}
				}
			}
			if ui.Button(c, "同步到本地书架").Clicked() {
				a.syncHistoryToShelf()
			}
		})
	})
}

// syncHistoryToShelf 把云端进度写回本地书架：已存在则更新进度，本地没有的补进去。
func (a *reader) syncHistoryToShelf() {
	a.busy = true
	a.status = "同步云端进度…"
	go func() {
		synced := 0
		for _, it := range a.history {
			book, _ := it["book"].(map[string]any)
			bookID := str(it, "book_id")
			if bookID == "" && book != nil {
				bookID = str(book, "id")
			}
			if bookID == "" {
				continue
			}
			data := map[string]any{}
			if v, ok := it["progress"].(float64); ok {
				data["progress"] = v
			}
			if v, ok := it["lastReadChapterId"].(string); ok && v != "" {
				data["lastReadChapterId"] = v
			}
			if v, ok := it["updatedAt"].(string); ok && v != "" {
				data["updatedAt"] = v
			}
			if len(data) == 0 {
				continue
			}
			local := toMaps(asSliceAny(store.GetBookshelf()))
			found := false
			for _, b := range local {
				if str(b, "id") == bookID || str(b, "book_id") == bookID {
					found = true
					break
				}
			}
			if found {
				store.UpdateBookshelfItem(bookID, data)
			} else if book != nil {
				store.AddToBookshelf(it)
			}
			synced++
		}
		a.send(event{kind: "history", books: a.history, msg: "已同步 " + fmt.Sprintf("%d", synced) + " 本"})
	}()
}

// openDetail 加载书籍详情页。
func (a *reader) openDetail(bookID string) {
	if strings.TrimSpace(bookID) == "" {
		return
	}
	// 界面测试里没有装配 Service，直接返回，免得空指针崩在 goroutine 里
	if a.svc == nil {
		return
	}
	a.busy = true
	a.backMode = a.mode
	a.status = "加载详情…"
	go func() {
		v, err := a.svc.BookDetail(bookID)
		if err != nil {
			a.send(event{kind: "error", msg: "加载详情失败: " + err.Error()})
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			a.send(event{kind: "error", msg: "详情数据格式异常"})
			return
		}
		a.send(event{kind: "detail", bookID: bookID, detail: m})
	}()
}

func (a *reader) openBook(bookID, bookName string) {
	if strings.TrimSpace(bookID) == "" {
		a.status = "book_id 为空"
		return
	}
	a.busy = true
	a.status = "加载目录…"
	a.bookID = bookID
	if bookName != "" {
		a.bookName = bookName
	}
	go func() {
		if os.Getenv("FANQIE_DEBUG") != "" {
			log.Printf("openBook bookID=%q name=%q", bookID, bookName)
		}
		v, err := a.svc.Chapters(bookID, 0, service.MaxChapterLimit)
		if err != nil {
			a.send(event{kind: "error", msg: "加载目录失败: " + err.Error()})
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			a.send(event{kind: "error", msg: "目录数据格式异常"})
			return
		}
		a.send(event{kind: "chapters", chapters: toMaps(asSliceAny(m["chapters"])), bookID: bookID, bookName: bookName})
	}()
}

func (a *reader) openChapter(idx int) {
	if idx < 0 || idx >= len(a.chapters) {
		return
	}
	itemID := str(a.chapters[idx], "id")
	a.busy = true
	a.status = "加载正文…"
	go func() {
		v, err := a.svc.ChapterContent(itemID, a.bookID)
		if err != nil {
			a.send(event{kind: "error", msg: "加载正文失败: " + err.Error()})
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			a.send(event{kind: "error", msg: "正文数据格式异常"})
			return
		}
		// paragraphs 在 Go 侧是 []string（不是 JSON 解出来的 []any），两种都接住
		var paras []string
		switch ps := m["paragraphs"].(type) {
		case []string:
			paras = ps
		case []any:
			for _, p := range ps {
				if s, ok := p.(string); ok {
					paras = append(paras, s)
				}
			}
		}
		var ids []int64
		if arr, ok := m["para_idx"].([]int64); ok {
			ids = arr
		}
		a.send(event{kind: "content", paras: paras, paraIDs: ids, chapIdx: idx})
	}()
}

// startLogin 申请二维码并进入登录页。
func (a *reader) startLogin() {
	a.mode = modeLogin
	a.busy = true
	a.loginMsg = "正在获取二维码…"
	a.qrImg = nil
	go func() {
		v, err := account.GetQRCode()
		if err != nil {
			a.send(event{kind: "error", msg: "获取二维码失败: " + err.Error()})
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			a.send(event{kind: "error", msg: "二维码数据格式异常"})
			return
		}
		a.send(event{kind: "qrcode", msg: str(m, "image"), bookName: str(m, "token")})
	}()
}

// pollLogin 轮询扫码状态，直到成功、过期或出错。
func (a *reader) pollLogin(token string) {
	if token == "" {
		return
	}
	go func() {
		for i := 0; i < 90; i++ {
			time.Sleep(2 * time.Second)
			v, err := account.CheckQRCode(token)
			if err != nil {
				continue
			}
			m, ok := v.(map[string]any)
			if !ok {
				continue
			}
			switch str(m, "status") {
			case "success":
				name := "番茄用户"
				if u, ok := m["user"].(map[string]any); ok && str(u, "name") != "" {
					name = str(u, "name")
				}
				a.send(event{kind: "login", bookName: name})
				return
			case "scanned":
				a.send(event{kind: "loginmsg", msg: "已扫码，请在手机上点确认"})
			case "expired":
				a.send(event{kind: "loginmsg", msg: "二维码已过期，点下面重新获取"})
				return
			case "error":
				a.send(event{kind: "loginmsg", msg: str(m, "message")})
				return
			}
		}
	}()
}

// checkSession 启动时看看本地是否已有登录态。
func (a *reader) checkSession() {
	go func() {
		if u, ok := account.GetUser().(map[string]any); ok && str(u, "name") != "" {
			a.send(event{kind: "user", bookName: str(u, "name")})
		}
	}()
}

// decodeDataURL 把 data:image/png;base64,... 解成可直接绘制的位图。
func decodeDataURL(s string) *ui.Bitmap {
	i := strings.Index(s, "base64,")
	if i < 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(s[i+len("base64,"):])
	if err != nil {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return ui.NewBitmap(img)
}

// ---- 视图 ----

func (a *reader) view(c *ui.Context) {
	a.drain()
	// 播放中：按播放位置更新跟读高亮，并请求下一帧继续跟随
	if a.player != nil && a.player.Playing() {
		a.audioParaID = paragraphAt(a.points, a.player.Position().Milliseconds())
		if a.stream != nil && !a.stream.Complete() {
			a.status = fmt.Sprintf("缓冲中 %d KB · %s", a.stream.Downloaded()/1024, a.toneName)
		} else if a.status == "" || strings.HasPrefix(a.status, "缓冲中") {
			a.status = "朗读中 · " + a.toneName
		}
		c.After(150 * time.Millisecond)
	}
	if os.Getenv("FANQIE_DEBUG") != "" {
		log.Printf("view mode=%d books=%d chapters=%d paras=%d", a.mode, len(a.books), len(a.chapters), len(a.paras))
	}
	t := pickTheme(a.dark)
	ui.Column(c).Fill().Background(t.Base).Children(func() {
		if a.mode == modeRead {
			a.readingPane(c, t)
		} else {
			a.topBar(c)
			ui.Column(c).Fill().Padding(20, 28, 20, 28).Gap(10).Children(func() {
				ui.Row(c).Gap(8).Children(func() {
					if a.busy {
						ui.Spinner(c)
					}
					ui.Text(c, a.status).MaxLines(2)
				})
				switch a.mode {
				case modeSearch:
					a.listBooks(c, a.books, &a.bookList)
				case modeShelf:
					a.listBooks(c, a.shelf, &a.bookList)
				case modeChapters:
					a.listChapters(c)
				case modeLogin:
					a.loginPane(c)
				case modeDetail:
					a.detailPane(c, t)
				case modeHome:
					a.homePane(c, t)
				case modeHistory:
					a.historyPane(c, t)
				}
			})
		}
		// 浮层在任何页面都能打开，不必先进阅读页
		a.drawToc(c, t)
		a.drawSettings(c, t)
		a.drawBookmarks(c, t)
		a.drawTones(c, t)
	})
}

func (a *reader) topBar(c *ui.Context) {
	ui.Row(c).Padding(6, 14).Radius(22).Material(glass.Glass{}).Gap(10).Children(func() {
		if a.loggedIn {
			ui.Text(c, "👤 "+a.userName).MaxLines(1)
		} else if ui.Button(c, "登录").Clicked() {
			a.startLogin()
		}
		if a.mode != modeSearch {
			if ui.Button(c, "搜索").Clicked() {
				a.mode = modeSearch
			}
		}
		if a.mode != modeHome {
			if ui.Button(c, "书架").Clicked() {
				a.loadHome()
			}
		}
		if a.mode != modeHistory && a.mode != modeHome {
			if ui.Button(c, "历史").Clicked() {
				a.loadHistory()
			}
		}
		if a.mode == modeRead || a.mode == modeChapters {
			if ui.Button(c, "目录").Clicked() {
				a.mode = modeChapters
			}
		}
		if a.mode == modeSearch {
			in := ui.TextInput(c, &a.query).Width(240).Placeholder("书名或作者，回车搜索")
			if in.Submitted() {
				a.search()
			}
			if ui.PrimaryButton(c, "搜").Clicked() {
				a.search()
			}
		}
		if ui.Button(c, "设置").Clicked() {
			a.showSettings = !a.showSettings
		}
		if a.mode != modeRead {
			if ui.Button(c, "A-").Clicked() && a.fontSize > 14 {
				a.fontSize -= 1
				a.saveSettings()
			}
			if ui.Button(c, "A+").Clicked() && a.fontSize < 30 {
				a.fontSize += 1
				a.saveSettings()
			}
		}
	})
}

// homePane 书架首页：继续阅读 + 封面网格。
func (a *reader) homePane(c *ui.Context, t theme) {
	if len(a.home) == 0 {
		ui.Text(c, "书架是空的，去搜一本吧").TextColor(t.Muted)
		return
	}
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Gap(26).Children(func() {
			if a.resume != nil {
				b := a.resume.book
				ui.Column(c).Gap(6).Children(func() {
					ui.Text(c, "继续阅读").FontSize(fontSmall).TextColor(t.Muted)
					label := "《" + str(b, "title") + "》"
					if a.resume.lastChapterTitle != "" {
						label += "  " + a.resume.lastChapterTitle
					}
					if a.resume.progress > 0 {
						label += fmt.Sprintf("   %d%%", int(a.resume.progress*100))
					}
					if ui.Button(c, label).Clicked() {
						a.openBookResume(str(b, "id"), str(b, "title"), a.resume.lastChapterID)
					}
				})
			}
			ui.Column(c).Gap(12).Children(func() {
				ui.Text(c, "全部").FontSize(fontSmall).TextColor(t.Muted)
				const perRow = 5
				for i := 0; i < len(a.home); i += perRow {
					end := i + perRow
					if end > len(a.home) {
						end = len(a.home)
					}
					chunk := a.home[i:end]
					ui.Row(c).Gap(24).Children(func() {
						for _, it := range chunk {
							book := it.book
							ui.Column(c).Width(150).Gap(6).Children(func() {
								if cover := str(book, "cover"); cover != "" {
									netimage.Image(c, cover, netimage.Options{MaxSide: 300}).Size(150, 200)
								} else {
									ui.Box(c).Size(150, 200).Background(t.Panel)
								}
								if ui.Button(c, str(book, "title")).Clicked() {
									a.openDetail(str(book, "id"))
								}
								ui.Text(c, str(book, "author")).FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
							})
						}
					})
				}
			})
		})
	})
}

func (a *reader) loginPane(c *ui.Context) {
	ui.Column(c).Gap(12).Children(func() {
		ui.Text(c, a.loginMsg).FontSize(16)
		if a.qrImg != nil {
			ui.Image(c, a.qrImg).Size(260, 260)
		} else if a.busy {
			ui.Spinner(c)
		}
		if ui.Button(c, "重新获取二维码").Clicked() {
			a.startLogin()
		}
		ui.Text(c, "扫码后会自动登录，登录态保存在本地。").MaxLines(2)
	})
}

func (a *reader) listBooks(c *ui.Context, books []map[string]any, state *ui.ListState) {
	if len(books) == 0 {
		ui.Text(c, "（空）")
		return
	}
	ui.List(c, state, len(books)).Fill().Rows(func(row ui.ListRow) {
		if row.Index < 0 || row.Index >= len(books) {
			return
		}
		b := books[row.Index]
		title := str(b, "title")
		author := str(b, "author")
		label := title
		if author != "" {
			label = title + "  ·  " + author
		}
		if ui.Button(row.Context, label).Clicked() {
			a.openDetail(str(b, "id"))
		}
	})
}

func (a *reader) listChapters(c *ui.Context) {
	if len(a.chapters) == 0 {
		ui.Text(c, "（没有目录）")
		return
	}
	ui.List(c, &a.chList, len(a.chapters)).Fill().Rows(func(row ui.ListRow) {
		if row.Index < 0 || row.Index >= len(a.chapters) {
			return
		}
		ch := a.chapters[row.Index]
		label := str(ch, "title")
		if boolOf(ch, "isVip") {
			label += "  🔒"
		}
		if ui.Button(row.Context, label).Clicked() {
			a.openChapter(row.Index)
		}
	})
}

// detailMeta 拼「作者 · 连载中 · 128 万字」这类元信息。
func detailMeta(d map[string]any) string {
	parts := make([]string, 0, 3)
	if v := str(d, "author"); v != "" {
		parts = append(parts, v)
	}
	if v := str(d, "status"); v != "" {
		parts = append(parts, v)
	}
	if n := fcutil.Num(d["wordCount"]); n > 0 {
		if n >= 10000 {
			parts = append(parts, fmt.Sprintf("%.1f 万字", n/10000))
		} else {
			parts = append(parts, fmt.Sprintf("%.0f 字", n))
		}
	}
	return strings.Join(parts, " · ")
}

// detailPane 详情页：一组文字信息加一个主按钮，不用卡片。
// percent 计算章内阅读进度（0–100）；没有可滚动内容时返回 0。
func percent(y, maxY float32) int {
	if maxY <= 0 {
		return 0
	}
	p := int(y / maxY * 100)
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return p
}

func (a *reader) detailPane(c *ui.Context, t theme) {
	if a.detail == nil {
		ui.Text(c, "（无详情）").TextColor(t.Muted)
		return
	}
	d := a.detail
	ui.Column(c).MaxWidth(720).Gap(12).Children(func() {
		// 回到进来时的那个列表，不必重新搜索
		if ui.Button(c, "‹ 返回").Clicked() {
			if a.backMode >= 0 {
				a.mode = a.backMode
			} else {
				a.mode = modeHome
			}
		}
		ui.Text(c, str(d, "title")).FontSize(fontChapter).Bold().TextColor(t.Text)
		if meta := detailMeta(d); meta != "" {
			ui.Text(c, meta).FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
		}
		if cat := str(d, "category"); cat != "" {
			ui.Text(c, cat).FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
		}
		ui.Row(c).Gap(10).Children(func() {
			if ui.PrimaryButton(c, "开始阅读").Clicked() {
				a.openBook(a.bookID, str(d, "title"))
			}
			if ui.Button(c, "加入书架").Clicked() {
				store.AddToBookshelf(map[string]any{"book": d})
				a.status = "已加入书架"
			}
		})
		if desc := str(d, "description"); desc != "" {
			ui.Text(c, "简介").FontSize(fontUI).Bold().TextColor(t.Text)
			ui.Text(c, desc).FontSize(16).LineHeight(1.7).MaxLines(8).TextColor(t.Muted)
		}
	})
}

// readingPane 是核心界面：正文优先，控件只占底部一条浮条。
func (a *reader) readingPane(c *ui.Context, t theme) {
	if len(a.paras) == 0 {
		ui.Text(c, "（正文为空）").TextColor(t.Muted)
		return
	}
	measure := measureEm * a.fontSize // 版心：一行最多 38 字
	title := ""
	if a.chapIdx >= 0 && a.chapIdx < len(a.chapters) {
		title = str(a.chapters[a.chapIdx], "title")
	}

	ui.Column(c).Fill().Children(func() {
		ui.Scroll(c).Fill().TrackScroll(&a.scroll).Children(func() {
			ui.Row(c).FillWidth().Center().Children(func() {
				ui.Column(c).Width(measure).Padding(pageTop, pageSide, pageBottom+96, pageSide).Gap(paraGap).Children(func() {
					if title != "" {
						ui.Text(c, title).FontSize(fontChapter).Bold().TextColor(t.Text)
						// 全应用唯一的结构线
						ui.Box(c).Height(1).FillWidth().Background(t.Line)
					}
					for i, p := range a.paras {
						e := ui.Text(c, p).
							Font(a.fontFamily).
							FontSize(a.fontSize).
							LineHeight(lineBody)
						// 正在朗读的段落用强调色，形成跟读高亮
						if a.audioParaID >= 0 && i < len(a.paraIDs) && int(a.paraIDs[i]) == a.audioParaID {
							e.TextColor(t.Accent).Bold()
						} else {
							e.TextColor(t.Text)
						}
						// 双击某段：从这一段开始朗读
						if e.DoubleClicked() {
							a.seekToParagraph(i)
						}
					}
				})
			})
		})

		// 正文从玻璃条下方淡出，macOS 26 的 scroll edge 效果
		ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(120).PassThrough().Material(glass.ScrollEdge{})
		// 悬浮液态玻璃操作条
		ui.Row(c).Absolute().Bottom(14).Left(14).Right(14).Height(54).Padding(0, 14).Radius(27).
			Background(t.Panel).Gap(14).Center().Children(func() {
			// 阅读页没有顶栏，出口只能放这儿：回书架首页
			if ui.Button(c, "书架").Clicked() {
				a.loadHome()
			}
			if ui.Button(c, "上一章").Clicked() && a.chapIdx > 0 {
				a.openChapter(a.chapIdx - 1)
			}
			ui.Text(c, fmt.Sprintf("%d / %d · %d%%", a.chapIdx+1, len(a.chapters), percent(a.scroll.Y, a.scroll.MaxY))).
				FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			if ui.Button(c, "下一章").Clicked() && a.chapIdx+1 < len(a.chapters) {
				a.openChapter(a.chapIdx + 1)
			}
			audioLabel := "听书"
			if a.player != nil && a.player.Playing() {
				audioLabel = "⏸ 暂停"
			} else if a.player != nil {
				audioLabel = "▶ 继续"
			}
			if ui.Button(c, audioLabel).Clicked() {
				a.startAudio()
			}
			if ui.Button(c, "音色").Clicked() {
				a.showTones = !a.showTones
			}
			if ui.Button(c, speedLabel(a.speed)).Clicked() {
				a.cycleSpeed()
			}
			// 听书过程与失败原因都在这里可见：阅读页没有别的状态栏
			ui.Text(c, a.status).FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			curMarked := false
			if a.chapIdx >= 0 && a.chapIdx < len(a.chapters) {
				curMarked = bookmarkPos(a.bookmarks, str(a.chapters[a.chapIdx], "id")) >= 0
			}
			label := "书签"
			if curMarked {
				label = "★ 已书签"
			}
			if ui.Button(c, label).Clicked() {
				a.toggleBookmark()
			}
			if ui.Button(c, "书签夹").Clicked() {
				a.showBookmarks = !a.showBookmarks
				a.showToc = false
				a.showSettings = false
			}
			if ui.Button(c, "目录").Clicked() {
				a.showToc = !a.showToc
				a.showSettings = false
				a.showBookmarks = false
			}
			if ui.Button(c, "设置").Clicked() {
				a.showSettings = !a.showSettings
				a.showToc = false
			}
		})
	})
}

// ---- 听书控制 ----

// 可选倍速档位
var audioSpeeds = []float64{0.75, 1, 1.25, 1.5, 1.75, 2}

// speedLabel 把倍速格式化成 "1×" / "1.25×"。
func speedLabel(s float64) string {
	return strconv.FormatFloat(s, 'g', 3, 64) + "×"
}

// cycleSpeed 在档位间循环切换，并立刻作用到正在播放的音频。
func (a *reader) cycleSpeed() {
	if a.speed <= 0 {
		a.speed = 1
	}
	next := audioSpeeds[0]
	for i, s := range audioSpeeds {
		if s == a.speed {
			next = audioSpeeds[(i+1)%len(audioSpeeds)]
			break
		}
	}
	a.speed = next
	if a.player != nil {
		a.player.SetPreservesPitch(true) // 变速不变调
		a.player.SetSpeed(a.speed)
	}
	a.saveSettings()
	a.refresh()
}

// seekToParagraph 跳到第 i 段对应的朗读位置。
func (a *reader) seekToParagraph(i int) {
	if i < 0 || i >= len(a.paraIDs) {
		return
	}
	if a.player == nil {
		a.status = "先点「听书」再双击段落跳转"
		a.refresh()
		return
	}
	pid := int(a.paraIDs[i])
	if ms, ok := pointStart(a.points, pid); ok {
		a.player.Seek(time.Duration(ms) * time.Millisecond)
		a.audioParaID = pid
		a.status = fmt.Sprintf("从第 %d 段开始", i+1)
		a.refresh()
		return
	}
	a.status = "这一段没有对应的朗读时间点"
	a.refresh()
}

// chooseTone 选中音色；正在播放时按新音色重新加载本章。
func (a *reader) chooseTone(id, name string) {
	if id == "" {
		return
	}
	changed := id != a.toneID
	a.toneID = id
	a.toneName = name
	a.saveSettings()
	a.showTones = false
	if a.player == nil {
		// 还没开始听：也要让用户看见选择生效了
		a.status = "音色已选：" + name + "，点「听书」开始"
	}
	if changed && a.player != nil {
		a.stopAudio()
		a.startAudio()
	}
	a.refresh()
}

// drawTones 音色选择浮层。
func (a *reader) drawTones(c *ui.Context, t theme) {
	if !a.showTones {
		return
	}
	ui.Column(c).Absolute().Top(0).Right(0).Width(300).
		Radius(28).Material(glass.Glass{}).Margin(12).Padding(20, 18, 20, 18).Gap(10).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Text(c, "朗读音色").FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			if ui.Button(c, "关闭").Clicked() {
				a.showTones = false
			}
		})
		if len(a.tones) == 0 {
			ui.Text(c, "先点一次「听书」，这里会列出可用音色").TextColor(t.Muted).MaxLines(2)
			return
		}
		for _, tone := range a.tones {
			id := str(tone, "key")
			name := str(tone, "title")
			label := "○ " + name
			if id == a.toneID {
				label = "● " + name
			}
			if desc := str(tone, "description"); desc != "" {
				label += "   " + desc
			}
			if ui.Button(c, label).Clicked() {
				a.chooseTone(id, name)
			}
		}
	})
}

// drawBookmarks 书签夹：与目录同款的右侧浮层。
func (a *reader) drawBookmarks(c *ui.Context, t theme) {
	if !a.showBookmarks {
		return
	}
	ui.Column(c).Absolute().Top(0).Right(0).Bottom(0).Width(360).
		Radius(28).Material(glass.Glass{}).Margin(12).Padding(20, 18, 20, 18).Gap(10).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Text(c, fmt.Sprintf("书签  %d 条", len(a.bookmarks))).
				FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			if ui.Button(c, "关闭").Clicked() {
				a.showBookmarks = false
			}
		})
		if len(a.bookmarks) == 0 {
			ui.Text(c, "还没有书签。读到想记的地方，点底部「书签」。").
				FontSize(fontSmall).TextColor(t.Muted).MaxLines(3)
			return
		}
		ui.List(c, &a.bmList, len(a.bookmarks)).Fill().Rows(func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(a.bookmarks) {
				return
			}
			bm, ok := a.bookmarks[row.Index].(map[string]any)
			if !ok {
				return
			}
			label := str(bm, "chapterTitle")
			if label == "" {
				label = "（未命名章节）"
			}
			if ui.Button(row.Context, label).Clicked() {
				idx := int(fcutil.Num(bm["chapterIndex"]))
				a.showBookmarks = false
				a.openChapter(idx)
			}
		})
	})
}

// drawToc 目录抽屉：右侧浮层，覆盖在正文之上。
func (a *reader) drawToc(c *ui.Context, t theme) {
	if !a.showToc {
		return
	}
	ui.Column(c).Absolute().Top(0).Right(0).Bottom(0).Width(360).
		Radius(28).Material(glass.Glass{}).Margin(12).Padding(20, 18, 20, 18).Gap(10).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Text(c, fmt.Sprintf("目录  %d 章", len(a.chapters))).
				FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			if ui.Button(c, "关闭").Clicked() {
				a.showToc = false
			}
		})
		ui.List(c, &a.tocList, len(a.chapters)).Fill().Rows(func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(a.chapters) {
				return
			}
			label := str(a.chapters[row.Index], "title")
			if row.Index == a.chapIdx {
				label = "● " + label
			}
			if ui.Button(row.Context, label).Clicked() {
				a.openChapter(row.Index)
				a.showToc = false
			}
		})
	})
}

// drawSettings 阅读设置浮层：字号、字体、主题。
func (a *reader) drawSettings(c *ui.Context, t theme) {
	if !a.showSettings {
		return
	}
	ui.Column(c).Absolute().Top(0).Right(0).Width(340).
		Radius(28).Material(glass.Glass{}).Margin(12).Padding(20, 18, 20, 18).Gap(14).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Text(c, "阅读设置").FontSize(fontSmall).TextColor(t.Muted).MaxLines(1)
			if ui.Button(c, "关闭").Clicked() {
				a.showSettings = false
			}
		})

		ui.Row(c).Gap(10).Children(func() {
			if ui.Button(c, "A-").Clicked() && a.fontSize > 14 {
				a.fontSize -= 1
				a.saveSettings()
			}
			ui.Text(c, fmt.Sprintf("%.0f", a.fontSize)).FontSize(fontUI).TextColor(t.Text)
			if ui.Button(c, "A+").Clicked() && a.fontSize < 30 {
				a.fontSize += 1
				a.saveSettings()
			}
			ui.Text(c, "字号").FontSize(fontSmall).TextColor(t.Muted)
		})

		ui.Text(c, "字体").FontSize(fontSmall).TextColor(t.Muted)
		ui.Row(c).Gap(8).Children(func() {
			families := []struct{ name, family string }{
				{"宋体", familySong}, {"楷体", familyKai}, {"雅黑", familyHei},
			}
			for _, fc := range families {
				label := fc.name
				if a.fontFamily == fc.family {
					label = "● " + label
				}
				if ui.Button(c, label).Clicked() {
					a.fontFamily = fc.family
					a.saveSettings()
				}
			}
		})

		ui.Text(c, "主题").FontSize(fontSmall).TextColor(t.Muted)
		ui.Row(c).Gap(8).Children(func() {
			night, day := "夜间", "日间"
			if a.dark {
				night = "● 夜间"
			} else {
				day = "● 日间"
			}
			if ui.Button(c, night).Clicked() {
				a.dark = true
				a.saveSettings()
			}
			if ui.Button(c, day).Clicked() {
				a.dark = false
				a.saveSettings()
			}
		})
	})
}

// ---- JSON 取值辅助 ----

func toMaps(list []any) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func asSliceAny(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func str(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	return fcutil.StrOf(m[k])
}

func numOf(m map[string]any, k string) int {
	if m == nil {
		return 0
	}
	return int(fcutil.Num(m[k]))
}

func boolOf(m map[string]any, k string) bool {
	if m == nil {
		return false
	}
	return fcutil.Truthy(m[k])
}
