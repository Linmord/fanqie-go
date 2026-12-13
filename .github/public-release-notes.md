Go + React + TypeScript + Webview_go

**修复多平台构建**

- 1.5.8 给 ffmpeg/ffprobe 加隐藏控制台时，把 Windows 专用的 `SysProcAttr` 字段写进了跨平台文件，导致 Linux/macOS 编译失败、Release 只出了 Windows。
- 现已把 `hideCmd` 拆到 `hide_windows.go` / `hide_other.go`，六个平台（Linux x64/arm64、macOS Intel/Apple Silicon、Windows x64/arm64）恢复构建。

**听书播放器**

- 双击正文段落直接开始听书：同书跳到该段，听的是另一本书时直接切到新书并从该段播，切书时音色按新书重拉。
- 播放栏音色收成图标按钮（点开才列名字），加倍速按钮（0.75→1→1.25→1.5→2→2.5→3 循环），进度条可点击/键盘 seek。
- 预览改成上下三段正文 + 高亮逐段推进，只在切章时播从底部滚入的动画，段落推进不再整块闪。

**其它**

- 导入字体：WebSocket 单条读上限从 1MB 提到 64MB，大字体不再提示「与本地服务连接断开」。
- 桌面壳改 GUI 子系统（`-H windowsgui`），启动不再弹控制台黑框。

**平台可用性**：Windows x64 经本机验证；macOS / Linux 桌面版由 CI 交叉编译产出，未经真机测试。

未签名：Windows 在 SmartScreen 点「仍要运行」，macOS 在「隐私与安全性」放行，报损坏执行 `xattr -cr <文件>`，Linux 先 `chmod +x`。数据在系统配置目录，加 `-data-dir ./data` 变绿色版。
