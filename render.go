package main

import (
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// Vector rendering layer: converts PaintResult into Ebiten draws.
// Mirrors the reference SVG structure exactly:
//
//	svg (viewBox -15 -15 259 259, CSS-scaled by poseScale, overflow visible)
//	  g#back        <- back ribbon segments + burst confetti
//	  path.dots[2]  circles scaled about (R,R)
//	  circle.rings[7]
//	  circle.parts[7]
//	  path.glyphs[3]
//	  g.body (transform translate(R+tx,R+ty) rotate(rot) scale(sx,sy) translate(-R,-R), opacity)
//	    path#body, g.eyes[clip-path=body], circle.badge
//	  g#front       <- front ribbon segments
//
// Layers are rasterized in character space at r.ss px per unit over the
// character-space rectangle r.minX..r.minX+r.layW/ss, r.minY.. — at least the
// 259-unit viewBox, grown per frame to cover overlays, confetti and hops that
// fly outside it (the reference svg is overflow: visible, so nothing may be
// clipped by the viewBox square). They are composited with one affine view
// transform: k = elemPx * poseScale * zoom / 259 px per unit; the viewBox
// centre lands on the element centre.

const (
	vbMin      = -15.0
	vbSize     = 259.0
	viewSpan   = vbSize / 2       // 129.5
	viewMid    = vbMin + viewSpan // 114.5, the viewBox centre in character space
	layerSSMin = 2.0
	layerSSMax = 4.0
	boundStep  = 32.0  // extended layer bounds snap outward to this grid
	boundLimit = 640.0 // character-space cap on how far layers grow from the viewBox
)

type Renderer struct {
	geo       *Geo
	bodyCache map[string]*vector.Path

	charLayer  *ebiten.Image
	eyesLayer  *ebiten.Image
	backLayer  *ebiten.Image
	frontLayer *ebiten.Image

	// Per-frame rasterization geometry (see layerBounds / Draw).
	ss, minX, minY float64
	layW, layH     int
}

func NewRenderer(geo *Geo) *Renderer {
	return &Renderer{
		geo:       geo,
		bodyCache: map[string]*vector.Path{},
	}
}

func (r *Renderer) ensureLayers() {
	need := func(img *ebiten.Image) *ebiten.Image {
		if img != nil && img.Bounds().Dx() == r.layW && img.Bounds().Dy() == r.layH {
			return img
		}
		return ebiten.NewImage(r.layW, r.layH)
	}
	r.charLayer = need(r.charLayer)
	r.eyesLayer = need(r.eyesLayer)
	r.backLayer = need(r.backLayer)
	r.frontLayer = need(r.frontLayer)
}

// layerGeo maps character-space coordinates (u) to layer pixels: (u - min) * ss.
func (r *Renderer) layerGeo() ebiten.GeoM {
	var m ebiten.GeoM
	m.Scale(r.ss, r.ss)
	m.Translate(-r.minX*r.ss, -r.minY*r.ss)
	return m
}

func (r *Renderer) fillPath(dst *ebiten.Image, p *vector.Path, cs ebiten.ColorScale) {
	var q vector.Path
	q.AddPath(p, &vector.AddPathOptions{GeoM: r.layerGeo()})
	vector.FillPath(dst, &q, nil, &vector.DrawPathOptions{ColorScale: cs, AntiAlias: true})
}

// fillPathM fills with an extra pre-transform (the body-group GeoM) applied first.
func (r *Renderer) fillPathM(dst *ebiten.Image, p *vector.Path, gm ebiten.GeoM, cs ebiten.ColorScale) {
	var q vector.Path
	q.AddPath(p, &vector.AddPathOptions{GeoM: gm})
	var q2 vector.Path
	q2.AddPath(&q, &vector.AddPathOptions{GeoM: r.layerGeo()})
	vector.FillPath(dst, &q2, nil, &vector.DrawPathOptions{ColorScale: cs, AntiAlias: true})
}

func (r *Renderer) strokePath(dst *ebiten.Image, p *vector.Path, width float64, lc vector.LineCap, lj vector.LineJoin, cs ebiten.ColorScale) {
	var q vector.Path
	q.AddPath(p, &vector.AddPathOptions{GeoM: r.layerGeo()})
	vector.StrokePath(dst, &q, &vector.StrokeOptions{
		Width: float32(width * r.ss), LineCap: lc, LineJoin: lj,
	}, &vector.DrawPathOptions{ColorScale: cs, AntiAlias: true})
}

// pathFromD builds a vector.Path from an SVG path string (M/L/C/Q/Z absolute).
func pathFromD(d string) *vector.Path {
	tokens := tokenizePath(d)
	p := &vector.Path{}
	i := ""
	r := 0
	rd := func() float32 { v := float32(parseFloat(tokens[r])); r++; return v }
	for r < len(tokens) {
		if isPathCmd(tokens[r]) {
			i = tokens[r]
			r++
			if i == "Z" || i == "z" {
				p.Close()
				continue
			}
		}
		switch i {
		case "M", "m":
			p.MoveTo(rd(), rd())
			i = "L"
		case "L", "l":
			p.LineTo(rd(), rd())
		case "Q", "q":
			x1, y1, x2, y2 := rd(), rd(), rd(), rd()
			p.QuadTo(x1, y1, x2, y2)
		case "C", "c":
			x1, y1, x2, y2, x3, y3 := rd(), rd(), rd(), rd(), rd(), rd()
			p.CubicTo(x1, y1, x2, y2, x3, y3)
		default:
			r++
		}
	}
	return p
}

// pathFromSpline builds the closed Catmull-Rom spline (FX.closedSpline) through pts.
func pathFromSpline(pts []Pt) *vector.Path {
	p := &vector.Path{}
	if len(pts) == 0 {
		return p
	}
	e := len(pts)
	p.MoveTo(float32(pts[0].X), float32(pts[0].Y))
	for s := 0; s < e; s++ {
		r := pts[(s-1+e)%e]
		i := pts[s]
		o := pts[(s+1)%e]
		l := pts[(s+2)%e]
		p.CubicTo(
			float32(i.X+(o.X-r.X)/6), float32(i.Y+(o.Y-r.Y)/6),
			float32(o.X-(l.X-i.X)/6), float32(o.Y-(l.Y-i.Y)/6),
			float32(o.X), float32(o.Y),
		)
	}
	p.Close()
	return p
}

func circlePath(x, y, rad float64) *vector.Path {
	p := &vector.Path{}
	const seg = 40
	p.MoveTo(float32(x+rad), float32(y))
	for i := 1; i < seg; i++ {
		a := float64(i) / seg * math.Pi * 2
		p.LineTo(float32(x+math.Cos(a)*rad), float32(y+math.Sin(a)*rad))
	}
	p.Close()
	return p
}

func hexColor(s string) color.Color {
	if len(s) != 7 || s[0] != '#' {
		return color.RGBA{255, 0, 255, 255}
	}
	v := parseHex(s[1:3])<<16 | parseHex(s[3:5])<<8 | parseHex(s[5:7])
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
}

func parseHex(s string) uint32 {
	v := uint32(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		}
		v = v<<4 | d
	}
	return v
}

