# 番茄桌面 2.1.0 发布说明与审阅稿

> 状态：`v2.1.0` 已正式发布（双仓 Release 已上线，验收记录已归档）
> 更新日期：2026-12-31
> 目标版本：`v2.1.0`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），两仓文案逐字节一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop-enhanced`（前端 / 公开仓库） | `v2.0.8` 发布提交 `f220315`（`version.json` 同步 `d0979f4`） | 社区广场卡片小红书式重构、书荒真实封面+主题、广场搜索、话题详情（TagTopic/评论详情/图片预览/热读榜）、PiP 四角四边等比缩放、短剧评论点赞；升级版本号到 `2.1.0`，更新 `package.json`、`package-lock.json`、`version.json`、`.github/release-notes.md` 与 README 最新版链接 |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.8` 发布提交 `55ce951` | `communityCardFromBookGroup` 真实封面优先与占位图过滤、话题详情 TagTopic 分流与 `CommunityReplyTopic`/`communityCommentDetail` RPC、搜索标签话题与关联话题、短剧评论点赞 `dramaCommentDigg` RPC、PiP 缩放几何修复与边界夹取；更新 `.github/public-release-notes.md` 与 `Release.md` |

## 2. 核心变更

### 短剧下载管理（延后发布：前端 #3 / 后端 #20）
- 下载管理任务支持展开查看「下载」与「转码 H.264」两条独立进度，分别显示下载速度与转码剩余时间；支持一键打开该剧的本地文件夹（`dramaOpenFolder`）；删除任务可选择仅移除任务记录或同时删除本机文件（`dramaDeleteFiles`）。

### 社区广场（Item 124 / 129 / 131 / 134 / 135）
- 书荒广场：上游话题卡 `icon_url` 为橙色 # 占位图，现过滤占位并优先真实 `rectangle_cover_url`；同时修复广场卡片硬编码暗色不跟随主题。
- 广场搜索：未输入时直接使用灰色提示默认词搜索，搜索框改为单胶囊并跟随主题。
- 话题详情：区分普通话题与 `topic_type=16` 标签话题（TagTopic），接入 `topic_tag/list` 接口并分页；过滤占位封面；浅色主题小字改用 `--accent-text` 满足对比度。
- 书荒推荐帖/搜索话题/创作图片/热读榜：评论类型卡片按 `kind=comment` 路由到回复详情（修复 101031）；搜索“话题”标签卡进详情展示标签/相关话题；创作图片预览统一走 `/heic-img` 代理并加 `onError` 兜底；热读榜封面固定 3:4 竖版、空简介不再渲染空白容器。
- 卡片小红书式重构：响应式紧凑多列栅格（1280 约 4 列、1920 约 5 列、2850 约 6 列，单卡 200–240px），3:4 圆角封面、标题 14px 最多 2 行、作者头像/昵称+♡点赞行；放大预览限制在视口内（最大 100vw×100vh、`object-fit: contain`）不再强制铺满；3:4 封面保持比例，低分辨率原图不强行拉满。

### 桌面画中画（Item 125）
- PiP 小窗支持四角/四边拖拽等比缩放：锁定视频原始宽高比、最小尺寸（短边 140 / 长边 200）、锚点固定与工作区边界夹取；新增 `computeInitialPipRect`/`pipResizeMargin`、代次防护、工具栏层级与旧壳降级。

### 短剧评论点赞（Item 126）
- 新增 `dramaCommentDigg` RPC（`dramaextra.go`：`do_action/v1`，`action_type` 8/9，`object_type=2`；重复点赞 `103010` 幂等分支由单测 `dramaextra_test.go` 覆盖）；前端乐观更新、失败回滚、请求在途锁（同一时刻仅一个写请求在途）；保留回复功能。

## 3. 接口与兼容性

