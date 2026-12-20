package main

import (
	"math"
)

// FX overlay glyph system (mirrors fx.js OverlayLayer math; rendering is vector-drawn).

const Re0 = 114.2705

var FX_MAP = map[string]string{
	"thinking": "dots", "orbit": "orbit", "radar": "radar", "progress": "progress",
	"spawning": "gather", "dictating": "wave", "sending": "send", "receiving": "receive",
	"uploading": "dock", "bouncing": "ball", "loading": "whirl", "powering-down": "standby",
	"writing": "pencil", "alerting": "bang",
}

var FX_CYCLE = map[string]bool{"progress": true, "spawning": true}
var FX_CYCLE_ON = map[string]float64{"progress": 2500, "spawning": 2000}

const FX_CYCLE_OFF = 1500.0

var FX_SCALE = map[string]float64{
	"dots": 1.5, "orbit": 1.14, "radar": 1.14, "progress": 1.32, "gather": 1.15,
	"wave": 1.42, "send": 1.12, "receive": 1.12, "dock": 1.3, "ball": 1.22,
	"whirl": 1.45, "pencil": 1.18, "bang": 1.28, "standby": 1.75,
}

var FX_RADIUS = map[string]float64{
	"dots": 22, "orbit": 19, "radar": 19, "progress": 19, "gather": 19, "wave": 16,
	"send": 20, "receive": 20, "dock": 20, "ball": 18, "whirl": 15, "pencil": 17,
	"bang": 13, "standby": 13,
}

const (
	P_BLEND   = 0.62
	DOT_R     = 22.0
	DOT_GAP   = 62.0
	POP0      = 0.84
	POP1      = 0.22
	SEND_MS   = 1500.0
	RECV_MS   = 1700.0
	PENCIL_MS = 2500.0
)

// FXDotsPulse returns {lift, pop, tone} for the thinking-dots heartbeat.
func fx_dotsPulse(nowMs, overlayAt, slot, yl float64) (lift, pop, tone float64) {
	Dt := math.Mod(math.Mod((nowMs-overlayAt)/1400+0.119, 1)+1, 1)
	Mt := math.Abs(Dt - slot/3)
	Mt = math.Min(Mt, 1-Mt)
	Lt := math.Exp(-(Mt * Mt) / (2 * 0.15 * 0.15))
	return Lt * 9 * yl, 1 + (POP0 + POP1*Lt - 1), 1 - 0.5*(1-Lt)
}

// FXExtras is the aggregate of overlay-driven body transforms (mirrors extras()).
type FXExtras struct {
	Lee                    float64 // dots pulse lift
	Pop, Tone              float64 // dots pulse for the body dot
	Yre, AX, WL, WRE, Fade float64
	Zoom                   float64
	A2                     float64 // mixed overlay radius
}

func fx_amount(name, cur, prev string, yl, mix float64) float64 {
	if name == cur {
		return yl * mix
	}
	if name == prev {
		return yl * (1 - mix)
	}
	return 0
}

func pencilPose(nowMs, stateAtMs float64) (x, y, wig, rot float64, lift bool) {
	Pt := nowMs - stateAtMs
	mt := math.Mod(math.Mod(Pt/PENCIL_MS, 1)+1, 1)
	if mt < 0.68 {
		Mt := mt / 0.68
		Lt := Mt * Mt * (3 - 2*Mt)
		yn := clamp(Mt/0.08, 0, 1) * clamp((1-Mt)/0.08, 0, 1)
		return -54 + 118*Lt, 26, math.Sin(Mt*24) * 3.2 * yn, 17 + math.Sin(Pt*6e-4), false
	}
	Dt := K2((mt - 0.68) / 0.32)
	return 64 - 118*Dt, 26 - 20*math.Sin(Dt*math.Pi), 0, 17 - 2*math.Sin(Dt*math.Pi) + math.Sin(Pt*6e-4), true
}

