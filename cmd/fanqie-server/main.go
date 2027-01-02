// fanqie-server 面向界面的本地服务：WebSocket 承载业务调用，可选托管前端静态文件。
//
// 协议（新行分隔不适用，走 WS 帧）：
//
//	请求  {"id":"1","method":"search","params":{"query":"剑来"}}
//	成功  {"id":"1","ok":true,"result":{...}}
//	失败  {"id":"1","ok":false,"error":{"message":"..."}}
//	推送  {"event":"hello","data":{...}}
//
// 安全：只绑回环地址；连接必须带 ?token=（启动时随机生成），
// 以免浏览器里任意网页 drive-by 调用本机服务。
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/singleflight"

	"fanqie-go/internal/appapi"
	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/service"
	"fanqie-go/internal/webapi"
)

// serverVersion 默认与 APP Ver 7.5.1 对齐，本机构建/直接 go build 即报告 7.5.1；
// 构建时仍可用 ldflags 覆盖：
//
//	go build -ldflags "-X main.serverVersion=7.5.1" ./cmd/fanqie-server
//
// CI 用 tag 名注入（v7.5.1 → 7.5.1），发版只需要打 tag。
var serverVersion = "7.5.1"

// methodFunc 是一个 WS 方法：入参为解好的 params，返回可直接 JSON 化的结果。
type methodFunc func(map[string]any) (any, error)

type gateway struct {
	svc     *service.Service
	methods map[string]methodFunc
	flight  singleflight.Group
	// token 是启动令牌，用于短剧 HTTP 接口的 token 变体鉴权。
	token string
	// remuxSource 仅用于测试注入 /drama-remux 的片源解析结果。
	remuxSource func(videoID, quality string, hevcNative bool) (webapi.DramaSource, error)
}

// handleHealthz 返回网关健康状态与当前版本号。
func (g *gateway) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, "{\"ok\":true,\"version\":%q,\"methods\":%d}\n", serverVersion, len(g.methods))
}