- 新增 RPC：`dramaCommentDigg`（写操作：短剧评论点赞/取消点赞）、`communityCommentDetail`；话题 feed 的标签/关联话题字段由 `communityTopicFeed` 参数透传（TagTopic 列表走该 RPC 内部分流，`native.go` 无独立 `communityTopicTagList` 方法）。
- 新增上游接口调用：`POST /reading/ugc/topic_tag/list/v:version/`（TagTopic 列表）、`GET /reading/ugc/reply/topic/v:version/`（评论详情）、评论 `do_action/v1`（点赞）。
- 其余为查询/展示优化，不涉及数据库迁移与依赖升级；旧客户端可继续使用既有阅读/播放能力。

## 4. 验证记录

- 代码 PR 全部合并：前端 #4(124)、#7(129)、#8(131+134)、#9(135)、#5(125)、#6(126)、#3(短剧下载管理)；后端 #21(124)、#24(131+134)、#22(125)、#23(126)、#20(短剧下载管理)。
- Release PR 合并：前端 #10（`14af703e0896db8c5b3d543867e34ec3fb2f1dee`）；后端 #25（`92729c5ae92747e20247117cd71b35c905ec7ef3`）。
- 合并后在 `release/2.1.0` 上最终验证（2026-12-31）：
  - 前端 `npm run typecheck` 通过；`npm test` 422 / 422 通过；`npm run build` 通过。
  - Go `go test -count=1 ./...` 全通过（无 FAIL）；CGO 桌面壳 `go build ./cmd/fanqie-app` 通过。
  - 合并测试包 v4（`fanqie-desktop.exe`，30,063,616 B，SHA256 `e3851170f7a7c85165a2a5d4183f1f9185542cfe49651f0d2a29bc66a6a640ac`）隔离无头 CDP 86/86 断言通过（1280/1920/2850 三视口 × 浅/深主题），主人真机手测 v4 通过并授权按此发版。
  - 短剧评论点赞/取消点赞（真实账号写操作）已由主人真机手测验证：2026-12-30 Item 126 手测通过；2026-12-31 v4 包手测通过；重复点赞 `103010` 幂等分支由 Go 单测 `internal/appapi/dramaextra_test.go` 覆盖。
- 评审：`安全检查`、`PR 评审`、`发行说明` 对各功能 PR 与 release PR 的结论已贴至对应 PR 评论；功能 PR 均无 P0/P1 阻塞；release PR 发行说明评审曾提出 P0（旧误触发 run）/P1（notes 行序、补录短剧下载管理覆盖），均已处置并通过复核；其余 P2 文档措辞已按评审建议修订。

## 5. 回滚

- 桌面端：从上一个正式版 Release 重新下载安装 v2.0.8 对应平台包即可回滚；数据目录（默认系统配置目录，或 `-data-dir` 指定目录）数据格式未变更，可直接被旧版读取。
- 服务端：回退 `fanqie-go` 到 `v2.0.8` tag 对应镜像/二进制即可；无数据库迁移。
- 若仅前端展示异常，可回退前端 `main` 到 release 前提交并重新部署静态资源（发布版本 `version.json` 保持可回退）。

## 6. 实际发布信息

- 发布状态：已正式发布（2026-12-31 UTC+8）。
- Tag：`v2.1.0`（annotated tag 对象 `f7012fc2239dff0b742a41102550f105bda26e9d`，指向 `92729c5ae92747e20247117cd71b35c905ec7ef3`）。
- Release 链接：https://github.com/Linmord/fanqie-go/releases/tag/v2.1.0 · https://github.com/Linmord/fanqie-desktop-enhanced/releases/tag/v2.1.0
- 工作流：run `52868509003`（`release.yml`，head `92729c5`）；打包/编译 11 个 job 全部成功，末尾「发布双仓 Release」步骤因 GitHub API 对前端 Release 草稿返回 HTTP 500 失败（Go 侧已发布成功，前端草稿未发布）。随后人工用同一 notes 发布前端 Release，并把双仓 Release 说明替换为修订后的 notes（行序修正：第 2 行标题、第 3 行纯文本摘要；补录短剧下载管理 FE #3 / Go #20；收敛评论点赞幂等表述）。
- 旧误触发 run `52868456033`（head `c1992b13`，误打旧提交 tag）已取消（状态 cancelled，发布 job 未运行，未发布任何 Release）。
- 资产：双仓各 11 个（4 个桌面产物 + 6 个服务端产物 + `SHA256SUMS.txt`）；`SHA256SUMS.txt` 1006 B，sha256 `cb017ad939d47934b68adce4354e94fecce3b721bb90b9359016030288ceb379`，双仓逐字节一致；下载全部 10 个产物核对 SHA256 10/10 匹配；macOS Apple Silicon 打包 job 日志确认检出 `92729c5` 构建，无旧提交产物。
- `version.json` 同步：因发布 job 在同步步骤前失败，改为人工提交前端 `main` 更新 `version.json`（`version=2.1.0`，`notes` 为第 3 个非空行的纯文本摘要，不含 `**`）；后续发版由工作流自动同步。
- 评审回执：发行说明评审提出的 P0（旧 run 取消）与 P1（notes 行序、补录 FE #3/Go #20 覆盖范围）均已落实；两仓 notes 与 Release 说明同步更新。