func fx_extras(nowMs, stateAtMs, overlayAt float64, cur, prev string, yl, mix float64) FXExtras {
	kl := func(name string) float64 { return fx_amount(name, cur, prev, yl, mix) }
	Lee := kl("dots")
	_, pop, tone := fx_dotsPulse(nowMs, overlayAt, 1, yl)
	iX := 1.0
	if cur == "dots" || prev == "dots" {
		iX = 1 + (pop-1)*(Lee/math.Max(yl, 0.001))
	}
	if Fme := kl("receive"); Fme > 0.004 {
		_t := math.Mod(math.Mod((nowMs-stateAtMs)/RECV_MS, 1)+1, 1)
		gn := clamp((_t-0.58)/0.34, 0, 1)
		iX *= 1 + 0.11*math.Sin(gn*math.Pi)*Fme
	}
	if zme := kl("send"); zme > 0.004 {
		_t := math.Mod(math.Mod((nowMs-stateAtMs)/SEND_MS, 1)+1, 1)
		gn := 0.0
		if _t < 0.18 {
			gn = -0.06 * math.Sin((_t/0.18)*math.Pi)
		}
		Gn := 0.0
		if _t >= 0.18 && _t < 0.42 {
			Gn = 0.05 * math.Sin(((_t-0.18)/0.24)*math.Pi)
		}
		iX *= 1 + (gn+Gn)*zme
	}
	if qee := kl("bang"); qee > 0.004 {
		iX *= 1 + 0.04*math.Exp(-(math.Mod((nowMs-stateAtMs)/1000, 2.2))*5.5)*qee
	}
	var yre, aX, wl float64
	if c1 := kl("pencil"); c1 > 0.004 {
		px, py, pwig, prot, _ := pencilPose(nowMs, stateAtMs)
		yre += px * c1
		aX += (py + pwig*0.5) * c1
		wl += prot * c1
	}
	if qee := kl("bang"); qee > 0.004 {
		aX += 58 * qee
	}
	if jee := kl("whirl"); jee > 0.004 {
		_t := nowMs / 1000
		yre += (math.Sin(_t*0.9)*2 + math.Sin(_t*1.7)*0.8) * jee
		aX += (math.Sin(_t*1.3)*2.4 + math.Sin(_t*0.6)*1.2) * jee
	}
	if kre := kl("ball"); kre > 0.004 {
		_t := (nowMs - stateAtMs) / 1000
		gn, Gn, Ui := 0.62, 52.0, 40.0
		Ti := (8 * Gn) / (gn * gn)
		Si := math.Sqrt((2 * Ui) / Ti)
		var Ea float64
		if _t < Si {
			Ea = Ui - 0.5*Ti*_t*_t
		} else {
			Ca := math.Mod(math.Mod((_t-Si)/gn, 1)+1, 1)
			Ea = 4 * Gn * Ca * (1 - Ca)
		}
		aX += (40 - Ea) * kre
	}
	mixR := func(tbl map[string]float64) float64 {
		if cur == "" {
			return 19
		}
		cv, cok := tbl[cur]
		if !cok {
			cv = 19
		}
		if prev == "" {
			return cv
		}
		pv, pok := tbl[prev]
		if !pok {
			pv = cv
		}
		return cv*mix + pv*(1-mix)
	}
	A2 := mixR(FX_RADIUS)
	wre := (A2 / Re0) * iX
	standby := kl("standby")
	fade := 0.0
	if standby > 0 {
		fade = (0.28 + 0.2*math.Sin(nowMs*0.0016)) * standby
	}
	zoomCur := 1.0
	if cur != "" {
		if s, ok := FX_SCALE[cur]; ok && s > 1 {
			zoomCur = s
		}
	}
	zoomPrev := zoomCur
	if prev != "" {
		if s, ok := FX_SCALE[prev]; ok && s > 1 {
			zoomPrev = s
		}
	}
	zoom := 1 + (zoomCur*mix+zoomPrev*(1-mix)-1)*yl
	return FXExtras{Lee: Lee, Pop: pop, Tone: tone, Yre: yre, AX: aX, WL: wl, WRE: wre, Fade: fade, Zoom: zoom, A2: A2}
}

// ---- Particle system (ribbons + burst confetti), math only; rendering is vector-drawn.

type Orbit struct {
	Lam, LamVel, Tilt, Roll, Rad, RadVel, Follow, Carry, Arc float64
}

type Particle struct {
	X, Y, VX, VY         float64
	Ret                  float64
	Life, Max            float64
	R                    float64
	Rot, VR              float64
	ColorIdx             int // index into PALETTE, or -1 for star color
	IsStar, IsRound      bool
	Orbit                *Orbit
	Hue, HueSpan, HueVel float64
	Hist                 []TrailPt
	TrailW               float64 // current ribbon half-width
}

type TrailPt struct {
	X, Y, L, Z float64
}

var PALETTE = [6]string{"#f9705c", "#5b95f0", "#3fbe86", "#f5b13f", "#9a72ee", "#35c3bd"}
var STAR_COLOR = "#f4c34e"

type ParticleSys struct {
	Parts     []Particle
	Spin      float64
	SizeScale float64
	Wide      bool
	Sustain   bool
	Last      float64
	// belt seeding
	Planes   []Plane
	BeltN    int
	Hue0     float64
	SpawnQ   []SpawnItem
	PrevSpin float64
	SpinVel  float64
	Seeding  bool
	Cooling  bool
	TrailID  int
	LastReal float64
	HasLast  bool
	Rng      RandI
}

