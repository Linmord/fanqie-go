package main

import (
	"math"
	"testing"
)

func testPipRect(l, t, r, b int32) pipResizeRect {
	return pipResizeRect{left: l, top: t, right: r, bottom: b}
}

func closeRatio(r pipResizeRect, want float64) bool {
	got := float64(r.width()) / float64(r.height())
	return math.Abs(got-want) < 0.02
}

var testWorkArea = testPipRect(0, 0, 1920, 1080)

func TestParsePipResizeEdge(t *testing.T) {
	cases := []struct {
		name       string
		ok         bool
		dirX, dirY int
		corner     bool
		widthDrive bool
	}{
		{"nw", true, -1, -1, true, false},
		{"ne", true, 1, -1, true, false},
		{"sw", true, -1, 1, true, false},
		{"se", true, 1, 1, true, false},
		{"n", true, 0, -1, false, false},
		{"s", true, 0, 1, false, false},
		{"w", true, -1, 0, false, true},
		{"e", true, 1, 0, false, true},
		{"bogus", false, 0, 0, false, false},
	}
	for _, c := range cases {
		got, ok := parsePipResizeEdge(c.name)
		if ok != c.ok {
			t.Fatalf("%s: ok=%v want %v", c.name, ok, c.ok)
		}
		if !ok {
			continue
		}
		if got.dirX != c.dirX || got.dirY != c.dirY || got.corner != c.corner || got.widthDriven != c.widthDrive {
			t.Fatalf("%s: got %+v", c.name, got)
		}
	}
}

func TestComputePipResizeCornerKeepsRatioAndAnchor(t *testing.T) {
	start := testPipRect(200, 120, 680, 390) // 480x270, 16:9
	ratio := 16.0 / 9.0

	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, 160, 0, ratio, testWorkArea, pipResizeMargin)
	if r.left != start.left || r.top != start.top {
		t.Fatalf("se anchor moved: %+v", r)
	}
	if r.width() != 640 {
		t.Fatalf("se width=%d want 640", r.width())
	}
	if !closeRatio(r, ratio) {
		t.Fatalf("se ratio=%f rect=%+v", float64(r.width())/float64(r.height()), r)
	}

	nw, _ := parsePipResizeEdge("nw")
	r = computePipResizeRect(start, nw, -80, -45, ratio, testWorkArea, pipResizeMargin)
	if r.right != start.right || r.bottom != start.bottom {
		t.Fatalf("nw anchor moved: %+v", r)
	}
	if r.width() != 560 {
		t.Fatalf("nw width=%d want 560", r.width())
	}
	if !closeRatio(r, ratio) {
		t.Fatalf("nw ratio mismatch: %+v", r)
	}
}

func TestComputePipResizeEdgesKeepRatio(t *testing.T) {
	start := testPipRect(400, 300, 880, 570) // 480x270
	ratio := 16.0 / 9.0

	wEdge, _ := parsePipResizeEdge("w")
	r := computePipResizeRect(start, wEdge, -120, 0, ratio, testWorkArea, pipResizeMargin)
	if r.right != start.right || r.top != start.top {
		t.Fatalf("w edge anchor moved: %+v", r)
	}
	if r.width() != 600 || !closeRatio(r, ratio) {
		t.Fatalf("w edge rect: %+v", r)
	}

	nEdge, _ := parsePipResizeEdge("n")
	r = computePipResizeRect(start, nEdge, 0, -90, ratio, testWorkArea, pipResizeMargin)
	if r.left != start.left || r.bottom != start.bottom {
		t.Fatalf("n edge anchor moved: %+v", r)
	}
	if r.height() != 360 || !closeRatio(r, ratio) {
		t.Fatalf("n edge rect: %+v", r)
	}

	eEdge, _ := parsePipResizeEdge("e")
	r = computePipResizeRect(start, eEdge, 160, 0, ratio, testWorkArea, pipResizeMargin)
	if r.left != start.left || r.top != start.top || r.width() != 640 || !closeRatio(r, ratio) {
		t.Fatalf("e edge rect: %+v", r)
	}

	sEdge, _ := parsePipResizeEdge("s")
	r = computePipResizeRect(start, sEdge, 0, 90, ratio, testWorkArea, pipResizeMargin)
	if r.left != start.left || r.top != start.top || r.height() != 360 || !closeRatio(r, ratio) {
		t.Fatalf("s edge rect: %+v", r)
	}
}

