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
	start := testPipRect(400, 300, 880, 570)
	se, _ := parsePipResizeEdge("se")
	r := computePipResizeRect(start, se, 100, 0, 0, testWorkArea, pipResizeMargin)
	if !closeRatio(r, 16.0/9.0) {
		t.Fatalf("fallback ratio mismatch: %+v", r)
	}
}
