package main

import "math"

// 画中画无边框小窗的等比缩放几何计算（与 Win32 解耦，便于单测）。
// 前端在四角/四边的热区按下鼠标后调用 goPipResizeFrom(edge, ratio)，
// 由桌面壳按锚点（对角/对边固定）等比计算新的窗口矩形。

type pipResizeEdgeSpec struct {
	dirX        int // -1 左边缘参与缩放，+1 右边缘，0 不参与
	dirY        int // -1 上边缘参与缩放，+1 下边缘，0 不参与
	corner      bool
	widthDriven bool // 非角热区：true=由水平位移定宽，false=由垂直位移定高
}

type pipResizeRect struct {
	left, top, right, bottom int32
}

func (r pipResizeRect) width() int32  { return r.right - r.left }
func (r pipResizeRect) height() int32 { return r.bottom - r.top }

const (
	pipResizeMinShort = 140
	pipResizeMinLong  = 200
	// pipResizeMargin 保底留白，避免窗口顶到工作区边缘无法再操作。
	// 初始定位与缩放松紧共用同一语义，避免默认窗口贴边后某个方向无法放大。
	pipResizeMargin = 8
)

func parsePipResizeEdge(name string) (pipResizeEdgeSpec, bool) {
	switch name {
	case "nw":
		return pipResizeEdgeSpec{dirX: -1, dirY: -1, corner: true}, true
	case "ne":
		return pipResizeEdgeSpec{dirX: 1, dirY: -1, corner: true}, true
	case "sw":
		return pipResizeEdgeSpec{dirX: -1, dirY: 1, corner: true}, true
	case "se", "":
		return pipResizeEdgeSpec{dirX: 1, dirY: 1, corner: true}, true
	case "n", "top":
		return pipResizeEdgeSpec{dirY: -1}, true
	case "s", "bottom":
		return pipResizeEdgeSpec{dirY: 1}, true
	case "w", "left":
		return pipResizeEdgeSpec{dirX: -1, widthDriven: true}, true
	case "e", "right":
		return pipResizeEdgeSpec{dirX: 1, widthDriven: true}, true
	default:
		return pipResizeEdgeSpec{}, false
	}
}

func validPipAspect(ratio float64) bool {
	return !math.IsNaN(ratio) && !math.IsInf(ratio, 0) && ratio >= 0.1 && ratio <= 10
}

