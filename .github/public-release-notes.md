Go + React + TypeScript + Webview_go

**App 接口全部恢复**（上游贡献 [#16](https://github.com/MoYiC6/fanqie-desktop/pull/16)、[#15](https://github.com/MoYiC6/fanqie-desktop/pull/15)）

- 新版请求签名 x-gorgon / x-helios / x-medusa，逐字节对齐上游实现，8 组向量单测校验（branch 0 / 2 都覆盖）
- 设备按新画像在 log5-applog-lq 注册，旧画像缓存自动作废并重新注册
- 正文改走单章接口 `reader/full/v`：批量接口 `batch_full` 自 2026-12 起对所有设备返回 code 110
- 修了「某章只有开头、点重新加载也没用」：一部分书的 App 正文是 `<article>` 片段形态（没有 `</html>`），此前被当成截断整章作废、退回网页只拿到约 150 字预览，现在按标签是否配对判截断

结果是搜索、推荐、听书音色与音频地址、正文全部恢复——这一版之前它们一律拿不到数据。

**短剧**

- 书城短剧推荐入口、播放页与本地转码

**阅读器**（上游贡献 [#14](https://github.com/MoYiC6/fanqie-desktop/pull/14)、[#9](https://github.com/MoYiC6/fanqie-desktop/pull/9)）

- 四种阅读主题：羊皮纸 / 护眼绿 / 雾蓝 / 墨黑，主题色块两行排列，墨黑按深色处理
- 导入字体：设置面板导入 ttf/otf、切换与删除，正文字体按 `custom:<id>` 记录
- 书架分组：分组栏筛选、右键书籍移到分组、右键分组重命名或删除，数据存 `shelf_groups.json`
- 正文疑似截断时给出提示与「重新加载」入口

**平台可用性**：只有 Windows x64 经过本机验证；macOS / Linux 桌面版由 CI 交叉编译产出，未经真机测试。

没签名：Windows 在 SmartScreen 点「仍要运行」，macOS 在「隐私与安全性」放行，报损坏执行 `xattr -cr <文件>`，Linux 先 `chmod +x`。数据在系统配置目录，加 `-data-dir ./data` 变绿色版。