func hslColorRGB(h, s, l float64) (r, g, b float64) {
	hn := math.Mod(math.Mod(h, 360)+360, 360) / 360
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(hn*6, 2)-1))
	m := l - c/2
	switch {
	case hn < 1.0/6:
		r, g, b = c, x, 0
	case hn < 2.0/6:
		r, g, b = x, c, 0
	case hn < 3.0/6:
		r, g, b = 0, c, x
	case hn < 4.0/6:
		r, g, b = 0, x, c
	case hn < 5.0/6:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return (r + m) * 255, (g + m) * 255, (b + m) * 255
}

func colorScaleOf(c color.Color, alpha float64) ebiten.ColorScale {
	var cs ebiten.ColorScale
	cr, cg, cb, ca := c.RGBA()
	cs.Set(float32(cr)/65535, float32(cg)/65535, float32(cb)/65535, float32(clamp(float64(ca)/65535*alpha, 0, 1)))
	return cs
}

func colorScaleRGB(r, g, b, a float64) ebiten.ColorScale {
	var cs ebiten.ColorScale
	cs.Set(float32(clamp(r/255, 0, 1)), float32(clamp(g/255, 0, 1)), float32(clamp(b/255, 0, 1)), float32(clamp(a, 0, 1)))
	return cs
}

// ---- overlay slots: mirror the persistent SVG elements that painters overwrite ----

type fillSlot struct {
	set        bool
	x, y, r, a float64
}

type ringSlot struct {
	set        bool
	x, y, r, w float64
	arc        float64 // <0: full circle; 0..1: arc fraction starting at -90deg clockwise
	a          float64
}

type glyphSlot struct {
	set           bool
	kind          int // 0 pencil capsule, 1 ink line, 2 bang
	tx, ty        float64
	rot, scale, a float64
	ink           []Pt
}

type ovSlots struct {
	dots   [2]fillSlot
	rings  [7]ringSlot
	parts  [7]fillSlot
	glyphs [3]glyphSlot
}

// buildSlots computes the overlay element state exactly as fx.paint() writes it
// to the persistent SVG elements (later painters overwrite shared slots).
func (r *Renderer) buildSlots(res *PaintResult) ovSlots {
	var sl ovSlots
	yl := res.OVAmount
	amount := func(name string) float64 { return fx_amount(name, res.OVKind, res.OVPrev, yl, res.OVMix) }
	run := func(name string, fn func(a float64)) {
		if a := amount(name); a > 0.004 {
			fn(a)
		}
	}
	run("dots", func(a float64) { r.paintDots(&sl, res, a) })
	run("orbit", func(a float64) { r.paintOrbit(&sl, res, a) })
	run("radar", func(a float64) { r.paintRadar(&sl, res, a) })
	run("progress", func(a float64) { r.paintProgress(&sl, res, a) })
	run("gather", func(a float64) { r.paintGather(&sl, res, a) })
	run("wave", func(a float64) { r.paintWave(&sl, res, a) })
	run("send", func(a float64) { r.paintSend(&sl, res, a) })
	run("receive", func(a float64) { r.paintRecv(&sl, res, a) })
	run("dock", func(a float64) { r.paintDock(&sl, res, a) })
	run("pencil", func(a float64) { r.paintPencil(&sl, res, a) })
	run("bang", func(a float64) { r.paintBang(&sl, res, a) })
	run("standby", func(a float64) { r.paintStandby(&sl, res, a) })

	// humming dots: written to parts[3..4] after fx.paint() in _paint
	if hum := clamp(res.HumDots, 0, 1); hum > 0.01 {
		R := res.Re
		for i := 0; i < 2; i++ {
			Gn := res.OvSpin*0.85 + float64(i)*math.Pi
			Ti := res.ShapeRadius * 1.3
			Ui := math.Cos(Gn)
			Si := 0.55 + 0.45*clamp((Ui+1)/2, 0, 1)
			sl.parts[3+i] = fillSlot{set: true, x: R + Ti*math.Sin(Gn), y: R - Ti*0.38*math.Cos(Gn) - 8, r: 7.5 * Si * hum, a: (0.3 + 0.7*Si) * hum}
		}
	}
	return sl
}

func (r *Renderer) drawOverlays(back, front *ebiten.Image, res *PaintResult, sl *ovSlots, ink color.Color) {
	// DOM order: back particle group, dots, rings, parts, glyphs, (body), front particle group.
	r.drawParticles(back, front, res)
	r.drawSlots(back, res, sl, ink)
}

