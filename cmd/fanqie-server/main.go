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
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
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

	"fanqie-go/internal/chapters"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/offline"
	"fanqie-go/internal/service"
)

const serverVersion = "1.2.3"

// methodFunc 是一个 WS 方法：入参为解好的 params，返回可直接 JSON 化的结果。
type methodFunc func(map[string]any) (any, error)

type gateway struct {
	svc     *service.Service
	methods map[string]methodFunc
}

func newGateway() *gateway {
	svc := service.New()
	g := &gateway{
		svc: svc,
		methods: map[string]methodFunc{
			"ping": func(map[string]any) (any, error) {
				return map[string]any{"pong": true, "time": time.Now().UTC().Format(time.RFC3339)}, nil
			},
			"search": func(p map[string]any) (any, error) {
				return svc.Search(pickS(p, "query"))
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
		},
	}
	for name, fn := range nativeMethods(svc) {
		g.methods[name] = fn
	}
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
		cfg, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "无法确定数据目录: %v\n", err)
			os.Exit(1)
		}
		root = filepath.Join(cfg, "fanqie-go")
	}
	fcutil.InitRoot(root)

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
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, "{\"ok\":true,\"version\":%q,\"methods\":%d}\n", serverVersion, len(g.methods))
	})
	mux.HandleFunc("/ws", g.handleWS(tk))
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
		Handler:           mux,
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

// handleWS 接受连接并在单条连接上并发处理请求。
func (g *gateway) handleWS(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != token {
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
		c.SetReadLimit(1 << 20)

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
	res, err := fn(req.Params)
	if err != nil {
		if err := send(response{ID: req.ID, OK: false, Error: &errInfo{Message: err.Error()}}); err != nil {
			fmt.Fprintf(os.Stderr, "发送执行出错响应失败: %v\n", err)
		}
		return
	}
	if err := send(response{ID: req.ID, OK: true, Result: res}); err != nil {
		fmt.Fprintf(os.Stderr, "发送执行成功响应失败: %v\n", err)
	}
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
