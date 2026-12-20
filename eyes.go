package main

import "math"

// Eye system math (mirrors eyes.js). All output values feed the vector renderer.

type BlinkKey struct{ At, V float64 }

func queueBlink(q *[]BlinkKey, now float64, rng RandI) {
	*q = append(*q,
		BlinkKey{now, 0.05},
		BlinkKey{now + 70, 0.05},
		BlinkKey{now + 150, 1.08},
		BlinkKey{now + 300, 1},
	)
	if rng.Float64() < 0.14 {
		*q = append(*q, BlinkKey{now + 370, 0.05}, BlinkKey{now + 480, 1})
	}
}

func consumeBlink(q *[]BlinkKey, now float64) (float64, bool) {
	var key float64
	found := false
	for len(*q) > 0 && now >= (*q)[0].At {
		key = (*q)[0].V
		*q = (*q)[1:]
		found = true
	}
	return key, found
}

func winkLid(base, now, winkAt float64, winkEye, i int) float64 {
	lid := math.Max(base, 0.04)
	if i == winkEye && now < winkAt+320 {
		xr := (now - winkAt) / 320
		var Fr float64
		if xr < 0.42 {
			Fr = 1 - xr/0.42
		} else {
			Fr = (xr - 0.42) / 0.58
		}
		lid = math.Max(lid*clamp(Fr, 0, 1), 0.04)
	}
	return lid
}

// EyePaint is one eye's full placement result for the renderer.
type EyePaint struct {
	D, Yj    float64    // translation
	Mat      [4]float64 // 2x3 matrix coefficients a,b,c,d (SVG matrix order minus translate)
	Centroid Pt
	Hidden   bool
}

// PaintEyesInput carries everything the eye placement needs.
type PaintEyesInput struct {
	Now          float64
	Polys        [2][]Pt
	Shape        *Shape
	Face         FaceVals
	FaceTune     bool // login wrap tune
	UniformEyes  bool
	EyeScaleProp float64
	BlinkX       float64
	EyeBoostX    float64
	MorphT       float64
	VJt          float64
	GazeX        float64
	GazeY        float64
	WinkAt       float64
	WinkEye      int
	Turn         float64
	HasTurn      bool
	CR           *[9]float64 // relRot matrix, nil if none
	Pointer      [2]float64
	HasPointer   bool
	NotifyX      float64
	OverlayX     float64
	Emphasis     float64
	Re, G9e      float64
	Extras       TrickFrame
	RingHint     []Pt // live ring when morphing/turned
	BadgeRing    []Pt // rest ring (notify badge position); preferred over RingHint
	Top, Bottom  float64
	LiveSpan     func(y float64) (float64, float64)
}