// layerBounds returns the character-space rectangle to rasterize: the viewBox,
// grown outward to cover the transformed body, overlay slots, ink and
// particles. Extended sides snap outward to a coarse grid so the layer size
// stays stable while effects move.
func (r *Renderer) layerBounds(res *PaintResult, sl *ovSlots) (minX, minY, maxX, maxY float64) {
	minX, minY, maxX, maxY = vbMin, vbMin, vbMin+vbSize, vbMin+vbSize
	grow := func(x0, y0, x1, y1 float64) {
		minX, minY = math.Min(minX, x0), math.Min(minY, y0)
		maxX, maxY = math.Max(maxX, x1), math.Max(maxY, y1)
	}
	growPt := func(x, y, rad float64) { grow(x-rad, y-rad, x+rad, y+rad) }
	R := res.Re
	// body group: translate(TX, TY) rotate scale about (R, R); TX/TY are the
	// absolute group translation (R+tx, R+ty), see Draw.
	sc := math.Max(1, math.Max(math.Abs(res.SX), math.Abs(res.SY)))
	growPt(res.TX, res.TY, (R+8)*sc)
	for _, s := range sl.dots {
		if s.set {
			growPt(s.x, s.y, s.r)
		}
	}
	for _, s := range sl.rings {
		if s.set {
			growPt(s.x, s.y, s.r+s.w)
		}
	}
	for _, s := range sl.parts {
		if s.set {
			growPt(s.x, s.y, s.r)
		}
	}
	for i := range sl.glyphs {
		g := &sl.glyphs[i]
		if !g.set {
			continue
		}
		switch g.kind {
		case 0: // pencil capsule
			growPt(g.tx, g.ty, 56*math.Max(1, g.scale))
		case 1: // ink line
			for _, p := range g.ink {
				growPt(p.X, p.Y, 10)
			}
		case 2: // bang: about (R, R-74) rotated and offset by (tx, ty)
			growPt(R+g.tx, R-74+g.ty, 64)
		}
	}
	for i := range res.Parts {
		p := &res.Parts[i]
		if p.Orbit != nil {
			rad := p.TrailW + 6
			for _, h := range p.Hist {
				growPt(h.X, h.Y, rad)
			}
			growPt(p.X, p.Y, rad)
			continue
		}
		growPt(p.X, p.Y, p.Radius()*2+24)
	}
	// Snap extended sides outward to the grid, keeping the viewBox sides exact
	// when nothing reaches them; cap the total extent.
	snapLo := func(v, base float64) float64 {
		if v >= base {
			return base
		}
		return math.Max(base-boundLimit, math.Floor(v/boundStep)*boundStep)
	}
	snapHi := func(v, base float64) float64 {
		if v <= base {
			return base
		}
		return math.Min(base+boundLimit, math.Ceil(v/boundStep)*boundStep)
	}
	minX = snapLo(minX, vbMin)
	minY = snapLo(minY, vbMin)
	maxX = snapHi(maxX, vbMin+vbSize)
	maxY = snapHi(maxY, vbMin+vbSize)
	return
}

// Draw paints one character. (cx, cy) is the centre of the svg element's box and
// elemPx is the element's CSS width (the 259-unit viewBox maps onto it); the
// CSS poseScale and viewBox zoom are applied on top, as the page does.
func (r *Renderer) Draw(dst *ebiten.Image, res *PaintResult, cx, cy, elemPx float64, ink, bg color.Color) {
	sl := r.buildSlots(res)
	minX, minY, maxX, maxY := r.layerBounds(res, &sl)
	k := elemPx * res.PoseScale * res.Zoom / vbSize // screen px per character unit
	// Rasterize at least at 2 px/unit and about the screen's own density, so
	// high render resolutions do not upscale a low-res layer.
	ss := math.Max(layerSSMin, math.Min(layerSSMax, math.Ceil(k*2)/2))
	r.ss, r.minX, r.minY = ss, minX, minY
	r.layW = int(math.Ceil((maxX - minX) * ss))
	r.layH = int(math.Ceil((maxY - minY) * ss))
	r.ensureLayers()
	cl, el, bl, fl := r.charLayer, r.eyesLayer, r.backLayer, r.frontLayer
	cl.Clear()
	el.Clear()
	bl.Clear()
	fl.Clear()

	R := res.Re
	// body-group transform: translate(R+tx,R+ty) rotate(rot) scale(sx,sy) translate(-R,-R).
	// Ebiten GeoM call order: first call = innermost (applied to the point first).
	var gm ebiten.GeoM
	gm.Translate(-R, -R)
	gm.Scale(res.SX, res.SY)
	gm.Rotate(res.Rot * math.Pi / 180)
	gm.Translate(res.TX, res.TY)

	// 1. body fill (transformed; group opacity applied at composite time)
	var bodyPath *vector.Path
	if res.BodyRing != nil {
		bodyPath = pathFromSpline(res.BodyRing)
	} else {
		bodyPath = r.bodyPathFor(res)
	}
	r.fillPathM(cl, bodyPath, gm, colorScaleOf(ink, 1))

	// 2. eyes on eyesLayer (transformed), clipped onto the body with SourceAtop
	for i := 0; i < 2; i++ {
		eye := res.Eyes[i]
		if eye.Hidden {
			continue
		}
		poly := res.EyePolys[i]
		if len(poly) == 0 {
			continue
		}
		ep := &vector.Path{}
		cx0, cy0 := eye.Centroid.X, eye.Centroid.Y
		a, b, cc, d := eye.Mat[0], eye.Mat[1], eye.Mat[2], eye.Mat[3]
		for j, pt := range poly {
			px := (pt.X-cx0)*a + (pt.Y-cy0)*cc + eye.D
			py := (pt.X-cx0)*b + (pt.Y-cy0)*d + eye.Yj
			if j == 0 {
				ep.MoveTo(float32(px), float32(py))
			} else {
				ep.LineTo(float32(px), float32(py))
			}
		}
		ep.Close()
		r.fillPathM(el, ep, gm, colorScaleOf(bg, 1))
	}
	cl.DrawImage(el, &ebiten.DrawImageOptions{Blend: ebiten.BlendSourceAtop})

	// 3. badge (child of the body group, after the eyes; not clipped)
	if res.BadgeAmt > 0.01 {
		bp := circlePath(res.BadgePos.X, res.BadgePos.Y, 20*res.BadgeAmt)
		r.fillPathM(cl, bp, gm, colorScaleOf(hexColor("#1d9bf0"), 1))
	}

	// 4. overlay glyphs + particles (svg root children — NOT group-transformed)
	r.drawOverlays(bl, fl, res, &sl, ink)

	// 5. composite onto dst: k px per character unit, viewBox centre at (cx, cy)
	opts := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	opts.GeoM.Scale(k/r.ss, k/r.ss)
	opts.GeoM.Translate(cx+(r.minX-viewMid)*k, cy+(r.minY-viewMid)*k)
	dst.DrawImage(bl, opts)
	copts := *opts
	copts.ColorScale.ScaleAlpha(float32(clamp(res.Opacity, 0, 1)))
	dst.DrawImage(cl, &copts)
	dst.DrawImage(fl, opts)
}

