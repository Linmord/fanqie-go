# fanqie-go

番茄小说接口层的 Go 实现：加密签名、设备注册、正文解密、网页端接口、账号与本地存储。
逐函数移植自 [fanqie-desktop](https://github.com/MoYiC6/fanqie-desktop) 的 Rust 后端，默认值、控制流与重试语义与原实现保持一致。

## 结构

```
internal/fcrypto    签名与加密（SM3 / Simon-4-72 / SPECK-64 / AES-CBC / TTEncrypt）
internal/fcutil     HTTP 链式请求、JS 松散 JSON 语义、路径管理
internal/appapi     App 接口：设备注册 → 密钥交换 → 签名请求 → 正文解密
internal/webapi     网页端接口：详情、目录、分类、排行、字体混淆解码
internal/chapters   章节内存 + 磁盘缓存与预取
internal/account    扫码登录、云端书架
internal/store      书架 / 设置 / 书签的本地 JSON 存储
internal/service    业务门面：MCP 与 WebSocket 两条适配层共用
internal/mcpclient  最小 MCP 客户端封装（把 server 当子进程拉起）
cmd/fanqie-mcp      MCP server（stdio）
cmd/fanqie-server   面向界面的本地服务（WebSocket + 可选静态托管）
cmd/fanqie-reader   阅读器（MyGo 原生 UI 桌面程序）
cmd/fanqie-dev      MCP 测试台（MyGo 原生 UI 桌面程序）
cmd/fanqie-smoke    真接口冒烟验证工具
```

业务逻辑全在 `internal/`，两个 `cmd` 只是协议适配层——加一个能力只写一次逻辑。

## 构建与验证

```bash
go build ./...                                      # 全部
go test ./internal/... ./cmd/... -count=1           # 单元测试
FANQIE_LIVE=1 go test ./cmd/fanqie-server/ -run TestLiveSearch -v   # 真网络用例
```

> go.mod 要求 Go 1.25（MCP 官方 SDK 的下限）。本机 Go 较旧时 `GOTOOLCHAIN=auto`（默认）会自动下载所需工具链，首次构建需联网。

## MCP server

```bash
./bin/fanqie-mcp.exe -data-dir "D:\\data\\fanqie"
```

- 传输：stdio；stdout 只走 JSON-RPC 帧，日志全部写 stderr
- 数据目录：`-data-dir` > `FANQIE_DATA_DIR` > 系统配置目录下的 `fanqie-go`
- 调试：`FANQIE_MCP_DEBUG=1` 把双向 JSON-RPC 帧打到 stderr

| 工具 | 参数 | 说明 |
|---|---|---|
| `search_books` | `query` | 搜索，返回 book_id |
| `get_book_detail` | `book_id` | 书籍详情 |
| `get_chapters` | `book_id`, `offset`, `limit` | 目录，默认 100 章，长书翻页 |
| `get_chapter_content` | `item_id`, `book_id` | 正文解密 + 分段（paragraphs / para_idx） |
| `get_bookshelf` | 无 | 本地书架 |
| `get_audio_tones` | `book_id` | 听书音色 |

**所有工具都不返回 Cookie、设备密钥等凭据。**

客户端配置（Claude Desktop / 同类）：

```json
{
  "mcpServers": {
    "fanqie": {
      "command": "D:\\AI work\\_repos\\fanqie-go\\bin\\fanqie-mcp.exe",
      "args": ["-data-dir", "D:\\data\\fanqie"]
    }
  }
}
```

## 阅读器（MyGo 原生 UI）

```bash
./bin/fanqie-reader.exe
```

搜索 → 打开书 → 目录 → 阅读，字号可调，读到第几章会记进书架，下次接着读。
它直接 import `internal/service`，**和 MCP、WebSocket 共用同一份业务实现**，不经过任何 IPC。

| 参数 | 说明 |
|---|---|
| `-book <book_id>` | 启动后直接打开这本书 |
| `-chapter <n>` | 目录加载后自动打开第 n 章（从 0 开始） |
| `-login` | 启动后直接进扫码登录页 |
| `-width` / `-height` | 窗口尺寸，默认 1400×860 |
| `-data-dir` | 数据目录 |

**登录**：点「登录」出二维码，用番茄 App 扫码，程序每 2 秒轮询一次状态（等待扫码 / 已扫码待确认 / 成功 / 过期），成功后登录态存本地 `data/account.json`，下次启动自动恢复。

登录态会带到签名请求的 Cookie 上——付费章节需要它才放行。

## MCP 测试台（MyGo 原生 UI）

不用命令行也能试 MCP：这个桌面程序把 `fanqie-mcp` 当子进程拉起，点按钮就能调工具。

```bash
./bin/fanqie-dev.exe
```

- 左上是状态栏；中间是工具按钮，点一下选中，参数框自动按 schema 填好必填项；改 JSON 后点「调用」看结果。
- `-method` / `-params` 可以在启动时自动调用一次，便于脚本化验证：

```bash
./bin/fanqie-dev.exe -method search_books -params '{"query":"剑来"}'
```

| 参数 | 说明 |
|---|---|
| `-method` | 启动后自动调用的工具名 |
| `-params` | 自动调用时使用的参数 JSON |
| `-width` / `-height` | 窗口尺寸，默认 1400×900 |
| `FANQIE_MCP_BIN` | MCP server 路径；缺省取同目录下的 `fanqie-mcp.exe` |

> **高 DPI 提醒**：150% 缩放下控件整体放大约 1.5 倍，窗口小于 1300 宽时工具按钮会排不下，用 `-width` 调大即可。

它是纯 Go 原生 UI（MyGo 直接绘制，无 webview、无 cgo），所以整个测试台只有一个 21 MB 的可执行文件。

## WebSocket 服务（给界面用）

```bash
./bin/fanqie-server.exe -addr 127.0.0.1:8787
```

启动后打印完整连接地址（含令牌）。令牌缺省随机生成，同时写入 `<数据目录>/ws-token.txt`；
连接必须带 `?token=`，否则 401——避免浏览器里任意网页 drive-by 调用本机服务。

| 参数 | 说明 |
|---|---|
| `-addr` | 监听地址，建议只绑回环（默认 `127.0.0.1:8787`） |
| `-static` | 前端静态目录；给了就一并托管，找不到文件回落 `index.html` |
| `-token` | 固定令牌；缺省随机 |
| `-data-dir` | 数据目录，同 MCP |

另有 `GET /healthz` 返回版本与方法数。

### 报文格式

```jsonc
// 请求
{"id":"1","method":"chapters","params":{"book_id":"742...","offset":0,"limit":100}}
// 成功
{"id":"1","ok":true,"result":{"total":582,"offset":0,"count":100,"chapters":[...]}}
// 失败（连接不断开）
{"id":"1","ok":false,"error":{"message":"book_id 不能为空"}}
// 连接建立时服务端主动推送
{"event":"hello","data":{"version":"0.1.0","methods":["ping","search",...]}}
```

方法共 21 个，覆盖原 Rust 前端的全部能力：

| 组 | 方法 |
|---|---|
| 基础 | `ping` `search` `bookDetail` `chapters` `chapterContent` |
| 书架与历史 | `bookshelf`（本地） `history`（云端阅读历史：`/api/reader/book/progress` 最多 200 条 + 云书架补漏，按最近阅读倒序，含未加入书架的书） |
| 听书 | `audioTones` `audioPlay` `audioTimeline` `audioNarration` |
| 段评 | `commentStats` `commentList` `commentReplies` `commentAdd` `commentReply` `commentDigg` `emojis` |
| 书城 | `categories` `ranking` `recommend` |

写操作（`commentAdd` / `commentReply` / `commentDigg`）没有登录态会直接返回「请先登录番茄账号」，不会静默失败。
`TestMethodRegistryCoverage` 守住这个清单：少一个方法测试就红，新增方法时同步更新它。

### 平替 fanqie-desktop 前端

除了上面这套 snake_case 方法，网关还额外注册了 40 个 camelCase 方法（`cmd/fanqie-server/native.go`），
名字和参数与 `fanqie-desktop/src/services/native.ts` 的 Tauri 命令一一对应，
返回形状也按前端需要的整形（`chapters` 回裸数组、`chapterContent` 回 `{content,fontCss,paraIdx}`、
`search` 回 `{books,total,hasMore}`、`getCloudShelf` 回按最近阅读倒序的 `BookshelfItem[]` 并补全作者）。

因此可以不装 Tauri 直接用浏览器跑桌面版界面：

```bash
cd ../fanqie-desktop && npm install --include=dev && ./node_modules/.bin/vite build
./bin/fanqie-server.exe -static ../fanqie-desktop/dist -data-dir ./runtime
# 打开终端打印的 http://127.0.0.1:8787/
```

托管时 `serveIndex` 会把 `window.__FANQIE_WS__ = {token, path}` 注入 `index.html`，
前端 `src/services/ws.ts` 拿到就直接连本机网关，不用手动填令牌。
纯桌面能力（摸鱼小窗拖拽、老板键、窗口全屏）在网页里由浏览器 API 兜底，行为一致但不依赖 Tauri。
请求在同一连接上并发处理，响应按 `id` 对应，不保证顺序。

书籍对象在 App 与网页两条路径上键名一致：
`id` / `title` / `author` / `cover` / `description` / `category` / `wordCount` / `status` / `latestChapter`。

## 冒烟验证

```bash
./bin/fanqie-smoke.exe flow 剑来
```

对真实服务器跑「App 搜索 → 章节目录 → 正文解密 → 分段解析」全链路。
分步：`websearch` / `appsearch` / `detail <book_id>` / `content <item_id>`。

## 阅读历史的数据源

番茄 App 里「历史」看的不是书架，是一条独立的接口：

- `GET https://fanqienovel.com/api/reader/book/progress` —— 只认 Cookie，返回
  `{book_id, index, item_id, read_progress, read_timestamp}`，**服务端固定 200 条**，
  `limit/offset/page/cursor` 等参数全部无效（试过十几种写法，都返回 200 条）。
  实测 200 条里有 169 本不在书架里——这就是「App 有历史、云书架没有」的原因。
- `POST /api/bookshelf/multidetail` —— 前面那条只给 id 和章节，书名/封面/简介/连载状态
  要靠它补；**对不在书架的书同样有效**，一次最多 50 本。
- 云书架接口 `/reading/bookapi/bookshelf/info` 只包含加入书架的书，用来给历史补漏
  （更早读过、已经滑出 200 条窗口的书）。

所以 `history()` 的返回是「progress ∪ 云书架」按 `updatedAt` 倒序，形状与 `getCloudShelf()`
一致，前端可以直接复用书架卡片。作者字段这两个接口都不给，网关按需再查一次详情。

### 「书封页」那些书

番茄 App 的历史页里，只点开过封面、还没进正文的书，章节行显示的是「书封页」而不是章名。
这类记录**只存在于云书架**（有 `book_type=0` 的条目、`last_operate_time == add_shelf_time`），
`/api/reader/book/progress` 里没有它们；我们另外穷举了 webapi 与 App 域上四十多条
`history / recent / click / visit / browse_history` 一类路径，全部 404，没有别的口子。

因此 `history()` 的云书架补漏**不再要求 `lastReadChapterId` 非空**：没读过正文的书也会返回，
`lastReadChapterId` 为空字符串，前端按「书封页」渲染并让点击落到书籍详情页。代价是
这类条目拿不到阅读时间，`updatedAt` 只能退回加入书架时间。

## 已知限制

- **网页端搜索已失效**：fanqienovel.com 的 `searchBookList` 现在返回 null（不再服务端渲染），原 Rust 实现同样搜不到。因此搜索优先走 App 接口，网页端仅作兜底。
- 付费章节需账号 cookie 才能取正文，本库不内置任何账号凭据。
- 用管道喂 MCP server 时 stdin 一 EOF 连接立即关闭，请求来不及派发；测试脚本要让 stdin 多保持一会儿。
