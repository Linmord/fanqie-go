# 番茄桌面 2.0.0 发布说明与审阅稿

> 状态：`v2.0.0` 发布准备中，待发布 PR 合并与 tag 构建完成
> 更新日期：2026-12-23
> 目标版本：`v2.0.0`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`）

## 1. 基线与范围

| 仓库 | 功能 PR | 合并提交 | 本版范围 |
| --- | --- | --- | --- |
| `Linmord/fanqie-desktop`（前端） | [#8](https://github.com/Linmord/fanqie-desktop/pull/8) `feat/offline-downloads-reader-ux` → `main` | `67b7df0` | 73 个文件（+18360 / -1352） |
| `Linmord/fanqie-go`（网关 / 桌面壳） | [#6](https://github.com/Linmord/fanqie-go/pull/6) `feat/offline-downloads-pure-go-media` → `master` | `449e051` | 66 个文件（+7375 / -1743） |

本版在 `v1.7.0` 基础上完成剧场三栏、无边框画中画、下载中心与离线媒体链路，并统一通过 `release/v2.0.0` PR 完成版本号、README 与发布说明更新。

## 2. 核心变更

对外可读的完整版本说明见 `.github/public-release-notes.md`，下面按工程模块列出审阅重点。

### 短剧剧场与播放器
- 重构 `.drama-page.theater-mode` 为三栏响应式剧场：简介栏、播放器、探索栏按窗体宽度自适应；侧栏默认保留贴边 peek，点击平滑滑出与收回，窗口缩放不溢出、不整栏消失。
- 竖屏播放器保持可用高度、横屏保持可用宽度；页内全屏与系统全屏下调整左右栏、播放器控件与选集抽屉布局，选集居中且不被侧栏覆盖，全屏点击侧栏外部关闭。
- 播放器整合原著链接、选集、收藏、赞、评、下载、弹幕与上一集/下一集/切屏；控制区随进度条隐藏，全屏下「简」「探」保持可用。
- 修复键盘空格暂停/继续、方向键控制与 0.5x–3x 倍速；倍速、弹幕、画面比例、音量与进度按账号记忆。
- 修复系列剧切季/切集映射、其他改编分组、右侧栏顺序与「其他改编」分组展示、评论徽章与表情弹幕渲染。

### 无边框画中画
- 新增 `cmd/fanqie-app/pip_window.go`：Windows 独立置顶 WebView2 顶层窗口，DWM 圆角、无边框、原生拖动/缩放，提供 `goPipIsOpen` 心跳与窗口自愈；非 Windows 平台由 `pip_window_other.go` 提供空实现以保持交叉编译。
- 主窗体退出时回收 PiP 窗口与服务端进程；`WM_DESTROY` 处理避免多 WebView 残留进程。
- 前端 `DramaPipOverlay` 支持弹幕层、0.5x–3x 倍速、弹幕开关、自动隐藏工具条、关闭与缩放拖动；通过 `pip=1` 与 `fanqie:player-prefs` / `fanqie:pip-prefs` 和主播放器双向同步，主窗体最小化仍持续播放，切集/跨季可继续。

### 下载中心与离线
- 新增 `/downloads` 页面、`DownloadTasks` 全局任务条、`downloadCenter` / `downloadMetrics` / `downloadRestore` 服务与 `offlineDownloads` 状态管理。
- 统一短剧、听书、漫画任务的队列、进度、速度/ETA、暂停、继续、取消、失败重试、重启恢复与清除；支持选集/范围/清晰度。
- 书架补充章节/集数进度、更新角标与批量删除进度/中止；已缓存漫画与听书音频离线页兼容，旧缓存与旧设置迁移。
- 短剧按清晰度独立缓存、下一集预热与切季自动续播；播放优先最高已缓存档，显式选档不静默降级。

### 纯 Go 媒体链路
- 移除 ffmpeg / ffprobe 外部组件配置与调用；新增 `internal/dramavid/cenc.go`、`direct.go`、`probe.go`、`vvc.go` 与 `cmd/fanqie-server/drama_cenc.go`，完成 CENC Range 解密直出、H.264 缓存、HEVC/VVC 探测与 VVC 封装规范化。
- 新增 `github.com/gen2brain/h265 v0.3.3` 依赖；短剧官网公开回退与新版 App v5 签名取流并存，多档清晰度与 Range 缓存路径完整。
- 前端新增 `wasm/bvc2/`、`public/workers/bvc2-worker.js` 与 `dramaTranscode.ts`，将 VVC/HEVC 本地片源转为 H.264/AAC；FFmpeg（LGPL）与 x264（GPL）许可已写入 `THIRD_PARTY_NOTICES.md`。
- `/heic-img` 兼容 CDN 直接返回 JPEG、PNG/GIF 纯 Go 转 JPEG，修复 `.heic` 头像/配图 502；补齐跨域与缓存测试。

### 阅读、听书与界面
- 阅读器完善双页/自动阅读布局、返回优先级、四角与侧边热区避让正文、开书翻页动画与离线缓存面板。
- 听书/真人主播识别、口播稿全屏、字幕 cue 同步、统一音量控制与迷你播放器贴边收起。
- 统一四点加载动画、消息提示、更新检查与玻璃卡片弹出层；重做「开源与关于」弹窗并适配浅深色与全部阅读主题。

## 3. 接口与兼容性

### 前端路由与入口
- 新增 `/downloads` 下载中心与全局下载任务入口。
- 新增 `DramaPipOverlay` 画中画页面模式（`?pip=1`），与主播放器通过 `fanqie:player-prefs` / `fanqie:pip-prefs` 同步。

### 网关 / 桌面壳
- 新增 `cmd/fanqie-app/pip_window*.go`，Windows 使用独立置顶 WebView2 窗口；其他平台保留 stub。
- 增加媒体 CENC 解密、H.264 缓存、HEVC/VVC 探测与 VVC 规范化逻辑；`/heic-img` 行为增强并保持既有 URL 接口。
- `go.mod` 新增纯 Go H.265 依赖 `github.com/gen2brain/h265 v0.3.3`。

### 数据与迁移
- `package.json`、`package-lock.json`、`version.json` 统一为 `2.0.0`；版本说明与公开 Release 保持一致。
- 旧账号、书架、下载缓存、清晰度无后缀缓存与旧版播放偏好保持兼容；新增的画中画/剧场/离线状态不破坏旧数据。
- 版本历史与回滚：`v1.7.0` 为上一稳定版本；本版不删除旧数据，回退时忽略未知字段即可。

## 4. 验证记录

### 自动化校验（本机）
- 前端：`npm run typecheck` 通过
- 前端：`npm test` 通过（81 项）
- 后端：变更 / 新增 Go 文件 `gofmt` 通过
- 后端：`go vet ./internal/... ./cmd/fanqie-server/...` 通过
- 后端：`go test ./internal/... ./cmd/fanqie-server/... -count=1` 通过

### CI / PR
- [x] 前端功能 PR [#8](https://github.com/Linmord/fanqie-desktop/pull/8) CI 通过（run 51166999853）并合并到 `main`
- [x] 网关功能 PR [#6](https://github.com/Linmord/fanqie-go/pull/6) CI 通过（run 51166995435）并合并到 `master`
- [ ] 前端 `release/v2.0.0` PR 检查通过并合并
- [ ] 网关 `release/v2.0.0` PR 检查通过并合并
- [ ] 打 tag `v2.0.0`，六平台构建与双仓 Release 同步完成
- [ ] 校验两仓 Release 资产、`SHA256SUMS.txt`、`version.json` 与 `/healthz`

### 实机验证
- Windows x64 经多轮真实运行与手测：剧场三栏、侧栏 peek/滑出、全屏竖屏/横屏、选集抽屉、空格键与倍速、下载中心恢复、无边框画中画（拖动/缩放/最小化/同步/切集）均通过。
- macOS / Linux 由 CI 交叉编译，未经真机手测；Linux 桌面版依赖 GTK 3 / WebKitGTK 4.1 与 glibc 2.39+。

## 5. 已知限制

- 无边框应用内画中画仅 Windows 实现；macOS / Linux 保留平台 stub，不提供同等独立窗口。
- VVC/HEVC 本地转码由浏览器 WebAssembly 完成，低配设备首次转码耗时可能增加；已缓存 H.264 档位不受影响。
- macOS / Linux 桌面版由 CI 构建，未做真机手测；产物未签名，需按 README 的放行/执行权限提示操作。

## 6. 发布记录

- 功能 PR：`fanqie-desktop#8`、`fanqie-go#6`
- 发布 PR：待发布
- 公开 Release：待 `v2.0.0` 构建完成后回填
- 网关 Release：待 `v2.0.0` 构建完成后回填