type Plane struct{ Tilt, Roll float64 }
type SpawnItem struct{ At, I float64 }

const (
	THRESH = 0.9
	HARD   = 5.0
)

func (p *ParticleSys) makePlanes(w int, rng RandI) {
	H := randRange(rng, -0.85, 0.85)
	p.Planes = p.Planes[:0]
	for g := 0; g < w; g++ {
		p.Planes = append(p.Planes, Plane{
			Tilt: randRange(rng, 0.16, 0.5),
			Roll: H + float64(g)*math.Pi/float64(w) + randRange(rng, -0.12, 0.12),
		})
	}
	if w > 1 {
		p.BeltN = w * 3
	} else {
		p.BeltN = int(math.Round(randRange(rng, 3, 5)))
	}
	p.Hue0 = randRange(rng, 0, 360)
}

func (p *ParticleSys) spawnBelt(lam, dir float64, i int, getRad float64, Re float64) {
	if len(p.Parts) > 110 {
		return
	}
	if len(p.Planes) == 0 {
		p.makePlanes(1, p.Rng)
	}
	Y := p.Planes[i%len(p.Planes)]
	var r float64
	if p.BeltN <= 3 {
		r = randRange(p.Rng, 8, 10.5)
	} else if p.BeltN == 4 {
		r = randRange(p.Rng, 6.6, 8.6)
	} else {
		r = randRange(p.Rng, 5.6, 7.4)
	}
	rot := randRange(p.Rng, 0, 360)
	vr := randRange(p.Rng, -240, 240)
	colorIdx := int(p.Rng.Float64()*6) % 6
	hue := p.Hue0 + float64(i)*360/math.Max(float64(p.BeltN), 1) + randRange(p.Rng, -14, 14)
	hueSpan := randRange(p.Rng, 45, 95)
	if p.Rng.Float64() < 0.5 {
		hueSpan = -hueSpan
	}
	hueVel := randRange(p.Rng, 18, 42)
	if p.Rng.Float64() < 0.5 {
		hueVel = -hueVel
	}
	lamVel := dir * randRange(p.Rng, 0.5, 1.1)
	tilt := Y.Tilt + randRange(p.Rng, -0.04, 0.04)
	roll := Y.Roll + randRange(p.Rng, -0.05, 0.05)
	// JS: rad: scale() * 116 + ((i / planes.length) | 0) * (38 / max(ceil(beltN / planes.length) - 1, 1)) + rand(-1.5, 1.5)
	// with scale() = getRadius() / Re0.
	rad := (getRad/Re0)*116 + math.Floor(float64(i)/float64(len(p.Planes)))*(38/math.Max(math.Ceil(float64(p.BeltN)/float64(len(p.Planes)))-1, 1)) + randRange(p.Rng, -1.5, 1.5)
	radVel := randRange(p.Rng, 0, 2.5)
	follow := randRange(p.Rng, 0.74, 0.94)
	arc := randRange(p.Rng, 2.2, 3.4)
	p.Parts = append(p.Parts, Particle{
		X: Re, Y: Re, Life: 0, Max: 9, R: r,
		Rot: rot, VR: vr,
		ColorIdx: colorIdx,
		Hue:      hue,
		HueSpan:  hueSpan, HueVel: hueVel,
		Orbit: &Orbit{
			Lam: lam, LamVel: lamVel,
			Tilt: tilt, Roll: roll,
			Rad: rad, RadVel: radVel,
			Follow: follow, Arc: arc,
		},
	})
}

func project(o *Orbit, lam float64, Re float64) (float64, float64) {
	G := o.Rad * math.Sin(lam)
	Y := -o.Rad * math.Cos(lam) * math.Sin(o.Tilt)
	U := math.Cos(o.Roll)
	E := math.Sin(o.Roll)
	return Re + G*U - Y*E, Re + G*E + Y*U
}

func depthAt(o *Orbit, lam float64) float64 { return math.Cos(lam) * math.Cos(o.Tilt) }

func (p *ParticleSys) tickVel(dt float64) {
	H := p.Spin - p.PrevSpin
	if math.IsNaN(H) || math.IsInf(H, 0) || math.Abs(H) > 1.2 {
		H = 0
	}
	p.PrevSpin = p.Spin
	was := math.Abs(p.SpinVel) >= THRESH
	if dt > 0 {
		p.SpinVel = H / dt
	} else {
		p.SpinVel = 0
	}
	nowFast := math.Abs(p.SpinVel) >= THRESH
	if !was && nowFast {
		w := 1
		if p.Wide {
			w = 3
		}
		p.makePlanes(w, p.Rng)
		p.Seeding = false
		p.Cooling = false
	}
	if was && !nowFast {
		p.SpawnQ = p.SpawnQ[:0]
		p.Cooling = false
	}
}