func TestComputePipResizePortraitRatio(t *testing.T) {
	start := testPipRect(600, 200, 880, 697) // ~280x497, 9:16
	ratio := 9.0 / 16.0
	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, 90, 0, ratio, testWorkArea, pipResizeMargin)
	if r.left != start.left || r.top != start.top || !closeRatio(r, ratio) {
		t.Fatalf("portrait se rect: %+v", r)
	}
	if r.width() <= 280 {
		t.Fatalf("portrait width should grow: %+v", r)
	}
}

func TestComputePipResizeMinSizeAndLinkage(t *testing.T) {
	start := testPipRect(400, 300, 880, 570)
	ratio := 16.0 / 9.0
	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, -5000, -5000, ratio, testWorkArea, pipResizeMargin)
	if r.width() != 249 && r.width() != 248 && r.width() != 250 {
		t.Fatalf("min width unexpected: %+v", r)
	}
	if r.height() < pipResizeMinShort {
		t.Fatalf("min height violated: %+v", r)
	}
	if !closeRatio(r, ratio) {
		t.Fatalf("min ratio mismatch: %+v", r)
	}

	// 竖屏也有最小宽高约束
	pStart := testPipRect(400, 100, 560, 384) // 160x284 ~9:16
	pse, _ := parsePipResizeEdge("se")
	pr := computePipResizeRect(pStart, pse, -1000, -1000, 9.0/16.0, testWorkArea, pipResizeMargin)
	if pr.width() < pipResizeMinShort || pr.height() < pipResizeMinShort {
		t.Fatalf("portrait min violated: %+v", pr)
	}
	if !closeRatio(pr, 9.0/16.0) {
		t.Fatalf("portrait min ratio mismatch: %+v", pr)
	}
}

func TestComputePipResizeWorkAreaClamp(t *testing.T) {
	start := testPipRect(400, 300, 880, 570)
	ratio := 16.0 / 9.0
	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, 10000, 0, ratio, testWorkArea, pipResizeMargin)
	if r.right > testWorkArea.right-pipResizeMargin {
		t.Fatalf("overflow right: %+v", r)
	}
	if r.bottom > testWorkArea.bottom-pipResizeMargin {
		t.Fatalf("overflow bottom: %+v", r)
	}
	if !closeRatio(r, ratio) {
		t.Fatalf("clamp ratio mismatch: %+v", r)
	}

	nw, _ := parsePipResizeEdge("nw")
	r = computePipResizeRect(start, nw, -10000, -10000, ratio, testWorkArea, pipResizeMargin)
	if r.left < testWorkArea.left+pipResizeMargin || r.top < testWorkArea.top+pipResizeMargin {
		t.Fatalf("overflow left/top: %+v", r)
	}
	if !closeRatio(r, ratio) {
		t.Fatalf("nw clamp ratio mismatch: %+v", r)
	}
}

func TestComputePipResizeInvalidRatioFallsBackToStart(t *testing.T) {
	// 用非 16:9 的起始窗口，确保断言真的校验“回退到 start 自身比例”而不是碰巧命中兜底比例。
	start := testPipRect(400, 300, 800, 600) // 4:3
	se, _ := parsePipResizeEdge("se")
	for _, bad := range []float64{0, math.NaN(), math.Inf(1)} {
		r := computePipResizeRect(start, se, 0, 0, bad, testWorkArea, pipResizeMargin)
		if !closeRatio(r, 4.0/3.0) {
			t.Fatalf("fallback ratio mismatch for %v: %+v", bad, r)
		}
		if r.width() != 400 || r.height() != 300 {
			t.Fatalf("fallback should keep start size for %v: %+v", bad, r)
		}
	}
}

func assertPipRectInside(t *testing.T, name string, r, work pipResizeRect, margin int32) {
	t.Helper()
	if r.width() <= 0 || r.height() <= 0 {
		t.Fatalf("%s: non-positive size: %+v", name, r)
	}
	if r.left < work.left+margin || r.top < work.top+margin {
		t.Fatalf("%s: outside min-bound %+v work=%+v margin=%d", name, r, work, margin)
	}
	if r.right > work.right-margin || r.bottom > work.bottom-margin {
		t.Fatalf("%s: outside max-bound %+v work=%+v margin=%d", name, r, work, margin)
	}
}