func (r *Renderer) drawSlots(back *ebiten.Image, res *PaintResult, sl *ovSlots, ink color.Color) {
	for _, s := range sl.dots {
		if s.set {
			r.fillCircle(back, s.x, s.y, s.r, colorScaleOf(ink, s.a))
		}
	}
	for _, s := range sl.rings {
		if !s.set {
			continue
		}
		cs := colorScaleOf(ink, s.a)
		if s.arc < 0 {
			r.strokeCircle(back, s.x, s.y, s.r, s.w, cs)
		} else {
			r.strokeArc(back, s.x, s.y, s.r, s.w, -math.Pi/2, 2*math.Pi*s.arc, cs)
		}
	}
	for _, s := range sl.parts {
		if s.set {
			r.fillCircle(back, s.x, s.y, s.r, colorScaleOf(ink, s.a))
		}
	}
	for i := range sl.glyphs {
		if sl.glyphs[i].set {
			r.drawGlyph(back, res.Re, &sl.glyphs[i], ink)
		}
	}
}

func (r *Renderer) fillCircle(dst *ebiten.Image, x, y, rad float64, cs ebiten.ColorScale) {
	if rad <= 0.05 {
		return
	}
	r.fillPath(dst, circlePath(x, y, rad), cs)
}

func (r *Renderer) strokeCircle(dst *ebiten.Image, x, y, rad, width float64, cs ebiten.ColorScale) {
	if rad <= 0.05 || width <= 0.05 {
		return
	}
	var p vector.Path
	const seg = 72
	for i := 0; i <= seg; i++ {
		a := float64(i) / seg * math.Pi * 2
		px, py := x+math.Cos(a)*rad, y+math.Sin(a)*rad
		if i == 0 {
			p.MoveTo(float32(px), float32(py))
		} else {
			p.LineTo(float32(px), float32(py))
		}
	}
	p.Close()
	r.strokePath(dst, &p, width, vector.LineCapButt, vector.LineJoinRound, cs)
}

func (r *Renderer) strokeArc(dst *ebiten.Image, x, y, rad, width, a0, sweep float64, cs ebiten.ColorScale) {
	if rad <= 0.05 || width <= 0.05 || sweep <= 0.0005 {
		return
	}
	seg := int(math.Ceil(sweep / (math.Pi / 36)))
	if seg < 4 {
		seg = 4
	}
	var p vector.Path
	for i := 0; i <= seg; i++ {
		a := a0 + sweep*float64(i)/float64(seg)
		px, py := x+math.Cos(a)*rad, y+math.Sin(a)*rad
		if i == 0 {
			p.MoveTo(float32(px), float32(py))
		} else {
			p.LineTo(float32(px), float32(py))
		}
	}
	r.strokePath(dst, &p, width, vector.LineCapButt, vector.LineJoinRound, cs)
}

func (r *Renderer) paintDots(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	lift0, pop0, tone0 := fx_dotsPulse(res.Now, res.OverlayAt, 0, ze)
	lift1, pop1, tone1 := fx_dotsPulse(res.Now, res.OverlayAt, 2, ze)
	lifts := [2]float64{lift0, lift1}
	pops := [2]float64{pop0, pop1}
	tones := [2]float64{tone0, tone1}
	mt := [2]float64{R - DOT_GAP, R + DOT_GAP}
	for Dt := 0; Dt < 2; Dt++ {
		Lt := clamp((ze-float64(Dt)*0.12)/(1-float64(Dt)*0.12), 0, 1)
		if Lt <= 0.004 {
			sl.dots[Dt] = fillSlot{}
			continue
		}
		yn := Rc(Lt)
		an := y1e(Lt)
		En := (DOT_R * yn * pops[Dt]) / R * 1.02
		sl.dots[Dt] = fillSlot{set: true, x: R + (mt[Dt]-R)*an, y: R - lifts[Dt], r: R * En, a: yn * tones[Dt]}
	}
}

func (r *Renderer) paintOrbit(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Mt := 52 * y1e(ze)
	const Lt = 12.0
	yn := res.Now * 0.0017
	for an := 0; an < 5; an++ {
		En := yn + float64(an)*math.Pi*2/5
		Zt := math.Cos(En)
		dn := 0.5 + 0.5*clamp(Zt, 0, 1)
		sl.parts[an] = fillSlot{
			set: true,
			x:   R + Mt*math.Sin(En), y: R - Mt*0.42*math.Cos(En),
			r: math.Max(Lt*dn*mt, 0.3), a: clamp((Zt+0.4)/0.6, 0.18, 1) * mt,
		}
	}
}

