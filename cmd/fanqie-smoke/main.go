// fanqie-smoke 冒烟验证：对番茄真实接口打请求，验证 Go 移植层在真网络下的行为。
// 用法: fanqie-smoke <websearch|appsearch|detail|content> [参数] [page]
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"time"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/webapi"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: fanqie-smoke <websearch|appsearch|detail|content> [参数] [page]")
		os.Exit(2)
	}
	root, err := os.UserConfigDir()
	must(err)
	fcutil.InitRoot(filepath.Join(root, "fanqie-go-smoke"))

	cmd := os.Args[1]
	switch cmd {
	case "websearch":
		q := argOr(os.Args, 2, "剑来")
		res, err := webapi.Search(q, 0)
		must(err)
		fmt.Println("== webapi.Search:", q, "==")
		printBooks(res)
	case "appsearch":
		q := argOr(os.Args, 2, "剑来")
		page, _ := strconv.ParseInt(argOr(os.Args, 3, "0"), 10, 64)
		api := appapi.New()
		api.Warm()
		res, err := api.SearchBooks(q, page)
		must(err)
		fmt.Printf("== appapi.SearchBooks: %s (page=%d) ==\n", q, page)
		printBooks(res)
	case "detail":
		id := argOr(os.Args, 2, "")
		if id == "" {
			fmt.Println("需要 book_id")
			os.Exit(2)
		}
		api := appapi.New()
		api.Warm()
		raw, err := api.BookInfo(id)
		must(err)
		res := appapi.NormalizeBook(raw)
		fmt.Println("== appapi.BookInfo:", id, "==")
		printBookDetail(res)
	case "flow":
		q := argOr(os.Args, 2, "剑来")
		api := appapi.New()
		api.Warm()
		res, err := api.SearchBooks(q, 0)
		must(err)
		fmt.Println("[1/4] appapi.SearchBooks OK")
		bookID := firstBookID(res)
		if bookID == "" {
			fmt.Println("  未能从搜索结果取到 book_id")
			os.Exit(1)
		}
		fmt.Println("      book_id =", bookID)
		raw, err := api.Catalog(bookID)
		must(err)
		ch := appapi.NormalizeCatalog(bookID, raw)
		itemID := firstItemID(ch)
		if itemID == "" {
			fmt.Println("  未能从 GetChapters 取到 item_id")
			os.Exit(1)
		}
		fmt.Printf("[2/4] appapi.Catalog OK，%d 章，首章 item_id = %s\n", len(ch), itemID)
		m, err := api.FetchChapters([]string{itemID}, bookID, 1)
		must(err)
		txt, ok := m[itemID]
		if !ok {
			fmt.Println("  返回中无该章节")
			os.Exit(1)
		}
		fmt.Println("[3/4] appapi.FetchChapters OK")
		runes := []rune(txt)
		n := 100
		if len(runes) < n {
			n = len(runes)
		}
		fmt.Printf("[4/4] 解密正文 %d 字(XHTML)\n", len(runes))
		ch2 := appapi.ParseChapterXhtml(txt)
		fmt.Printf("[5/5] XHTML 解析出 %d 段，前两段:\n", len(ch2.Paragraphs))
		for i, p := range ch2.Paragraphs {
			if i >= 2 {
				break
			}
			pr := []rune(p)
			if len(pr) > 60 {
				pr = pr[:60]
			}
			fmt.Printf("      %s\n", string(pr))
		}
	case "audioall":
		// 逐个音色试同一章，确认「音色按章支持」这个假设
		bid := argOr(os.Args, 2, "")
		iid := argOr(os.Args, 3, "")
		if bid == "" || iid == "" {
			fmt.Println("用法: fanqie-smoke audioall <book_id> <item_id>")
			os.Exit(2)
		}
		api := appapi.New()
		api.Warm()
		tones, err := api.AudioTones(bid)
		must(err)
		arr, _ := tones.([]any)
		for _, t := range arr {
			m, _ := t.(map[string]any)
			key := fcutil.StrOf(m["key"])
			name := fcutil.StrOf(m["title"])
			_, perr := api.AudioPlayInfo(iid, key)
			if perr != nil {
				fmt.Printf("  key=%-3s %-16s 失败: %v\n", key, name, perr)
				continue
			}
			fmt.Printf("  key=%-3s %-16s OK\n", key, name)
		}
	case "audio":
		// 探查听书链路：音色 → 播放信息 → 时间轴
		bid := argOr(os.Args, 2, "")
		iid := argOr(os.Args, 3, "")
		if bid == "" || iid == "" {
			fmt.Println("用法: fanqie-smoke audio <book_id> <item_id>")
			os.Exit(2)
		}
		api := appapi.New()
		api.Warm()

		tones, err := api.AudioTones(bid)
		must(err)
		fmt.Println("== AudioTones ==")
		dump(tones, 700)

		toneID := firstKey(tones)
		fmt.Println("选中音色 key =", toneID)

		if toneID != "" {
			pi, err := api.AudioPlayInfo(iid, toneID)
			must(err)
			fmt.Println("== AudioPlayInfo ==")
			if m, ok := pi.(map[string]any); ok {
				u := fcutil.StrOf(m["url"])
				if u == "" {
					u = fcutil.StrOf(m["backupUrl"])
				}
				fmt.Println("AUDIO_URL=" + u)
			}
			dump(pi, 300)

			tp, err := api.AudioTimepoints(bid, iid, toneID)
			must(err)
			fmt.Println("== AudioTimepoints ==")
			dump(tp, 1400)
		}
	case "comic":
		// 漫画：详情判定 → 目录 → 首章图片清单 → 下载前两张到本地
		bid := argOr(os.Args, 2, "")
		if bid == "" {
			fmt.Println("用法: fanqie-smoke comic <book_id> [章数,默认2]")
			os.Exit(2)
		}
		api := appapi.New()
		api.Warm()
		raw, err := api.BookInfo(bid)
		must(err)
		book := appapi.NormalizeBook(raw)
		fmt.Println("== BookInfo ==")
		fmt.Println("  title          =", fcutil.StrOf(book["title"]))
		fmt.Println("  comic          =", book["comic"])
		fmt.Println("  comicLayout    =", book["comicLayout"])
		fmt.Println("  comic_book_type=", fcutil.StrOf(raw["comic_book_type"]))
		fmt.Println("  img_number     =", fcutil.StrOf(raw["img_number"]))
		if book["comic"] != true {
			fmt.Println("!! 这本没被判成漫画")
		}
		cat, err := api.Catalog(bid)
		must(err)
		chaptersList := appapi.NormalizeCatalog(bid, cat)
		fmt.Printf("== 目录 %d 章 ==\n", len(chaptersList))
		n := 2
		if len(chaptersList) < n {
			n = len(chaptersList)
		}
		ids := make([]string, 0, n)
		for i := 0; i < n; i++ {
			m, _ := chaptersList[i].(map[string]any)
			ids = append(ids, fcutil.StrOf(m["id"]))
		}
		txts, err := api.FetchChapters(ids, bid, n)
		must(err)
		total := 0
		var first []appapi.ComicImage
		for _, id := range ids {
			ch := appapi.ParseChapterXhtml(txts[id])
			fmt.Printf("  章 %s: %d 段, %d 图\n", id, len(ch.Paragraphs), len(ch.Images))
			total += len(ch.Images)
			if len(first) == 0 {
				first = ch.Images
			}
		}
		fmt.Println("== 合计图片 ==", total)
		if len(first) == 0 {
			fmt.Println("!! 首章没解析出图片")
			os.Exit(1)
		}
		okN := 0
		for i, im := range first {
			if i >= 2 {
				break
			}
			fmt.Printf("  下载 %s (%dx%d) … ", im.MD5, im.Width, im.Height)
			body, err := chapters.FetchImage(im)
			if err != nil {
				fmt.Println("失败:", err)
				continue
			}
			if err := chapters.SaveImage(im.MD5, body); err != nil {
				fmt.Println("落盘失败:", err)
				continue
			}
			fmt.Printf("OK %d B, local=%v\n", len(body), chapters.ImageLocal(im.MD5))
			okN++
		}
		fmt.Printf("== 图片落盘 %d/2，目录 %s ==\n", okN, chapters.ImageDir())
	case "offline":
		// 整本离线（含逐图下载），轮询到结束
		bid := argOr(os.Args, 2, "")
		if bid == "" {
			fmt.Println("用法: fanqie-smoke offline <book_id> [标题]")
			os.Exit(2)
		}
		title := argOr(os.Args, 3, "离线测试")
		api := appapi.New()
		api.Warm()
		cat, err := api.Catalog(bid)
		must(err)
		list := appapi.NormalizeCatalog(bid, cat)
		ids := make([]string, 0, len(list))
		for _, c := range list {
			m, _ := c.(map[string]any)
			ids = append(ids, fcutil.StrOf(m["id"]))
		}
		it, err := offline.Start(api, bid, title, ids, offline.Options{})
		must(err)
		fmt.Println("== offline.Start ==", it.BookID, it.Total, "章")
		for i := 0; i < 240; i++ {
			time.Sleep(500 * time.Millisecond)
			cur, ok := offline.Status(bid)
			if !ok {
				break
			}
			if i%4 == 0 {
				fmt.Printf("  %d/%d 章, 图 %d/%d, %s\n", cur.Done, cur.Total, cur.ImagesDone, cur.Images, cur.State)
			}
			if cur.State != "downloading" {
				fmt.Printf("== 结束 %s: %d/%d 章, 图 %d/%d, 失败 %d 章, err=%q\n",
					cur.State, cur.Done, cur.Total, cur.ImagesDone, cur.Images, len(cur.Missing), cur.Error)
				break
			}
		}
	case "content":
		itemID := argOr(os.Args, 2, "")
		if itemID == "" {
			fmt.Println("需要 item_id(章节id)")
			os.Exit(2)
		}
		api := appapi.New()
		api.Warm()
		m, err := api.FetchChapters([]string{itemID}, "", 1)
		must(err)
		txt, ok := m[itemID]
		if !ok {
			fmt.Println("返回中无该章节")
			os.Exit(1)
		}
		fmt.Println("== appapi.FetchChapters:", itemID, "==")
		fmt.Println("正文字符数:", len([]rune(txt)))
		runes := []rune(txt)
		prev := 120
		if len(runes) < prev {
			prev = len(runes)
		}
		fmt.Println("开头预览:", string(runes[:prev]))
	default:
		fmt.Println("未知命令:", cmd)
		os.Exit(2)
	}
}

