package main

import (
	"math"
	"strconv"
)

// Spring mirrors the replica's spring(x) {x, v, t} with stepSpring.
type Spring struct {
	X, V, T float64
}

func NewSpring(x float64) Spring { return Spring{X: x, V: 0, T: x} }

func stepSpring(s *Spring, freq, damp, dt float64) {
	s.V += (-2*damp*freq*s.V - freq*freq*(s.X-s.T)) * dt
	s.X += s.V * dt
	if math.IsNaN(s.X) || math.IsInf(s.X, 0) || math.IsNaN(s.V) || math.IsInf(s.V, 0) {
		s.X = s.T
		s.V = 0
	}
}

const springDT = 1.0 / 120.0

func springSteps(dt float64) int {
	n := int(math.Ceil(dt / springDT))
	if n < 1 {
		return 1
	}
	return n
}

func clamp(n, a, b float64) float64 { return math.Min(b, math.Max(a, n)) }
func lerp(a, b, t float64) float64  { return a + (b-a)*t }

// RandI is the shared random interface (so char ctx, tricks and pose share one source).
type RandI interface{ Float64() float64 }

func randRange(rng RandI, a, b float64) float64 {
	if rng == nil {
		return a
	}
	return a + rng.Float64()*(b-a)
}

func signFlip(rng RandI) float64 {
	if rng == nil {
		return 1
	}
	if rng.Float64() < 0.5 {
		return -1
	}
	return 1
}

// Easings (names kept from the source: K2/Rc/y1e/Dke).
func K2(n float64) float64 {
	if n < 0.5 {
		return 4 * n * n * n
	}
	return 1 - math.Pow(-2*n+2, 3)/2
}

func Rc(n float64) float64 { return 1 - math.Pow(1-n, 3) }

func y1e(n float64) float64 {
	return 1 + 2.70158*math.Pow(n-1, 3) + 1.70158*math.Pow(n-1, 2)
}

func Dke(n float64) float64 { return n * n * (3 - 2*n) }

// Rn is the frame-rate smoothing factor x_t(n, 1/60).
func Rn(n float64) float64 { return 1 - math.Exp(math.Log(1-n)*60*(1.0/60.0)) }

func lerpPoly(a, b []Pt, t float64) []Pt {
	out := make([]Pt, len(a))
	for i := range a {
		out[i] = Pt{X: a[i].X + (b[i].X-a[i].X)*t, Y: a[i].Y + (b[i].Y-a[i].Y)*t}
	}
	return out
}

func centroid(pts []Pt) Pt {
	var x, y float64
	for _, p := range pts {
		x += p.X
		y += p.Y
	}
	return Pt{X: x / float64(len(pts)), Y: y / float64(len(pts))}
}

type FaceVals struct {
	X, Y, SX, SY, Eye, LeftDX float64
}

func lerpFace(n, e FaceVals, t float64) FaceVals {
	return FaceVals{
		X:      lerp(n.X, e.X, t),
		Y:      lerp(n.Y, e.Y, t),
		SX:     lerp(n.SX, e.SX, t),
		SY:     lerp(n.SY, e.SY, t),
		Eye:    lerp(n.Eye, e.Eye, t),
		LeftDX: lerp(n.LeftDX, e.LeftDX, t),
	}
}

