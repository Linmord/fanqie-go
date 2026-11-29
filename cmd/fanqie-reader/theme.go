package main

import "github.com/egoist/mygo/ui"

// 设计令牌：与 DESIGN.md 一一对应。改配色或字号阶梯只改这里。
type theme struct {
	Base   ui.Color // 窗口底色
	Panel  ui.Color // 面板、浮条
	Text   ui.Color // 正文
	Muted  ui.Color // 次要信息
	Accent ui.Color // 当前选中、可点
	Line   ui.Color // 唯一允许的细线
}

var themeDark = theme{
	Base:   ui.Hex("#17181A"),
	Panel:  ui.Hex("#1E2023"),
	Text:   ui.Hex("#D8D5CE"),
	Muted:  ui.Hex("#8A867E"),
	Accent: ui.Hex("#8FA9C9"),
	Line:   ui.Hex("#2B2D30"),
}

var themeLight = theme{
	Base:   ui.Hex("#FAF8F3"),
	Panel:  ui.Hex("#FFFFFF"),
	Text:   ui.Hex("#1F1E1B"),
	Muted:  ui.Hex("#6B675F"),
	Accent: ui.Hex("#3E5C80"),
	Line:   ui.Hex("#E2DED6"),
}

// 字号阶梯
const (
	fontBodyDefault = float32(19)
	fontChapter     = float32(28)
	fontUI          = float32(14)
	fontSmall       = float32(12)
)

// 行距与间距
const (
	lineBody    = float32(1.9)
	lineUI      = float32(1.45)
	paraGap     = float32(17) // ≈0.9 行
	pageTop     = float32(48)
	pageBottom  = float32(72)
	pageSide    = float32(24)
	measureEm   = float32(38) // 每行最多 38 个汉字
	stripHeight = float32(44) // 底部浮条
)

// 字体族：Windows 家族名
const (
	familySong = "SimSun"          // 宋体
	familyKai  = "KaiTi"           // 楷体
	familyHei  = "Microsoft YaHei" // 雅黑
)

// pickTheme 按当前模式选色板。
func pickTheme(dark bool) theme {
	if dark {
		return themeDark
	}
	return themeLight
}