func TestComputePipResizeCornersStayInsideWorkAreaWhenDraggedToEdges(t *testing.T) {
	ratio := 16.0 / 9.0
	work := testPipRect(0, 0, 1920, 1080)
	starts := []struct {
		name string
		rect pipResizeRect
	}{
		{"top-left", testPipRect(8, 8, 248, 143)},
		{"top-right", testPipRect(1672, 8, 1912, 143)},
		{"bottom-left", testPipRect(8, 929, 248, 1072)},
		{"bottom-right", testPipRect(1672, 929, 1912, 1072)},
	}
	edges := []string{"nw", "ne", "sw", "se"}
	deltas := [][2]int{
		{-10000, -10000}, {10000, -10000}, {-10000, 10000}, {10000, 10000},
		{-1066, 0}, {1066, 0}, {0, -1066}, {0, 1066},
	}
	for _, st := range starts {
		for _, edgeName := range edges {
			edge, _ := parsePipResizeEdge(edgeName)
			for _, d := range deltas {
				name := st.name + "/" + edgeName
				r := computePipResizeRect(st.rect, edge, d[0], d[1], ratio, work, pipResizeMargin)
				assertPipRectInside(t, name, r, work, pipResizeMargin)
				if !closeRatio(r, ratio) {
					t.Fatalf("%s: ratio mismatch: %+v", name, r)
				}
			}
		}
	}
}

func TestComputePipResizeNegativeCoordinateWorkAreas(t *testing.T) {
	ratio := 16.0 / 9.0
	works := []pipResizeRect{
		testPipRect(-1920, 0, 0, 1080),
		testPipRect(100, -1080, 900, -480),
	}
	edges := []string{"nw", "ne", "sw", "se", "w", "e", "n", "s"}
	for _, work := range works {
		starts := []pipResizeRect{
			{left: work.left + 8, top: work.top + 8, right: work.left + 248, bottom: work.top + 143},
			{left: work.right - 248, top: work.top + 8, right: work.right - 8, bottom: work.top + 143},
			{left: work.left + 8, top: work.bottom - 143, right: work.left + 248, bottom: work.bottom - 8},
			{left: work.right - 248, top: work.bottom - 143, right: work.right - 8, bottom: work.bottom - 8},
		}
		for _, start := range starts {
			for _, edgeName := range edges {
				edge, _ := parsePipResizeEdge(edgeName)
				for _, d := range [][2]int{{-3000, -3000}, {3000, -3000}, {-3000, 3000}, {3000, 3000}} {
					name := "neg-work/" + edgeName
					r := computePipResizeRect(start, edge, d[0], d[1], ratio, work, pipResizeMargin)
					assertPipRectInside(t, name, r, work, pipResizeMargin)
					if !closeRatio(r, ratio) {
						t.Fatalf("%s: ratio mismatch: %+v", name, r)
					}
				}
			}
		}
	}

	// PR 评审复现探针：ne + 负坐标 work + 起始高度小于最小尺寸。
	work := testPipRect(100, -1080, 900, -480)
	start := testPipRect(540, -1072, 763, -876)
	ne, _ := parsePipResizeEdge("ne")
	r := computePipResizeRect(start, ne, -1066, -423, 0.8, work, pipResizeMargin)
	assertPipRectInside(t, "probe-ne", r, work, pipResizeMargin)
	if !closeRatio(r, 0.8) {
		t.Fatalf("probe-ne ratio mismatch: %+v", r)
	}
}

func TestComputePipResizeTinyWorkAreaClampsWithinAvailableSpace(t *testing.T) {
	// 工作区比最小尺寸还小：允许低于 minShort/minLong，但必须等比且完整落在 margin 内。
	work := testPipRect(0, 0, 220, 160)
	start := testPipRect(10, 10, 150, 90)
	ratio := 16.0 / 9.0
	for _, edgeName := range []string{"nw", "ne", "sw", "se", "w", "e", "n", "s"} {
		edge, _ := parsePipResizeEdge(edgeName)
		r := computePipResizeRect(start, edge, 10000, 10000, ratio, work, pipResizeMargin)
		assertPipRectInside(t, "tiny/"+edgeName, r, work, pipResizeMargin)
		if r.width() > 204 || r.height() > 144 {
			t.Fatalf("tiny/%s: exceeds available: %+v", edgeName, r)
		}
		if !closeRatio(r, ratio) {
			t.Fatalf("tiny/%s: ratio mismatch: %+v", edgeName, r)
		}
	}
}

