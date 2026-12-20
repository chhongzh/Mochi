package main

import (
	"math"
	"testing"
)

// idleCharacter returns a character that has been ticked a few frames with no
// tricks running, so no particles or overlays exist.
func idleCharacter(t *testing.T) (*Character, *PaintResult) {
	t.Helper()
	c := NewCharacter(loadGeo(), CharOpts{Shape: "blob", Mode: "hold", Seed: 42})
	var res *PaintResult
	for i := 0; i < 30; i++ {
		res = c.Tick(1.0 / 60.0)
	}
	return c, res
}

func TestLayerBoundsExactViewBoxWhenIdle(t *testing.T) {
	c, res := idleCharacter(t)
	if len(res.Parts) != 0 {
		t.Fatalf("idle character has %d particles", len(res.Parts))
	}
	r := NewRenderer(c.Geo)
	sl := r.buildSlots(res)
	minX, minY, maxX, maxY := r.layerBounds(res, &sl)
	if minX != vbMin || minY != vbMin || maxX != vbMin+vbSize || maxY != vbMin+vbSize {
		t.Fatalf("idle bounds = (%.1f, %.1f)-(%.1f, %.1f), want the viewBox (%.1f, %.1f)-(%.1f, %.1f)",
			minX, minY, maxX, maxY, vbMin, vbMin, vbMin+vbSize, vbMin+vbSize)
	}
}

// TestLayerBoundsCoverConfettiOutsideViewBox is the regression test for the
// character being clipped to a square: a confetti burst flies past the 259-unit
// viewBox, and the rasterization bounds must grow to contain every particle
// (the reference SVG is overflow: visible).
func TestLayerBoundsCoverConfettiOutsideViewBox(t *testing.T) {
	c, _ := idleCharacter(t)
	r := NewRenderer(c.Geo)
	c.BurstOnce()

	reachedOutside := false
	frames := 0
	for i := 0; i < 180; i++ {
		res := c.Tick(1.0 / 60.0)
		if len(res.Parts) == 0 {
			if i > 5 {
				break
			}
			continue
		}
		frames++
		sl := r.buildSlots(res)
		minX, minY, maxX, maxY := r.layerBounds(res, &sl)
		for j := range res.Parts {
			p := &res.Parts[j]
			rad := p.Radius() * 2
			if p.X-rad < minX || p.X+rad > maxX || p.Y-rad < minY || p.Y+rad > maxY {
				t.Fatalf("frame %d particle %d at (%.1f, %.1f) r=%.1f is outside layer bounds (%.1f, %.1f)-(%.1f, %.1f)",
					i, j, p.X, p.Y, rad, minX, minY, maxX, maxY)
			}
			if p.X-rad < vbMin || p.X+rad > vbMin+vbSize || p.Y-rad < vbMin || p.Y+rad > vbMin+vbSize {
				reachedOutside = true
			}
		}
		if minX < vbMin-boundLimit-1e-9 || minY < vbMin-boundLimit-1e-9 ||
			maxX > vbMin+vbSize+boundLimit+1e-9 || maxY > vbMin+vbSize+boundLimit+1e-9 {
			t.Fatalf("frame %d bounds exceed the cap: (%.1f, %.1f)-(%.1f, %.1f)", i, minX, minY, maxX, maxY)
		}
		if math.IsNaN(minX) || math.IsNaN(maxX) || math.IsNaN(minY) || math.IsNaN(maxY) {
			t.Fatalf("frame %d bounds are NaN", i)
		}
	}
	if frames == 0 {
		t.Fatal("burst produced no particles")
	}
	if !reachedOutside {
		t.Fatal("confetti never left the viewBox; test no longer exercises the clipping regression")
	}
}

// TestLayerBoundsCoverHopAndOrbit checks that the body's hop translation and
// the orbit ribbon's trail are also inside the layer bounds.
func TestLayerBoundsCoverHopAndOrbit(t *testing.T) {
	c, _ := idleCharacter(t)
	r := NewRenderer(c.Geo)
	c.BounceOnce()
	c.SpinOnce(1)
	for i := 0; i < 120; i++ {
		res := c.Tick(1.0 / 60.0)
		sl := r.buildSlots(res)
		minX, minY, maxX, maxY := r.layerBounds(res, &sl)
		R := res.Re
		sc := math.Max(1, math.Max(math.Abs(res.SX), math.Abs(res.SY)))
		cx, cy := res.TX, res.TY // absolute body-group translation (R+tx, R+ty)
		ext := (R + 8) * sc
		if cx-ext < minX-1e-9 || cx+ext > maxX+1e-9 || cy-ext < minY-1e-9 || cy+ext > maxY+1e-9 {
			t.Fatalf("frame %d body (%.1f, %.1f) ± %.1f is outside layer bounds (%.1f, %.1f)-(%.1f, %.1f)",
				i, cx, cy, ext, minX, minY, maxX, maxY)
		}
		for j := range res.Parts {
			p := &res.Parts[j]
			if p.Orbit == nil {
				continue
			}
			rad := p.TrailW + 6
			for _, h := range p.Hist {
				if h.X-rad < minX-1e-9 || h.X+rad > maxX+1e-9 || h.Y-rad < minY-1e-9 || h.Y+rad > maxY+1e-9 {
					t.Fatalf("frame %d orbit point (%.1f, %.1f) r=%.1f outside bounds (%.1f, %.1f)-(%.1f, %.1f)",
						i, h.X, h.Y, rad, minX, minY, maxX, maxY)
				}
			}
		}
	}
}