func (r *Renderer) paintRadar(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	now := res.Now
	Dt := Rc(ze)
	bodyR := res.Extras.A2
	for yn := 0; yn < 3; yn++ {
		Et := math.Mod(now/1300+float64(yn)/3, 1)
		sl.rings[yn] = ringSlot{
			set: true, x: R, y: R,
			r: bodyR + (104-bodyR)*Et, w: 3.4 * (1 - Et*0.55), arc: -1,
			a: Dt * (1 - Et) * 0.9,
		}
	}
}

func (r *Renderer) paintProgress(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Dt := y1e(ze)
	const Mt = 62.0
	Lt := clamp((res.Now-res.OverlayAt)/FX_CYCLE_ON["progress"], 0, 1)
	yn := clamp(Lt/0.85, 0, 1)
	En := Mt * Dt
	sl.rings[3] = ringSlot{set: true, x: R, y: R, r: En, w: 5, arc: -1, a: mt * 0.16}
	sl.rings[4] = ringSlot{set: true, x: R, y: R, r: En, w: 5, arc: yn, a: mt}
}

func (r *Renderer) paintGather(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Dt := FX_CYCLE_ON["spawning"]
	for Mt := 0; Mt < 5; Mt++ {
		yn := clamp(((res.Now-res.OverlayAt)/Dt-float64(Mt)*0.09)/0.62, 0, 1)
		if yn >= 1 {
			sl.parts[Mt] = fillSlot{}
			continue
		}
		an := 1 - math.Pow(1-yn, 3)
		Et := float64(Mt)*2.4 + yn*2.2
		En := 96 * (1 - an)
		sl.parts[Mt] = fillSlot{
			set: true,
			x:   R + En*math.Cos(Et), y: R + En*math.Sin(Et)*0.8,
			r: 9 * (0.5 + 0.5*an) * mt,
			a: mt * clamp(yn*5, 0, 1) * (1 - an*0.25),
		}
	}
}

func (r *Renderer) paintWave(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	now := res.Now
	dirs := [4]float64{-2, -1, 1, 2}
	const Dt = 44.0
	for Mt := 0; Mt < 4; Mt++ {
		yn := dirs[Mt]
		an := clamp((ze-math.Abs(yn)*0.1)/(1-math.Abs(yn)*0.1), 0, 1)
		if an <= 0.004 {
			if Mt < 2 {
				sl.dots[Mt] = fillSlot{}
			} else {
				sl.parts[3+Mt] = fillSlot{}
			}
			continue
		}
		Et := y1e(an)
		En := waveFn(now) * (0.55 + 0.45*math.Sin(now*0.012-math.Abs(yn)*1.05))
		Zt := (7 + 9*clamp(En, 0.08, 1)) * Rc(an)
		dn := 6 * clamp(En, 0, 1) * an
		// dots are circlePath (radius R) scaled by Zt/R*1.02; parts are <circle r=Zt> as-is
		fs := fillSlot{set: true, x: R + yn*Dt*Et, y: R - dn, r: Zt * 1.02, a: an}
		if Mt < 2 {
			sl.dots[Mt] = fs
		} else {
			fs.r = Zt
			sl.parts[3+Mt] = fs
		}
	}
}

func waveFn(now float64) float64 {
	return 0.42 + 0.29*math.Sin(now*0.0021)*math.Sin(now*0.0034) + 0.29*math.Sin(now*0.0013+1.7)
}

func (r *Renderer) paintSend(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Dt := math.Mod(math.Mod((res.Now-res.StateAt)/SEND_MS, 1)+1, 1)
	Mt := clamp((Dt-0.18)/0.55, 0, 1)
	Lt := Mt * Mt * (0.4 + 0.6*Mt)
	const yn, an = 0.74, -0.62
	Et := 108 * Lt
	if Mt > 0 && Mt < 1 {
		sl.parts[5] = fillSlot{set: true, x: R + yn*Et, y: R + an*Et, r: 10 * (1 - Lt*0.55) * mt, a: mt * (1 - Lt*Lt)}
	} else {
		sl.parts[5] = fillSlot{}
	}
	on2 := clamp((Dt-0.26)/0.55, 0, 1)
	bn := on2 * on2 * (0.4 + 0.6*on2)
	if Mt > 0 && on2 > 0 && on2 < 1 {
		bi := 108 * bn
		sl.parts[6] = fillSlot{set: true, x: R + yn*bi, y: R + an*bi, r: 5 * (1 - bn*0.6) * mt, a: mt * 0.3 * (1 - bn)}
	} else {
		sl.parts[6] = fillSlot{}
	}
	on3 := clamp((Dt-0.18)/0.3, 0, 1)
	if on3 > 0 && on3 < 1 {
		sl.rings[5] = ringSlot{set: true, x: R, y: R, r: 20 + 34*Rc(on3), w: 2.8 * (1 - on3), arc: -1, a: mt * (1 - on3) * 0.8}
	} else {
		sl.rings[5] = ringSlot{}
	}
}

func (r *Renderer) paintRecv(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Dt := res.Now - res.StateAt
	Lt := math.Mod(math.Mod(Dt/RECV_MS, 1)+1, 1)
	yn := clamp(Lt/0.6, 0, 1)
	an := 1 - math.Pow(1-yn, 3)
	Et, En := math.Cos(res.RecvDir), math.Sin(res.RecvDir)
	Zt := 108 * (1 - an)
	if yn < 1 {
		Cn := 18 * math.Sin(yn*math.Pi) * (1 - an*0.7)
		sl.parts[5] = fillSlot{
			set: true,
			x:   R + Et*Zt + (-En)*Cn, y: R + En*Zt + Et*Cn,
			r: 3.5 + 6.5*an,
			a: mt * clamp(yn*3.5, 0, 1) * (0.3 + 0.7*an),
		}
	} else {
		sl.parts[5] = fillSlot{}
	}
	bn2 := clamp((Lt-0.58)/0.32, 0, 1)
	if bn2 > 0 && bn2 < 1 {
		sl.rings[6] = ringSlot{set: true, x: R, y: R, r: 20 + 26*Rc(bn2), w: 2.8 * (1 - bn2), arc: -1, a: mt * (1 - bn2) * 0.8}
	} else {
		sl.rings[6] = ringSlot{}
	}
}