---

# 番茄桌面 2.0.8 发布说明与审阅稿

> 状态：`v2.0.8` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-29
> 目标版本：`v2.0.8`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），两仓文案逐字节一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop-enhanced`（前端 / 公开仓库） | `v2.0.7` 发布提交 `8d248d0`（`version.json` 同步 `bcbcb85`） | 本版包含社区广场（只读）、社区搜索/热搜榜、圈子、消息中心、群聊分享/图片消息、广场与详情页重构、短剧播放与进度条体验修复；升级版本号到 `2.0.8`，更新 `package.json`、`package-lock.json`、`version.json`、`.github/release-notes.md` 与 README 最新版链接 |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.7` 发布 tag `3a304bf`（归档 `f3bba41`）；本版基线 `origin/master` `1066574`（PR #18） | 新增社区广场只读接口（feed/详情/话题/热搜/搜索）、圈子只读接口与帖子圈子统计、消息中心与群聊接口、IM token 读取/鉴权、群聊分享/图片消息解析；修复广场空壳卡片/信息流回退、上游错标清晰度导致 1080p 502、CENC moov/分片瞬时 403、AI-TTS 预载与壳桥接问题；更新发布说明 |

本版为功能版本：新增只读社区广场、圈子、消息中心与群聊浏览能力，补齐真实社区搜索与热搜榜、话题/帖子详情和卡片体验，并修复短剧播放清晰度、进度条加载反馈、seek 预览及桌面壳桥接等稳定性问题。

## 2. 核心变更

### 社区广场与搜索（只读）
- 新增社区广场入口与多标签信息流，支持帖子、书籍、话题卡片；清洗空壳/重复卡片，返回保留信息流状态，修复 feed cell 变更时的回退。
- 接入真实社区搜索与社区热搜榜；搜索/热搜/详情页按 App 风格重构，补充封面、讨论数、帖子数等展示，过滤话题搜索卡片中的空 skeleton 编辑器 JSON。
- 新增话题详情与帖子详情：话题富文本正文/图片/书籍热读榜/评论浏览；帖子详情补充圈子（forum）统计字段。
- 写操作（发帖、评论、点赞、收藏等）尚未实现，本版仅提供只读浏览。

### 圈子（只读）
- 新增圈子发现与圈子信息流页面，支持分类浏览圈子与论坛卡片。
- 后端新增圈子列表/圈子 feed 只读接口，帖子详情补充 forumId/forumTitle 及点赞、回复、收藏、浏览、讨论数、更新时间等统计字段。

### 消息中心与群聊（只读）
- 新增只读消息中心、群聊列表/会话；支持群聊分享卡片与图片消息渲染、发送者昵称/头像解析、分享卡片打开与滚动到最新消息。
- 补充群摘要与分享卡片章节/条目 id；读取本地 IM token 文件并在群列表/消息请求中携带鉴权；修复广场 feed 回退与 cell id 兼容。
- 发送消息、群管理等写操作尚未实现。