// TestLayerBoundsSnapToGrid checks that extended sides land on the coarse grid
// so the layer size does not change every frame while effects move.
func TestLayerBoundsSnapToGrid(t *testing.T) {
	c, _ := idleCharacter(t)
	r := NewRenderer(c.Geo)
	c.BurstOnce()
	extended := 0
	for i := 0; i < 120; i++ {
		res := c.Tick(1.0 / 60.0)
		sl := r.buildSlots(res)
		minX, minY, maxX, maxY := r.layerBounds(res, &sl)
		for _, v := range [][2]float64{{minX, vbMin}, {minY, vbMin}, {maxX, vbMin + vbSize}, {maxY, vbMin + vbSize}} {
			if v[0] == v[1] {
				continue
			}
			extended++
			if math.Mod(v[0], boundStep) != 0 {
				t.Fatalf("frame %d extended bound %.2f is not on the %.0f grid", i, v[0], boundStep)
			}
		}
	}
	if extended == 0 {
		t.Fatal("bounds never extended past the viewBox during a burst")
	}
}

func TestAmLyricModelScalesMetrics(t *testing.T) {
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	p1 := newAmLyricModel(src, chatViewW, chatViewH, nil)
	p2 := newAmLyricModelScaled(src, chatViewW, chatViewH, nil, 2)

	if p1.k != 1 || p2.k != 2 {
		t.Fatalf("k = %.1f / %.1f, want 1 / 2", p1.k, p2.k)
	}
	if !near(p2.F, 2*p1.F, 1e-9) || !near(p2.lh, 2*p1.lh, 1e-9) || !near(p2.padY, 2*p1.padY, 1e-9) ||
		!near(p2.textX, 2*p1.textX, 1e-9) || !near(p2.wordH, 2*p1.wordH, 1e-9) {
		t.Errorf("scaled metrics not doubled: F %.2f/%.2f lh %.2f/%.2f padY %.2f/%.2f textX %.2f/%.2f",
			p2.F, p1.F, p2.lh, p1.lh, p2.padY, p1.padY, p2.textX, p1.textX)
	}
	if !near(p2.viewW, 2*p1.viewW, 1e-9) || !near(p2.viewH, 2*p1.viewH, 1e-9) {
		t.Errorf("scaled viewport = %.1fx%.1f, want %.1fx%.1f", p2.viewW, p2.viewH, 2*p1.viewW, 2*p1.viewH)
	}
	if !near(p2.maxW, 2*p1.maxW, 1e-9) {
		t.Errorf("scaled maxW = %.2f, want %.2f", p2.maxW, 2*p1.maxW)
	}
	if !near(p2.spaceW, 2*p1.spaceW, 0.5) {
		t.Errorf("scaled spaceW = %.3f, want ~%.3f", p2.spaceW, 2*p1.spaceW)
	}
	// Line images get the scaled padding on both sides.
	if p2.imgPad != 2*p1.imgPad {
		t.Errorf("imgPad = %.0f, want %.0f", p2.imgPad, 2*p1.imgPad)
	}
	if want := 2 * p1.imgW; p2.imgW < want-2 || p2.imgW > want+2 {
		t.Errorf("imgW = %d, want ~%d", p2.imgW, want)
	}
	if want := 2 * p1.imgH; p2.imgH < want-2 || p2.imgH > want+2 {
		t.Errorf("imgH = %d, want ~%d", p2.imgH, want)
	}

	// Laying out the same text at 2x yields twice the glyph advances while the
	// karaoke timing (driven by durations, not pixels) stays the same.
	text := "Hello world\n你好世界"
	for _, p := range []*AmLyricPlayer{p1, p2} {
		p.SetText(text)
		p.SetStreamDone(true)
		p.Update(0)
	}
	if len(p1.lines) == 0 || len(p2.lines) == 0 {
		t.Fatalf("no lines laid out: %d / %d", len(p1.lines), len(p2.lines))
	}
	l1, l2 := p1.lines[0], p2.lines[0]
	if len(l1.words) == 0 || len(l1.words) != len(l2.words) {
		t.Fatalf("word counts differ: %d vs %d", len(l1.words), len(l2.words))
	}
	for i := range l1.words {
		w1, w2 := l1.words[i], l2.words[i]
		if w1.text != w2.text {
			t.Errorf("word %d = %q vs %q", i, w1.text, w2.text)
		}
		if !near(w2.w, 2*w1.w, 1.5) {
			t.Errorf("word %q width = %.2f at 2x, want ~%.2f", w2.text, w2.w, 2*w1.w)
		}
		if !near(w2.x, 2*w1.x, 2) {
			t.Errorf("word %q x = %.2f at 2x, want ~%.2f", w2.text, w2.x, 2*w1.x)
		}
		if w1.start != w2.start || w1.end != w2.end {
			t.Errorf("word %q timing = [%.0f, %.0f] at 2x, want [%.0f, %.0f]", w2.text, w2.start, w2.end, w1.start, w1.end)
		}
	}
	if !near(p2.linePitch(), 2*p1.linePitch(), 1e-6) {
		t.Errorf("linePitch = %.2f at 2x, want %.2f", p2.linePitch(), 2*p1.linePitch())
	}
	if got, want := p2.textTop(), 2*p1.textTop(); !near(got, want, 1.5) {
		t.Errorf("textTop = %.2f at 2x, want ~%.2f", got, want)
	}
}

func TestAmLyricModelScaleDefaults(t *testing.T) {
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	p := newAmLyricModelScaled(src, chatViewW, chatViewH, nil, 0)
	if p.k != 1 || p.F != amFontSize {
		t.Fatalf("non-positive scale gave k=%.1f F=%.2f, want 1 and %.2f", p.k, p.F, amFontSize)
	}
}