func (r *Renderer) paintDock(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	now := res.Now
	mt := Rc(ze)
	Dt := (now - res.StateAt) / 1000
	const Mt, Lt = 42.0, 1.1
	for yn := 0; yn < 2; yn++ {
		Et := clamp((Dt-(0.2+float64(yn)*1.3))/0.9, 0, 1)
		if Et <= 0 {
			sl.parts[5+yn] = fillSlot{}
			continue
		}
		En := 1 - math.Pow(1-Et, 3)
		Zt := now*0.001*Lt + float64(yn)*math.Pi
		dn := R + Mt*math.Sin(Zt)
		on := R + Mt*0.5*math.Cos(Zt) + math.Sin(now*0.003+float64(yn))*2
		bn := R - 120 + float64(yn)*30
		Cn := R + 95
		sl.parts[5+yn] = fillSlot{
			set: true,
			x:   bn + (dn-bn)*En, y: Cn + (on-Cn)*En,
			r: (7 + 3*En) * mt, a: mt * clamp(Et*4, 0, 1),
		}
	}
}

func (r *Renderer) paintPencil(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	Dt := res.PencilPose
	Lt := (Dt.Rot - 90) * math.Pi / 180
	const yn = 68.0
	an := math.Cos(Lt) * yn
	Et := math.Sin(Lt) * yn
	sl.glyphs[0] = glyphSlot{
		set: true, kind: 0,
		tx:  R + (Dt.X+an)*ze,
		ty:  R + (Dt.Y+Dt.Wig*0.15+Et)*ze,
		rot: Dt.Rot * ze, scale: Rc(ze),
		a: clamp(ze*1.6-0.3, 0, 1),
	}
	if len(res.Ink) >= 2 {
		sl.glyphs[1] = glyphSlot{set: true, kind: 1, ink: res.Ink, a: clamp(ze*1.2, 0, 1)}
	} else {
		sl.glyphs[1] = glyphSlot{}
	}
}

func (r *Renderer) paintBang(sl *ovSlots, res *PaintResult, ze float64) {
	Dt := (res.Now - res.StateAt) / 1000
	Mt := Rc(clamp(ze*1.1, 0, 1))
	Lt := math.Exp(-math.Mod(Dt, 2.2) * 5.5)
	yn := math.Sin(Dt*42) * 2.2 * Lt
	sl.glyphs[2] = glyphSlot{
		set: true, kind: 2,
		tx: 0, ty: -26 - (1-Mt)*70,
		rot: yn, scale: clamp(ze*1.2, 0, 1),
		a: clamp(ze*1.5-0.2, 0, 1),
	}
}

func (r *Renderer) paintStandby(sl *ovSlots, res *PaintResult, ze float64) {
	R := res.Re
	mt := Rc(ze)
	Lt := 0.5 + 0.5*math.Sin(res.Now*0.0016)
	sl.parts[4] = fillSlot{set: true, x: R, y: R, r: 26 + 7*Lt, a: mt * (0.06 + 0.1*Lt)}
	if ze < 0.995 {
		sl.rings[2] = ringSlot{set: true, x: R, y: R, r: 104 - 88*mt, w: 2.4, arc: -1, a: (1 - mt) * 0.5}
	}
}

