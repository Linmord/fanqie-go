Vite 前端 + Go 后端；桌面版是系统 WebView2 原生窗口，不打包 Chromium，十几 MB。

新增：
· 桌面版带应用图标与版本信息
· 听书倍速到 3x，新增「历史」页与榜单首页，支持整本离线下载

修复：
· 书籍状态一直误显示「已完结」
· 只打开过书封页的书不出现在历史页
· 历史数据改用番茄的阅读进度接口，不再只依赖云书架

Windows 双击 `fanqie-desktop-*-windows-amd64.exe` 即用；macOS 下 `fanqie-desktop-*-darwin-*`（首次打开需右键「打开」绕过未签名限制）；Linux 请用 `fanqie-server-*`，加 `-open` 会在浏览器里打开同一个界面。