// computePipResizeRect 根据起始窗口矩形、拖拽边/角、鼠标位移（相对按下点）与目标宽高比
// 计算新矩形：固定对边/对角为锚点，保持 width/height == ratio，并满足最小尺寸与工作区上限。
//
// 几何约束：
//  1. 结果矩形的四边始终落在带 margin 的 work area 内（支持多屏负坐标 work area）。
//     固定锚点侧空间不足时，整体平移窗口向内让位（如右拉不够就往左扩、下拉不够就往上扩）；
//     工作区物理上放不下最小尺寸时，按可用空间等比夹取，绝不越界。
//  2. 首帧比例变化（视频 metadata 到达导致 ratio 与当前窗口比例不同）时，先按目标比例做
//     面积守恒的基准变换再套用手势位移，避免正交方向直接跳变。
func computePipResizeRect(start pipResizeRect, edge pipResizeEdgeSpec, dx, dy int, ratio float64, work pipResizeRect, margin int) pipResizeRect {
	startW := float64(start.width())
	startH := float64(start.height())
	if startW < 1 {
		startW = 1
	}
	if startH < 1 {
		startH = 1
	}
	if !validPipAspect(ratio) {
		ratio = startW / startH
	}
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		ratio = 16.0 / 9.0
	}
	if margin < 0 {
		margin = 0
	}

	// 最小尺寸按短边/长边共同约束，宽高联动。
	minW, minH := float64(pipResizeMinShort), float64(pipResizeMinShort)
	if ratio >= 1 {
		minH = float64(pipResizeMinShort)
		minW = math.Max(float64(pipResizeMinLong), minH*ratio)
	} else {
		minW = float64(pipResizeMinShort)
		minH = math.Max(float64(pipResizeMinLong), minW/ratio)
	}

	// 工作区可用范围（含 margin）。工作区太小导致 margin 后没有空间时收缩 margin，
	// 保证仍有一个合法的可用区域，负坐标只参与加减，不做“必须从 0 开始”的假设。
	workW, workH := int(work.width()), int(work.height())
	if workW < 1 {
		workW = 1
	}
	if workH < 1 {
		workH = 1
	}
	marginX, marginY := margin, margin
	if workW-2*marginX < 1 {
		marginX = (workW - 1) / 2
	}
	if workH-2*marginY < 1 {
		marginY = (workH - 1) / 2
	}
	fxMarginX, fxMarginY := float64(marginX), float64(marginY)
	leftBound := float64(work.left) + fxMarginX
	topBound := float64(work.top) + fxMarginY
	rightBound := float64(work.right) - fxMarginX
	bottomBound := float64(work.bottom) - fxMarginY
	availW := rightBound - leftBound
	availH := bottomBound - topBound
	if availW < 1 {
		availW = 1
	}
	if availH < 1 {
		availH = 1
	}

	// 目标比例下的工作区最大等比尺寸；若物理可用空间连最小尺寸都放不下，
	// 不再抬升上限，而是允许按可用空间等比缩小。
	maxWByWork := math.Min(availW, availH*ratio)
	if maxWByWork < 1 {
		maxWByWork = 1
	}
	if minW > maxWByWork {
		minW = maxWByWork
		minH = minW / ratio
	}

	// 首帧比例适配（P2-2）：start 的实际比例与目标 ratio 不一致时，按面积守恒换算基准尺寸，
	// 再沿用当前锚点，避免某个正交边突然跳变（例如 16:9 窗口切 9:16 时高度直接翻倍）。
	baseW, baseH := startW, startH
	startRatio := startW / startH
	if math.Abs(startRatio-ratio) > ratio*0.01 {
		area := startW * startH
		baseW = math.Sqrt(area * ratio)
		baseH = baseW / ratio
		if baseW < 1 || math.IsNaN(baseW) {
			baseW, baseH = startW, startH
		}
	}

	var newW float64
	switch {
	case edge.corner:
		// 角拖拽：比较横向/纵向缩放幅度，取变化更大的方向为主，避免斜向拖动时跟手滞后。
		sx := (baseW + float64(edge.dirX*dx)) / baseW
		sy := (baseH + float64(edge.dirY*dy)) / baseH
		if math.Abs(sx-1) >= math.Abs(sy-1) {
			newW = baseW * sx
		} else {
			newW = baseH * sy * ratio
		}
	case edge.widthDriven:
		newW = baseW + float64(edge.dirX*dx)
	default:
		newW = (baseH + float64(edge.dirY*dy)) * ratio
	}
	if newW < 1 || math.IsNaN(newW) {
		newW = minW
	}
	if newW < minW {
		newW = minW
	}
	if newW > maxWByWork {
		newW = maxWByWork
	}

	// 取整后再做一次整数边界保护，保证左右/上下都不越过带 margin 的 work area。
	wi := int(math.Round(newW))
	if wi < 1 {
		wi = 1
	}
	maxWi := int(math.Floor(availW))
	maxHi := int(math.Floor(availH))
	if maxWi < 1 {
		maxWi = 1
	}
	if maxHi < 1 {
		maxHi = 1
	}
	if wi > maxWi {
		wi = maxWi
	}
	hi := int(math.Round(float64(wi) / ratio))
	if hi < 1 {
		hi = 1
	}
	if hi > maxHi {
		hi = maxHi
		wi = int(math.Round(float64(hi) * ratio))
		if wi > maxWi {
			wi = maxWi
		}
		if wi < 1 {
			wi = 1
		}
	}

	// 先按固定锚点算出理想位置：dirX<0 拖左边 -> 右边固定；dirX>0 拖右边 -> 左边固定；
	// dirX==0（上下边）保持左边；dirY 同理。
	left := int(start.left)
	if edge.dirX < 0 {
		left = int(start.right) - wi
	}
	top := int(start.top)
	if edge.dirY < 0 {
		top = int(start.bottom) - hi
	}

	// 越界时整体平移回带 margin 的工作区（等价于把固定锚点向内平移让位）。
	leftMin := int(work.left) + marginX
	topMin := int(work.top) + marginY
	leftMax := int(work.right) - marginX - wi
	topMax := int(work.bottom) - marginY - hi
	if leftMax < leftMin {
		leftMax = leftMin
	}
	if topMax < topMin {
		topMax = topMin
	}
	if left < leftMin {
		left = leftMin
	}
	if left > leftMax {
		left = leftMax
	}
	if top < topMin {
		top = topMin
	}
	if top > topMax {
		top = topMax
	}
	return pipResizeRect{
		left:   int32(left),
		top:    int32(top),
		right:  int32(left + wi),
		bottom: int32(top + hi),
	}
}

// computeInitialPipRect 计算初始画中画窗口矩形：按 margin 贴右下角放置，
// 超出工作区可用尺寸时按比例整体缩小。初始定位与缩放共用 pipResizeMargin 语义，
// 避免初始留白大于缩放松紧时默认窗口在右下角无法向外放大（P2-3）。
func computeInitialPipRect(work pipResizeRect, width, height, margin int) pipResizeRect {
	if width < 200 {
		width = 200
	}
	if height < 120 {
		height = 120
	}
	if margin < 0 {
		margin = 0
	}
	workW, workH := int(work.width()), int(work.height())
	if workW < 1 {
		workW = 1
	}
	if workH < 1 {
		workH = 1
	}
	marginX, marginY := margin, margin
	if workW-2*marginX < 1 {
		marginX = (workW - 1) / 2
	}
	if workH-2*marginY < 1 {
		marginY = (workH - 1) / 2
	}
	availW := workW - 2*marginX
	availH := workH - 2*marginY
	if availW < 1 {
		availW = 1
	}
	if availH < 1 {
		availH = 1
	}

	ratio := float64(width) / float64(height)
	scale := 1.0
	if float64(width) > float64(availW) {
		scale = math.Min(scale, float64(availW)/float64(width))
	}
	if float64(height) > float64(availH) {
		scale = math.Min(scale, float64(availH)/float64(height))
	}
	w := int(math.Round(float64(width) * scale))
	h := int(math.Round(float64(height) * scale))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w > availW {
		w = availW
		h = int(math.Floor(float64(w) / ratio))
	}
	if h > availH {
		h = availH
		w = int(math.Floor(float64(h) * ratio))
	}
	if w > availW {
		w = availW
	}
	if h > availH {
		h = availH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}

	left := int(work.right) - marginX - w
	top := int(work.bottom) - marginY - h
	minLeft := int(work.left) + marginX
	minTop := int(work.top) + marginY
	if left < minLeft {
		left = minLeft
	}
	if top < minTop {
		top = minTop
	}
	return pipResizeRect{
		left:   int32(left),
		top:    int32(top),
		right:  int32(left + w),
		bottom: int32(top + h),
	}
}