func argOr(args []string, i int, def string) string {
	if i < len(args) && args[i] != "" {
		return args[i]
	}
	return def
}

func printBooks(res any) {
	data, _ := json.Marshal(res)
	var v any
	if json.Unmarshal(data, &v) != nil {
		fmt.Println("(结果无法解析)")
		return
	}
	arr, ok := v.([]any)
	if !ok {
		if m, isMap := v.(map[string]any); isMap {
			arr, ok = m["books"].([]any)
			if ok {
				if p, exists := m["page"]; exists {
					fmt.Printf("page=%v total=%v hasMore=%v\n", p, m["total"], m["hasMore"])
				}
			}
		}
	}
	if !ok {
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Println("结果条数:", len(arr))
	for i, it := range arr {
		if i >= 3 {
			break
		}
		m, _ := it.(map[string]any)
		fmt.Printf("  [%d] %s / %s (book_id=%s)\n", i+1,
			firstStr(m, "title", "book_name"), fcutil.StrOf(m["author"]), firstStr(m, "id", "book_id", "bookId"))
	}
}

func printBookDetail(res any) {
	data, _ := json.Marshal(res)
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		fmt.Println("(结果无法解析)")
		return
	}
	fmt.Println("书名:", firstStr(m, "title", "book_name"), "/ 作者:", fcutil.StrOf(m["author"]))
	fmt.Println("状态:", fcutil.StrOf(m["status"]), "/ 字数:", fcutil.StrOf(m["wordCount"]), "/ 分类:", fcutil.StrOf(m["category"]))
	fmt.Println("简介:", trunc(firstStr(m, "description", "abstract"), 80))
}