func TestComputePipResizeShiftsAnchorInwardForMinSize(t *testing.T) {
	work := testPipRect(0, 0, 400, 300)
	start := testPipRect(200, 150, 360, 240) // 160x90, 16:9，左侧锚点距右边界已不足最小宽度
	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, 10, 0, 16.0/9.0, work, pipResizeMargin)
	assertPipRectInside(t, "anchor-shift-se", r, work, pipResizeMargin)
	if r.width() < 248 {
		t.Fatalf("min width should be respected when space allows: %+v", r)
	}
	if r.left >= start.left {
		t.Fatalf("anchor should shift inward (left) instead of overflowing: %+v", r)
	}
	if !closeRatio(r, 16.0/9.0) {
		t.Fatalf("ratio mismatch: %+v", r)
	}
}

func TestComputePipResizeRatioChangeRebasesWithoutOrthogonalJump(t *testing.T) {
	start := testPipRect(400, 200, 880, 470) // 480x270, 16:9
	se, _ := parsePipResizeEdge("se")
	// 首帧拿到 9:16 元数据、位移仍为 0：按面积守恒换算成约 270x480，而不是宽度保持 480 导致高度跳到 853。
	r := computePipResizeRect(start, se, 0, 0, 9.0/16.0, testWorkArea, pipResizeMargin)
	if r.width() < 268 || r.width() > 272 || r.height() < 478 || r.height() > 482 {
		t.Fatalf("ratio rebase should preserve area: %+v", r)
	}
	if r.height() > 600 {
		t.Fatalf("orthogonal dimension jumped too much: %+v", r)
	}
	if r.left != start.left || r.top != start.top {
		t.Fatalf("se anchor should stay top-left: %+v", r)
	}
	if !closeRatio(r, 9.0/16.0) {
		t.Fatalf("ratio mismatch: %+v", r)
	}

	// 随后拖动位移在基准尺寸上平滑增长，不会二次跳变。
	r2 := computePipResizeRect(start, se, 90, 0, 9.0/16.0, testWorkArea, pipResizeMargin)
	if r2.width() < r.width()+85 || r2.width() > r.width()+95 {
		t.Fatalf("drag should grow from rebased width: base=%+v next=%+v", r, r2)
	}
	if !closeRatio(r2, 9.0/16.0) {
		t.Fatalf("drag ratio mismatch: %+v", r2)
	}
}

func TestComputeInitialPipRectAndSeGrowsFromDefault(t *testing.T) {
	work := testPipRect(0, 0, 1920, 1080)
	initial := computeInitialPipRect(work, 480, 270, pipResizeMargin)
	if initial.width() != 480 || initial.height() != 270 {
		t.Fatalf("default initial size changed: %+v", initial)
	}
	if initial.right != work.right-pipResizeMargin || initial.bottom != work.bottom-pipResizeMargin {
		t.Fatalf("initial placement should share pipResizeMargin: %+v", initial)
	}
	assertPipRectInside(t, "initial", initial, work, pipResizeMargin)

	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(initial, se, 600, 0, 16.0/9.0, work, pipResizeMargin)
	assertPipRectInside(t, "initial-se-grow", r, work, pipResizeMargin)
	if r.width() <= 1000 {
		t.Fatalf("SE should grow smoothly from default placement: %+v", r)
	}
	if r.left >= initial.left {
		t.Fatalf("SE should shift left/inward when anchored at right edge: %+v", r)
	}
	if !closeRatio(r, 16.0/9.0) {
		t.Fatalf("SE grow ratio mismatch: %+v", r)
	}

	negWork := testPipRect(-1920, 0, 0, 1080)
	negInitial := computeInitialPipRect(negWork, 480, 270, pipResizeMargin)
	assertPipRectInside(t, "neg-initial", negInitial, negWork, pipResizeMargin)
	if negInitial.width() != 480 || negInitial.height() != 270 {
		t.Fatalf("negative work initial size: %+v", negInitial)
	}
}