func (p *ParticleSys) seedBelts(nowMs float64, getRad float64, Re float64) {
	H := math.Abs(p.SpinVel)
	live := false
	for i := range p.Parts {
		if p.Parts[i].Orbit != nil && p.Parts[i].Ret < 1 {
			live = true
			break
		}
	}
	if p.Sustain && p.Seeding && len(p.SpawnQ) == 0 && H >= THRESH && !live {
		p.Seeding = false
		p.Cooling = true
	}
	if !p.Seeding && (H >= HARD || (p.Sustain && p.Cooling && H >= THRESH)) {
		p.Seeding = true
		p.Cooling = false
		p.SpawnQ = p.SpawnQ[:0]
		for u := 0; u < p.BeltN; u++ {
			p.SpawnQ = append(p.SpawnQ, SpawnItem{At: nowMs + float64(u)*randRange(p.Rng, 55, 105), I: float64(u)})
		}
	}
	for len(p.SpawnQ) > 0 && nowMs >= p.SpawnQ[0].At {
		u := p.SpawnQ[0]
		p.SpawnQ = p.SpawnQ[1:]
		dir := 1.0
		if p.SpinVel < 0 {
			dir = -1
		}
		p.spawnBelt(p.Spin-randRange(p.Rng, 0, 0.18), dir, int(u.I), getRad, Re)
	}
}

// Burst spawns confetti particles. Mirrors fx.js burst(W, H, G).
// Random call order matches the JS object literal evaluation order.
func (p *ParticleSys) Burst(count, power, G float64, getRad, Re float64) {
	if len(p.Parts) > 120 {
		return
	}
	scale := getRad / Re0
	// JS loops `for (let Y = 0; Y < W; Y++)` with a float W, so the count rounds up.
	n := int(math.Ceil(count))
	for Y := 0; Y < n; Y++ {
		U := float64(Y)/count*math.Pi*2 + randRange(p.Rng, -0.35, 0.35)
		ee := randRange(p.Rng, 96, 116) * scale
		te := randRange(p.Rng, 170, 360) * power
		ne, j := -math.Sin(U), math.Cos(U)
		Z := G * te * 0.2
		X := p.Rng.Float64() < 0.18
		vyRand := randRange(p.Rng, 20, 75)
		maxL := randRange(p.Rng, 0.45, 0.85)
		var r float64
		if X {
			r = randRange(p.Rng, 4, 7)
		} else {
			r = randRange(p.Rng, 3.5, 8)
		}
		rot := randRange(p.Rng, 0, 360)
		vr := randRange(p.Rng, -260, 260)
		part := Particle{
			X: Re + math.Cos(U)*ee, Y: Re + math.Sin(U)*ee,
			VX: math.Cos(U)*te + ne*Z, VY: math.Sin(U)*te + j*Z - vyRand,
			Life: 0, Max: maxL,
			R: r, Rot: rot, VR: vr,
		}
		if X {
			part.IsStar = true
		} else {
			part.ColorIdx = int(p.Rng.Float64()*6) % 6
			part.IsRound = p.Rng.Float64() < 0.3
		}
		p.Parts = append(p.Parts, part)
	}
}

func (p *ParticleSys) Clear() {
	p.Parts = p.Parts[:0]
	p.SpawnQ = p.SpawnQ[:0]
	p.Seeding = false
	p.Cooling = false
}

func (p *ParticleSys) HasLife() bool { return len(p.Parts) > 0 || len(p.SpawnQ) > 0 }

// Update advances all particles. spinAngle drives belt physics; getRadius feeds orbit size.
func (p *ParticleSys) Update(nowMs, dt float64, spinAngle float64, sizeScale float64, wideStyle, sustainBelts bool, getRadius float64, Re float64) {
	realDt := dt
	if p.HasLast {
		if d := (nowMs - p.Last) / 1000; d > 0 {
			realDt = d
		}
	}
	p.Last = nowMs
	p.HasLast = true
	p.SizeScale = sizeScale
	p.Spin = spinAngle
	p.Wide = wideStyle
	p.Sustain = sustainBelts
	p.tickVel(dt)
	p.seedBelts(nowMs, getRadius, Re)
	p.step(dt, realDt, Re)
}

