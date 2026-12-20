package main

import (
	"math"
	"testing"
)

func TestViewMapsDesignSpaceOntoBuffer(t *testing.T) {
	cases := []struct {
		rw, rh     int
		scale      float64
		ox, oy     float64
		debugScale int
	}{
		{1120, 600, 1, 0, 0, 1},
		{2240, 1200, 2, 0, 0, 2},
		{1920, 1080, 1920.0 / 1120.0, 0, (1080 - 600*(1920.0/1120.0)) / 2, 2},
		{3840, 2160, 3840.0 / 1120.0, 0, (2160 - 600*(3840.0/1120.0)) / 2, 3},
		{1280, 960, 1280.0 / 1120.0, 0, (960 - 600*(1280.0/1120.0)) / 2, 1},
		{1600, 720, 720.0 / 600.0, (1600 - 1120*1.2) / 2, 0, 1},
	}
	for _, c := range cases {
		var v view
		v.layout(c.rw, c.rh)
		if !near(v.scale, c.scale, 1e-9) || !near(v.ox, c.ox, 1e-9) || !near(v.oy, c.oy, 1e-9) {
			t.Errorf("layout(%d,%d) = scale %.4f ox %.4f oy %.4f, want %.4f %.4f %.4f", c.rw, c.rh, v.scale, v.ox, v.oy, c.scale, c.ox, c.oy)
		}
		if v.debugScale != c.debugScale {
			t.Errorf("layout(%d,%d) debugScale = %d, want %d", c.rw, c.rh, v.debugScale, c.debugScale)
		}
		// The whole design space fits inside the buffer and is centred.
		if v.X(0) < -1e-9 || v.Y(0) < -1e-9 || v.X(chatWinW) > float64(c.rw)+1e-9 || v.Y(chatWinH) > float64(c.rh)+1e-9 {
			t.Errorf("layout(%d,%d): design space %v..%v x %v..%v leaves the buffer", c.rw, c.rh, v.X(0), v.X(chatWinW), v.Y(0), v.Y(chatWinH))
		}
		if !near(v.X(0)+v.X(chatWinW), float64(c.rw), 1e-6) || !near(v.Y(0)+v.Y(chatWinH), float64(c.rh), 1e-6) {
			t.Errorf("layout(%d,%d): design space is not centred", c.rw, c.rh)
		}
		// Cursor positions in render pixels map back to the design point.
		dx, dy := v.toDesign(v.X(321), v.Y(123))
		if !near(dx, 321, 1e-9) || !near(dy, 123, 1e-9) {
			t.Errorf("layout(%d,%d): toDesign round trip = (%.4f, %.4f), want (321, 123)", c.rw, c.rh, dx, dy)
		}
		if !near(v.Len(26), 26*v.scale, 1e-9) {
			t.Errorf("layout(%d,%d): Len(26) = %.4f", c.rw, c.rh, v.Len(26))
		}
	}
}

func TestViewLayoutClampsDegenerateSizes(t *testing.T) {
	var v view
	v.layout(0, -10)
	if v.rw != 1 || v.rh != 1 || v.debugScale != 1 || math.IsNaN(v.scale) || math.IsInf(v.scale, 0) {
		t.Fatalf("layout(0,-10) = %+v", v)
	}
}

func TestParseResolution(t *testing.T) {
	for _, spec := range []string{"", "auto", "AUTO", " auto "} {
		p, ok := parseResolution(spec)
		if !ok || p.w != 0 || p.h != 0 {
			t.Errorf("parseResolution(%q) = %+v, %v; want auto", spec, p, ok)
		}
	}
	p, ok := parseResolution("1920x1080")
	if !ok || p.w != 1920 || p.h != 1080 {
		t.Errorf("parseResolution(1920x1080) = %+v, %v", p, ok)
	}
	p, ok = parseResolution(" 1000X700 ")
	if !ok || p.w != 1000 || p.h != 700 || p.label != "1000 × 700" {
		t.Errorf("parseResolution(1000X700) = %+v, %v", p, ok)
	}
	for _, bad := range []string{"1080", "1920x", "x1080", "100x100", "1920x1080x2", "99999x1080", "abcxdef", "-1920x1080"} {
		if _, ok := parseResolution(bad); ok {
			t.Errorf("parseResolution(%q) accepted, want rejection", bad)
		}
	}
}

func TestResolutionIndexFindsBuiltinsAndAppendsCustom(t *testing.T) {
	if i := resolutionIndex(renderResolutions[4]); i != 4 {
		t.Fatalf("built-in preset resolved to %d, want 4", i)
	}
	n := len(renderResolutions)
	custom := resolutionPreset{label: "1000 × 700", w: 1000, h: 700}
	i := resolutionIndex(custom)
	if i != n || len(renderResolutions) != n+1 {
		t.Fatalf("custom preset index = %d, len = %d; want %d, %d", i, len(renderResolutions), n, n+1)
	}
	if j := resolutionIndex(custom); j != i {
		t.Fatalf("second lookup of custom preset = %d, want %d", j, i)
	}
}

func TestRenderSizePresetAndAuto(t *testing.T) {
	a := &ChatApp{}
	// Fixed presets ignore the window size: a 4K monitor can render 1080p.
	for idx, want := range map[int][2]int{1: {1120, 600}, 4: {1920, 1080}, 6: {3840, 2160}} {
		a.ui.resIdx = idx
		if rw, rh := a.renderSize(2240, 1200); rw != want[0] || rh != want[1] {
			t.Errorf("renderSize with preset %d = %dx%d, want %dx%d", idx, rw, rh, want[0], want[1])
		}
	}
	// Out-of-range indices fall back to the clamped preset rather than panicking.
	last := renderResolutions[len(renderResolutions)-1]
	a.ui.resIdx = len(renderResolutions) + 10
	if rw, rh := a.renderSize(2240, 1200); rw != last.w || rh != last.h {
		t.Errorf("renderSize with out-of-range preset = %dx%d, want %dx%d", rw, rh, last.w, last.h)
	}
	// Auto follows the window's physical pixels (no monitor before RunGame, so
	// the device scale factor is 1 and the outside size is used as is).
	a.ui.resIdx = 0
	if rw, rh := a.renderSize(1120, 600); rw < 1120 || rh < 600 || rw == 0 || rh == 0 {
		t.Errorf("renderSize auto = %dx%d, want at least 1120x600", rw, rh)
	}
	if rw, rh := a.renderSize(0, 0); rw != chatWinW || rh != chatWinH {
		t.Errorf("renderSize auto with zero window = %dx%d, want %dx%d", rw, rh, chatWinW, chatWinH)
	}
}

func TestLayoutUpdatesViewAndReturnsRenderSize(t *testing.T) {
	a := &ChatApp{}
	a.ui.resIdx = 4 // 1920x1080
	rw, rh := a.Layout(2240, 1200)
	if rw != 1920 || rh != 1080 {
		t.Fatalf("Layout = %dx%d, want 1920x1080", rw, rh)
	}
	if a.view.rw != 1920 || a.view.rh != 1080 || a.view.debugScale != 2 {
		t.Fatalf("view after Layout = %+v", a.view)
	}
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }
