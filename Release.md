# 番茄桌面 2.0.5 发布说明与审阅稿

> 状态：`v2.0.5` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-25
> 目标版本：`v2.0.5`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次与前端 `main` 上的文案逐字一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.4` 发布基线 `5528374`（tag `v2.0.4` 对应 `5b1df20`） | PR #13（`feat/drama-p1-3-all`，合并提交 `ed1d82e`）与 PR #14（`feat/drama-explore-seasons`，head `2868704`，合并提交 `bd3c1cf`）已合入 `main`；发布提交 `aaf9d72`（`release: 升级 2.0.5`）直接推送 `main`：`package.json`、`package-lock.json`、`version.json`、`.github/release-notes.md` 更新到 `2.0.5` |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.4` 归档基线 `16f0daf` | PR #15（`feat/drama-p1-3-all`，head `7d24b47`，合并提交 `919d5b7`）已合入 `master`；发布说明提交 `e3adc01`（`release: 准备 2.0.5 发布说明`）及本归档提交 |

本版将短剧播放器三阶段优化、合集多季（含无原著短剧）与播放器细节修复一起发布。

## 2. 核心变更

### 播放器第一期：切集秒开与边下边播
- 后端 `/drama-stream` 对 CENC 加密内容边下载边解密输出，普通直连源透传 Range；新增 2 GiB LRU 流式块缓存（默认 2 GiB，按块分片落盘、合并 in-flight 请求、播放完成后校验并转正为 `.mp4`）。
- 编码选档：同一清晰度下优先 H.264 / 原生 HEVC，再退到需转码编码；流地址统一带 `hevc=0/1` 契约，混合编码档位使用独立缓存键；`/drama-source` 允许 VVC 流式 CENC Range。
- `warmDrama` 改为轻预热（moov + 首块），覆盖后面最多 3 个已解锁剧集；`needUnlock` 取自目录字段 OR，仅自动选集与预热会跳过锁定集。
- 前端普通切集原地复用同一 `<video>`（无重建、无 380ms 滑屏），保持倍速/音量/静音/画面比例；`playEpisode` 并行起播不等 `dramaPlay` 串行返回，并加请求序号防护防连点串集。

### 播放器第二期：VVC / HEVC 流式 WASM 转码（fMP4 + MSE）
- 在 `wasm/bvc2` 增加 C 层流式输入/输出 API，Worker 分片产出 fMP4（init + moof/mdat），前端 `MseStreamSession` 通过 MSE 边转边播，支持 Range 拉流、背压（>20s 暂停 / <8s 恢复）、分段 append 与配额回收、seek/重启（tfdt 偏移）；完整转完的流才上传 `/drama-cache`。
- 无 MSE / 浏览器无法直接解码的平台保留整段转码 fallback（旧 `type:'transcode'` 兼容）。

### 播放器第三期：全剧无缝连播
- 新增 `DramaSeriesEngine`（单 `<video>` + 单条全剧时间轴 MSE）与后端纯 Go MP4 无损重封装：`/drama-remux` init + 分段接口，无需 ffmpeg 外部进程；稀疏关键帧按实际窗口回传并带 `X-Drama-Segment-Start/End` 与 `X-Drama-Episode-End`，越界返回 204，前端自动退避重试与游标只进不退。
- 全剧模式支持总进度条、拖到任意集、集内进度切换、暂停/播放、倍速、画面比例、弹幕按当前集偏移/时长、切清晰度保持进度与播放态、跨集续播与关窗/重载恢复。
- 全剧模式适配桌面自有画中画窗口：`pipSeriesMode=1` + `pipGlobalTime` 启动引擎连续跨集，`pipPlaying` 传递播放态，关窗按当前集/集内进度与播放态接回；PiP 隐藏原生 controls 并提供走 `seekGlobal` 的进度条/±15s，主窗与 PiP 切集/画质双向同步且后台不重复拉流。
- 引擎层对外部 `<video>` 的非内部 `seeking` 做兜底转 `seekGlobal`；`DramaControls` 键盘方向键在全剧下走引擎。

