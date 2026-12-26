# fanqie-go

番茄小说接口层的 Go 实现：加密签名、设备注册、正文解密、网页端接口、账号与本地存储。
逐函数移植自 [fanqie-desktop](https://github.com/MoYiC6/fanqie-desktop) 的 Rust 后端，默认值、控制流与重试语义与原实现保持一致。

## 下载

[Releases](https://github.com/Linmord/fanqie-desktop-enhanced/releases) 里每个平台一个文件，前端已经内嵌在里面，双击就能跑：

| 平台 | 文件 | 说明 |
|---|---|---|
| Windows x64 | `fanqie-desktop-<版本>-windows-amd64.exe` | 桌面版，双击就开窗口（WebView2） |
| Windows x64（服务端） | `fanqie-server-<版本>-windows-amd64.exe` | 只跑服务，用浏览器开界面 |
| Windows arm64 | `fanqie-server-<版本>-windows-arm64.exe` |
| macOS Intel / Apple Silicon | `fanqie-desktop-<版本>-darwin-amd64` / `-arm64` | 桌面版 |
| Linux x86_64 / arm64 | `fanqie-server-<版本>-linux-amd64` / `-arm64` | 服务端（需系统 WebKit 时用桌面版） |

启动后会自己叫起系统默认浏览器打开 <http://127.0.0.1:8787>，不需要装 Node，也不需要 `static/` 目录。
数据（登录态、离线章节）默认存在系统配置目录下的 `fanqie-go/data`，用 `-data-dir ./data` 可以改成绿色版（数据落在程序旁边）。

> macOS / Linux 拿到文件后需要 `chmod +x`。用到的开关：`-addr` 换端口、`-open=false` 不自动开浏览器、`-token` 固定 WS 令牌。

本仓库是私有源码库：对外只发布二进制，下载与更新说明见 [fanqie-desktop-enhanced 的 Releases](https://github.com/Linmord/fanqie-desktop-enhanced/releases)。

## 桌面版（单文件 fanqie-desktop.exe）

`cmd/fanqie-app` 是一个很薄的壳：内嵌服务端可执行文件与前端，启动时释放到缓存目录、
挑一个空闲端口、生成一次性令牌、把服务端拉起来，然后用系统 WebView 开窗口——
Windows 走 WebView2，macOS 走 WebKit，单文件 16 MB 左右，不依赖 Node，也不打包 Chromium。

- 不需要改服务端：壳只传 `-addr` / `-token` / `-open=false` 三个现成开关。
- 关窗即退出，服务端进程随壳一起收（Windows 上挂在 job object 上，壳被强杀也不会留孤儿）。
- 服务端二进制落在 `%LOCALAPPDATA%\fanqie-app\`（macOS/Linux 同理在缓存目录），同尺寸复用不重复写。
- 构建（Windows 本机）：

```powershell
pwsh -File scripts\build-app.ps1          # 产物 dist\fanqie-desktop.exe
```

需要 Go + gcc（cgo）。CI 里由 `release.yml` 的 `app` 任务在三个系统上分别打包。

## 结构

```
internal/fcrypto    签名与加密（SM3 / Simon-4-72 / SPECK-64 / AES-CBC / TTEncrypt）
internal/fcutil     HTTP 链式请求、JS 松散 JSON 语义、路径管理
internal/appsign    App 新版签名（x-gorgon / x-helios / x-medusa），2026-12 起正文接口只认它
internal/appapi     App 接口：设备注册 → 密钥交换 → 签名请求 → 正文解密
internal/webapi     网页端接口：分类、排行、字体混淆解码（详情与目录已移到 appapi）
internal/chapters   章节内存 + 磁盘缓存与预取
internal/account    扫码登录、云端书架
internal/store      书架 / 设置 / 书签 / 书架分组的本地 JSON 存储
internal/fonts      导入字体的清单、落盘与按 id 读取
internal/dramavid   短剧视频信息解析与本地转码
internal/service    业务门面：MCP 与 WebSocket 两条适配层共用
internal/mcpclient  最小 MCP 客户端封装（把 server 当子进程拉起）
cmd/fanqie-mcp      MCP server（stdio）
cmd/fanqie-server   面向界面的本地服务（WebSocket + 可选静态托管）
cmd/fanqie-app      桌面壳（内嵌服务端 + 系统 WebView，cgo）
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

方法覆盖原 Rust 前端的全部能力（`/healthz` 的 `methods` 是当前总数，现为 61）：

| 组 | 方法 |
|---|---|
| 基础 | `ping` `search` `bookDetail` `chapters` `chapterContent` |
| 书架与历史 | `bookshelf`（本地） `history`（云端阅读历史：`/api/reader/book/progress` 最多 200 条 + 云书架补漏，按最近阅读倒序，含未加入书架的书） |
| 听书 | `audioTones` `audioPlay` `audioTimeline` `audioNarration` |
| 段评 | `commentStats` `commentList` `commentReplies` `commentAdd` `commentReply` `commentDigg` `emojis` |
| 书城 | `categories` `ranking` `recommend` `rankBoards` `rankBoard` |

写操作（`commentAdd` / `commentReply` / `commentDigg`）没有登录态会直接返回「请先登录番茄账号」，不会静默失败。
`TestMethodRegistryCoverage` 守住这个清单：少一个方法测试就红，新增方法时同步更新它。

### 平替 fanqie-desktop 前端

除了上面这套 snake_case 方法，网关还额外注册了一批 camelCase 方法（`cmd/fanqie-server/native.go`），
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
窗口全屏在网页里由浏览器 API 兜底，行为一致但不依赖 Tauri。
请求在同一连接上并发处理，响应按 `id` 对应，不保证顺序。

书籍对象在 App 与网页两条路径上键名一致：
`id` / `title` / `author` / `cover` / `description` / `category` / `wordCount` / `status` / `latestChapter`。

## 榜单

App 的「排行榜」是一个 `show_type=117` 的 cell：主榜按 `cell_sub_id` 分，听书 tab 的排行榜按
`algo_type` 分。每个榜服务端固定给 30 本。接入方式（`internal/webapi/rank.go`）：

- 目录：`rankBoards()` → `[{id,name,desc,group}]`，前端据此渲染 tab。
- 取书：`rankBoard(id, limit)` → `{id,name,desc,books,total,hasMore}`。

| id | 名字 | 来源 |
| --- | --- | --- |
| `recommend` `finish` `tomato` `dark_horse` `hot_search` | 推荐榜 / 完本榜 / 番茄榜 / 黑马榜 / 热搜榜 | **APP 签名通道** + 排行榜 cell `6800923207869136909` 的 sub 0–4 |
| `audio_hot` | 番茄听书榜（根据实时听书热度排行） | **APP 签名通道** + 听书 tab 排行榜 cell `6953192618935189511`，`algo_type=201`（105/132/133/134 是推荐/热播/高分/完本） |
| `audio` | 听书 | **APP 签名通道** + 书城「听书」推荐流：首屏 `bookmall/tab`（tab_type=5），之后 `bookmall/cell/change` 按 cell_id/session_id/next_offset 翻页 |
| `top` | 巅峰榜 | 网页通道 `/api/author/misc/top_book_list/v1/` |
| `random` | 换一批 | **APP 签名通道** `/bookapi/ranklist/random`，一次 15 本，按 limit 多拉几轮去重 |

前端「换一批」并不需要调用 `random`：**同一个 cell 榜每重新请求一次就换一批新书**（实测连拉 4 次
推荐榜，30 本全不一样），所以按钮做的事就是把当前榜重拉一遍，tab 停在原地。`random` 留着当兜底。

### 为什么 cell 榜必须走 APP 签名通道

这是本项目最容易踩错的地方。**同一个 cell_id，两条通道拿到的书完全不是同一批**：

- 网页通道（`fanqienovel.com` + Cookie）：永远返回那批老牌完结书——「推荐榜」=《我在精神病院学斩神》
  《十日终焉》《我不是戏神》《天渊》……不管怎么刷新都一样，是一份公共兜底榜。
- APP 签名通道（`reading.snssdk.com` + SM3/SPECK 签名）：返回的是 App 里真正看到的榜，
  每天在换，带 `read_count`（「xx 人在读」）。**把网页登录的 Cookie 一并带上后，榜单按账号个性化**；
  未登录时落回公共档，同样是 App 里能看到的那一批。

实现上，`appapi.CellChange(path, extra, cookie)` 负责这条通道：`buildQuery` 补公共参数、
`signHeaders` 签名、Cookie 可选。`webapi.fetchRankCell` 调它并把 `book_data` 整形为统一的 Book 形状
（`normalizeRankBook` 比网页端多带 `readCount` / `shelfCount`）。

几条实测出来的限制，改之前先看这里：

- `cell_id` 必须是 19 位全值。JSON 当数字解析会丢精度，全都按字符串拼。
- `offset` / `limit` / `cell_gender` 对 `cell/change` 完全无效（换个值返回同一批 JSON），
  所以 cell 榜不翻页，`hasMore` 恒 `false`。
- 听书榜不能省略 `algo_type`：旧 cell `6812858334333370375` 默认返回的是推荐榜，不是 App 的热播榜。
- 但**重复请求同一个 cell 会得到新的一批书**（服务端按请求重算），这才是「换一批」的实现方式；
  早先误以为榜单是固定 30 本、只能靠 `ranklist/random` 换，那是错的。
- 不带 `change_type=1` 时 `book_data` 是空的——这是最容易踩的一脚。
- 男频/女频的高分、新上 cell（`6862907148259557384` 等）在**两条通道上都已下线**（返回无 cell），
  故不再收录，保持 `rankBoards` 只列真正有数据的榜。
- 老的 `/api/rank/category/list`（分类榜）线上恒返回空，别再往那条路上接。
- 「新书榜 / 书友榜 / 追更榜」接不了：这三个名字在 APK dex 的全部字符串表里查不到路径，
  站点 `activity_api/get_multi_rank_list` 那一套在 fanqienovel.com 上 404；
  `rank_name` 参数已爆破约 250 个，只有 `popular` / `hot_search` / `finish` 三个有效，各 15 本。
- App 的榜单页本来是 WebView（`rank.html`），该页服务端已 404，别指望从页面 JS 里找参数。

## 冒烟验证

```bash
./bin/fanqie-smoke.exe flow 剑来
```

对真实服务器跑「App 搜索 → 章节目录 → 正文解密 → 分段解析」全链路。
分步：`websearch` / `appsearch` / `detail <book_id>` / `content <item_id>`。

## 阅读历史的数据源

番茄 App 里「历史」看的不是书架，是独立接口。历史数据分三部分，网关把它们合并成
`history()`（形状与 `getCloudShelf()` 一致，前端直接复用书架卡片，按阅读时间倒序）。

### 主数据源：`/reading/bookapi/read_history/list`

```
GET https://fanqienovel.com/reading/bookapi/read_history/list/v:version/?aid=1967&iid=0&version_code=57700&update_version_code=57700[&offset=N]
```

这才是 App「历史」页真正调用的接口，只认 Cookie，不需要签名。

- 一页 **500 条**，响应里 `data.has_more` / `data.next_offset` 是**真实有效**的翻页游标
  （早期误以为所有历史接口都不支持翻页，是因为只试了下面那个 `progress`）。
- **包含只点开过封面、没读正文的书**——这就是 App 里章节行显示「书封页」的那批。
- 条目字段：`book_id`（数值，18 位有精度风险）、**`book_id_str`（精确字符串，取这个）**、
  `read_timestamp_ms`、`read_source`（排行榜 / 猜你喜欢 / push / 话题榜…）、
  `distribution_source`、`current_play_position`（听书断点）、`listen_book_id`、
  `book_type`、`is_delete`、`genre_type`、`color_dominate`。
- 不含书名封面章节，要拿 `book_id` 再走 `multidetail` 补。

### 辅助：`GET /api/reader/book/progress`

只认 Cookie，返回 `{book_id, index, item_id, read_progress, read_timestamp}`。
**服务端硬上限 200 条**，`limit/offset/page/cursor/start_timestamp/...` 等二十多种参数
全部无效（响应逐字节相同），只覆盖最近十来天，而且**不含书封页记录**。

所以它现在的角色只有一个：给 `read_history` 里的书补「读到第几章 + 进度百分比」。
书目本身不再依赖它。

### 补漏：云书架 `/reading/bookapi/bookshelf/info`

加到书架、但从没打开过的书，`read_history` 里不会有记录，用书架补上。
这类条目 `lastReadChapterId` 为空，前端渲染成「书封页」占位，点击落到书籍详情页。

### 详情：`POST /api/bookshelf/multidetail`

前两条只给 id 和章节，书名/封面/简介/连载状态靠它补；**对不在书架的书同样有效**，
一次最多 50 本，`item_id` 传 `"0"` 也能返回完整书目（书封页书就是这种情况）。
**不返回作者**——作者只能靠 `webapi` 查详情页，因此网关只回填最前面若干本
（`historyBackfillLimit`）。

### 合并结果

`history()` = `read_history`（全量，含书封页）∪ 云书架（没打开过的）∪ progress（只补章节）。
条目额外带 `readAt`（最近阅读时间）与 `readSource`（从哪儿点进去的）。
实测一个 500+ 本的账号：507 本历史、其中 325 本只有「书封页」。

## App 新版签名（2026-12 起）

正文接口从 2026-12-11 起只认新版签名 `x-gorgon` / `x-helios` / `x-medusa`（`x-argus`、`x-ladon` 退化成时间戳），
旧签名（`fcrypto.SignRequest`）请求 `reader/full/v` 只拿到 200 空包；设备也要按新画像在
`log5-applog-lq.fqnovel.com` 注册，旧画像注册的设备同样是空包。实现见 `internal/appsign`，
逐字节移植自[上游 Rust 实现](https://github.com/MoYiC6/fanqie-desktop/pull/16)，8 组向量单测覆盖 branch 0 / 2。

移植时踩的三个 Go 与 Rust 语义差，改之前先看：

- `rotate_left(x, n)` 不是 `x << n`：少了右移那半，`md5_v3_step` 整章签名都会错
- Go 的 `&` 优先级高于 `^`：`(a ^ b) & c ^ d` 照抄 Rust 会变成 `(a ^ (b & c)) ^ d`
- Rust 的 `Vec::rotate_right(1)` 被译成左移，`mix_rounds` 的结果全偏

正文现在走单章接口 `/reader/full/v`（`batch_full` 对所有设备返回 code 110），间隔 1 秒；
`compress_status=1` 的响应要先解 gzip 再解 AES。

判断正文是否被截断只看 `<p>` 与 `</p>` 是否配对——一部分书的 App 正文是
`<header></header><article>…</article><footer></footer>` 的片段形态，拿 `</html>` 当判据会把好章节整章作废，
退回网页只剩约 150 字预览，表现就是「某章只有开头、点重新加载也没用」。

## 详情与目录：走 App 签名通道

2026-11-30 起 `https://fanqienovel.com/page/<book_id>` 整站失效——HTTP 200 但
`Content-Length: 0`，页面里既没有 `__INITIAL_STATE__` 也没有章节列表。原先详情与目录
全靠解析这一页，结果目录恒为空、阅读页卡在加载画面。首页 / 搜索页 / 正文页
`/reader/<item_id>` 都还正常，只有详情页挂了。

现在两者都走 App 接口（GET + 签名，不需要 Cookie）：

| 用途 | 接口 | 关键字段 |
|---|---|---|
| 书目详情 | `/reading/bookapi/multi-detail/v1/?book_id=<id>` | `data[0]` 是 197 个字段：book_name / author / abstract / thumb_url / category / word_number / creation_status / last_chapter_title / read_count / content_chapter_number |
| 全量目录 | `/reading/bookapi/directory/all_items/v1/?book_id=<id>` | `data.item_data_list`，582 章一次返回，每项含 item_id / title / volume_name / chapter_word_number |

`book_id` 只能给一个：重复同名参数服务端只认最后一个，逗号分隔或 JSON 数组都报
`100103 book_id无效`，所以不做批量合并。

`webapi.GetBookDetail` / `webapi.GetChapters` 保留但已标 `Deprecated`，站点若恢复还能用。

## 离线下载

正文落到本地后不联网也能读：网关按书批量拉章节、写成和普通缓存同一种文件，前端只负责发进度。

- 索引在 `<data-dir>/offline/<book_id>.json`，章节正文仍在 `<data-dir>/cache/chapters/<item_id>.json`。同一章只存一份，在线读过的直接计入已下载，续传不会从 0 开始。
- 一次只跑一本，批大小 30 章，批间沿用 `appapi` 的 6 秒节流；因此 300 多章大约要一分多钟，关掉页面下载继续。
- 取消 / 删书只动索引，不动章节文件；`chapters.Prune()` 现在会跳过离线书保护名单里的章节，磁盘上限（2000 章）只清没被离线引用的。
- 网关重启时，索引里还在 `downloading` 的记录会被标成 `canceled`（错误写「上次下载被中断」），点「点此继续」即续传。
- 下载前会把这本书的**详情、全量目录、封面**一起固化到 `<data-dir>/offline/catalog/<book_id>.json` 与 `offline/covers/`。断网后打开详情页 / 目录页读的就是这份快照，不用等上游超时。
- 漫画书另外逐图下载（6 并发）到 `offline/images/<md5>.img`，进度单独记在 `images` / `imagesDone`；图片失败不算章节失败，重跑一遍就补齐。

| WS 方法 | 参数 | 返回 |
|---|---|---|
| `offlineList` | — | 全部离线条目，下载中的排前面 |
| `offlineStatus` | `bookId` | 单本状态，没有该书记录时为 null |
| `offlineDownload` | `bookId`, `title?` | 立即返回条目（state=downloading），后台继续 |
| `offlineCancel` | `bookId` | 当前条目，state=canceled |
| `offlineRemove` | `bookId` | 删索引与进度，章节文件留给缓存管理 |

前端入口：书籍详情页第三个按钮（下载离线 / 进度条 / 已离线 N 章），书架与历史卡片右上角角标（下载中显示百分比、完成显示「离线」）。Tauri 版尚未实现这五个命令，界面按 `canOffline` 隐藏入口。

## 断网判定

番茄的 App 通道断网要等 dial 超时（15 秒）才报错，详情页忍不了——点一本书转十几秒才看到本地内容，体感就是卡死。`internal/netstate` 管这一件事：

- 任何一次网络类失败都记一笔（`Note`，按错误文本认：timeout / dial tcp / connection refused / EOF…），之后 **30 秒**内网关直接把请求交给本地数据，不再往上游打。「书不存在」「设备被作废」这类业务错误不算断网，不会把标记打上。
- 标记过期时先做一次轻量 TCP 探活（`reading.snssdk.com:443`，超时 1.2 秒，结果缓存 5 秒）确认网回没回来，避免一个 CDN 抽风就把整个网关按进离线模式半分钟。
- 自测断网不必拔网线：`FANQIE_PROBE_ADDR=127.0.0.1:1` 起一个实例，探活必然失败，行为等同断网。

读接口的兜底顺序统一是「在线就取上游并顺手存快照 → 取不到或判定断网就用快照 → 都没有就明确报『还没有离线缓存，联网后再打开一次』」。

## 漫画

漫画章正文有两种格式，解析入口都在 `internal/appapi`：

| 格式 | 长相 | 出处 |
|---|---|---|
| JSON | 首字符是 `{`，`picInfos[]` 里每项带 `picUrl` / `width` / `height` / `md5` | 番茄自有漫画（`genre=1`） |
| XHTML | `<p class="picture"><img src=…>` | 媒体库漫画（`genre=6`） |

两条路径都归一成 `appapi.ComicImage`，后面的取图、落盘、离线全部共用同一套逻辑。

几个坑，改之前先看：

- 图片地址是**带时效的**，过期后连同原图域一起失效，所以离线必须把图片本身缓下来，只存地址等于没存。
- 同一张图有多个候选地址，某个地址有时返回的不是图片，要换下一个重试，不能直接落盘。
- `comic_book_type` 决定客户端能切哪几种翻页：`"1"` 只能上下滚动，`"2"` 上下和左右都行，没有这个字段时按图片高宽比兜底。
- 网关只吐解密后的明文，并且按真实文件头回 `Content-Type`；前端不需要知道上游给了什么。
- 图片落盘是「按内容寻址」的第 `.img` 文件，**不是**原样转发上游字节：判断一张图是否可用不能只看文件在不在，要读头几个字节认图片魔数，老版本落过一批密文，被当成可用的话整本书都是空白。

图片落盘在 `<data-dir>/offline/images/<md5>.img`，由 `/comic-img/<md5>` 与 `/offline-img/<md5>` 提供给界面。
前端那一半（判定、三种翻页、跨章连读、自动阅读）见 [fanqie-desktop-enhanced/docs/comic.md](https://github.com/Linmord/fanqie-desktop-enhanced/blob/main/docs/comic.md)。

## 已知限制

- **网页端搜索已失效**：fanqienovel.com 的 `searchBookList` 现在返回 null（不再服务端渲染），原 Rust 实现同样搜不到。因此搜索优先走 App 接口，网页端仅作兜底。
- 付费章节需账号 cookie 才能取正文，本库不内置任何账号凭据。
- 用管道喂 MCP server 时 stdin 一 EOF 连接立即关闭，请求来不及派发；测试脚本要让 stdin 多保持一会儿。