// drawGlyph renders glyph slots (paths behind the body group).
func (r *Renderer) drawGlyph(dst *ebiten.Image, R float64, g *glyphSlot, ink color.Color) {
	cs := colorScaleOf(ink, g.a)
	switch g.kind {
	case 0:
		// capsule(30, 88, R) centred at origin, transformed by
		// translate(tx,ty) rotate(rot) scale(scale) translate(-R,-R).
		const w, h = 30.0, 88.0
		t := w / 2
		cyTop, cyBot := -h/2+t, h/2-t
		var pts []Pt
		const seg = 12
		pts = append(pts, Pt{X: -t, Y: cyTop})
		for i := 1; i <= seg; i++ { // left -> top -> right (screen-clockwise)
			a := -math.Pi + math.Pi*float64(i)/seg
			pts = append(pts, Pt{X: math.Cos(a) * t, Y: cyTop + math.Sin(a)*t})
		}
		pts = append(pts, Pt{X: t, Y: cyBot})
		for i := 1; i <= seg; i++ { // right -> bottom -> left
			a := math.Pi * float64(i) / seg
			pts = append(pts, Pt{X: math.Cos(a) * t, Y: cyBot + math.Sin(a)*t})
		}
		cos, sin := math.Cos(g.rot*math.Pi/180), math.Sin(g.rot*math.Pi/180)
		var p vector.Path
		for i, pt := range pts {
			px := (pt.X*cos - pt.Y*sin) * g.scale
			py := (pt.X*sin + pt.Y*cos) * g.scale
			if i == 0 {
				p.MoveTo(float32(g.tx+px), float32(g.ty+py))
			} else {
				p.LineTo(float32(g.tx+px), float32(g.ty+py))
			}
		}
		p.Close()
		r.fillPath(dst, &p, cs)
	case 1:
		// smoothLine(ink)
		pts := g.ink
		n := len(pts)
		var p vector.Path
		p.MoveTo(float32(pts[0].X), float32(pts[0].Y))
		if n == 2 {
			p.LineTo(float32(pts[1].X), float32(pts[1].Y))
		} else {
			for i := 0; i < n-1; i++ {
				m := pts[max(i-1, 0)]
				l := pts[i]
				y := pts[i+1]
				a := pts[min(i+2, n-1)]
				p.CubicTo(
					float32(l.X+(y.X-m.X)/6), float32(l.Y+(y.Y-m.Y)/6),
					float32(y.X-(a.X-l.X)/6), float32(y.Y-(a.Y-l.Y)/6),
					float32(y.X), float32(y.Y),
				)
			}
		}
		r.strokePath(dst, &p, 6, vector.LineCapRound, vector.LineJoinRound, cs)
	case 2:
		// taper(30, 17, 96, R) then translate(0 ty) rotate(rot,R,R-74) translate(R,R) scale(scale) translate(-R,-R)
		const s, rr = 15.0, 8.5
		iTop, oBot := R-48, R+48
		var pts []Pt
		pts = append(pts, Pt{X: R - s, Y: iTop + s})
		const seg = 12
		for i := 1; i <= seg; i++ { // top cap: left -> top -> right
			a := math.Pi + math.Pi*float64(i)/seg
			pts = append(pts, Pt{X: R + math.Cos(a)*s, Y: iTop + s + math.Sin(a)*s})
		}
		pts = append(pts, Pt{X: R + rr, Y: oBot - rr})
		for i := 1; i <= seg; i++ { // bottom cap: right -> bottom -> left
			a := math.Pi * float64(i) / seg
			pts = append(pts, Pt{X: R + math.Cos(a)*rr, Y: oBot - rr + math.Sin(a)*rr})
		}
		rot := g.rot * math.Pi / 180
		cos, sin := math.Cos(rot), math.Sin(rot)
		qx, qy := R, R-74
		var p vector.Path
		for i, pt := range pts {
			// scale about (R,R), then rotate about (R,R-74), then translate (tx,ty)
			ax := R + g.scale*(pt.X-R)
			ay := R + g.scale*(pt.Y-R)
			dx, dy := ax-qx, ay-qy
			fx := qx + dx*cos - dy*sin + g.tx
			fy := qy + dx*sin + dy*cos + g.ty
			if i == 0 {
				p.MoveTo(float32(fx), float32(fy))
			} else {
				p.LineTo(float32(fx), float32(fy))
			}
		}
		p.Close()
		r.fillPath(dst, &p, cs)
	}
}

// drawParticles renders burst confetti (back only) and ribbon trails (split front/back by depth).
func (r *Renderer) drawParticles(back, front *ebiten.Image, res *PaintResult) {
	for i := range res.Parts {
		part := &res.Parts[i]
		if part.Orbit != nil {
			r.drawRibbon(back, front, part)
		} else {
			r.drawBurst(back, part)
		}
	}
}

func (r *Renderer) drawBurst(dst *ebiten.Image, part *Particle) {
	alpha := part.FadeAlpha()
	if alpha <= 0.0005 {
		return
	}
	rad := part.Radius()
	if part.IsStar {
		r.drawStar(dst, part.X, part.Y, rad, part.Rot, colorScaleOf(hexColor(STAR_COLOR), alpha))
		return
	}
	col := hexColor(PALETTE[part.ColorIdx%len(PALETTE)])
	cs := colorScaleOf(col, alpha)
	if part.IsRound {
		r.fillCircle(dst, part.X, part.Y, rad, cs)
		return
	}
	ce := math.Hypot(part.VX, part.VY)
	w := math.Max(rad*2, math.Min(ce*0.05, 30))
	h := rad * 1.5
	ang := math.Atan2(part.VY, part.VX) * 180 / math.Pi
	r.drawRoundRect(dst, part.X, part.Y, w, h, ang, h/2, cs)
}