### 无原著短剧合集多季与细节修复
- 后端新增 `dramaSeasons`：通过 `book_pack_fields/inner_feed_detail`（及 `series_detail_info`）读取 `album_series_ids` / `series_in_album_order` / `album_serial_count`，逐季 `VideoSeriesV2` 取标题与集数；单季失败不缓存 partial、不跳号、无随机兜底。
- 前端选集面板季条、探索栏右侧「系列剧」与「切换剧」抽屉共用 `visibleSeriesGroups` 回退合集季列表；季号识别认 `title`/`label`、中文数字补 `百零〇两`，「第十一季」不再排成第一季；`relatedAlbumId` 缺失用 `res.albumId` 归并。
- 全剧模式左上角「全剧连播」徽标改为随底部控制栏显隐；锁集弹窗去掉不可达的伪「去解锁」，改为官方 App 解锁说明与「接着播已解锁集」；`DramaMediaController` 外部 `<video>` 同步 `volumechange` 与 `loadedmetadata` 音量/倍速/画面比例。
- 安全与稳定性：短剧 HTTP 路由加 token/同源/`Sec-Fetch-Site` 校验，502 错误脱敏，`/drama-remux` 的 `dur<=120` 与 moov/表 count 分配前校验，`StreamCache` finalize 防覆盖与代际防护，fMP4 splitter 64 MiB 上限，`tfdt` 负值钳制到 0。

## 3. 接口与兼容性

- 前端流地址统一 `hevc=0/1`；新增 `/drama-remux` 分段接口，`/drama-stream`、`/drama-source`、`/drama-cache`、`/drama-progress` 沿用并需要本机 token 与同源/同站请求；WebSocket 新增 `dramaSeasons`。
- 建议服务端与页面一起升级到 `2.0.5`；旧服务端配新页面仍可分集播放，但全剧连播、边转边播与合集多季切换不可用。
- 流式块缓存默认上限 2 GiB（LRU，自动清理最久未看临时分片，不删已下载正式剧集）；无新增外部运行时依赖、不引入 ffmpeg。

## 4. 验证记录

- 前端：`npm run typecheck` 通过；`npm test` 209/209 通过；`npm run build:web` 成功（Vite 仅 chunk 体积提示）。
- 网关：`go build ./internal/...` 及非 GUI cmd 通过；`go test -count=1 ./internal/...` 与非 GUI cmd 共 18 个含测试包全部 ok；CI 的 gofmt/go vet 已通过。
- 本地实装：`2.0.4-local-221/222/223` 均构建并启动，`/healthz` 校验 version 与前端资源一致；`2.0.4-local-223` 用于验证探索栏季分组、全剧设置与桌面画中画改动。
- 联调实测（前期整合 worker）：真实后端 + 无头 Edge 验证 `dramaSeasons` 返回 11 季、`/drama-remux` init/segment 与 ffmpeg 拼接解码正常、全剧单 video 连续播放跨集、1080p HEVC 走 WASM 流式转码兜底。
- 三 bot 审核：安全检查（无阻断，2 项低危已修）、PR 评审复审通过（https://github.com/Linmord/fanqie-desktop/pull/14#issuecomment-8058978189）、发行说明复查无误（https://github.com/Linmord/fanqie-desktop/pull/14#issuecomment-8058883976）。
- 已知限制：WebView2 真机上的全剧 PiP 跨集/关窗接回未由 CI 覆盖，仍需发版后手测；全剧模式暂不支持页内浮窗；《算死仙》合集实际返回 11 个可播季（官方标称 12 季，第 12 季下架）。
- CI / Release：frontend `main` `aaf9d72`（升级 2.0.5）与 `d3decde`（version.json 同步）CI 均 success；fanqie-go `master` `e3adc01` / `bd7d839` CI success；发布工作流 [run 51743393586](https://github.com/Linmord/fanqie-go/actions/runs/51743393586) success；注解 tag `v2.0.5`（tag 对象 `fbcb59b`）指向 `bd7d839`。

## 5. 回滚

- 本版无不可逆数据格式变更；回滚可直接使用 `v2.0.4` 产物。流式缓存与 `/drama-remux` 缓存位于数据目录内，可安全删除重建。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v2.0.5
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.5
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：网关仓 2026-12-25T07:00:53Z，公开仓 2026-12-25T07:00:55Z（北京时间 2026-12-25 15:00）。
- 发布工作流：https://github.com/Linmord/fanqie-go/actions/runs/51743393586（success，12/12 job）。
- 校验：两仓 `SHA256SUMS.txt` 逐字一致（sha256 `3c6b0576…`，1006 字节，10 条摘要），10 个二进制逐条与两仓 GitHub asset digest 一致（10/10）；两仓 Release 正文一致；`fanqie-desktop` `main` 已由工作流同步 `version.json` 到 `2.0.5`（提交 `d3decde`）。
- 本机已用官方资产替换运行实例：`D:/AI work/_repos/fanqie-go/dist/fanqie-desktop-2.0.5-windows-amd64.exe`（sha256 `420e4481…`）启动，内置服务 `127.0.0.1:16372` `/healthz` 返回 `{"ok":true,"version":"2.0.5","methods":115}`。