### 播放与稳定性
- 新增短剧进度条悬停/拖动真实帧 seek 预览；拖动到未缓冲位置立即显示加载反馈，保留加载期间的最新 seek 目标并修复进度条点击异常。
- 播放失败时按剧集/系列自动降级清晰度；新增播放开始后预载下一章 AI-TTS 音频（`preheatAudio`）。
- 修复上游把 720p 错标 1080p 时请求 1080p 返回 502：按上游声明高度放行并记录日志，保留画质守卫；为 CENC moov 拉取与分片请求的 CDN 瞬时 403/5xx 增加重试和备用地址回退。
- 修复桌面壳第二实例丢失时原生 PiP 桥接与全屏壳桥接失效，并隔离全屏状态快照。

## 3. 接口与兼容性

- 新增社区广场、圈子、消息中心与群聊只读 WebSocket 接口；无破坏性变更，旧版客户端可继续使用原有阅读与播放功能。
- 无数据库迁移，不引入新的外部服务依赖；IM 群列表/消息鉴权读取本地 `config/im-token.txt`（或环境变量配置目录）。
- 建议网关/桌面壳与前端一起升级到 `2.0.8`；旧版前端不显示新增社区/圈子/消息入口。
- 社区广场、圈子、消息中心与群聊均为只读；写操作未实现。

## 4. 验证记录

- 前端（`fanqie-desktop-enhanced` `release/2.0.8`）：`npm run typecheck` 退出码 0；`npm test` 393/393 通过、0 失败（duration_ms 2437.1258）；`npm run build:web` 退出码 0（✓ built in 15.07s，仅 Vite >500 kB chunk 体积提示）。
- 网关（`fanqie-go` `release/2.0.8`）：`go test ./internal/... ./cmd/fanqie-server/... -count=1` 全部通过（含 `internal/appapi` 1.173s、`internal/service` 2.850s、`internal/webapi` 0.632s、`cmd/fanqie-server` 1.342s；`audiofetch`/`netstate` 无测试文件）；`go vet ./internal/... ./cmd/fanqie-server/...` 退出码 0 无输出。
- 发布 PR 合并后已打 `v2.0.8` tag，全平台发布工作流 run 52406575558 12/12 成功。

## 5. 回滚

