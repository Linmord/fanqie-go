package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

func main() {
	root := os.Getenv("FANQIE_DATA_DIR")
	if root == "" {
		root = `D:\fanqie_data`
	}
	fcutil.InitRoot(root)
	outDir := os.Getenv("APIMINE_OUT")
	if outDir == "" {
		outDir = ".apimine"
	}
	_ = os.MkdirAll(outDir, 0o755)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: apimine series|play|feed|get ...")
		os.Exit(2)
	}
	api := appapi.New()
	cookie := account.GetCookieHeader()
	var (
		raw string
		err error
	)
	switch os.Args[1] {
	case "full":
		v, ferr := webapi.GetDramaPlay(api, os.Args[2], "", cookie)
		if ferr != nil {
			err = ferr
			break
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		raw = string(b)
	case "series":
		raw, err = api.VideoSeries(os.Args[2], "", cookie)
	case "seriesv2":
		ct := 1
		if len(os.Args) > 3 {
			ct, _ = strconv.Atoi(os.Args[3])
		}
		raw, err = api.VideoSeriesV2Host(os.Args[2], "", ct, os.Getenv("APIMINE_HOST"), cookie)
	case "play":
		raw, err = api.VideoPlay(os.Args[2], cookie)
	case "playv2":
		all := len(os.Args) > 3 && os.Args[3] == "all"
		raw, err = api.VideoPlayV2Host(os.Args[2], 1004, all, os.Getenv("APIMINE_HOST"), cookie)
	case "comments":
		count := 20
		channel := 34
		if len(os.Args) > 3 {
			count, _ = strconv.Atoi(os.Args[3])
		}
		if len(os.Args) > 4 {
			channel, _ = strconv.Atoi(os.Args[4])
		}
		cursor := ""
		if len(os.Args) > 5 {
			cursor = os.Args[5]
		}
		raw, err = api.DramaCommentsJSON(os.Args[2], count, channel, cursor, cookie)
	case "commentsflat":
		v, ferr := api.DramaComments(os.Args[2], 20, 34, "", cookie)
		if ferr != nil {
			err = ferr
			break
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		raw = string(b)
	case "feed":
		idx, _ := strconv.Atoi(os.Args[2])
		raw, err = api.DramaFeed(idx, 0, cookie)
	case "danmaku":
		var start int64
		var dur int64 = 100000
		if len(os.Args) > 4 {
			start, _ = strconv.ParseInt(os.Args[4], 10, 64)
		}
		if len(os.Args) > 5 {
			dur, _ = strconv.ParseInt(os.Args[5], 10, 64)
		}
		cur := ""
		if len(os.Args) > 6 {
			cur = os.Args[6]
		}
		v, ferr := api.DramaDanmaku(os.Args[2], os.Args[3], start, dur, cur, cookie)
		if ferr != nil {
			err = ferr
			break
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		raw = string(b)
	case "rawcomment":
		src, _ := strconv.Atoi(os.Args[3])
		ct, _ := strconv.Atoi(os.Args[4])
		gt, _ := strconv.Atoi(os.Args[5])
		ch, _ := strconv.Atoi(os.Args[6])
		cnt, _ := strconv.Atoi(os.Args[7])
		cur := ""
		if len(os.Args) > 8 {
			cur = os.Args[8]
		}
		raw, err = api.RawComments(os.Args[2], src, ct, gt, ch, cnt, cur, cookie)
	case "reply":
		src, _ := strconv.Atoi(os.Args[4])
		ct, _ := strconv.Atoi(os.Args[5])
		gt, _ := strconv.Atoi(os.Args[6])
		ch, _ := strconv.Atoi(os.Args[7])
		cnt, _ := strconv.Atoi(os.Args[8])
		raw, err = api.RawReplies(os.Args[2], os.Args[3], src, ct, gt, ch, cnt, "", cookie)
	case "gethost":
		extra := [][2]string{}
		for _, arg := range os.Args[4:] {
			k, v, ok := strings.Cut(arg, "=")
			if ok {
				extra = append(extra, [2]string{k, v})
			}
		}
		raw, err = api.GetAPPBase(os.Args[2], os.Args[3], extra, cookie)
	case "get":
		extra := [][2]string{}
		for _, arg := range os.Args[3:] {
			k, v, ok := strings.Cut(arg, "=")
			if ok {
				extra = append(extra, [2]string{k, v})
			}
		}
		raw, err = api.CellChange(os.Args[2], extra, cookie)
	case "post":
		raw, err = api.PostAPPBase(os.Getenv("APIMINE_HOST"), os.Args[2], nil, []byte(os.Args[3]), cookie)
	default:
		err = fmt.Errorf("unknown mode %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	name := strings.Join(os.Args[1:], "_")
	name = strings.NewReplacer("/", "_", "\\", "_", "=", "-", ":", "_",
		`"`, "", "{", "", "}", "", ",", "_", " ", "").Replace(name)
	path := filepath.Join(outDir, name+".json")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		panic(err)
	}
	v, err := fcutil.DecodeJSON([]byte(raw))
	if err != nil {
		panic(err)
	}
	fmt.Printf("saved %s (%d bytes)\n", path, len(raw))
	printNode("$", v, 0)
}

func printNode(path string, v any, depth int) {
	if depth > 8 {
		return
	}
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			printNode(path+"."+k, t[k], depth+1)
		}
	case []any:
		fmt.Printf("%s []%d\n", path, len(t))
		for i, item := range t {
			if i >= 3 {
				fmt.Printf("%s[%d...] ...\n", path, i)
				break
			}
			printNode(fmt.Sprintf("%s[%d]", path, i), item, depth+1)
		}
	default:
		s := fcutil.StrOf(v)
		if strings.Contains(strings.ToLower(path), "url") || strings.Contains(strings.ToLower(path), "cookie") || strings.Contains(strings.ToLower(path), "token") {
			s = redactURL(s)
		}
		if len([]rune(s)) > 120 {
			s = string([]rune(s)[:120]) + "..."
		}
		fmt.Printf("%s = %s\n", path, s)
	}
}

func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" {
		return s
	}
	for _, key := range []string{"x-expires", "x-signature", "lk3s", "sign", "token", "auth_key"} {
		q := u.Query()
		if q.Has(key) {
			q.Set(key, "***")
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}