// PaintEyes computes placement for both eyes (mirrors eyes.js paintEyes).
func PaintEyes(opt *PaintEyesInput) [2]EyePaint {
	var out [2]EyePaint
	polys := opt.Polys
	morphT := opt.MorphT
	pulse := 1 + 0.07*math.Sin(morphT*math.Pi)
	var fi FaceVals
	fi.X = opt.Face.X
	fi.Y = opt.Face.Y
	if opt.FaceTune {
		fi.SX = opt.Face.SX * TUNE_GAP
		fi.SY = opt.Face.SY * TUNE_HEIGHT
		fi.Eye = opt.Face.Eye * TUNE_SIZE
	} else {
		fi.SX = opt.Face.SX
		fi.SY = opt.Face.SY
		fi.Eye = opt.Face.Eye
	}
	fi.LeftDX = opt.Face.LeftDX
	// JS: const sX = uniformEyes ? $i.leftDX : 0;
	sX := 0.0
	if opt.UniformEyes {
		sX = fi.LeftDX
	}
	cents := [2]Pt{centroid(polys[0]), centroid(polys[1])}
	var a1, o1 float64
	for _, p := range polys[0] {
		a1 = math.Max(a1, math.Abs(p.X-cents[0].X))
	}
	for _, p := range polys[1] {
		o1 = math.Max(o1, math.Abs(p.X-cents[1].X))
	}
	l1 := math.Abs(cents[1].X-(cents[0].X+sX)) * fi.SX
	pre := 0.0
	if !opt.UniformEyes {
		pre = opt.VJt
	}
	ee := 4.0
	if a1+o1 > 0.5 {
		ee = clamp((l1-pre)/(a1+o1), 0.35, 4)
	}
	Uee := 1.0
	if !opt.UniformEyes {
		Uee = fi.Eye
	}
	Uee *= clamp(opt.EyeScaleProp, 0.25, 4)
	oX := math.Min(clamp(opt.EyeBoostX, 0.2, 2)*Uee, ee/pulse)
	Hee := oX
	if opt.FaceTune {
		Hee = oX * clamp(TUNE_EYE_WIDTH, 0.2, 3)
	}
	Hee = math.Min(Hee, ee/pulse)
	u1 := oX
	if opt.FaceTune {
		u1 = oX * clamp(TUNE_EYE_HEIGHT, 0.2, 3)
	}
	liveSpan := opt.LiveSpan
	top := opt.Top
	bottom := opt.Bottom
	Vn := opt.Emphasis
	midX := (cents[0].X + cents[1].X) / 2
	midY := (cents[0].Y + cents[1].Y) / 2
	pullX := (opt.Re - midX) * 0.42 * Vn
	pullY := (opt.Re - midY) * 0.42 * Vn
	gazeW := 1.0
	if opt.HasPointer {
		gazeW = 0.2
	}
	// JS: const badgeRing = opt.badgeRing || ringHint;
	badgeRing := opt.BadgeRing
	if badgeRing == nil {
		badgeRing = opt.RingHint
	}
	var Yl Pt
	if badgeRing != nil {
		Yl = badgeRing[int(math.Round(float64(len(badgeRing))*7/8))%len(badgeRing)]
	} else {
		Yl = Pt{X: opt.Re, Y: opt.Shape.Top}
	}

	for i := 0; i < 2; i++ {
		poly := polys[i]
		Gn, Ti := cents[i].X, cents[i].Y
		lid := winkLid(opt.BlinkX, opt.Now, opt.WinkAt, opt.WinkEye, i)
		Ea := Gn
		if i == 0 {
			Ea = Gn + sX
		}
		Ca := opt.Re + fi.X
		Wo := (Ea - opt.Re) * fi.SX
		cc, vre, km, Ree, Fee, zee := 1.0, 1.0, 1.0, 0.0, 0.0, 1.0
		bre := true
		Tre := 1.0
		Sre := clamp(opt.Re+fi.Y+(Ti-opt.Re)*fi.SY, top+2, bottom-2)
		use3d := opt.CR != nil

		if use3d {
			cr := opt.CR
			xr := (Ea - opt.Re) / opt.Re
			Fr := (opt.Re - Ti) / opt.Re
			Ia := math.Sqrt(math.Max(0, 1-xr*xr-Fr*Fr))
			if Ia == 0 {
				Ia = 0.02
			}
			li := cr[0]*xr + cr[1]*Fr + cr[2]*Ia
			bl := cr[3]*xr + cr[4]*Fr + cr[5]*Ia
			Io := cr[6]*xr + cr[7]*Fr + cr[8]*Ia
			Wo = li * opt.Re * fi.SX
			Sre = clamp(opt.Re+fi.Y-bl*opt.Re*fi.SY, top+2, bottom-2)
			uo, Tl, Zi := -Fr*xr, 1-Fr*Fr, -Fr*Ia
			Yo := math.Hypot(math.Hypot(uo, Tl), Zi)
			if Yo < 1e-6 {
				uo, Tl, Zi = 0, 0, 1
			} else {
				uo /= Yo
				Tl /= Yo
				Zi /= Yo
			}
			md := Fr*Zi - Ia*Tl
			Oc := Ia*uo - xr*Zi
			yu := xr*Tl - Fr*uo
			vm := cr[0]*uo + cr[1]*Tl + cr[2]*Zi
			Hme := cr[3]*uo + cr[4]*Tl + cr[5]*Zi
			Nre := cr[0]*md + cr[1]*Oc + cr[2]*yu
			Ere := cr[3]*md + cr[4]*Oc + cr[5]*yu
			Cre, Ha, ci, Ys := md, -Oc, uo, -Tl
			ku := Cre*Ys - ci*Ha
			if ku == 0 {
				ku = 1e-6
			}
			Ql, Gee, bm, Ire := Ys/ku, -ci/ku, -Ha/ku, Cre/ku
			km = Nre*Ql + vm*bm
			Fee = Nre*Gee + vm*Ire
			Ree = -Ere*Ql + -Hme*bm
			zee = -Ere*Gee + -Hme*Ire
			cc = math.Max(math.Hypot(km, Ree), 0.02)
			vre = math.Max(math.Hypot(Fee, zee), 0.02)
			bre = Io > 0.02
			Tre = Dke(clamp(Io/0.5, 0, 1))
		}

		if opt.HasTurn {
			spL, spR := liveSpan(Sre)
			rad := math.Max((spR-spL)/2, 12)
			Ca = (spL + spR) / 2
			li0 := math.Asin(clamp(Wo/rad, -1, 1))
			bl0 := li0 + opt.Turn
			Io0 := math.Cos(bl0)
			uo0 := math.Max(math.Cos(li0), 0.02)
			bre = Io0 > 0.02
			cc = math.Max(Io0, 0.02) / uo0
			Wo = rad * math.Sin(bl0)
			Tre = Dke(clamp(Io0/0.5, 0, 1))
		}

		Kj := math.Sin(opt.Now*42e-5+float64(i))*1.4 + math.Sin(opt.Now*0.001+float64(i)*2)*0.5
		Ko := math.Sin(opt.Now*58e-5+float64(i)) * 0.9
		if opt.HasPointer {
			Kj += opt.Pointer[0]*(1-0.6*Vn) + pullX
			Ko += opt.Pointer[1]*(1-0.6*Vn) + pullY
		} else {
			Kj += pullX
			Ko += pullY
		}
		Kj += opt.GazeX*gazeW + opt.Extras.Zr
		Ko += opt.GazeY*gazeW + opt.Extras.Wi
		sNotify := clamp(opt.NotifyX, 0, 1)
		Kj -= 10 * sNotify
		Ko += 7 * sNotify

		Vee := clamp(cc*Hee*pulse, 0.02, 2.4)
		_2 := clamp(vre*lid*u1*pulse, 0.02, 2.4)
		hidden := !bre || opt.OverlayX >= 0.5
		useTurnOr3d := opt.HasTurn || use3d
		Ume := opt.G9e*_2 + 2
		var vl float64
		if useTurnOr3d {
			vl = Sre + Ko*fi.SY
		} else {
			vl = opt.Re + fi.Y + (Ti+Ko-opt.Re)*fi.SY
		}
		vl = clamp(vl, top+Ume, bottom-Ume)
		O2, Xl := math.Inf(-1), math.Inf(1)
		for p := 0; p < len(poly); p += 2 {
			Frp := (poly[p].X - Gn) * Vee
			Ia2, li2 := liveSpan(vl + (poly[p].Y-Ti)*_2)
			O2 = math.Max(O2, Ia2-Frp)
			Xl = math.Min(Xl, li2-Frp)
		}
		xre := Ca + Wo + Kj*fi.SX
		var lX float64
		if O2 <= Xl {
			lX = clamp(xre, O2, Xl)
		} else {
			lX = (O2 + Xl) / 2
		}
		dd := lX + (xre-lX)*(1-Tre)
		Yj := vl
		if opt.NotifyX > 0.01 {
			xr := 20 * clamp(opt.NotifyX, 0, 1.4)
			Fr := dd - Yl.X
			Ia := Yj - Yl.Y
			li := math.Hypot(Fr, Ia)
			if li == 0 {
				li = 1
			}
			bl, Io := Fr/li, Ia/li
			var ua float64
			if i == 0 {
				ua = a1
			} else {
				ua = o1
			}
			uo := ua * Vee
			Tl := math.Hypot(uo*bl, opt.G9e*_2*Io)
			Zi := xr + Tl + 5
			if li < Zi {
				dd += bl * (Zi - li)
				Yj += Io * (Zi - li)
			}
		}

		if use3d {
			FrM := clamp(Hee*pulse, 0.02, 2.4)
			if opt.HasTurn {
				FrM = clamp(cc*Hee*pulse, 0.02, 2.4)
			}
			IaM := clamp(lid*u1*pulse, 0.02, 2.4)
			out[i] = EyePaint{
				D: dd, Yj: Yj,
				Mat:      [4]float64{km * FrM, Ree * FrM, Fee * IaM, zee * IaM},
				Centroid: cents[i],
				Hidden:   hidden,
			}
		} else {
			out[i] = EyePaint{
				D: dd, Yj: Yj,
				Mat:      [4]float64{Vee, 0, 0, _2},
				Centroid: cents[i],
				Hidden:   hidden,
			}
		}
	}
	return out
}