func newGateway() *gateway {
	svc := service.New()
	svc.SetDramaWarmHook(warmDramaStreamFirstBlock)
	g := &gateway{
		svc: svc,
		methods: map[string]methodFunc{
			"ping": func(map[string]any) (any, error) {
				return map[string]any{"pong": true, "time": time.Now().UTC().Format(time.RFC3339)}, nil
			},
			"search": func(p map[string]any) (any, error) {
				page := searchPageParam(p)
				searchType := service.NormalizeSearchType(pickS(p, "type", "searchType", "search_type", "tab"))
				v, err := svc.SearchTyped(pickS(p, "query"), page, searchType)
				if err != nil {
					return nil, err
				}
				out := normalizeSearchRPCResult(v, page)
				if _, ok := out["type"]; !ok {
					out["type"] = searchType
				}
				return out, nil
			},
			"bookDetail": func(p map[string]any) (any, error) {
				return svc.BookDetail(pickS(p, "book_id", "bookId"))
			},
			"chapters": func(p map[string]any) (any, error) {
				return svc.Chapters(pickS(p, "book_id", "bookId"), pickN(p, "offset"), pickN(p, "limit"))
			},
			"chapterContent": func(p map[string]any) (any, error) {
				return svc.ChapterContent(pickS(p, "item_id", "itemId"), pickS(p, "book_id", "bookId"))
			},
			"bookshelf": func(map[string]any) (any, error) {
				return svc.Bookshelf(), nil
			},
			"history": func(p map[string]any) (any, error) {
				v, err := svc.History()
				if err != nil {
					return nil, err
				}
				return v, nil
			},
			"audioTones": func(p map[string]any) (any, error) {
				return svc.AudioTones(pickS(p, "book_id", "bookId"))
			},
			"audioPlay": func(p map[string]any) (any, error) {
				return svc.AudioPlay(pickS(p, "item_id", "itemId"), pickS(p, "tone_id", "toneId"))
			},
			"audioTimeline": func(p map[string]any) (any, error) {
				return svc.AudioTimeline(pickS(p, "book_id", "bookId"), pickS(p, "item_id", "itemId"), pickS(p, "tone_id", "toneId"))
			},
			"audioNarration": func(p map[string]any) (any, error) {
				return svc.AudioNarration(pickS(p, "book_id", "bookId"), pickS(p, "item_id", "itemId"), pickS(p, "abook_id", "abookId"))
			},
			"commentStats": func(p map[string]any) (any, error) {
				return svc.CommentStats(pickS(p, "item_id", "itemId"))
			},
			"commentList": func(p map[string]any) (any, error) {
				return svc.CommentList(pickS(p, "item_id", "itemId"), pickS(p, "book_id", "bookId"), int64(pickN(p, "para_index", "paraIndex")), pickS(p, "cursor"), int64(pickN(p, "sort")))
			},
			"commentReplies": func(p map[string]any) (any, error) {
				return svc.CommentReplies(pickS(p, "comment_id", "commentId"), pickS(p, "cursor"))
			},
			"bookReviews": func(p map[string]any) (any, error) {
				return svc.BookReviews(
					pickS(p, "bookId", "book_id"), pickS(p, "sort"), pickS(p, "cursor"), int64(pickN(p, "count")),
				)
			},
			"bookReviewSummary": func(p map[string]any) (any, error) {
				return svc.BookReviewSummary(pickS(p, "bookId", "book_id"))
			},
			"commentAdd": func(p map[string]any) (any, error) {
				return svc.CommentAdd(pickS(p, "item_id", "itemId"), pickS(p, "book_id", "bookId"), int64(pickN(p, "para_index", "paraIndex")), pickS(p, "para_text", "paraText"), pickS(p, "text"))
			},
			"commentReply": func(p map[string]any) (any, error) {
				return svc.ReplyAdd(pickS(p, "item_id", "itemId"), pickS(p, "book_id", "bookId"), int64(pickN(p, "para_index", "paraIndex")),
					pickS(p, "para_text", "paraText"), pickS(p, "root_id", "rootId"), pickS(p, "to_user_id", "toUserId"), pickS(p, "text"), pickS(p, "to_reply_id", "toReplyId"))
			},
			"commentDigg": func(p map[string]any) (any, error) {
				return svc.CommentDigg(pickS(p, "book_id", "bookId"), pickS(p, "id"), pickB(p, "like"), pickB(p, "is_reply", "isReply"), int64(pickN(p, "service_id", "serviceId")))
			},
			"emojis": func(map[string]any) (any, error) {
				return svc.Emojis()
			},
			"categories": func(map[string]any) (any, error) {
				return svc.Categories()
			},
			"ranking": func(p map[string]any) (any, error) {
				return svc.Ranking(pickS(p, "rank_id", "rankId"), int64(pickN(p, "page")))
			},
			"recommend": func(map[string]any) (any, error) {
				return svc.Recommend()
			},
			"search_tab": func(p map[string]any) (any, error) {
				return svc.SearchTab(pickS(p, "query"), pickS(p, "tab"), int64(pickN(p, "offset")), int64(pickN(p, "count")), pickS(p, "passback"))
			},
			"author_profile": func(p map[string]any) (any, error) {
				return svc.AuthorProfile(pickS(p, "user_id", "userId"), int64(pickN(p, "offset")), int64(pickN(p, "count")))
			},
			"user_profile_tab": func(p map[string]any) (any, error) {
				return svc.UserProfileTab(pickS(p, "user_id", "userId"), pickS(p, "tab"), pickS(p, "cursor"), int64(pickN(p, "count")))
			},
			"audio_feed": func(p map[string]any) (any, error) {
				return svc.AudioFeed(int64(pickN(p, "offset")), pickS(p, "cell_id", "cellId"), pickS(p, "plan_id", "planId"), pickS(p, "session_id", "sessionId"), int64(pickN(p, "algo_type", "algoType")))
			},
		},
	}
	for name, fn := range nativeMethods(svc) {
		g.methods[name] = fn
	}
	for name, fn := range appStateHandlers() {
		g.methods[name] = fn
	}
	// 设置页：数据目录 / 缓存占用
	g.methods["appPaths"] = g.mGetAppPaths
	g.methods["cacheStats"] = g.mCacheStats
	g.methods["clearCache"] = g.mClearCache
	g.methods["cacheResources"] = g.mCacheResources
	g.methods["clearCacheEntries"] = g.mClearCacheEntries
	g.methods["migrateCacheLayout"] = g.mMigrateCacheLayout
	g.methods["setDataDir"] = g.mSetDataDir
	g.methods["deviceRegistration"] = g.mDeviceRegistration
	g.methods["renewDevice"] = g.mRenewDevice
	g.methods["updateDeviceProfile"] = g.mUpdateDeviceProfile
	g.methods["setDeviceIdentity"] = g.mSetDeviceIdentity
	// 短剧弹幕（复用评论列表接口）
	g.methods["dramaDanmaku"] = g.mDramaDanmaku
	return g
}

