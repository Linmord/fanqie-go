# 番茄桌面 2.0.6 发布说明与审阅稿

> 状态：审阅稿（待三 bot 审核与正式发布）
> 更新日期：2026-12-26
> 目标版本：`v2.0.6`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次两仓 `release/v2.0.6` 分支文案逐字节一致，合并后生效

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.5` 发布基线 `aaf9d72` | PR #15（`feat/v2.0.6-player-improvements`，合并提交 `6caeae6`）与 PR #16（`fix/drama-buffer-stall`，head `20aeb34`，合并提交 `61af1d2`）已合入 `main`；版本与说明提交更新 `package.json`、`package-lock.json`、`version.json`、`.github/release-notes.md` 到 `2.0.6` |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.5` 归档基线 `bd7d839` | PR #16（`feat/v2.0.6-player-improvements`，head `15c7d1a`，合并提交 `9a2967e`）已合入 `master`；发布说明提交更新 `.github/public-release-notes.md`，本文件同步更新 |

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
- 三 bot 审核：待安全检查、PR 评审、发行说明在发布 PR 下贴评论。
- 已知风险：预热未完成就快速切集会走普通加载；预建 MSE 会话在接管后仍保持半核直到本次转码结束（已在对外注意事项说明）；`tests/dramaControllerPrewarm.test.mjs` 直接 import `esbuild` 但未写入 `package.json`；“已预载”徽标悬停 title 若指向相邻集文案有偏差（aria-label 正确）留待下版。
- 稳定性补充：源获取重试为总共最多尝试 6 次（首次 + 最多 5 次重试）。

## 5. 回滚

- 本版无不可逆数据格式变更；可直接回退到 `v2.0.5` 产物。`*.invalid-*.mp4` 隔离文件与流式缓存可安全清理或重新下载。

## 6. 实际发布信息

- 待发布：合并双仓 release/v2.0.6 PR、打 `v2.0.6` tag、等待双仓 Release 与 `version.json` 同步后补充。