// drawRibbon mirrors fx.js ribbon(hist, H): a variable-width band with a 5-stop linear
// gradient along the first->last trail point, split into front (z>=0) and back (z<0) runs.
func (r *Renderer) drawRibbon(back, front *ebiten.Image, part *Particle) {
	hist := part.Hist
	G := len(hist)
	if G < 2 || part.TrailW < 0.5 {
		return
	}
	alpha := part.OrbitAlpha()
	if alpha <= 0.01 {
		return
	}
	total := 0.0
	for le := 1; le < G; le++ {
		total += math.Hypot(hist[le].X-hist[le-1].X, hist[le].Y-hist[le-1].Y)
	}
	if total < 2 {
		return
	}
	U := math.Min(part.TrailW, total*0.34)
	ee := make([]float64, G)
	te := make([]float64, G)
	for le := 0; le < G; le++ {
		q := hist[max(le-1, 0)]
		a := hist[min(le+1, G-1)]
		dx, dy := a.X-q.X, a.Y-q.Y
		l := math.Hypot(dx, dy)
		if l == 0 {
			l = 1
		}
		dx /= l
		dy /= l
		fe := U * (0.5 + 0.5*float64(le)/float64(G-1)) / 2
		ee[le] = -dy * fe
		te[le] = dx * fe
	}
	// gradient stops: hsl(hue + Pe*hueSpan, 56%, (56 + 11*Pe)%)
	qe := part.Hue + part.HueVel*part.Life
	var stops [5][3]float64
	for i := 0; i < 5; i++ {
		Pe := float64(i) / 4
		stops[i][0], stops[i][1], stops[i][2] = hslColorRGB(qe+Pe*part.HueSpan, 0.56, (56+11*Pe)/100)
	}
	p0, p1 := hist[0], hist[G-1]
	dxg, dyg := p1.X-p0.X, p1.Y-p0.Y
	dd := dxg*dxg + dyg*dyg
	gradAt := func(x, y float64) ebiten.ColorScale {
		t := 0.0
		if dd > 1e-9 {
			t = ((x-p0.X)*dxg + (y-p0.Y)*dyg) / dd
		}
		t = clamp(t, 0, 1)
		k := int(t * 4)
		if k > 3 {
			k = 3
		}
		f := t*4 - float64(k)
		rr := stops[k][0] + (stops[k+1][0]-stops[k][0])*f
		gg := stops[k][1] + (stops[k+1][1]-stops[k][1])*f
		bb := stops[k][2] + (stops[k+1][2]-stops[k][2])*f
		return colorScaleRGB(rr, gg, bb, alpha)
	}
	drawTri := func(dst *ebiten.Image, a, b, c Pt) {
		cs := gradAt((a.X+b.X+c.X)/3, (a.Y+b.Y+c.Y)/3)
		var p vector.Path
		p.MoveTo(float32(a.X), float32(a.Y))
		p.LineTo(float32(b.X), float32(b.Y))
		p.LineTo(float32(c.X), float32(c.Y))
		p.Close()
		r.fillPath(dst, &p, cs)
	}
	drawBand := func(le, Q int, dst *ebiten.Image) {
		n := Q - le + 1
		plus := make([]Pt, n)
		minus := make([]Pt, n)
		for i := 0; i < n; i++ {
			ce := le + i
			plus[i] = Pt{hist[ce].X + ee[ce], hist[ce].Y + te[ce]}
			minus[i] = Pt{hist[ce].X - ee[ce], hist[ce].Y - te[ce]}
		}
		for i := 0; i < n-1; i++ {
			drawTri(dst, plus[i], plus[i+1], minus[i+1])
			drawTri(dst, plus[i], minus[i+1], minus[i])
		}
		// semicircular end caps bulging along the trail tangent
		capFan := func(idx int, end bool) {
			k := idx - le
			c := Pt{hist[idx].X, hist[idx].Y}
			var tang Pt
			if end {
				q := hist[max(idx-1, 0)]
				tang = Pt{c.X - q.X, c.Y - q.Y}
			} else {
				nx := hist[min(idx+1, G-1)]
				tang = Pt{c.X - nx.X, c.Y - nx.Y}
			}
			tl := math.Hypot(tang.X, tang.Y)
			if tl == 0 {
				return
			}
			tang = Pt{tang.X / tl, tang.Y / tl}
			hx, hy := (minus[k].X-plus[k].X)/2, (minus[k].Y-plus[k].Y)/2
			hw := math.Hypot(hx, hy)
			const seg = 5
			prev := plus[k]
			for i := 1; i <= seg; i++ {
				f := float64(i) / seg
				pt := Pt{
					c.X + hx*math.Cos(f*math.Pi) + tang.X*hw*math.Sin(f*math.Pi),
					c.Y + hy*math.Cos(f*math.Pi) + tang.Y*hw*math.Sin(f*math.Pi),
				}
				drawTri(dst, c, prev, pt)
				prev = pt
			}
		}
		capFan(Q, true)
		capFan(le, false)
	}
	se := 0
	for se < G {
		isFront := hist[se].Z >= 0
		Q := se
		for Q+1 < G && (hist[Q+1].Z >= 0) == isFront {
			Q++
		}
		ae := max(se-1, 0)
		ce := min(Q+1, G-1)
		if ce > ae {
			if isFront {
				drawBand(ae, ce, front)
			} else {
				drawBand(ae, ce, back)
			}
		}
		se = Q + 1
	}
}

func (r *Renderer) drawStar(dst *ebiten.Image, x, y, scale, rotDeg float64, cs ebiten.ColorScale) {
	cos, sin := math.Cos(rotDeg*math.Pi/180), math.Sin(rotDeg*math.Pi/180)
	var p vector.Path
	for i := 0; i < 10; i++ {
		t := -math.Pi/2 + float64(i)*math.Pi/5
		s := 1.0
		if i%2 == 1 {
			s = 0.42
		}
		px, py := math.Cos(t)*s*scale, math.Sin(t)*s*scale
		rx, ry := px*cos-py*sin, px*sin+py*cos
		if i == 0 {
			p.MoveTo(float32(x+rx), float32(y+ry))
		} else {
			p.LineTo(float32(x+rx), float32(y+ry))
		}
	}
	p.Close()
	r.fillPath(dst, &p, cs)
}

func (r *Renderer) drawRoundRect(dst *ebiten.Image, x, y, w, h, rotDeg, rad float64, cs ebiten.ColorScale) {
	rad = math.Min(rad, math.Min(w, h)/2)
	cos, sin := math.Cos(rotDeg*math.Pi/180), math.Sin(rotDeg*math.Pi/180)
	hw, hh := w/2, h/2
	corners := [4]struct {
		cx, cy, a0 float64
	}{
		{hw - rad, -hh + rad, -math.Pi / 2},
		{hw - rad, hh - rad, 0},
		{-hw + rad, hh - rad, math.Pi / 2},
		{-hw + rad, -hh + rad, math.Pi},
	}
	var p vector.Path
	first := true
	const seg = 4
	for _, c := range corners {
		for i := 0; i <= seg; i++ {
			a := c.a0 + (math.Pi/2)*float64(i)/seg
			lx := c.cx + math.Cos(a)*rad
			ly := c.cy + math.Sin(a)*rad
			px := x + lx*cos - ly*sin
			py := y + lx*sin + ly*cos
			if first {
				p.MoveTo(float32(px), float32(py))
				first = false
			} else {
				p.LineTo(float32(px), float32(py))
			}
		}
	}
	p.Close()
	r.fillPath(dst, &p, cs)
}

func (r *Renderer) bodyPathFor(res *PaintResult) *vector.Path {
	if res.BodyD != "" {
		if p, ok := r.bodyCache[res.BodyD]; ok {
			return p
		}
		p := pathFromD(res.BodyD)
		if res.BodyIsRaw && len(r.bodyCache) < 64 {
			r.bodyCache[res.BodyD] = p
		}
		return p
	}
	return &vector.Path{}
}