func (g *gateway) methodNames() []string {
	names := make([]string, 0, len(g.methods))
	for k := range g.methods {
		names = append(names, k)
	}
	return names
}

// ---- 报文 ----

type request struct {
	ID     string         `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type response struct {
	ID     string   `json:"id"`
	OK     bool     `json:"ok"`
	Result any      `json:"result,omitempty"`
	Error  *errInfo `json:"error,omitempty"`
}

type errInfo struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

type event struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "监听地址，建议只绑回环")
	staticDir := flag.String("static", "", "前端静态目录；非空则一并托管（SPA 回落 index.html）")
	dataDir := flag.String("data-dir", "", "数据目录；缺省取 FANQIE_DATA_DIR，再次取系统配置目录下的 fanqie-go")
	token := flag.String("token", "", "连接令牌；缺省随机生成")
	openBrowserFlag := flag.Bool("open", true, "启动后用系统浏览器打开页面；-open=false 关闭")
	flag.Parse()

	root := *dataDir
	if root == "" {
		root = os.Getenv("FANQIE_DATA_DIR")
	}
	if root == "" {
		// 设置页迁移过数据目录的话，优先用用户选过的那个
		if saved := fcutil.LoadDataDirChoice(); saved != "" {
			if st, err := os.Stat(saved); err == nil && st.IsDir() {
				root = saved
			}
		}
	}
	if root == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "无法确定数据目录: %v\n", err)
			os.Exit(1)
		}
		root = filepath.Join(cfg, "fanqie-go")
	}
	fcutil.InitRoot(root)
	migrateLegacyConfig(root)
	if err := fcutil.MigrateLayout(); err != nil {
		fmt.Fprintf(os.Stderr, "整理缓存目录时部分文件未完成：%v\n", err)
	}

	// 离线下载的章节不能被缓存淘汰清掉，先把保护名单接上再清理一次旧缓存
	chapters.SetProtectFn(offline.ProtectedIDs)
	chapters.Prune()
	go func() {
		// 长时间开着也不至于把磁盘撑满：每小时清一次，超出上限删最旧的
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			chapters.Prune()
		}
	}()

	tk := strings.TrimSpace(*token)
	if tk == "" {
		var err error
		if tk, err = randomToken(); err != nil {
			fmt.Fprintf(os.Stderr, "生成令牌失败: %v\n", err)
			os.Exit(1)
		}
	}
	tokenPath := filepath.Join(root, "ws-token.txt")
	if err := os.MkdirAll(root, 0o700); err == nil {
		if err := os.WriteFile(tokenPath, []byte(tk), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "写入 ws-token.txt 失败: %v\n", err)
		}
	}

	g := newGateway()
	g.token = tk
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", g.handleHealthz)
	mux.HandleFunc("/ws", g.handleWS(tk))
	// 离线漫画的图片：下载时按 md5 落在 <root>/offline/images/<md5>.img，
	// 这里按 md5 吐回去。文件名本身就是内容哈希，所以可以放心长缓存。
	mux.HandleFunc("/offline-img/", serveOfflineImage)
	mux.HandleFunc("/comic-img/", serveComicImage)
	// 评论头像/配图是 .heic（Chromium 不解码），按需转成 JPEG 再吐给 <img>
	mux.HandleFunc("/heic-img", serveHeicImage)
	// 封面转发缓存：/cover-img/<去签名地址的稳定 key>?src=<当前签名地址>。
	// 封面签名参数会轮换，前端直接用原始 URL 就等于每次换集都重新回源，
	// 这里按稳定 key 落盘，命中直发并带 immutable 长缓存。
	mux.HandleFunc("/cover-img/", serveCoverImage)
	// 听书音频：CDN 挑 TLS 指纹，前端直接播必被断，网关下载后转发（Range 透传）
	mux.HandleFunc("/audio/", g.handleAudioStream())
	// 听书准备进度：前端「正在准备音频…」时轮询，显示下载/解码真实百分比
	mux.HandleFunc("/audio-progress", g.handleAudioProgress())
	mux.HandleFunc("/audio-cache/stats", g.handleAudioCacheStats())
	mux.HandleFunc("/audio-cache/clear", g.handleAudioCacheClear(tk))
	// 短剧：HEVC/H.264 的 CENC 源按 Range 纯 Go 解密直出，VVC 无损标准化后落本地；
	// 成品落在 <root>/data/drama 下，第二次起直接发文件（支持 Range）。
	mux.HandleFunc("/drama-stream/", g.handleDramaStream())
	mux.HandleFunc("/drama-source/", g.handleDramaSource())
	mux.HandleFunc("/drama-cache/", g.handleDramaCacheUpload())
	// 纯 Go 无损重封装成 fMP4（init + 按时间窗口切 segment），供 MSE 播放。
	mux.HandleFunc("/drama-remux/", g.handleDramaRemux())
	// 短剧准备进度：下载/处理成品的实时百分比
	mux.HandleFunc("/drama-progress", g.handleDramaProgress())
	// 离线封面：下载离线时顺手把封面落盘，断网时详情页 / 书架指到这里，
	// 否则只会挂一个指向远程的白框。一本书一张，内容不会再变，长缓存。
	mux.HandleFunc("/offline-cover/", serveOfflineCover)
	// 前端来源：优先 -static 指定的目录（改前端时方便），否则用编进二进制的产物。
	var front fs.FS
	if *staticDir != "" {
		front = os.DirFS(*staticDir)
	} else if em, ok := embeddedFrontend(); ok {
		front = em
	}
	useEmbedded := *staticDir == ""
	if front != nil {
		// 前端是单页应用，运行时才知道令牌；页面里注入一段 boot 脚本，
		// 浏览器打开就不用再手工拼 ?token=。
		mux.Handle("/", spaHandler(front, tk))
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "二进制里没有前端产物；用 -static <目录> 指定，或只连接 /ws", http.StatusNotFound)
		})
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           withCrossOriginIsolation(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	pageURL := "http://" + *addr + "/"
	fmt.Fprintf(os.Stderr, "fanqie-server %s\n  页面: %s\n  WS:  ws://%s/ws?token=%s\n  数据: %s\n  令牌文件: %s\n",
		serverVersion, pageURL, *addr, tk, root, tokenPath)
	if *openBrowserFlag && front != nil {
		if useEmbedded {
			// 从任意目录双击也能用：数据落在用户目录，不依赖工作目录
			fmt.Fprintln(os.Stderr, "  前端: 已内置在二进制里")
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := openInBrowser(pageURL); err != nil {
				fmt.Fprintf(os.Stderr, "打不开浏览器（%v），请手动访问 %s\n", err, pageURL)
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "服务异常退出: %v\n", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr, "收到退出信号，正在关闭…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}
}

// migrateLegacyConfig 把旧数据根（以及默认用户数据根）里的小配置文件补到固定
// ConfigDir。只补缺失文件，不覆盖新配置；失败只记日志，不阻塞服务启动。
func migrateLegacyConfig(root string) {
	roots := []string{root}
	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		roots = append(roots, filepath.Join(cfg, "fanqie-go"))
	}
	seen := map[string]bool{}
	for _, legacyRoot := range roots {
		key := filepath.Clean(legacyRoot)
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := fcutil.MigrateLegacyConfig(legacyRoot); err != nil {
			fmt.Fprintf(os.Stderr, "迁移旧配置到 %s 失败: %v\n", fcutil.ConfigDir(), err)
		}
	}
}

// serveOfflineImage 吐离线漫画的本地图片：/offline-img/<md5>。
// md5 是图片内容的哈希，同一个 md5 永远对应同一张图，所以可以 immutable 长缓存。
//
// 落盘的是解密后的明文，按文件头猜 Content-Type（绝大多数是 JPEG，也有 PNG），
// 不再硬编码 image/jpeg——猜错会让浏览器解码失败，画面上就是一片空白。
func serveOfflineImage(w http.ResponseWriter, r *http.Request) {
	md5 := strings.TrimPrefix(r.URL.Path, "/offline-img/")
	if !chapters.ValidImageID(md5) {
		http.Error(w, "图片 id 不合法", http.StatusBadRequest)
		return
	}
	path := chapters.ImagePathOf(md5)
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "图片还没下载到本地", http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "读图片失败", http.StatusInternalServerError)
		return
	}
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	mime, ok := appapi.ImageMagic(head[:n])
	name := md5 + ".jpg"
	if !ok {
		// 老版本留下的密文：先解出来再吐，不逼用户重下。
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			if plain, derr := appapi.DecryptComicImage(r.URL.Query().Get("k"), readAllLimit(f, 32<<20)); derr == nil {
				if m, ok2 := appapi.ImageMagic(plain); ok2 {
					w.Header().Set("Content-Type", m)
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					_, _ = w.Write(plain)
					return
				}
			}
		}
		http.Error(w, "本地图片损坏，请重新下载离线", http.StatusUnprocessableEntity)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err == nil {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.ServeContent(w, r, name, st.ModTime(), f)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// serveComicImage 漫画图统一出口：/comic-img/<md5>。
//
// 番茄自有漫画的图是 AES-256-GCM 密文，原始 CDN 地址直接丢给 <img> 只会得到一张
// 空白（用户报的"图片无法显示"就是这个）。这里负责：本地有明文就直发；
// 没有就用章节详情时记下的侧车（地址 + 章级密钥）回源、解密、落盘，再发。
func serveComicImage(w http.ResponseWriter, r *http.Request) {
	md5 := strings.TrimPrefix(r.URL.Path, "/comic-img/")
	if !chapters.ValidImageID(md5) {
		http.Error(w, "图片 id 不合法", http.StatusBadRequest)
		return
	}
	if _, ok := chapters.LoadImageSource(md5); !ok && !chapters.ImageLocal(md5) {
		http.Error(w, "还没有这张图的信息，请重新打开这一话", http.StatusNotFound)
		return
	}
	path := chapters.ImagePathOf(md5)
	if !chapters.ImageLocal(md5) {
		// 回源：地址带签名会过期，但刚打开章节时记下的那份还有效
		src, ok := chapters.LoadImageSource(md5)
		if !ok {
			http.Error(w, "图片地址已过期，请重新打开这一话", http.StatusNotFound)
			return
		}
		body, ferr := chapters.FetchImage(appapi.ComicImage{
			MD5:        md5,
			URL:        src.URL,
			OriginURL:  src.OriginURL,
			EncryptKey: src.EncryptKey,
		})
		if ferr != nil {
			http.Error(w, "图片取回失败："+ferr.Error(), http.StatusBadGateway)
			return
		}
		if err := chapters.SaveImage(md5, body); err == nil {
			writeImageFile(w, r, path, md5, true)
			return
		}
		writeImageBytes(w, body, md5)
		return
	}
	writeImageFile(w, r, path, md5, false)
}

// writeImageFile 把一个本地图片文件按真实类型吐出去
func writeImageFile(w http.ResponseWriter, r *http.Request, path, md5 string, noCache bool) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "读图片失败", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "读图片失败", http.StatusInternalServerError)
		return
	}
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "读图片失败", http.StatusInternalServerError)
		return
	}
	if mime, ok := appapi.ImageMagic(head[:n]); ok {
		w.Header().Set("Content-Type", mime)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if noCache {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, md5+".img", st.ModTime(), f)
}

// writeImageBytes 手上只有字节（刚下回来还没落盘成功）时直接写
func writeImageBytes(w http.ResponseWriter, body []byte, md5 string) {
	mime, ok := appapi.ImageMagic(body)
	if !ok {
		http.Error(w, "图片解码失败", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// readAllLimit 读文件到上限（给就地解密老密文用）
func readAllLimit(f *os.File, limit int64) []byte {
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil
	}
	return b
}

// serveOfflineCover 吐离线时存下的封面。<bookId>.img 就是一张图，一本书一张，
// 内容不会变，所以可以放心长缓存——断网时详情页和书架都靠它。
func serveOfflineCover(w http.ResponseWriter, r *http.Request) {
	bookID := strings.TrimPrefix(r.URL.Path, "/offline-cover/")
	// 书名目录是纯数字 id，挡掉带分隔符的路径，避免 ../ 逃出目录
	if bookID == "" || strings.ContainsAny(bookID, "/\\.") {
		http.Error(w, "书籍 id 不合法", http.StatusBadRequest)
		return
	}
	if !offline.CoverLocal(bookID) {
		http.Error(w, "这本书没有离线封面", http.StatusNotFound)
		return
	}
	writeImageFile(w, r, offline.CoverFile(bookID), bookID, false)
}

// handleWS 接受连接并在单条连接上并发处理请求。
func (g *gateway) handleWS(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requestTokenValid(r, token) {
			http.Error(w, "token 无效", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			// 令牌已挡住未授权方；此处放开 Origin 以兼容 tauri:// 等非 http 来源
			InsecureSkipVerify: true,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "WS 握手失败: %v\n", err)
			return
		}
		defer c.CloseNow()
		// 字体等单条消息可能很大（大字库 base64 可达数十 MB），上限放到 64MB
		c.SetReadLimit(64 << 20)

		// 不用 r.Context()：连接被接管后该 ctx 可能被取消
		ctx := context.Background()
		var writeMu sync.Mutex
		send := func(v any) error {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			return c.Write(ctx, websocket.MessageText, b)
		}

		if err := send(event{Event: "hello", Data: map[string]any{
			"version": serverVersion,
			"methods": g.methodNames(),
		}}); err != nil {
			fmt.Fprintf(os.Stderr, "发送 hello 事件失败: %v\n", err)
		}

		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			go g.dispatch(ctx, data, send)
		}
	}
}

const fanqieTokenHeader = "X-Fanqie-Token"

func requestTokenValid(r *http.Request, token string) bool {
	if token == "" {
		return false
	}
	got := strings.TrimSpace(r.URL.Query().Get("token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get(fanqieTokenHeader))
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func sameOriginHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return strings.EqualFold(u.Host, strings.TrimSpace(host))
}

// dramaHTTPAllowed 是短剧媒体/缓存 HTTP 接口的两层防护（token + 同源浏览请求）。
// 鉴权矩阵：
//   - Origin 跨源（host 与 r.Host 不一致）→ 拒（403）
//   - Sec-Fetch-Site: cross-site → 拒（403），即使带了 token 也拒
//   - 带有效 token（?token= 或 X-Fanqie-Token）→ 放
//   - 同源 Origin（host == r.Host）→ 放（同源 fetch/XHR）
//   - 无 Origin 且 Sec-Fetch-Site 为空 / same-origin / none → 放
//     （浏览器 <video>/顶层导航与本地 curl/工具兼容）
//   - 无 Origin 且 Sec-Fetch-Site: same-site（如本机其他端口页面）→ 无 token 拒
func (g *gateway) dramaHTTPAllowed(r *http.Request) bool {
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "cross-site" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !sameOriginHost(origin, r.Host) {
		return false
	}
	if g.token != "" && requestTokenValid(r, g.token) {
		return true
	}
	if origin != "" {
		return true // 同源 Origin
	}
	switch site {
	case "", "same-origin", "none":
		return true
	default:
		return false
	}
}

// denyDramaCrossSite 校验当前请求是否允许访问短剧媒体/进度接口；不允许时已写入 403。
func (g *gateway) denyDramaCrossSite(w http.ResponseWriter, r *http.Request) bool {
	if g.dramaHTTPAllowed(r) {
		return false
	}
	http.Error(w, "跨站请求被拒绝", http.StatusForbidden)
	return true
}

func (g *gateway) dispatch(ctx context.Context, raw []byte, send func(any) error) {
	req, err := decodeRequest(raw)
	if err != nil {
		if err := send(response{OK: false, Error: &errInfo{Message: "报文解析失败: " + err.Error()}}); err != nil {
			fmt.Fprintf(os.Stderr, "发送解析失败响应失败: %v\n", err)
		}
		return
	}
	fn, ok := g.methods[req.Method]
	if !ok {
		if err := send(response{ID: req.ID, OK: false, Error: &errInfo{Message: "未知方法: " + req.Method}}); err != nil {
			fmt.Fprintf(os.Stderr, "发送未知方法响应失败: %v\n", err)
		}
		return
	}
	res, err := g.invoke(req.Method, req.Params, fn)
	if err != nil {
		if err := send(response{ID: req.ID, OK: false, Error: &errInfo{Message: err.Error(), Code: service.ErrorCode(err)}}); err != nil {
			fmt.Fprintf(os.Stderr, "发送执行出错响应失败: %v\n", err)
		}
		return
	}
	if err := send(response{ID: req.ID, OK: true, Result: res}); err != nil {
		fmt.Fprintf(os.Stderr, "发送执行成功响应失败: %v\n", err)
	}
}

var coalesceReadMethods = map[string]struct{}{
	"search": {}, "searchTab": {}, "authorProfile": {}, "userProfileTab": {}, "userCreation": {}, "userDiscussion": {}, "audioFeed": {},
	"bookDetail": {}, "chapters": {}, "chapterContent": {},
	"categories": {}, "ranking": {}, "recommend": {}, "rankBoards": {}, "rankBoard": {},
	"commentStats": {}, "commentList": {}, "commentReplies": {}, "commentEmojis": {}, "emojis": {},
	"bookReviews": {}, "bookReviewSummary": {}, "bookReviewReplies": {},
	"userProfile": {}, "userBookshelf": {}, "userReviews": {},
	"circleSync": {}, "communitySearch": {}, "communityHotSearch": {}, "communityTopicSearch": {}, "postCommentList": {}, "postCommentReplies": {},
	"audioTones": {}, "audioOrigin": {}, "audioTimepoints": {}, "narrationCatalog": {},
	"narrationScript": {}, "narrationCues": {}, "narrationEpisodeLocation": {},
	"dramaTimePoint": {}, "dramaProbe": {}, "dramaProbeBatch": {}, "dramaPlay": {}, "dramaCommentFeed": {}, "dramaReplyFeed": {},
	"history": {}, "getCloudShelf": {}, "getBookshelf": {}, "getShelfGroups": {},
	"getBookmarks": {}, "getSettings": {}, "appPaths": {}, "cacheStats": {}, "cacheResources": {},
	"checkUpdate": {}, "appVersion": {}, "devicePool": {},
}

func (g *gateway) invoke(method string, params map[string]any, fn methodFunc) (any, error) {
	if _, ok := coalesceReadMethods[method]; !ok {
		return fn(params)
	}
	keyBytes, err := json.Marshal(params)
	if err != nil {
		return fn(params)
	}
	value, err, _ := g.flight.Do(method+"\x00"+string(keyBytes), func() (any, error) {
		return fn(params)
	})
	return value, err
}

func decodeRequest(raw []byte) (request, error) {
	var req request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return req, err
	}
	if strings.TrimSpace(req.Method) == "" {
		return req, errors.New("method 不能为空")
	}
	return req, nil
}

// ---- 辅助 ----

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func str(p map[string]any, k string) string {
	if s, ok := p[k].(string); ok {
		return s
	}
	return ""
}

func num(p map[string]any, k string) int {
	switch v := p[k].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return 0
}

// truthy 取布尔参数，兼容 true / 1 / "1" / "true" 几种前端写法。
func truthy(p map[string]any, k string) bool {
	switch v := p[k].(type) {
	case bool:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n != 0
	case float64:
		return v != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "1" || s == "true" || s == "yes"
	}
	return false
}

// withCrossOriginIsolation 为页面和静态资源统一加上跨源隔离响应头，
// 让浏览器开启 SharedArrayBuffer，供 bvc2 WASM 多线程转码使用。
func withCrossOriginIsolation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Embedder-Policy", "credentialless")
		next.ServeHTTP(w, r)
	})
}

// spaHandler 托管前端文件（磁盘目录或编进二进制的产物都行），
// 找不到实体文件时回落到 index.html（前端路由用）。
// 返回首页时把网关地址与令牌注入 boot 脚本，前端据此直接连 WS。
func spaHandler(front fs.FS, token string) http.Handler {
	files := http.FileServer(http.FS(front))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		// 首页不走文件服务器，否则注入不了 window.__FANQIE_WS__，前端连不上 WS
		if name == "index.html" {
			serveIndex(w, r, front, token)
			return
		}
		if st, err := fs.Stat(front, name); err == nil && !st.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		serveIndex(w, r, front, token)
	})
}

// serveIndex 读取 index.html，在 </head> 前插一段 window.__FANQIE_WS__，
// 让前端知道令牌；注入失败就退回原样发送，保证页面一定能打开。
func serveIndex(w http.ResponseWriter, r *http.Request, front fs.FS, token string) {
	raw, err := fs.ReadFile(front, "index.html")
	if err != nil {
		http.Error(w, "找不到前端页面；确认 -static 指向 vite build 出来的 dist", http.StatusNotFound)
		return
	}
	boot, err := json.Marshal(map[string]string{"token": token, "path": "/ws"})
	if err != nil {
		boot = []byte("{}")
	}
	script := "<script>window.__FANQIE_WS__=" + string(boot) + ";</script>"
	page := string(raw)
	if i := strings.Index(page, "</head>"); i >= 0 {
		page = page[:i] + script + page[i:]
	} else {
		page = script + page
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, page)
}

// openInBrowser 用系统默认浏览器打开本地页面：三个平台各自的启动方式。
func openInBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
