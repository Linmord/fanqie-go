# 番茄桌面 2.0.3 发布说明与审阅稿

> 状态：`v2.0.3` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-24
> 已发布版本：`v2.0.3`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次与前端 `main` 上的文案逐字一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.2` 发布基线 `e5d5867` | PR #11（`release/2.0.3`，head `7a9e53b`）以合并提交 `836e50f` 合入 `main`：短剧封面改走网关 `/cover-img/` 缓存地址、服务端版（浏览器访问）改用原生视频画中画并移除 document PiP 旧实现与样式镜像、发行说明与版本号更新；版本号在合并前已更新为 `2.0.3`，`version.json` 由发布工作流同步（`8f25365`） |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.2` 归档基线 `fcf6d14` | PR #11（`release/2.0.3`，head `4612c56`）以合并提交 `378406f` 合入 `master`：解 HTML 转义修复正文插图 502、新增 `/cover-img/` 封面转发缓存、封面回源签名/重定向校验与 256MB 容量上限、发布说明收尾，以及本次归档 |

本版同时包含前端与网关改动，PR diff 概览：前端 15 个文件 +554 / −666，网关 9 个文件 +1046 / −26。两个仓库统一按 `v2.0.3` 重新构建与发布全部桌面端、服务端产物。

## 2. 核心变更

### 正文插图
- 修复漫画正文插图（如页尾图）加载失败 / 502：章节 HTML 图片地址里的 `&amp;` 转义未还原导致签名失效，已统一解转义，并修正 `novel-pic-r` 图片的错误回落地址（不再拼不存在的 `/origin/novel-pic-r`）。
- 网关新增 `UnescapeImageURL` / `OriginImageURLFor` / `NormalizeImageURLs` / `NormalizeComicImage` 统一归一化入口；章节目录侧车元数据与章节缓存读出时就地归一化，老缓存无需清缓存重新下载。

### 封面缓存
- 网关新增 `GET /cover-img/<base64url(去签名地址)>?src=<当前签名地址>`：按去掉轮换签名后的地址做稳定 key 落盘，命中直接返回并带 `immutable` 长缓存，容量上限 256MB（超出按最旧淘汰）。
- key 仅允许 base64url 且解码后必须是不带 query/fragment 的番茄 CDN 地址（阻挡 SSRF 与路径穿越）；命中不读取 `?src=`，未命中才带签名 `src` 回源并逐跳校验重定向；上游 404 透出 404、其余失败 502；同一 key 并发只回源一次。
- 前端短剧播放页背景封面与系统媒体封面 artwork 改走缓存地址，换集不再向源站重复取图；Vite 开发代理补齐 `/cover-img`。

### 画中画
- 服务端版（浏览器访问）点画中画改为弹出浏览器原生视频画中画小窗（无浏览器标题栏，使用浏览器自带控件，不含弹幕、倍速、分辨率等自定义界面）。
- 桌面客户端仍使用无边框原生画中画窗口；离开短剧播放页自动收成页内画中画浮窗、回到播放页恢复的体验保持不变，页内浮窗进度交棒与防双播逻辑保留。
- 移除依赖浏览器文档画中画的旧实现及其样式镜像代码；修复进度回调陈旧闭包、换剧串台、封面背景带 `?src=` 回源与 CSS `url` 转义。

## 3. 接口与兼容性

- 网关新增 `/cover-img/` 路由与缓存；前端与网关需一起升级（旧网关配新前端会导致封面取图失败）。
- 数据格式、已有缓存与账号数据保持兼容（旧章节缓存里的插图地址会在读取时自动修正），可直接覆盖安装或替换桌面版 / 服务端程序。
- 无新增依赖、无构建流程变更；`package.json`、`package-lock.json`、`version.json` 与发布说明统一更新到 `2.0.3`。

## 4. 验证记录

### 自动化校验（本机，合并前）
- 前端：`npm run typecheck`（`tsc -p tsconfig.check.json`）✅ 0 错误
- 前端：`npm test` ✅ **156 / 156**
- 前端：`npm run build`（Vite 6.4.6）✅ 构建成功，仅有既有的动态导入与 chunk 体积提示
- 网关：`gofmt -l` ✅ 干净
- 网关：`go test -count=1 ./internal/... ./cmd/...` ✅ 通过（24 个包中 17 个含测试包全部 ok、7 个无测试文件；352 个顶层用例含 65 个子测试共 417 项通过，1 个联网用例 `TestLiveSearch` 跳过，0 失败；`cmd/fanqie-app` 以 `CGO_ENABLED=1` 跑齐）