func polarRing(pts []Pt, R float64, n int) []Pt {
	out := make([]Pt, n)
	for t := 0; t < n; t++ {
		s := float64(t) / float64(n) * math.Pi * 2
		r, i := math.Cos(s), math.Sin(s)
		o := 0.0
		for l := 0; l < len(pts); l++ {
			c := pts[l]
			u := pts[(l+1)%len(pts)]
			d, m := c.X-R, c.Y-R
			f, h := u.X-R, u.Y-R
			y := (f-d)*i - (h-m)*r
			if math.Abs(y) < 1e-9 {
				continue
			}
			k := (d*i - m*r) / -y
			if k < 0 || k > 1 {
				continue
			}
			v := (d+(f-d)*k)*r + (m+(h-m)*k)*i
			if v > o {
				o = v
			}
		}
		out[t] = Pt{X: R + r*o, Y: R + i*o}
	}
	return out
}

func rotateRing(n []Pt, e int, R float64) []Pt {
	t := len(n)
	s := float64(e) / float64(t) * math.Pi * 2
	r, i := math.Cos(s), math.Sin(s)
	out := make([]Pt, t)
	for l := 0; l < t; l++ {
		src := n[((l-e)%t+t)%t]
		d, m := src.X-R, src.Y-R
		out[l] = Pt{X: R + d*r - m*i, Y: R + d*i + m*r}
	}
	return out
}

