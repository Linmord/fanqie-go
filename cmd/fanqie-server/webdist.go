// 前端构建产物编译进二进制：拿到一个可执行文件就能当客户端用，
// 不用再带 static 目录。
//
// CI 里先 `npm run build:web`，再把 dist 复制到 cmd/fanqie-server/webdist/。
// 本地没复制过时只放着 .gitkeep，embeddedFrontend 返回 false，
// 仍然可以用 -static 指向任意 dist 目录。
package main

import (
	"embed"
	"io/fs"
)

//go:embed all:webdist
var embeddedWeb embed.FS

// embeddedFrontend 返回嵌在二进制里的前端；没有 index.html 时返回 false。
func embeddedFrontend() (fs.FS, bool) {
	sub, err := fs.Sub(embeddedWeb, "webdist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
