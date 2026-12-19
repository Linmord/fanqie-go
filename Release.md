# 番茄桌面 1.7.0 发布说明与审阅稿

> 状态：`v1.7.0` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-19  
> 已发布版本：`v1.7.0`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`）

## 1. 基线与范围

| 仓库 | 发布 PR | 基线 | 本版范围 / 合并提交 |
| --- | --- | --- | --- |
| `Linmord/fanqie-desktop`（前端） | [#4](https://github.com/Linmord/fanqie-desktop/pull/4) `release/v1.7.0` → `main` | `5cdb8f6`（包含 `v1.6.0` 与 `version.json` 同步） | 77 个文件（+9951 / -1706），合并提交 `4869e21` |
| `Linmord/fanqie-go`（网关 / 桌面壳） | [#4](https://github.com/Linmord/fanqie-go/pull/4) `release/v1.7.0` → `master` | `0ba3643`（`v1.6.0`） | 59 个文件（+7128 / -648，含本文件），合并提交 `c7d2b2a` |

本版是 `v1.6.0` 之后累计多轮本地构建与手测后的正式整理版。除功能改动外，已清理不属于源码的探针输出（`audioalgo_*.json`、`probe_hit.json`、`cmd/rankprobe/`），并恢复 `cmd/fanqie-server/webdist/.gitkeep`。

## 2. 核心变更

对外可读的完整版本说明见 `.github/public-release-notes.md`，下面按工程模块列出审阅重点。

### 账号、设备与数据隔离
- 新增多账号账号簿（`accounts.json`）及登录、切换、移除、取消扫码流程；旧 `account.json` 保持镜像兼容。
- 账号级设备指纹：`accountStore` 保存每个账号的指纹与 DID/IID，切号时按账号画像重新注册并防止复用同一组指纹；超过 4 个账号自动派生不同分辨率 / DPI / 构建号。
- 设置新增设备指纹页：自动注册 / 固定身份、4 组预置画像、自定义参数编辑、重新生成指纹。
- 设备池失效设备自动暂停并持久化，轮换时跳过；v5 取流使用独立状态账本。
- 前端新增账号作用域与账号状态桶；短剧清晰度 / 倍速 / 比例 / 弹幕 / 音量、短剧进度与竖屏、听书记录、历史缓存、侧栏标签等按账号隔离。

### 发现、榜单与书籍详情
- 推荐页新增「听书」频道与「听书榜」：听书频道走 `bookmall/tab` + `cell/change` 推荐流，听书榜走实时热度榜；榜单缓存版本与展示同步更新。
- 听书书籍直达正文并自动分流真人主播 / AI 朗读；有声版通过 `audioOrigin` 反查原小说，详情 / 榜单侧优先带出 `novelId`。
- 漫画榜改单请求读取服务端 `tab_index`，移除逐本详情复核；设备未下发漫画 tab 时自动换设备重试。短剧榜减少定位请求并批量取页。
- `BookInfo` 切到 `/bookapi/detail/v1/`；云书架兼容有声书条目与类型化移除。

### 短剧
- 官网公开回退取址 + 明文 H.264 Range 代理（`drama_web.go`、`drama_proxy.go`），含 `vid_list` 对齐 `v1_` 视频 id；公开源不可用集数做一次快速兜底并返回明确错误。
- 新版 v5 取流签名（`internal/appsign/v5.go`、`appapi/video_v5*.go`）与多清晰度解析；`dramaResolutions` 接口、`_qualities` 侧车、按清晰度独立缓存及旧无后缀缓存兼容。
- 播放器内随时切换清晰度并保持进度；设置里的分辨率改为默认偏好；显式档位不静默降级，缺档时给出重试与准确提示。
- 下载 / 解密 / 转码并行合并、真实进度广播、单集队列、下一集预热、切季自动续播；`/drama-progress` 对接四点加载 + 玻璃卡遮罩。
- 「其他改编」批量探活、多季与其他剧分类聚合、折叠展开、封面缓存、漫画听书跳原小说；短剧评论 / 弹幕 / 表情 / 徽标与空包重试完善。

### 听书、主播与阅读器
- 听书音色按书持久到应用状态，解决桌面随机端口导致 `localStorage` 重启丢失；AI / 真人主播自动识别，AI 书隐藏主播分集与口播稿。
- 主播口播稿全屏页、跟读暂停与恢复、统一音量控制；字幕窗口改用 `cue.start/end`，修正切集、跨章与段落高亮映射。
- 迷你播放器贴边收起为侧边标签，口播稿与阅读页自动避让。
- 阅读器四角热区 portal 到 body 并置顶；侧边翻页热区按几何绕开正文段落；开书动画改为摊开书本持续翻页；指针静止隐藏提示与光标。
- 全局导航栈、左上角返回热区与右上角全屏热区：推荐页作为起点，返回逐级回退，深链自动补起点，阅读器保留自身四角手势。

### 视觉与交互
- 重做「开源与关于」弹窗（品牌头图、更新状态卡、外链宫格、参考项目、免责声明）。
- 统一加载体系：`InlineLoading` 四点动画 + 文案 + 主题玻璃卡，全局 `.ant-spin-dot-item` 跟随主题强调色；短剧准备遮罩、搜索、改编加载、设置统计等统一使用。
- 关于、背景、设置、书架批量操作等页面适配浅色 / 深色与全部阅读主题；批量删除增加实时进度与中止。

## 3. 接口与兼容性

### 新增 WebSocket 方法
- `audioOrigin`
- `dramaResolutions`
- `dramaProbeBatch`
- `listAccounts`、`switchAccount`、`removeAccount`、`cancelLogin`
- `deviceRegistration`、`renewDevice`、`setDeviceIdentity`、`updateDeviceProfile`

### 新增 HTTP 路由
- `GET /heic-img?url=...`：评论头像 / 配图的 HEIC → JPEG 转换与缓存
- `GET /drama-progress?videoId=...&q=...`：短剧准备 / 下载 / 转码进度

### 数据与迁移
- `account.json` 继续写入当前账号，`accounts.json` 存放多账号；旧版本回退后仍可读到当前账号。
- 旧 `device.json` 可直接读取，新字段（暂停信息、v5 状态、替换原因等）按默认值兼容。
- 旧短剧无后缀缓存可被新清晰度解析兼容；新分档缓存使用 `_<label>` 后缀，旧版本忽略未知文件。
- 旧版全局 `appState` 播放 / 历史键迁移到当前账号桶，其他账号不串数据。
- `package.json`、`package-lock.json`、`version.json` 统一为 `1.7.0`；更新说明与公开 Release 保持一致。

## 4. 验证记录

### 自动化校验（本机）
- 前端：`npm run typecheck` ✅
- 前端：`npm test` ✅（55 项通过）
- 前端：`npm run build` ✅
- 后端：变更 / 新增 Go 文件 `gofmt` 检查 ✅
- 后端：`go vet ./internal/... ./cmd/fanqie-server/...` ✅
- 后端：`go test ./internal/... ./cmd/fanqie-server/... -count=1` ✅（全部包通过）

### 真实运行与手测
- 短剧缓存清晰度实测：`dramaResolutions` 返回 5 档；720p / 540p / 1080p / 无 `q` 的 `/drama-stream` 均命中本地文件，自动档落到最高档。
- 播放器分辨率菜单实测展示 5 档并可切换；设置清晰度不再导致缓存误报单路。
- Headless Edge 真实链路：推荐 → 短剧 → 设置 → 返回短剧 → 返回推荐；推荐页为起点、深链回推荐、阅读器不叠加全局热区。
- Headless Edge 视觉：开书翻页动画、阅读器热区层级、搜索 / 关于加载卡、主题强调色（mist 主题）。
- 本机 Windows x64 真实接口与手测由爱月确认通过；macOS / Linux 由 CI 构建，无真机手测。

### PR / CI / Release
- [x] 创建前端版本 PR [#4](https://github.com/Linmord/fanqie-desktop/pull/4) 并合并到 `Linmord/fanqie-desktop:main`
- [x] 创建网关版本 PR [#4](https://github.com/Linmord/fanqie-go/pull/4) 并合并到 `Linmord/fanqie-go:master`
- [x] 两条 PR 的 GitHub Actions 检查通过
- [x] 打 tag `v1.7.0`，等待六平台构建与 Release 同步完成（[run 50473159912](https://github.com/Linmord/fanqie-go/actions/runs/50473159912)）
- [x] 校验 Release 资产、`SHA256SUMS.txt`、`version.json` 与公开仓库文案（两仓各 11 个资产，均正式发布）
- [x] 发布完成后更新公开 README（[PR #5](https://github.com/Linmord/fanqie-desktop/pull/5)，合并提交 `c22db23`）

## 5. 已知限制与回滚

- 短剧官网公开回退仅覆盖游客开放的集数；未开放集数依赖 App v5 多清晰度通道（设备空响应时自动换设备）。
- 评论图片转码依赖 ffmpeg 外部组件；无 ffmpeg 时该代理无法转换 HEIC。
- 跨平台桌面版由 CI 构建，Windows x64 为本机验证平台；macOS / Linux 未经真机手测。
- 本版不做破坏性数据删除；回滚到 `v1.6.0` 时旧逻辑会忽略 `accounts.json`、清晰度侧车与新增 app-state 键，当前账号仍由 `account.json` 提供。

## 6. 实际发布信息

- `fanqie-desktop` PR #4：`release: v1.7.0 多账号设备身份、榜单与短剧/阅读体验升级`
- `fanqie-go` PR #4：`release: v1.7.0 账号设备隔离、榜单与短剧/阅读体验升级`
- 公开 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v1.7.0
- 网关 Release：https://github.com/Linmord/fanqie-go/releases/tag/v1.7.0