func (p *ParticleSys) step(dt, realDt, Re float64) {
	spinning := math.Abs(p.SpinVel) >= THRESH
	keep := p.Parts[:0]
	for j := range p.Parts {
		part := &p.Parts[j]
		if part.Life > 0 {
			part.Life += realDt
		} else {
			part.Life += dt
		}
		Z := clamp(part.Life/part.Max, 0, 1)
		if part.Orbit == nil && part.Life >= part.Max {
			continue
		}
		if part.Orbit != nil {
			ce := part.Orbit
			fast := !spinning || Z > 0.55
			if fast {
				part.Ret = clamp(part.Ret+realDt/0.5, 0, 1)
			} else {
				part.Ret = clamp(part.Ret-realDt/0.35, 0, 1)
			}
			if part.Ret >= 1 {
				continue
			}
			if spinning {
				ce.Carry = p.SpinVel * ce.Follow
				ce.Lam += p.SpinVel*dt*ce.Follow + ce.LamVel*dt
				ce.Rad += ce.RadVel * dt
			} else {
				ce.Lam += (ce.Carry + ce.LamVel) * dt
				ce.Carry *= math.Exp(-2.6 * dt)
				ce.LamVel *= math.Exp(-2.6 * dt)
				ce.Rad += ce.RadVel * dt
			}
			part.X, part.Y = project(ce, ce.Lam, Re)
			Se := depthAt(ce, ce.Lam)
			fe := 0.72 + 0.28*clamp(Se, 0, 1)
			ke := math.Min(part.Life/0.34, 1)
			be := ke * ke * (3 - 2*ke)
			part.TrailW = math.Max(part.R*fe*1.7*p.SizeScale*be*(1-0.72*part.Ret*part.Ret), 0.5)
			// history
			hist := part.Hist
			var oe float64
			if len(hist) > 0 {
				oe = hist[len(hist)-1].L
			} else {
				oe = ce.Lam
			}
			ve := ce.Lam - oe
			ge := int(math.Min(math.Ceil(math.Abs(ve)/0.09), 24))
			for di := 1; di <= ge; di++ {
				Te := oe + (ve*float64(di))/float64(ge)
				x, y := project(ce, Te, Re)
				hist = append(hist, TrailPt{X: x, Y: y, L: Te, Z: depthAt(ce, Te)})
			}
			if len(hist) == 0 {
				hist = append(hist, TrailPt{X: part.X, Y: part.Y, L: ce.Lam, Z: Se})
			}
			ye := ce.Arc * (1 - part.Ret*part.Ret*(3-2*part.Ret))
			for len(hist) > 2 && math.Abs(ce.Lam-hist[0].L) > ye {
				hist = hist[1:]
			}
			ue := math.Abs(ce.Lam-hist[0].L) - ye
			if len(hist) >= 2 && ue > 0 {
				var dl float64
				if ce.Lam < hist[0].L {
					dl = hist[0].L - ue
				} else {
					dl = hist[0].L + ue
				}
				x, y := project(ce, dl, Re)
				hist[0] = TrailPt{X: x, Y: y, L: dl, Z: depthAt(ce, dl)}
			}
			if len(hist) > 48 {
				hist = hist[len(hist)-48:]
			}
			part.Hist = hist
			keep = append(keep, *part)
			continue
		}
		part.X += part.VX * dt
		part.Y += part.VY * dt
		if part.IsStar {
			part.Rot += part.VR * dt
		}
		se := math.Pow(0.94, dt*60)
		part.VX *= se
		part.VY = part.VY*se + 40*dt
		keep = append(keep, *part)
	}
	p.Parts = keep
}

// FadeAlpha returns the draw opacity of a burst particle.
func (part *Particle) FadeAlpha() float64 {
	le := part.Life / part.Max
	if le < 0.1 {
		return le / 0.1
	}
	return math.Pow(1-(le-0.1)/0.9, 1.7)
}

// Radius returns the current draw radius of a burst particle.
func (part *Particle) Radius() float64 {
	le := part.Life / part.Max
	return math.Max(part.R*(1-le*0.4), 0.5)
}

// OrbitAlpha is the appear/fade alpha of a belt particle.
func (part *Particle) OrbitAlpha() float64 {
	Z := clamp(part.Life/part.Max, 0, 1)
	if part.Orbit != nil {
		return math.Min(1, part.Life/0.26)
	}
	if Z < 0.1 {
		return Z / 0.1
	}
	return math.Pow(1-(Z-0.1)/0.9, 1.7)
}

func (part *Particle) BeltHue() float64 {
	return part.Hue + part.HueVel*part.Life
}