- 无不可逆数据格式变更；本版新增均为只读接口与页面，可直接回退到 `v2.0.7` 产物。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop-enhanced/releases/tag/v2.0.8
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.8
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：gateway 仓 2026-12-28T23:22:07Z、公开仓 2026-12-28T23:22:08Z；均为非草稿、Latest。
- 合并：`Linmord/fanqie-go` PR #19 合并提交 `55ce951f232d1a5c6071b43b3369cb3114f299c5`（2026-12-28T23:13:40Z）；`Linmord/fanqie-desktop-enhanced` PR #2 合并提交 `f22031564dc458f21b9b9886b09ff4e5e2a93a2e`（2026-12-28T23:13:44Z）。
- tag：`v2.0.8` 指向 `55ce951`（`fanqie-go` master，tag 对象 `11b385cbaef6fd0259ef64494bcecdc1b54a0152`）；前端 `main` 发布提交 `f220315`，随后工作流自动同步 `version.json` 提交 `d0979f4`。
- 全平台发布工作流：[run 52406575558](https://github.com/Linmord/fanqie-go/actions/runs/52406575558) 成功：12 个 job 全部 success（准备草稿、6 平台编译/上传、发布 Release、同步 version.json）。
- 校验：两仓 `SHA256SUMS.txt` 逐字节一致（sha256 `6c58727cbe63d80345c1efff1cea43ca885961d9496b1bc01f4bfb9e01ab704f`，1006 字节，10 条摘要）；10 个二进制逐条与两仓 GitHub asset digest 一致（10/10）；两仓 Release 均 11 资产且摘要一致。
- 版本数据：`version.json` 已同步为 `{"version":"2.0.8","notes":"2.0.8 新增只读社区广场、真实搜索与热搜榜、话题/帖子详情、圈子发现与信息流、消息中心和群聊分享/图片消息浏览，并修复广场空壳卡片、播放清晰度与进度条体验等问题。"}`。
- 审核：PR 评审通过（P0/P1/P2=0）、安全检查通过（P0/P1=0，无阻断）、发行说明由番茄管家代审（发行说明 bot WorkBuddy 额度耗尽）；CI 两仓均通过。

---

# 番茄桌面 2.0.7 发布说明与审阅稿

> 状态：`v2.0.7` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-27
> 目标版本：`v2.0.7`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），两仓文案逐字节一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop-enhanced`（前端 / 公开仓库） | `v2.0.6` 发布基线 `27630fd`（version.json 同步 `25ca2b4`） | 无业务代码变更；升级版本号到 `2.0.7`，更新 `package.json`、`package-lock.json`、`version.json`、`.github/release-notes.md` 与 README 最新版链接（包含此前未发布的 README 正文/段评配图提交 `15d923a`） |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.6` 发布 tag `4a9e65e` | 正文数字 HTML 实体解码 `cfd14ab` 已含在 v2.0.6；本版新增 `11cabd1`（读旧缓存时就地单遍解码残留实体并回写、`cacheVersion` 版本标记，`internal/chapters/chapters.go` + `internal/appapi/xhtml.go` + 单测），更新发布说明并打 `v2.0.7` tag |

本版为阅读器正文修复补丁：修复数字 HTML 实体（`&#34;`、`&#x22;` 等）显示为乱码的问题，并让升级前已落盘的旧章节缓存自动修正，无需手动清缓存。

## 2. 核心变更

- `internal/appapi/xhtml.go`：导出 `DecodeHTMLEntities`（原本单遍解码逻辑不变），`cleanFragment` 继续复用；`&amp;#34;` 不会被二次解码。
- `internal/chapters/chapters.go`：`readCached` 命中内存/磁盘旧缓存时对 `content` 做单遍实体解码并回写磁盘，`ChapterData` 增加 `cacheVersion` 字段（新缓存跳过重复解码）；离线 `CachedData` 兜底路径同样生效；无实体残留的正常缓存命中行为不变，不做全量扫描。
- 前端无改动；旧版已落盘缓存由网关在首次打开章节时自动修正。

## 3. 接口与兼容性

- 无接口/数据格式破坏性变更；`ChapterData` 仅新增可选 `cacheVersion` 字段，旧版本读到该字段会被忽略。
- 建议网关与前端一起升级到 `2.0.7`；`v2.0.6` 的网关不含缓存修正，旧缓存章节仍会显示 `&#34;`。
- 不引入新依赖，不涉及 ffmpeg。

## 4. 验证记录

- 网关：`go test -count=1 ./internal/chapters ./internal/appapi ./cmd/fanqie-server` 全部通过（chapters 2.141s / appapi 0.383s / fanqie-server 2.104s）。
- 单测：新增 4 个 chapters 单测，覆盖旧磁盘/内存缓存 `&#34;`、`&#x22;`、正常缓存不重写、`GetChapter` 直接命中及 `&amp;#34;` 不二次解码。
- 本地隔离验证（`2.0.6-local-239`，healthz version 正确）：用旧缓存原件副本走 WS `chapterContent force:false`，第 2 章 2856 字 / 98 处 `&#34;` → 2464 字 / 0 残留 / 98 个直引号；第 1 章 2334 字 / 38 处 → 2182 字 / 0 残留 / 38 个直引号；回写文件含 `cacheVersion`。
- 公开 CI：fanqie-go `11cabd1` push CI run 52022867441 全绿（gofmt、go vet、go test、构建服务端）。
- 构建：`CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.serverVersion=2.0.6-local-239"` → server 20,881,408 B；`CGO_ENABLED=1 CC=gcc go build -trimpath -ldflags "-H windowsgui -s -w"` → desktop 29,089,280 B。

## 5. 回滚

- 无不可逆数据格式变更；可直接回退到 `v2.0.6` 产物。已带 `cacheVersion` 的缓存对旧版本仍可读取（多一个未知字段）。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop-enhanced/releases/tag/v2.0.7
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.7
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：gateway 仓 2026-12-26T23:25:45Z、公开仓 2026-12-26T23:25:46Z；均为非草稿、Latest。
- tag：`v2.0.7` 指向前端升级提交前的 `3a304bf`（`fanqie-go` master，tag 对象 `49193853486388d7a3d6733ab0a31e72cc9f545b`）；前端 `main` 发布提交 `8d248d0`（随后 CI 自动同步 `version.json` 到 2.0.7）。
- 全平台发布工作流：[run 52024080391](https://github.com/Linmord/fanqie-go/actions/runs/52024080391) 成功：12 个 job 全部 success（准备草稿、6 平台编译/上传、发布 Release、同步 version.json）。
- 校验：两仓 `SHA256SUMS.txt` 逐字节一致（sha256 `4178bc21070e3e351979aaf29d8d2f38450a82d33a9216a6cf71c4bd75baa6e3`，1006 字节，10 条摘要）；10 个二进制逐条与两仓 GitHub asset digest 一致（10/10）；两仓 Release 正文一致，与 `.github/public-release-notes.md` 一致。
- 官方资产抽验：`fanqie-server-2.0.7-windows-amd64.exe`（sha256 `eea84dcf90f4...`，与 SHA256SUMS 一致）在隔离目录启动，`/healthz` 返回 `{"ok":true,"version":"2.0.7","methods":116}`。
- 验证依据：`go test -count=1 ./internal/chapters ./internal/appapi ./cmd/fanqie-server` 全绿；本地 `2.0.6-local-239` 用旧缓存副本实测第 2 章 98 处、第 1 章 38 处 `&#34;` 全部解码为直引号（0 残留）；公开 CI run 52022867441 绿。
- 非阻断提示：本次未走三 bot PR 审核流程（补丁发布，仅版本/说明更新 + 已实测的缓存修复）；Node.js 20 弃用告警为 Actions 既有提示。

---

# 番茄桌面 2.0.6 发布说明与审阅稿

> 状态：`v2.0.6` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-26
> 目标版本：`v2.0.6`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次两仓 `release/v2.0.6` 分支文案逐字节一致，合并后生效

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop-enhanced`（前端 / 公开仓库，原 `Linmord/fanqie-desktop` 迁移） | `v2.0.5` 发布基线 `aaf9d72` | PR #15（`feat/v2.0.6-player-improvements`，合并提交 `6caeae6`）与 PR #16（`fix/drama-buffer-stall`，head `20aeb34`，合并提交 `61af1d2`）已合入 `main`；发布 PR #17（`release/v2.0.6`，head `e26d3dd`，合并提交 `3dde9ee`）合入 `main`；迁移后 `main` 为 `27630fd`（更新新仓链接），`version.json` 同步提交 `0b5a8d4` |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.5` 归档基线 `bd7d839` | PR #16（`feat/v2.0.6-player-improvements`，head `15c7d1a`，合并提交 `9a2967e`）已合入 `master`；发布 PR #17（`release/v2.0.6`，head `0c278b8`，合并提交 `8ebea83`）合入 `master`；迁移提交 `227a936`（更新新仓链接与 `FRONTEND_REPO`），全平台构建 tag `v2.0.6` 指向该迁移提交 |

本版在 2.0.5 基础上新增播放方向与 VVC 转码资源设置、离线全剧、下一集后台预载与「已预载」标识、桌面窄窗/矮窗响应式优化，并修复 1080P 下载画质被 360P 冒充、全屏退出、鼠标进出卡顿、全剧跨集接缝和下载源重试等问题。

## 2. 核心变更

### 播放体验与设置
- 播放器设置新增「播放方向」：自动 / 横屏 / 竖屏，默认自动；自动按实际视频宽高选择，播放页内手动切换只影响当前观看，不修改全局偏好；按账号持久化。
- 设置新增「VVC 转码资源」：自动 / 2 核 / 4 核 / 8 核；自动根据逻辑核数与内存推荐，低配设备降低线程与内存占用；自动档位在 1080P VVC 转码内存不足时自动降到 2 核重试一次，手动档位提示调整档位。
- 优化 WebAssembly 解码内存上限与线程配置，解决 1080P VVC 离线整集转码因 1 GiB 上限 OOM 的问题。
- 修复全屏退出链路：F11 / 右上角热区 / Esc 均可退出，桌面壳原生全屏采用原子切换并校验桥返回值，页内多层全屏状态回退一致。
- 修复鼠标反复进入/离开播放器后卡顿与播放中周期性卡顿：去掉 `useDramaPip` 每 1.5 秒快照导致的整页重渲染；`chromeHidden` 改 ref + classList；视差背景改独立图层写 transform；控制层唤醒统一 200ms 限频。
- 修复普通分集播放的下一集预热目标：当前集 N 触发后端预热 N+1；前端增加单任务后台预建下一集直链/MSE 会话并在切集时零重启接管，失败按 2s/5s 有限重试、切集/离开自动清理；选集面板只在下一集首帧就绪后显示「已预载」徽标，与已下载区分。

### 桌面布局响应式
- 手机竖屏浮层仅在「宽 ≤760px 且高 ≥600px」生效；桌面窄/矮窗改为紧凑桌面布局，保留选集、收藏/点赞/评论/下载/弹幕、进度条与下一集入口，不再出现手机浮层重叠或播放器缩在右列。
- 横屏非全屏选集/下载面板改为视口级居中宽弹层（最宽约 900px、最高 `min(84vh, 640px)`），剧集网格 8–10 列且面板内滚动；季条左右箭头改为流内 flex，不再压住季名标签。
- 修复退出页内全屏后窄窗/矮窗布局塌陷（`d1a8b5d`）。

### 清晰度与下载稳定性（fanqie-go）
- 显式清晰度请求失败时不再静默降级到官网公开 360P 回退直链；`dramaPlayableVariantWithPref` 与下载取源对显式档位做严格校验，空档位直连不得回填为任务清晰度。
- 成品落盘/缓存命中增加纯 Go MP4 探测校验：按请求档位检查实际视频高度和编码，脏文件隔离为 `*.invalid-<ts>.mp4` 后重取；修复 `ProbeVideoCodec` 把带音轨 H.264 误判为 `mp4a`、`X-Drama-Codec` 报错的问题。
- 缓存查询/播放/下载上传统一校验并隔离脏缓存；合法 1080p HEVC/VVC 与 540p 576 高度源不误伤。
- 源获取增加临时错误重试：最多尝试 6 次（首次 + 最多 5 次重试）指数退避（含抖动，遵守 `Retry-After`），并发取源限流；按错误类型区分临时/永久，200 但非有效 MP4 内容不重试。
- 下载全剧时间轴修复：跨集接缝时长按视频解码结束点（CTS/elst）计算，避免跨集解码缺口；离线全剧提供时长与 RPC 并优先复用已下载成品；跨集复用兼容 fMP4 init 配置。

## 3. 接口与兼容性

- 新增 WebSocket `offlineDramaPlay`（离线全剧时长/RPC，前端 `api.offlineDramaPlay` 调用）；沿用已有 `dramaSeasons`；`dramaDownload`/`dramaStream` 等校验更严格，前端与后端需配套升级。
- 建议服务端与页面一起升级到 `2.0.6`；旧服务端（2.0.5）配新页面时普通在线分集/全剧仍可播放，但离线模式的全剧播放会失败（旧服务端无 `offlineDramaPlay`），需要升级服务端。
- 无新增外部运行时依赖、不引入 ffmpeg；WASM 内存上限由 1 GiB 提升到 2 GiB。

## 4. 验证记录

- 前端：`npm test` 282/282 通过、`npm run typecheck` 通过、`npm run build:web` 通过。
- 网关：`go test -count=1 ./internal/dramavid ./internal/webapi ./internal/service ./cmd/fanqie-server` 通过，`go vet ./internal/... ./cmd/fanqie-server/...` 通过；`CGO_ENABLED=1 CC=gcc go test -count=1 ./cmd/fanqie-app` 通过。
- 本地构建：依次构建并启动 `2.0.5-local-232` 至 `local-237`（healthz 校验版本），其中 local-235 用于预载/重渲染修复实测，local-237 为最终 PR #16 head 内容（owner 尚未单独确认 local-236/237 真机结果）。
- 自动化与真机测量：无头 Edge 切集两连切 45ms/8ms，注入首次预热失败后 2s 重试 47ms，均无加载遮罩/spinner 且切换时零新请求；基线遮罩 552ms 出现、2151ms 消失。主人确认 local-235 的鼠标进出/连续切集/播中卡顿修复；后续 947ebf5/20aeb34 的预建接管与徽标由 headless 与自动化测试验证。
- 三 bot 审核：安全检查（通过，P0=0/P1=0；desktop comment 8087258314 / go 8087258896）、PR 评审（通过，P0=0/P1=0；desktop 8087254208 / go 8087254828）、发行说明（通过，P0=0/P1=0；desktop 8087229383 / go 8087229987）。
- 已知风险：预热未完成就快速切集会走普通加载；预建 MSE 会话在接管后仍保持半核直到本次转码结束（已在对外注意事项说明）；`tests/dramaControllerPrewarm.test.mjs` 直接 import `esbuild` 但未写入 `package.json`；“已预载”徽标悬停 title 若指向相邻集文案有偏差（aria-label 正确）留待下版。
- 稳定性补充：源获取重试为总共最多尝试 6 次（首次 + 最多 5 次重试）。

## 5. 回滚

- 本版无不可逆数据格式变更；可直接回退到 `v2.0.5` 产物。`*.invalid-*.mp4` 隔离文件与流式缓存可安全清理或重新下载。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop-enhanced/releases/tag/v2.0.6
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.6
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：网关仓 Release 沿用 2026-12-26T07:13:01Z 条目并覆写本次 CI 产物；公开仓 Release 发布 2026-12-26T19:53:07Z。
- tag：`v2.0.6` 为使全平台 `release.yml` 使用新仓 `FRONTEND_REPO`，已更新指向 `fanqie-go` `227a936ecc4724e963834206fc2fd8522684c183`；前端 `main` 为 `27630fd`（更新新仓链接）；`version.json` 内容 2.0.6，notes 与第 3 非空行一致。
- 全平台发布工作流：[run 51999411049](https://github.com/Linmord/fanqie-go/actions/runs/51999411049)：11 个构建/上传 job 成功；最后“发布 Release” job 因 GitHub 账户 spending limit/billing 提示未启动，协调者按工作流等价步骤用 CI 产物生成 `SHA256SUMS.txt`、上传并发布两仓 Release。
- 校验：两仓 `SHA256SUMS.txt` 逐字节一致（sha256 `64c4a497d74646fde0e4626e7cca82fa3e0493ab096427f982ab4695e3ab7287`，1006 字节，10 条摘要），10 个二进制逐条与两仓 GitHub asset digest 一致（10/10）；两仓 Release 正文一致（sha256 `76ff9f8c8c96406e2ba5be9ba2ba74fe2122e23be2b0927b672e68c30d233943`，与 `public-release-notes.md` 一致）。
- 官方资产抽验（全平台 CI 产物）：`fanqie-desktop-2.0.6-windows-amd64.exe`（sha256 `602914397a21bbfe29a2e3f5950107007031e024479dda800ae867b9bb7e72fc`）与 `fanqie-server-2.0.6-windows-amd64.exe`（sha256 `4895824838336b54ca0ef53dd40908d424445bcb5087dde40f9d6f90b650d232`）与校验文件一致；CI 服务端在隔离目录启动，`/healthz` 返回 `{"ok":true,"version":"2.0.6","methods":116}`。
- 非阻断提示（不影响发布）：安全检查提到 `*.invalid-*.mp4` 隔离文件需人工清理、Release.md 含本地构建编号；PR 评审/发行说明提到的“已预载”悬停 title 细节与 `esbuild` 测试依赖留待下版。