### PR 与评审
- 前端 PR #11（head `7a9e53b`）与网关 PR #11（head `4612c56`）均已复审通过，`mergeable` 为 `MERGEABLE`、`mergeStateStatus` 为 `CLEAN`，两仓均以合并提交合入、零冲突。
- 审阅 bot 的安全检查、PR 评审、发行说明结论均为通过。

### CI / Release
- [x] 前端 PR #11 以合并提交合入 `Linmord/fanqie-desktop:main`：`836e50f`（2026-12-24T02:15:32Z）；PR 检查「类型检查与构建」success（[run 51489126794](https://github.com/Linmord/fanqie-desktop/actions/runs/51489126794)）
- [x] 网关 PR #11 以合并提交合入 `Linmord/fanqie-go:master`：`378406f`（2026-12-24T02:15:47Z）；PR 检查「格式检查与测试」success（[run 51489130245](https://github.com/Linmord/fanqie-go/actions/runs/51489130245)）
- [x] 合并后核对 `main` 上 `version.json` 与 `package.json` 均为 `2.0.3`
- [x] 在 `fanqie-go` 基于 `origin/master` 的 `378406f` 创建并推送**注解** tag `v2.0.3`（tag 对象 `3bbaa4e`），触发发布工作流
- [x] 合并后 CI 为绿：网关 `master` CI [run 51489816582](https://github.com/Linmord/fanqie-go/actions/runs/51489816582) success；前端 `main` 合并提交 CI [run 51489780112](https://github.com/Linmord/fanqie-desktop/actions/runs/51489780112) success；前端 `main` 同步 `version.json` 后 CI [run 51490454773](https://github.com/Linmord/fanqie-desktop/actions/runs/51490454773) success
- [x] 发布工作流成功（[run 51489852289](https://github.com/Linmord/fanqie-go/actions/runs/51489852289)）：12 个 job（准备草稿、6 个 Go 交叉编译、4 个桌面端打包、发布 Release）全部 success；构建日志确认前端检出 `836e50f0e9ce13f217b1da212b0a00f1381d8f00`
- [x] 校验两仓 Release 各 11 个资产均已正式发布（草稿关闭、非预发布）；两仓 `SHA256SUMS.txt` 内容一致，其中 10 个二进制摘要与两仓 GitHub 资产 `sha256` 摘要逐条比对完全一致（各 10/10，无差异）
- [x] 前端公开仓库 `main` 已由发布工作流同步 `version.json`（`8f25365`），内容为 `{"version":"2.0.3","notes":"2.0.3 修复了漫画正文插图加载失败，封面改走网关缓存不再每集回源，服务端版（浏览器访问）模式画中画改用浏览器原生视频画中画小窗。"}`；两仓发布说明文件 blob 哈希一致（`fad92e06af1e4692a3cf081a3277e56dec1ae769`）

## 5. 已知限制与回滚

- Windows x64 已在本机经多轮手测与自动化测试验证；macOS / Linux 桌面版由 CI 构建，未经真机手测。Linux 桌面版需要 GTK 3 / WebKitGTK 4.1 与 glibc 2.39+。
- 本版前端与网关必须一起升级，不可只升级一侧（`/cover-img/` 为 2.0.3 新增网关路由）。
- 回滚到 `v2.0.2` 需同时回退前端 `836e50f` 与网关 `378406f` 合并提交（或直接使用 `v2.0.2` 产物）；不涉及数据迁移或不可逆变更，旧章节缓存中的插图地址在读取时会自动修正。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v2.0.3
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.3
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：2026-12-24T02:20:00Z（北京时间 2026-12-24 10:20），前端仓 02:20:01Z。
- 发布工作流：https://github.com/Linmord/fanqie-go/actions/runs/51489852289（success）
- 本次未替换当前机器上正在运行的本地实例；2.0.3 产物可从上述 Release 下载。
