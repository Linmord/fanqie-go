# 番茄桌面 2.0.2 发布说明与审阅稿

> 状态：`v2.0.2` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-23
> 已发布版本：`v2.0.2`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次与前端 `main` 上的文案逐字一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.1` 发布基线 `3fa56f8` | PR #10（`release/2.0.2`，head `36e85f2`）以合并提交 `e5d5867` 合入 `main`：短剧选集与系列剧分季、窄屏短剧模式、画中画联动与页内浮窗、正文页惯性滚动，以及两轮手测与评审修复；版本号在合并前已更新为 `2.0.2`，`version.json` 由发布工作流同步（`f88ded9`） |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.1` 归档基线 `4958633` | 仅更新 `2.0.2` 发布说明（`c1ae12a`，即 `v2.0.2` tag）与本次归档；Go 源码、数据格式与接口无变更 |

本版是 `v2.0.1` 之后的功能版，全部改动集中在前端（`src/**`、`src/styles/**`、`tests/**` 与版本号三个文件），PR diff 概览 27 个文件 +5039 / −599。两个仓库统一按 `v2.0.2` 重新构建与发布全部桌面端、服务端产物。

## 2. 核心变更

### 短剧选集
- 选集面板改为半透明背景，选集时仍能看到画面，不再是整块实心遮罩。
- 系列剧支持分季：按季聚合集数（新增 `src/services/episodeSeasons.ts`），季条改为左右箭头切换，窄画布下不再挤压选集网格。
- 选集内每集卡片自带下载入口，与离线媒体库打通，选好集数即可直接下载。
- 选集面板按 9:16 竖屏画布对齐，打开面板不再带动左右两侧栏布局。
- 窄屏下「下载」工具卡按钮不再横向溢出，改为可换行布局并放大点击区域（40px）。

### 窄屏短剧模式
- 窗口宽度 760px 及以下自动进入短剧模式（新增 `src/services/dramaNarrowMode.ts`）：不改变窗口尺寸，播放器在页面内铺满整个内容区。
- 右侧切集条随控制条一起自动隐藏，不再常驻遮挡画面。
- 上下拖拽画面即可切上一集 / 下一集；配套移动端样式在 `src/styles/drama-theater-mobile.css` 与 `src/styles/index.css`。

### 画中画
- 画中画与播放状态、当前集、音量互相联动（`src/stores/dramaPip.ts`、`src/services/pipVolumeSync.ts`），从浮窗回到播放页时状态延续。
- 浮窗按画面比例自适应，支持四角拖拽缩放，音量与分辨率、倍速随主播放器同步。
- 新增页内画中画（不依赖浏览器原生画中画）与「回到播放页」入口，浮窗内同样显示弹幕。
- 修复项：音量回声（跨窗广播用 `origin + stamp` 信封，只有本地发起才广播，收到只应用不回写）、初始音量不继承与首帧静音、页内浮窗不显示弹幕、浮窗缺少分辨率入口、倍速在浮窗侧不生效、首次打开浮窗偶现黑屏、横竖屏切换时浮窗比例不跟随。

### 正文页滚动
- 漫画与小说正文支持拖拽甩动的加速度滚动（`src/components/Reader/useDragScroll.ts` + `velocity.ts`），松手后带惯性继续滑行，慢速拖动仍保持 1:1 跟手。
- 滚轮与触控板分别估速，触控板的小幅滚动不会被误判成鼠标滚轮而突然加速；单帧步长有上限。
- 评审修复（`36e85f2`）：翻页 / 首尾 / 方向键到界时取消惯性并放行原生行为，增量设上限，四类监听一一对应清理。

## 3. 接口与兼容性

- 无 Go 源码、WebSocket 方法或 HTTP 路由变更；服务端与数据格式保持 `2.0.0` / `2.0.1` 兼容。
- 无新增依赖、无构建流程变更；已有缓存、账号数据与播放偏好不受影响。
- 版本号统一更新：`package.json`、`package-lock.json`、`version.json`、发布说明同步到 `2.0.2`。

## 4. 验证记录

### 自动化校验（本机，合并前）
- 前端：`npm run typecheck`（`tsc -p tsconfig.check.json`）✅ 0 错误
- 前端：`npm test` ✅ **143 / 143**（合并前 133 项，复审修复新增 `tests/dramaPipStore.test.mjs` 与 `velocity` 断言至 143）
- 前端：`npm run build`（Vite）✅ 构建成功，仅有既有的 >500kB chunk 体积提示

### PR 与评审
- PR #10 由评审复审通过，head `36e85f2`，两次 `--no-ff` 合并均 ort 自动合并、零冲突。
- 评审遗留项（季表走后端轻接口、死代码 `moveToHost` / `createPipPlayer`、1.5s tick 白重渲染、`Drama/index.tsx` 拆分 `useDramaGestures()` 等 nit 与测试缺口）按建议留到 2.0.3。

### CI / Release
- [x] PR #10 以合并提交合入 `Linmord/fanqie-desktop:main`：`e5d5867`（2026-12-23T07:23:34Z）；PR 检查「类型检查与构建」success
- [x] 合并后核对 `main` 上 `version.json` 与 `package.json` 均为 `2.0.2`
- [x] 推送网关发布说明提交 `c1ae12a`（`.github/public-release-notes.md` 与前端 `main:.github/release-notes.md` blob 哈希一致，`9431d52`），创建并推送**注解** tag `v2.0.2`（指向 `c1ae12a`）
- [x] 网关 CI 工作流通过（[run 51275568707](https://github.com/Linmord/fanqie-go/actions/runs/51275568707)）
- [x] 发布工作流成功（[run 51275600497](https://github.com/Linmord/fanqie-go/actions/runs/51275600497)）：12 个 job（准备草稿、6 个 Go 交叉编译、4 个桌面端打包、发布 Release）全部 success；构建 job 日志确认前端检出 `e5d5867eb71086d31846db2d8a65b1fe1ff3728d`
- [x] 校验两仓 Release 各 11 个资产均已正式发布（草稿关闭、非预发布）；`SHA256SUMS.txt` 中 10 个二进制摘要与 GitHub 资产 `sha256` 摘要逐条比对完全一致（10/10，无差异）
- [x] 前端公开仓库 `main` 已由发布工作流同步 `version.json`（`f88ded9`），内容为 `{"version":"2.0.2","notes":"2.0.2 优化了短剧选集与系列剧分季，新增窄屏短剧模式与页内画中画联动，正文页（漫画与小说）滚动支持加速度与松手惯性，并修掉两轮手测发现的播放与联动问题。"}`

## 5. 已知限制与回滚

- Windows x64 已在本机两轮手测回归；macOS / Linux 桌面版由 CI 构建，未经真机手测。Linux 桌面版需要 GTK 3 / WebKitGTK 4.1 与 glibc 2.39+。
- 回滚到 `v2.0.1` 需回退前端 `e5d5867` 合并提交（或直接使用 `v2.0.1` 产物）；不涉及数据迁移或不可逆变更。
- 季表走后端轻接口（避免 `api.dramaPlay(id,'')` 触发预热转码）未在本版处理，属资源浪费而非正确性问题。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v2.0.2
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.2
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：2026-12-23T07:31:13Z（北京时间 2026-12-23 15:31），前端仓 07:31:14Z。
- 发布工作流：https://github.com/Linmord/fanqie-go/actions/runs/51275600497（success）
- 本次未替换当前机器上正在运行的本地实例；2.0.2 产物可从上述 Release 下载。