// flattenPath turns an SVG path (M/L/C/Q/Z) into a polyline, step ~4 units.
// Mirrors the source flattenPath(d, 4).
func flattenPath(d string, step float64) []Pt {
	tokens := tokenizePath(d)
	var s []Pt
	var o, l, c, u float64 // lastX, lastY, ctrlCloseX, ctrlCloseY
	i := ""
	r := 0
	rd := func() float64 {
		v := parseFloat(tokens[r])
		r++
		return v
	}
	emit := func(f func(t float64) Pt, h float64) {
		y := int(math.Ceil(h / step))
		if y < 2 {
			y = 2
		}
		for k := 1; k <= y; k++ {
			s = append(s, f(float64(k)/float64(y)))
		}
	}
	for r < len(tokens) {
		if isPathCmd(tokens[r]) {
			i = tokens[r]
			r++
		}
		switch i {
		case "Z", "z":
			if math.Hypot(c-o, u-l) > 0.01 {
				emit(func(f float64) Pt { return Pt{X: o + (c-o)*f, Y: l + (u-l)*f} }, math.Hypot(c-o, u-l))
			}
			o = c
			l = u
			continue
		case "M", "m":
			o = rd()
			l = rd()
			c = o
			u = l
			s = append(s, Pt{X: o, Y: l})
			i = "L"
			continue
		case "L", "l":
			fx, fy := rd(), rd()
			emit(func(t float64) Pt { return Pt{X: o + (fx-o)*t, Y: l + (fy-l)*t} }, math.Hypot(fx-o, fy-l))
			o, l = fx, fy
			continue
		case "Q", "q":
			fx, fy := rd(), rd()
			tx, ty := rd(), rd()
			v, b := o, l
			emit(func(t float64) Pt {
				N := 1 - t
				return Pt{
					X: N*N*v + 2*N*t*fx + t*t*tx,
					Y: N*N*b + 2*N*t*fy + t*t*ty,
				}
			}, math.Hypot(fx-o, fy-l)+math.Hypot(tx-fx, ty-fy))
			o, l = tx, ty
			continue
		case "C", "c":
			fx, fy := rd(), rd()
			tx, ty := rd(), rd()
			v, b := rd(), rd()
			x, N := o, l
			emit(func(E float64) Pt {
				A := 1 - E
				return Pt{
					X: A*A*A*x + 3*A*A*E*fx + 3*A*E*E*tx + E*E*E*v,
					Y: A*A*A*N + 3*A*A*E*fy + 3*A*E*E*ty + E*E*E*b,
				}
			}, math.Hypot(fx-o, fy-l)+math.Hypot(tx-fx, ty-fy)+math.Hypot(v-tx, b-ty))
			o, l = v, b
			continue
		default:
			r++
		}
	}
	return s
}

