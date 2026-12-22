# 番茄桌面 2.0.1 发布说明与审阅稿

> 状态：`v2.0.1` 发布准备中（等待推送 tag 与发布工作流完成）
> 更新日期：2026-12-23
> 目标版本：`v2.0.1`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`）

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.0` 发布基线 `0880d0f` | README 截图与字体说明更新（`53db3bd`）、竖屏全屏样式修复（`a529cdb`），以及 `2.0.1` 版本号与发布说明更新 |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.0` 归档基线 `616b191` | 仅更新 `2.0.1` 发布说明与归档；Go 源码、数据格式与接口无变更 |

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

### PR / CI / Release
- [ ] 推送前端文档提交、修复提交与 `2.0.1` 版本提交到 `Linmord/fanqie-desktop:main`
- [ ] 推送网关发布说明提交并创建 `v2.0.1` tag
- [ ] 发布工作流六平台构建成功并正式发布双仓 Release
- [ ] 校验两仓 Release 资产、`SHA256SUMS.txt` 与 `version.json`

## 5. 已知限制与回滚

- 本次验证为真实样式表 + 最小 DOM 的 Headless Chrome 布局验证；未进行真机全屏手测，macOS / Linux 桌面端未经真机手测。
- 回滚到 `v2.0.0` 仅需回退 `src/styles/drama-theater.css` 的样式改动；不涉及数据迁移或不可逆变更。

## 6. 实际发布信息

- 待发布完成后回填：双仓 Release 地址、`v2.0.1` tag 提交、发布工作流 run 与资产校验结果。
