# 番茄桌面 2.0.4 发布说明与审阅稿

> 状态：`v2.0.4` 已正式发布，发布记录与验收结果已归档
> 更新日期：2026-12-24
> 已发布版本：`v2.0.4`
> 完整对外文案：`.github/public-release-notes.md`（前端仓库同名文件：`.github/release-notes.md`），本次与前端 `main` 上的文案逐字一致

## 1. 基线与范围

| 仓库 | 基线 | 本版范围 |
| --- | --- | --- |
| `Linmord/fanqie-desktop`（前端 / 公开仓库） | `v2.0.3` 发布基线 `836e50f`（`version.json` 同步 `8f25365`） | 发布提交 `5b1df20`（`release: 升级 2.0.4`）直接推送到 `main`：`package.json`、`package-lock.json`、`version.json` 与 `.github/release-notes.md` 更新到 `2.0.4`，无前端源码改动；`version.json` 由发布工作流同步为 `5528374` |
| `Linmord/fanqie-go`（网关 / 桌面壳） | `v2.0.3` 归档基线 `854b0d2` | PR #12（`fix-mygo-webview2-user`，head `de98650`，合并提交 `6b00afb`）与 PR #13（`feat-webview2-userdata-folder`，head `9fc1c1a`，合并提交 `94bed87`）已合入 `master`：固定桌面端 WebView2 用户数据目录、旧版 EBWebView 迁移与遗留目录清理、本地补丁版 `webview_go`；发布说明提交 `b9da5df`（即 `v2.0.4` tag 指向提交）及本归档提交 |

本版改动集中在桌面端 WebView2 用户数据目录修复：`854b0d2..94bed87` 共 21 个文件 +28542 / −0（其中 PR #12 为 21 个文件 +28322，PR #13 为 2 个文件 +252 / −32）。两个仓库统一按 `v2.0.4` 重新构建与发布全部桌面端、服务端产物。

## 2. 核心变更

### WebView2 用户数据目录固定
- 桌面端（`cmd/fanqie-app`）、`cmd/fanqie-dev`、`cmd/fanqie-reader` 在创建任何窗口前调用 `webviewdata.Prepare()`，将 WebView2 用户数据目录统一固定为 `%LOCALAPPDATA%\fanqie-desktop\WebView2`，所有版本、所有窗口共用同一份登录态。
- `cmd/fanqie-dev` / `cmd/fanqie-reader` 同时调用 `mygo.App.SetName("fanqie-desktop")`，避免 MyGO 再按 exe 文件名在 `%LOCALAPPDATA%` 下另建目录。
- 修复每个新版本 exe 都会在 `%APPDATA%` 下按 exe 文件名生成一份新的 `EBWebView` 目录、升级后登录态丢失的问题。
- 新增本地补丁版 `third_party/webview_go`（`go.mod` 使用 `replace` 指向它），支持通过 `WEBVIEW2_USER_DATA_FOLDER` 固定 WebView2 的 userDataFolder。

### 旧版登录态迁移
- 首次启动（固定目录为空或仅有空目录骨架）时扫描 `%APPDATA%` 下旧版目录：优先当前 exe 同名目录，其次在 `fanqie-desktop` / `fanqie-server` / `fanqie-app` / `fanqie-dev` / `fanqie-reader` 及其带后缀版本的白名单目录中，选择最近修改且含非空 `EBWebView` 的目录。
- 同盘优先原子 `rename` 迁移；跨盘或 `rename` 失败时完整复制到固定目录外的临时目录，再原子改名到目标位置，避免半截 `EBWebView` 让下次启动误判已迁移。
- 迁移失败时本次启动把 `WEBVIEW2_USER_DATA_FOLDER` 回退到旧目录，固定目录保持为空、不删除任何旧目录，下次启动继续重试迁移。

### 清理旧版本遗留目录
- 仅在本次确实成功迁移过才清理旧目录；固定目录已有 profile 跳过迁移或迁移失败时一律不删除旧目录：只处理白名单 fanqie exe 目录，且要求目录内含 `EBWebView` 或为空壳；与固定目录路径重叠时跳过，不按通配符删除其它程序或用户数据。

### 并行调试
- 可通过 `FANQIE_WEBVIEW_DATA_DIR` 或 `WEBVIEW2_USER_DATA_FOLDER` 指定独立用户数据目录；固定 profile 没有单实例锁，同一时间只应运行一个 GUI 进程，或为并行调试分别指定独立目录。

## 3. 接口与兼容性

- 无 HTTP 路由、WebSocket 方法、数据格式或账号数据结构变更；前端源码无改动。
- 新增本地 `third_party/webview_go`（含 WebView2 / WebKit 头文件）并通过 `go.mod` `replace` 引用；无新增外部运行时依赖，无构建流程变更。
- `package.json`、`package-lock.json`、`version.json` 与两仓发布说明统一更新到 `2.0.4`。

## 4. 验证记录