// firstStr 按顺序取第一个非空字符串字段，兼容整形前后的字段名。
func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := fcutil.StrOf(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func firstBookID(res any) string {
	data, _ := json.Marshal(res)
	var v any
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	arr, _ := v.([]any)
	if arr == nil {
		if m, ok := v.(map[string]any); ok {
			arr, _ = m["books"].([]any)
		}
	}
	if len(arr) == 0 {
		return ""
	}
	m, _ := arr[0].(map[string]any)
	if m == nil {
		return ""
	}
	for _, k := range []string{"id", "book_id", "bookId"} {
		if s := fcutil.StrOf(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func firstItemID(res any) string {
	data, _ := json.Marshal(res)
	var arr []map[string]any
	if json.Unmarshal(data, &arr) != nil || len(arr) == 0 {
		return ""
	}
	return fcutil.StrOf(arr[0]["id"])
}

// dump 打印结构，最多 n 字节。
func dump(v any, n int) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Println("(无法序列化)")
		return
	}
	if len(b) > n {
		fmt.Printf("%s\n…（共 %d 字节，已截断）\n", b[:n], len(b))
		return
	}
	fmt.Println(string(b))
}

// firstKey 从音色列表里取第一个 key。
func firstKey(v any) string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	m, _ := arr[0].(map[string]any)
	if m == nil {
		return ""
	}
	if s := fcutil.StrOf(m["key"]); s != "" {
		return s
	}
	return fcutil.StrOf(m["id"])
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