func isPathCmd(t string) bool {
	if len(t) != 1 {
		return false
	}
	c := t[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// tokenizePath splits an SVG path string into command letters and numbers.
func tokenizePath(d string) []string {
	var out []string
	i := 0
	for i < len(d) {
		c := d[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			out = append(out, string(c))
			i++
			continue
		}
		if c == ' ' || c == ',' || c == '\n' || c == '\r' || c == '\t' {
			i++
			continue
		}
		// number
		j := i
		if j < len(d) && (d[j] == '-' || d[j] == '+') {
			j++
		}
		dot := false
		exp := false
		for j < len(d) {
			ch := d[j]
			if ch >= '0' && ch <= '9' {
				j++
			} else if ch == '.' && !dot {
				dot = true
				j++
			} else if (ch == 'e' || ch == 'E') && !exp {
				exp = true
				j++
				if j < len(d) && (d[j] == '-' || d[j] == '+') {
					j++
				}
			} else {
				break
			}
		}
		if j > i {
			out = append(out, d[i:j])
			i = j
		} else {
			i++
		}
	}
	return out
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// buildSpan builds a lookup table of [left,right] x-span at e vertical slices.
func buildSpan(pts []Pt, Re float64, e int) func(y float64) (float64, float64) {
	top, bot := math.Inf(1), math.Inf(-1)
	for _, m := range pts {
		if m.Y < top {
			top = m.Y
		}
		if m.Y > bot {
			bot = m.Y
		}
	}
	r := bot - top
	yAt := func(m int) float64 { return top + r*(float64(m)+0.5)/float64(e) }
	lefts := make([]float64, e)
	rights := make([]float64, e)
	for m := 0; m < e; m++ {
		f := yAt(m)
		h := math.Inf(-1)
		yv := math.Inf(1)
		for b := 0; b < len(pts); b++ {
			x := pts[b]
			N := pts[(b+1)%len(pts)]
			if (x.Y <= f) == (N.Y <= f) {
				continue
			}
			E := x.X + (N.X-x.X)*(f-x.Y)/(N.Y-x.Y)
			if E <= Re {
				if E > h {
					h = E
				}
			} else if E < yv {
				yv = E
			}
		}
		if math.IsInf(h, -1) {
			lefts[m] = Re
		} else {
			lefts[m] = h
		}
		if math.IsInf(yv, 1) {
			rights[m] = Re
		} else {
			rights[m] = yv
		}
	}
	return func(h float64) (float64, float64) {
		y := clamp((h-top)/r*float64(e)-0.5, 0, float64(e-1))
		k := int(math.Floor(y))
		v := y - float64(k)
		b := k + 1
		if b > e-1 {
			b = e - 1
		}
		return lerp(lefts[k], lefts[b], v), lerp(rights[k], rights[b], v)
	}
}

// spanPoly is the live span of a closed polyline at Y.
func spanPoly(n []Pt, e, Re float64) (float64, float64) {
	t, s := math.Inf(-1), math.Inf(1)
	for r := 0; r < len(n); r++ {
		i := n[r]
		o := n[(r+1)%len(n)]
		if (i.Y <= e) == (o.Y <= e) {
			continue
		}
		l := i.X + (o.X-i.X)*(e-i.Y)/(o.Y-i.Y)
		if l <= Re {
			if l > t {
				t = l
			}
		} else if l < s {
			s = l
		}
	}
	if math.IsInf(t, -1) {
		t = Re
	}
	if math.IsInf(s, 1) {
		s = Re
	}
	return t, s
}

// rot3 builds the 9-element rotation matrix for turn/tilt/roll (degrees).
func rot3(turn, tilt, roll float64) [9]float64 {
	d := math.Pi / 180
	Ui, Si := math.Cos(turn*d), math.Sin(turn*d)
	Ea, Ca := math.Cos(tilt*d), math.Sin(tilt*d)
	Wo, Cc := math.Cos(roll*d), math.Sin(roll*d)
	return [9]float64{
		Wo*Ui - Cc*Ca*Si, -Cc * Ea, Wo*Si + Cc*Ca*Ui,
		Cc*Ui + Wo*Ca*Si, Wo * Ea, Cc*Si - Wo*Ca*Ui,
		-Ea * Si, Ca, Ea * Ui,
	}
}

// relRot mirrors math.js relRot: entry (r,c) is row r of gn dotted with row c of Gn.
func relRot(pose, home [3]float64) [9]float64 {
	gn := rot3(pose[0], pose[1], pose[2])
	Gn := rot3(home[0], home[1], home[2])
	return [9]float64{
		gn[0]*Gn[0] + gn[1]*Gn[1] + gn[2]*Gn[2],
		gn[0]*Gn[3] + gn[1]*Gn[4] + gn[2]*Gn[5],
		gn[0]*Gn[6] + gn[1]*Gn[7] + gn[2]*Gn[8],
		gn[3]*Gn[0] + gn[4]*Gn[1] + gn[5]*Gn[2],
		gn[3]*Gn[3] + gn[4]*Gn[4] + gn[5]*Gn[5],
		gn[3]*Gn[6] + gn[4]*Gn[7] + gn[5]*Gn[8],
		gn[6]*Gn[0] + gn[7]*Gn[1] + gn[8]*Gn[2],
		gn[6]*Gn[3] + gn[7]*Gn[4] + gn[8]*Gn[5],
		gn[6]*Gn[6] + gn[7]*Gn[7] + gn[8]*Gn[8],
	}
}

// solidRadii: silhouette radii of a solid-of-revolution at yaw angle.
func solidRadii(solid [][]float64, angle float64, n int) []float64 {
	c, s := math.Cos(angle), math.Sin(angle)
	type srf struct{ x, y, rad float64 }
	r := make([]srf, len(solid))
	for i, row := range solid {
		r[i] = srf{x: row[0]*c + row[2]*s, y: row[1], rad: row[3]}
	}
	raw := make([]float64, n)
	for idx := 0; idx < n; idx++ {
		u := float64(idx) / float64(n) * math.Pi * 2
		d, m := math.Cos(u), math.Sin(u)
		f := 0.0
		for _, k := range r {
			v := d*k.x + m*k.y
			b := v*v - (k.x*k.x + k.y*k.y) + k.rad*k.rad
			if b <= 0 {
				continue
			}
			x := v + math.Sqrt(b)
			if x > f {
				f = x
			}
		}
		raw[idx] = f
	}
	// 5-tap smoothing [1 4 6 4 1]/16
	o := len(raw)
	out := make([]float64, o)
	for i := range raw {
		out[i] = (raw[(i-2+o)%o] + 4*raw[(i-1+o)%o] + 6*raw[i] + 4*raw[(i+1)%o] + raw[(i+2)%o]) / 16
	}
	return out
}

// makeTurnAt scales the polar ring by solidRadii(yaw)/solidRadii(0).
func makeTurnAt(solid [][]float64, ring []Pt, Re float64) func(yaw float64) []Pt {
	rest := solidRadii(solid, 0, 96)
	return func(yaw float64) []Pt {
		v := solidRadii(solid, yaw, 96)
		for i := range v {
			v[i] = clamp((v[i]+12)/(rest[i]+12), 0.32, 1.5)
		}
		n := len(v)
		for p := 0; p < 3; p++ {
			prev := v
			next := make([]float64, n)
			for A := range prev {
				next[A] = (prev[(A-2+n)%n] + 4*prev[(A-1+n)%n] + 6*prev[A] + 4*prev[(A+1)%n] + prev[(A+2)%n]) / 16
			}
			v = next
		}
		out := make([]Pt, len(ring))
		for i, p := range ring {
			out[i] = Pt{X: Re + (p.X-Re)*v[i], Y: Re + (p.Y-Re)*v[i]}
		}
		return out
	}
}