### 自动化校验（本机，合并前）
- 前端：`npm ci` ✅ 227 个包安装完成
- 前端：`npm run typecheck`（`tsc -p tsconfig.check.json`）✅ 0 错误
- 前端：`npm test` ✅ **156 / 156** 通过
- 前端：`npm run build`（Vite 6.4.6）✅ 构建成功，仅有既有的动态导入与 chunk 体积提示
- 网关：`CGO_ENABLED=1 go test ./... -count=1` ✅ 通过（先构建未跟踪的 `cmd/fanqie-app/bin/fanqie-server.exe` 满足 `go:embed`；25 个包中 18 个含测试包全部 ok、7 个无测试文件，0 失败；`cmd/fanqie-app` 以 `CGO_ENABLED=1` 参与）
- 网关：新增 `internal/webviewdata` 测试全部通过（含固定目录、迁移成功/失败回退、旧目录清理范围用例）

### CI / Release
- [x] 前端发布提交 `5b1df20` 直接推送到 `Linmord/fanqie-desktop:main`，CI [run 51504532997](https://github.com/Linmord/fanqie-desktop/actions/runs/51504532997) success
- [x] 网关发布说明提交 `b9da5df` 推送到 `Linmord/fanqie-go:master`，CI [run 51504695061](https://github.com/Linmord/fanqie-go/actions/runs/51504695061) success
- [x] 在 `fanqie-go` 基于更新后的 `master` 提交 `b9da5df` 创建并推送**注解** tag `v2.0.4`（tag 对象 `66b4f05`），触发发布工作流；tag 指向 `b9da5dfd6e6c85345c66c95d8ca9a5f2ea35afdd`
- [x] 发布工作流成功（[run 51504719570](https://github.com/Linmord/fanqie-go/actions/runs/51504719570)）：12 个 job（准备草稿、6 个 Go 交叉编译、4 个桌面端打包、发布 Release）全部 success
- [x] 校验两仓 Release 各 11 个资产均已正式发布（`draft=false`、`prerelease=false`）；两仓 `SHA256SUMS.txt` 逐字一致（1006 字节，10 条摘要），各 10 个二进制摘要与两仓 GitHub 资产 `sha256` digest 逐条比对完全一致（10/10，无差异），`SHA256SUMS.txt` 自身 digest 亦与下载文件实测 sha256 一致
- [x] 前端公开仓库 `main` 已由发布工作流同步 `version.json`（`5528374`），内容为 `{"version":"2.0.4","notes":"2.0.4 修复桌面端每个新版本在 %APPDATA% 下新建 EBWebView 目录导致登录态丢失的问题：WebView2 用户数据现已固定到 %LOCALAPPDATA%\\fanqie-desktop\\WebView2，旧版登录态首次启动自动迁移并清理遗留旧目录。"}`；同步提交 CI [run 51505263295](https://github.com/Linmord/fanqie-desktop/actions/runs/51505263295) success
- [x] 两仓发布说明文件 blob 哈希一致：`041743ef73bc1640dfeda311544033c095bdb710`（`fanqie-go` `.github/public-release-notes.md` 与 `fanqie-desktop` `.github/release-notes.md`，tag/main 版本一致）

### 已知限制
- 本版为 Windows 桌面端 WebView2 修复，macOS / Linux 桌面版由 CI 构建，未经真机手测；Linux 桌面版需要 GTK 3 / WebKitGTK 4.1 与 glibc 2.39+。
- 旧版 EBWebView 迁移由单元测试覆盖，尚未在本机真实旧版目录上做手工升级实测。
- 固定 profile 没有单实例锁；同时启动多个 GUI 进程可能争用同一 WebView2 profile，并行调试请用环境变量指向独立目录。

## 5. 回滚

- 本版无数据格式与不可逆变更；回滚到 `v2.0.3` 可直接使用 `v2.0.3` 产物。注意旧版不读取固定目录 `%LOCALAPPDATA%\fanqie-desktop\WebView2`，若回滚后需要恢复登录态，需将其中 `EBWebView` 复制回旧版对应 `%APPDATA%\<exe 名>\EBWebView`。

## 6. 实际发布信息

- 公开仓库 Release：https://github.com/Linmord/fanqie-desktop/releases/tag/v2.0.4
- 网关仓库 Release：https://github.com/Linmord/fanqie-go/releases/tag/v2.0.4
- 双仓均包含 11 个资产：4 个桌面端（Windows x64、macOS Apple Silicon、macOS Intel、Linux x64）、6 个服务端（Windows x64/arm64、macOS Apple Silicon/Intel、Linux x64/arm64）与 `SHA256SUMS.txt`。
- 发布时间：网关仓 2026-12-24T04:00:29Z，公开仓 2026-12-24T04:00:30Z（北京时间 2026-12-24 12:00）。
- 发布工作流：https://github.com/Linmord/fanqie-go/actions/runs/51504719570（success，12/12 job）
- 本次未替换当前机器上正在运行的本地实例；2.0.4 产物可从上述 Release 下载。