func lerpRing(a, b []Pt, t float64) []Pt {
	out := make([]Pt, len(a))
	for i := range a {
		out[i] = Pt{X: a[i].X + (b[i].X-a[i].X)*t, Y: a[i].Y + (b[i].Y-a[i].Y)*t}
	}
	return out
}

func spanHalf(ring []Pt, y, R float64) (float64, float64) {
	left, right := math.Inf(-1), math.Inf(1)
	for i := 0; i < len(ring); i++ {
		a := ring[i]
		b := ring[(i+1)%len(ring)]
		if (a.Y <= y) == (b.Y <= y) {
			continue
		}
		x := a.X + (b.X-a.X)*(y-a.Y)/(b.Y-a.Y)
		if x <= R {
			if x > left {
				left = x
			}
		} else if x < right {
			right = x
		}
	}
	if math.IsInf(left, -1) {
		left = R
	}
	if math.IsInf(right, 1) {
		right = R
	}
	return left, right
}

func beltRadius(ring []Pt, R float64) float64 {
	top, bot := math.Inf(1), math.Inf(-1)
	for _, p := range ring {
		if p.Y < top {
			top = p.Y
		}
		if p.Y > bot {
			bot = p.Y
		}
	}
	m := 0.0
	for y := top; y <= bot; y += 2 {
		L, Rt := spanHalf(ring, y, R)
		half := (Rt - L) / 2
		if half > m {
			m = half
		}
	}
	return m
}
