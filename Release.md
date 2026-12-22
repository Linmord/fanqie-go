# 番茄桌面 2.0.1 发布说明与审阅稿

> 状态：`v2.0.1` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-23
> 已发布版本：`v2.0.1`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`）

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.0` 发布基线 `0880d0f` | README 截图与字体说明更新（`53db3bd`）、竖屏全屏样式修复（`a529cdb`）、`2.0.1` 版本号与发布说明更新（`6242d0b`），`version.json` 由工作流同步（`3fa56f8`） |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.0` 归档基线 `616b191` | 仅更新 `2.0.1` 发布说明与归档（`b6ab422`，即 `v2.0.1` tag）；Go 源码、数据格式与接口无变更 |

本版是 `v2.0.0` 之后的短剧竖屏体验修复版。修复集中在 `src/styles/drama-theater.css`；两个仓库统一按 `v2.0.1` 重新构建与发布全部桌面端、服务端产物。

## 2. 核心变更

### 竖屏全屏控制区随进度条隐藏
- 全屏（含竖屏与横屏）下，`.drama-controls-top`（选集胶囊、简/探按钮）与 `.drama-controls-actions`（收藏、点赞、评论、下载、弹幕）现在和进度条、控制栏一起隐藏，不再常驻遮挡画面。
- 覆盖 `.drama-controls:not(.show)` 与 `.drama-main.chrome-hidden` 两种隐藏路径，并将规则适用范围从横屏全屏扩展到 761px 及以上的全部全屏场景；唤醒控制条时随 `.show` 同步恢复。

### 竖屏全屏左侧背景完整覆盖
- 播放器全屏 / 页内全屏时给 `.content:has(> .drama-page.theater-mode)` 添加 `body.drama-fullscreen` 下的固定铺满规则（`position: fixed; inset: 0`）。
- 隐藏的应用侧栏不再占据 220px / 68px 的布局宽度，竖屏全屏左右安全区由页面模糊封面完整覆盖，不再露出底色。

### 页内全屏缩放时侧栏遵循开关
- 将全屏侧栏固定抽屉与播放器全屏布局规则从 `@media (min-width: 960px)` 独立为 `@media (min-width: 761px)`。
- 761px–959px 宽度下拖动窗口时，左侧简介栏与右侧探索栏继续按 `is-open` 状态显示 / 收起（由「简」「探」控制），不再退回普通网格布局从播放器背后漏出。

### README 与预览
- `docs/screenshots/detail.jpg` 更换为新的详情页截图（2952×1872）。
- 短剧播放页改为两张预览并排展示：竖屏 `docs/screenshots/drama-portrait.jpg`（1201×1734）与横屏 `docs/screenshots/drama-landscape.jpg`（2323×1635），移除旧的 `docs/screenshots/drama.png`。
- 听书预览说明补充正文字体信息：霞鹜文楷（LXGW WenKai，https://github.com/lxgw/LxgwWenkai）。

## 3. 接口与兼容性

- 无 Go 源码、WebSocket 方法或 HTTP 路由变更；服务端与数据格式保持 `2.0.0` 兼容。
- 无新增依赖、无构建流程变更；仅调整 CSS 选择器与媒体查询边界，已有缓存、账号数据与播放偏好不受影响。
- 版本号统一更新：`package.json`、`package-lock.json`、`version.json`、README 下载产物文件名与发布说明同步到 `2.0.1`。

## 4. 验证记录

### 自动化校验（本机）
- 前端：`npm run typecheck` ✅
- 前端：`npm test` ✅（81 项通过）
- 前端：`npm run build` ✅（Vite 生产构建成功）

### 布局验证（Headless Chrome + 真实样式表）
- 1081×914 视口（≥960px）：全屏竖屏隐藏态下内容区铺满 0..1081，控制区两组按钮 `opacity: 0 / visibility: hidden`，进度条与底栏同为隐藏；显示态下全部恢复可见。
- 958×902 与 798×902 视口（761–959px）：全屏侧栏保持 `position: fixed`，关闭态位于视口外且 `visibility: hidden`，开启态按「简」「探」显示，不再出现背景未覆盖或侧栏漏出。
- 760px 及以下沿用移动端样式，未受本次改动影响。

### CI / Release
- [x] 推送前端文档提交、修复提交与 `2.0.1` 版本提交到 `Linmord/fanqie-desktop:main`（`53db3bd` / `a529cdb` / `6242d0b`）
- [x] 推送网关发布说明提交 `b6ab422`，创建并推送轻量 tag `v2.0.1`（指向 `b6ab422`）
- [x] CI 工作流通过（[run 51196703713](https://github.com/Linmord/fanqie-go/actions/runs/51196703713)）
- [x] 发布工作流成功（[run 51196709374](https://github.com/Linmord/fanqie-go/actions/runs/51196709374)）：6 个服务端、4 个桌面端与 `SHA256SUMS.txt` 全部成功；各构建 job 日志确认前端检出 `6242d0b`
- [x] 校验两仓 Release 各 11 个资产均已正式发布（草稿关闭、非预发布），`SHA256SUMS.txt` 中 10 个二进制摘要与 GitHub 资产 `sha256` 摘要完全一致；抽检下载 `fanqie-server-2.0.1-windows-amd64.exe`，本地 `Get-FileHash` 与清单摘要 `d7647b06…4278f` 一致
- [x] 前端公开仓库 `main` 已由发布工作流同步 `version.json`（`3fa56f8`），内容为 `{"version":"2.0.1","notes":"2.0.1 修复了短剧竖屏模式下的三处全屏显示问题，并更新了 README 的预览截图与听书字体说明。"}`

## 5. 已知限制与回滚

- 本次验证为真实样式表 + 最小 DOM 的 Headless Chrome 布局验证；未进行真机全屏手测，macOS / Linux 桌面端未经真机手测。
- 回滚到 `v2.0.0` 仅需回退 `src/styles/drama-theater.css` 的样式改动；不涉及数据迁移或不可逆变更。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v2.0.1
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.1
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：2026-12-22T23:26:39Z（北京时间 2026-12-23 07:26）。
- 发布工作流：https://github.com/Linmord/fanqie-go/actions/runs/51196709374（success）
- 本次未替换当前机器上正在运行的本地实例；2.0.1 产物可从上述 Release 下载。
