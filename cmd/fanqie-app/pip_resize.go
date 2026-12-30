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

	m := float64(margin)
	leftBound := float64(work.left) + m
	topBound := float64(work.top) + m
	rightBound := float64(work.right) - m
	bottomBound := float64(work.bottom) - m

	// 水平方向：dirX<0 拖左边 -> 右边固定；其余情况左边固定（含上下边缩放时宽向右扩展）。
	var maxW float64
	if edge.dirX < 0 {
		maxW = float64(start.right) - leftBound
	} else {
		maxW = rightBound - float64(start.left)
	}
	// 垂直方向：dirY<0 拖上边 -> 下边固定；其余情况上边固定。
	var maxH float64
	if edge.dirY < 0 {
		maxH = float64(start.bottom) - topBound
	} else {
		maxH = bottomBound - float64(start.top)
	}
	if maxW < minW {
		maxW = minW
	}
	if maxH < minH {
		maxH = minH
	}

	var newW, newH float64
	switch {
	case edge.corner:
		// 角拖拽：比较横向/纵向缩放幅度，取变化更大的方向为主，避免斜向拖动时跟手滞后。
		sx := (startW + float64(edge.dirX*dx)) / startW
		sy := (startH + float64(edge.dirY*dy)) / startH
		if math.Abs(sx-1) >= math.Abs(sy-1) {
			newW = startW * sx
			newH = newW / ratio
		} else {
			newH = startH * sy
			newW = newH * ratio
		}
	case edge.widthDriven:
		newW = startW + float64(edge.dirX*dx)
		newH = newW / ratio
	default:
		newH = startH + float64(edge.dirY*dy)
		newW = newH * ratio
	}

	// 先受工作区最大等比尺寸约束，再受最小尺寸约束。
	maxWByHeight := maxH * ratio
	if maxW > maxWByHeight {
		maxW = maxWByHeight
	}
	if maxW < minW {
		maxW = minW
	}
	if newW < minW {
		newW = minW
	}
	if newW > maxW {
		newW = maxW
	}
	newH = newW / ratio
	if newH < minH {
		newH = minH
		newW = newH * ratio
		if newW > maxW {
			newW = maxW
			newH = newW / ratio
		}
	}

	wi := int(math.Round(newW))
	hi := int(math.Round(newH))
	if wi < 1 {
		wi = 1
	}
	if hi < 1 {
		hi = 1
	}

	left := int(start.left)
	top := int(start.top)
	if edge.dirX < 0 {
		left = int(start.right) - wi
	}
	if edge.dirY < 0 {
		top = int(start.bottom) - hi
	}
	return pipResizeRect{
		left:   int32(left),
		top:    int32(top),
		right:  int32(left + wi),
		bottom: int32(top + hi),
	}
}
