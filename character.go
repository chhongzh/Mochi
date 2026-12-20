package main

import (
	"math"
	"time"
)

// Character mirrors character.js: orchestration of pose, eyes, tricks, overlays.
// Time base: all "now" values are milliseconds, matching performance.now() usage.

type CharOpts struct {
	Shape     string
	Color     string
	Mode      string // "onboarding" | "hold"
	State     string
	LoginWrap bool
	Seed      int64
	Rng       RandI // optional shared source (parity with the reference's global Math.random)
	// RectW is the CSS width getBoundingClientRect() would report for the svg
	// (includes the CSS poseScale transform). The engine samples it every 500ms
	// for pxW / partScale, exactly like character.js. 0 disables the sampling.
	RectW float64
}

type Snapshot struct {
	State, Mode, Shape, Color   string
	EyeFrom, EyeTo              int
	Spin, TX, TY, Squash, Blink float64
	Overlay                     string
}

type PaintResult struct {
	BodyD     string // SVG path string when static (no morph/turn)
	BodyRing  []Pt   // live ring when morphing/turned/overlaying; nil if BodyD covers it
	BodyIsRaw bool   // BodyD is the untouched shape path (renderer may use tessellated path too)

	TX, TY, Rot, SX, SY float64
	Opacity             float64
	Zoom                float64 // viewBox zoom (renderer scales 1/zoom around center)
	PoseScale           float64 // whole-character scale (login wrap)

	Eyes     [2]EyePaint
	EyePolys [2][]Pt // current eye polys (post-lerp), for the renderer

	OVKind, OVPrev string
	OVAmount       float64
	OVMix          float64
	Extras         FXExtras
	Trick          TrickFrame // per-frame trick extras (ex)

	NotifyAmt   float64
	BadgePos    Pt
	BadgeAmt    float64
	HumDots     float64
	OvSpin      float64
	ShapeRadius float64
	Re          float64
	Ink         []Pt
	Parts       []Particle

	Now        float64 // paint-time ms clock
	StateAt    float64 // state start ms
	OverlayAt  float64 // overlay kick-start ms (fx.overlayAt)
	RecvDir    float64
	PencilPose pencilPoseT

	Snap Snapshot
}

type pencilPoseT struct {
	X, Y, Wig, Rot float64
	Lift           bool
}

type Character struct {
	Geo *Geo
	Opt CharOpts

	shapeName string
	colorID   string
	state     string
	mode      string

	spin        Spring
	tx, ty      Spring
	squash      Spring
	blink       Spring
	eyeScale    Spring
	gazeX       Spring
	gazeY       Spring
	eyeMorph    Spring
	overlay     Spring
	overlayMix  Spring
	notify      Spring
	humDots     Spring
	shapeSpr    Spring
	overlayTurn Spring
	spinTurn    *Spring

	eyeFrom, eyeTo int
	eyeStiffness   float64
	eyeIdx         int
	fromPolys      [2][]Pt
	hasFromPolys   bool

	t0, stateAt, last float64 // ms virtual clock (last kept for compat; clock is authoritative)
	clock             float64 // virtual ms clock, advanced only by Tick
	moodN             int
	eyeUntil          float64
	blinkUntil        float64
	gazeUntil         float64
	blinkQueue        []BlinkKey
	winkAt            float64
	winkEye           int
	winkUntil         float64
	trick             *Trick
	hopAt             float64
	trickAt           float64
	trickCycle        int
	wildWide          bool
	ovSpin            float64
	ovOn              bool
	ovTurnDir         float64
	ovTurnAcc         float64
	pointer           struct{ X, Y, TX, TY float64 }
	pointerRaw        *[2]float64
	prevShape         string
	prevFace          *FaceVals
	prevRing          []Pt
	prevTilt          float64
	prevBelt          float64
	ctx               CharCtx
	ovKind, ovPrev    string
	ovTarget          string
	ovRest            bool
	ovRestAt          float64
	overlayAt         float64
	pxW               float64 // svg CSS width as getBoundingClientRect reports it (190 until sampled)
	pxAt              float64 // ms clock of last pxW sample
	rectW             float64 // configured rect width (CharOpts.RectW)
	partScale         float64
	celebrateAt       float64
	extras            TrickFrame
	particles         ParticleSys
	emphasis          bool
	emphasisBlend     float64
	recvTick          int
	recvDir           float64
	ink               []Pt

	rings        map[string][]Pt
	spans        map[string]func(float64) (float64, float64)
	turnAts      map[string]func(float64) []Pt
	belts        map[string]float64
	eyeScaleProp float64
}

func NewCharacter(geo *Geo, opt CharOpts) *Character {
	if opt.Shape == "" {
		opt.Shape = "blob"
	}
	if opt.Color == "" {
		opt.Color = "black"
	}
	if opt.Mode == "" {
		opt.Mode = "onboarding"
	}
	if opt.State == "" {
		opt.State = "idle"
	}
	c := &Character{
		Geo: geo, Opt: opt,
		shapeName: opt.Shape, colorID: opt.Color, state: opt.State, mode: opt.Mode,
		eyeFrom: 0, eyeTo: 0, eyeStiffness: 7,
		prevShape: opt.Shape,
		rings:     map[string][]Pt{},
		spans:     map[string]func(float64) (float64, float64){},
		turnAts:   map[string]func(float64) []Pt{},
		belts:     map[string]float64{},
		recvTick:  -1, recvDir: -0.7,
		// constructor defaults from character.js (lines 77-107)
		winkAt: -1e9, hopAt: -1, ovTurnDir: 1,
		pxW: 190, pxAt: 0, rectW: opt.RectW, partScale: 1,
		emphasisBlend: 0,
	}
	rng := opt.Rng
	if rng == nil {
		rng = NewSeededRng(opt.Seed)
	}
	c.ctx.Rng = rng
	c.particles.Rng = rng

	c.spin = NewSpring(0)
	c.tx = NewSpring(0)
	c.ty = NewSpring(0)
	c.squash = NewSpring(1)
	c.blink = NewSpring(1)
	c.eyeScale = NewSpring(1)
	c.gazeX = NewSpring(0)
	c.gazeY = NewSpring(0)
	c.eyeMorph = NewSpring(1)
	c.overlay = NewSpring(0)
	c.overlayMix = NewSpring(1)
	c.notify = NewSpring(0)
	c.humDots = NewSpring(0)
	c.shapeSpr = NewSpring(1)
	c.overlayTurn = NewSpring(0)

	now := c.clock // 0 at construction
	c.t0 = now
	c.stateAt = now
	c.last = now / 1000
	hold := EYE_HOLD_MS["idle"]
	c.eyeUntil = now + randRange(rng, hold.Lo, hold.Hi)
	c.blinkUntil = now + randRange(rng, 1500, 7000)
	c.gazeUntil = now + 800
	c.winkUntil = now + randRange(rng, 3000, 8000)
	c.trickAt = now + randRange(rng, 2500, 5000)
	c.trickCycle = int(randRange(rng, 0, 5))
	c.ctx = freshCtx(rng, now)
	// the reference _build() draws two Math.random() values (clip id, fx uid);
	// consume them here so the shared stream stays aligned in parity mode.
	rng.Float64()
	rng.Float64()
	if opt.LoginWrap {
		c.eyeScaleProp = shapeEyeScale(c.shapeName)
	} else {
		c.eyeScaleProp = 1
	}
	c.precompute()
	c.setState(opt.State, true)
	return c
}

func freshCtx(rng RandI, now float64) CharCtx {
	return CharCtx{
		Rng:       rng,
		NodUntil:  now + 1800,
		ImpulseAt: now + randRange(rng, 500, 1200),
		StAt:      now + randRange(rng, 6000, 10000),
		DragCycle: -1,
	}
}

func (c *Character) precompute() {
	R := c.Geo.Re
	for name, sh := range c.Geo.Shapes {
		pts := flattenPath(sh.Path, 4)
		c.rings[name] = polarRing(pts, R, 96)
	}
}

func (c *Character) spanAt(name string) func(float64) (float64, float64) {
	if fn, ok := c.spans[name]; ok {
		return fn
	}
	R := c.Geo.Re
	pts := flattenPath(c.Geo.Shapes[name].Path, 4)
	fn := buildSpan(pts, R, 160)
	c.spans[name] = fn
	return fn
}

func (c *Character) turnAtOf(name string) func(float64) []Pt {
	if fn, ok := c.turnAts[name]; ok {
		return fn
	}
	solid, ok := c.Geo.Solids[name]
	if !ok {
		c.turnAts[name] = nil
		return nil
	}
	fn := makeTurnAt(solid, c.rings[name], c.Geo.Re)
	c.turnAts[name] = fn
	return fn
}

func (c *Character) beltOf(name string) float64 {
	if b, ok := c.belts[name]; ok {
		return b
	}
	b := beltRadius(c.rings[name], c.Geo.Re)
	c.belts[name] = b
	return b
}

func (c *Character) setState(name string, resetEyes bool) {
	if _, ok := EYE_PLAYLIST[name]; !ok {
		return
	}
	c.state = name
	now := c.clock
	c.stateAt = now
	list := EYE_PLAYLIST[name]
	c.eyeIdx = 0
	if resetEyes {
		c.eyeFrom = list[0]
		c.eyeTo = list[0]
		c.hasFromPolys = false
		c.eyeMorph.X = 1
		c.eyeMorph.T = 1
		c.eyeMorph.V = 0
	} else if name != "sleeping" && name != "waking" {
		stiff := 8.0
		if name == "excited" {
			stiff = 10
		}
		c.morphEyes(list[0], stiff)
	}
	hold := EYE_HOLD_MS[name]
	c.eyeUntil = now + randRange(c.ctx.Rng, hold.Lo, hold.Hi)
	if bl := BLINK_MS[name]; bl != nil {
		c.blinkUntil = now + randRange(c.ctx.Rng, 1500, 7000)
	} else {
		c.blinkUntil = math.Inf(1)
	}
	c.gazeUntil = now + randRange(c.ctx.Rng, 500, 1400)
	c.winkUntil = now + randRange(c.ctx.Rng, 3000, 8000)
	c.ctx = freshCtx(c.ctx.Rng, now)
	switch name {
	case "excited":
		c.ctx.StAt = now + randRange(c.ctx.Rng, 400, 1100)
	case "searching":
		c.ctx.StAt = now + randRange(c.ctx.Rng, 800, 1600)
	case "working":
		c.ctx.StAt = now + randRange(c.ctx.Rng, 1200, 2400)
	default:
		c.ctx.StAt = now + randRange(c.ctx.Rng, 6000, 10000)
	}
	if name == "celebrate" {
		c.celebrateAt = now + 140
	} else {
		c.celebrateAt = -1
	}
	c.trick = nil
	c.spinTurn = nil
	c.hopAt = -1
	c.wildWide = false
	if name != "writing" {
		c.ink = c.ink[:0]
	}
	if name != "waking" && name != "sleeping" && name != "drowsy" {
		queueBlink(&c.blinkQueue, now, c.ctx.Rng)
	}
}

func (c *Character) SetMode(mode string) {
	c.mode = mode
	if mode == "onboarding" {
		c.moodN = 0
		c.stateAt = c.clock
		c.setState("idle", true)
	}
}

func (c *Character) SetShape(name string) {
	if _, ok := c.Geo.Shapes[name]; !ok || name == c.shapeName {
		return
	}
	k := K2(clamp(c.shapeSpr.X, 0, 1))
	restFace := faceValsOf(c.Geo.Shapes[c.shapeName].Face)
	restRing := c.rings[c.shapeName]
	restTilt := c.Geo.Shapes[c.shapeName].TiltScale
	restBelt := c.beltOf(c.shapeName)
	if k >= 1 || c.prevFace == nil || c.prevRing == nil {
		c.prevFace = &restFace
		c.prevRing = restRing
		c.prevTilt = restTilt
		c.prevBelt = restBelt
	} else {
		nf := lerpFace(*c.prevFace, restFace, k)
		c.prevFace = &nf
		c.prevRing = lerpRing(c.prevRing, restRing, k)
		c.prevTilt += (restTilt - c.prevTilt) * k
		c.prevBelt += (restBelt - c.prevBelt) * k
	}
	c.prevShape = c.shapeName
	c.shapeName = name
	c.shapeSpr.X = 0
	c.shapeSpr.V = 0
	c.shapeSpr.T = 1
	if c.Opt.LoginWrap {
		c.eyeScaleProp = shapeEyeScale(name)
	}
	c.cycleShapeTrick()
}

func faceValsOf(f Face) FaceVals {
	return FaceVals{X: f.X, Y: f.Y, SX: f.SX, SY: f.SY, Eye: f.Eye, LeftDX: f.LeftDX}
}

func (c *Character) SetEmphasis(v bool) { c.emphasis = v }

// SetPointer takes the pointer in character-local units:
// x = (px - centerX) / width, y = (py - centerY) / height.
func (c *Character) SetPointer(x, y float64) {
	c.pointerRaw = &[2]float64{x, y}
}

func (c *Character) ClearPointer() { c.pointerRaw = nil }

// SetRectWidth sets the svg's getBoundingClientRect width (CSS box scaled by
// poseScale). Tick samples it every 500ms into pxW / partScale.
func (c *Character) SetRectWidth(w float64) { c.rectW = w }

func (c *Character) SpinOnce(turns float64) { c.pn(turns, signFlip(c.ctx.Rng)) }

func (c *Character) BounceOnce() { c.hop(c.clock) }

func (c *Character) BurstOnce() {
	c.particles.Burst(22, 1.1, 0.3, c.currentBelt(), c.Geo.Re)
}

func (c *Character) morphEyes(index int, stiffness float64) {
	// JS: if (index === this.eyeTo && this.eyeMorph.t === 1) return;
	if index == c.eyeTo && c.eyeMorph.T == 1 {
		return
	}
	t := clamp(c.eyeMorph.X, 0, 1)
	cur := c.currentPolys(t)
	c.eyeFrom = c.eyeTo
	c.fromPolys = [2][]Pt{cur[0], cur[1]}
	c.hasFromPolys = true
	c.eyeTo = index
	c.eyeMorph.X = 0
	c.eyeMorph.V = 0
	c.eyeMorph.T = 1
	c.eyeStiffness = stiffness
}

func (c *Character) currentPolys(t float64) [2][]Pt {
	eyes := c.Geo.Eyes
	var from [2][]Pt
	if c.hasFromPolys {
		from = c.fromPolys
	} else {
		from = eyes[c.eyeFrom]
	}
	to := eyes[c.eyeTo]
	return [2][]Pt{lerpPoly(from[0], to[0], t), lerpPoly(from[1], to[1], t)}
}

func (c *Character) pn(turns, dir float64) {
	if c.spinTurn != nil {
		return
	}
	s := makeSpinTurn(turns, dir)
	c.spinTurn = &s
}

func (c *Character) hop(now float64) {
	if c.hopAt < 0 {
		c.hopAt = now
	}
}

func (c *Character) cycleShapeTrick() {
	c.trickCycle = (c.trickCycle + 1) % 5
	c.wildWide = false
	now := c.clock
	switch c.trickCycle {
	case 0:
		c.pn(1, signFlip(c.ctx.Rng))
	case 1:
		c.wildWide = true
		c.pn(2, signFlip(c.ctx.Rng))
	case 2:
		c.trick = startTrick("spinBounce", now, c.ctx.Rng)
	case 3:
		c.trick = startTrick("spinDizzy", now, c.ctx.Rng)
	default:
		c.pn(1, signFlip(c.ctx.Rng))
		c.particles.Burst(16, 0.95, 0.3, c.currentBelt(), c.Geo.Re)
	}
}

func (c *Character) stepOverlay(now float64) {
	want := FX_MAP[c.state]
	if want != c.ovTarget {
		c.ovTarget = want
		c.overlayAt = now
		c.ovRest = false
		c.ovRestAt = 0
	}
	on := want != ""
	if want != "" && FX_CYCLE[c.state] {
		cycleOn := FX_CYCLE_ON[c.state]
		if cycleOn == 0 {
			cycleOn = 2500
		}
		if !c.ovRest && now-c.overlayAt > cycleOn {
			c.ovRest = true
			c.ovRestAt = now
		} else if c.ovRest && now-c.ovRestAt > FX_CYCLE_OFF {
			c.ovRest = false
			c.overlayAt = now
		}
		on = !c.ovRest
	}
	c.overlay.T = boolF(on)
	if on != c.ovOn {
		if on {
			c.ovTurnDir = signFlip(c.ctx.Rng)
		}
		c.ovTurnAcc += math.Pi * c.ovTurnDir
		c.overlayTurn.T = c.ovTurnAcc
		c.ovOn = on
	}
	if want != "" && want != c.ovKind {
		if c.ovKind != "" && c.overlay.X > 0.02 {
			c.ovPrev = c.ovKind
			c.overlayMix.X = 0
			c.overlayMix.V = 0
			c.overlayMix.T = 1
		} else {
			c.ovPrev = ""
			c.overlayMix.X = 1
			c.overlayMix.V = 0
			c.overlayMix.T = 1
		}
		c.ovKind = want
		c.overlayAt = now
		if want != "pencil" {
			c.ink = c.ink[:0]
		}
	}
	if want == "" && c.overlay.X < 0.004 {
		c.ovKind = ""
		c.ovPrev = ""
	}
	if c.overlayMix.X > 0.996 {
		c.ovPrev = ""
	}
}

func boolF(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (c *Character) updatePointer() {
	if c.pointerRaw != nil {
		r, i := c.pointerRaw[0], c.pointerRaw[1]
		// JS mapPointer: o = min(1, sqrt(hypot(r,i) / (width*2))) with r,i in px;
		// our raw pointer is divided by the rect width, so hypot/(width*2) = hypot/2.
		o := math.Min(1, math.Sqrt(math.Hypot(r, i)/2))
		l := math.Atan2(i, r)
		mx := 0.6 * (14.0 / 22.0) * o * math.Cos(l)
		my := 0.6 * o * math.Sin(l)
		c.pointer.TX = clamp(mx, -0.6, 0.6) * 22
		c.pointer.TY = clamp(my, -0.6, 0.6) * 14
	} else {
		c.pointer.TX = 0
		c.pointer.TY = 0
	}
	z := Rn(0.16)
	c.pointer.X += (c.pointer.TX - c.pointer.X) * z
	c.pointer.Y += (c.pointer.TY - c.pointer.Y) * z
}

// Tick advances the simulation by dt seconds and returns the paint result.
func (c *Character) Tick(dt float64) *PaintResult {
	if dt > 0.1 {
		dt = 0.1
	}
	return c.TickAt(c.clock + dt*1000)
}

// TickAt advances the virtual clock to nowMs and steps by the elapsed time,
// mirroring JS _tick(now): dt = min((now - last)/1000, 0.1). Keeping the clock
// in this form reproduces the reference's float accumulation of rAF timestamps.
func (c *Character) TickAt(nowMs float64) *PaintResult {
	dt := math.Min((nowMs-c.clock)/1000, 0.1)
	c.clock = nowMs
	c.last = c.clock / 1000
	now := c.clock

	if c.mode == "onboarding" && now-c.stateAt >= ONBOARDING_MS {
		c.moodN++
		c.setState(onboardMood(c.moodN), false)
	}

	mt := (now - c.t0) / 1000
	dtState := (now - c.stateAt) / 1000
	pose := applyPose(c.state, mt, dtState, now, &c.ctx, PoseExtra{
		EyeTo: c.eyeTo, EyeMorphX: c.eyeMorph.X, BlinkX: c.blink.X,
	})
	c.spin.T = pose.Spin
	c.tx.T = pose.TX
	c.ty.T = pose.TY
	c.squash.T = pose.Squash
	c.eyeScale.T = pose.EyeBoost
	if c.ctx.TyKick != 0 {
		c.ty.V += c.ctx.TyKick
		c.ctx.TyKick = 0
	}
	if c.ctx.SpinKick != 0 {
		c.spin.V += c.ctx.SpinKick
		c.ctx.SpinKick = 0
	}
	if c.ctx.ForceSleepEye {
		c.ctx.ForceSleepEye = false
		c.morphEyes(13, 11)
	}
	if c.ctx.HasWakeEye {
		c.morphEyes(int(c.ctx.WakeEye[0]), c.ctx.WakeEye[1])
		c.ctx.HasWakeEye = false
	}
	if c.ctx.WakeBlink && !c.ctx.WakingBlinked && len(c.blinkQueue) == 0 {
		queueBlink(&c.blinkQueue, now, c.ctx.Rng)
		c.ctx.WakingBlinked = true
	}
	c.ctx.WakeBlink = false
	if c.ctx.WantBlink {
		queueBlink(&c.blinkQueue, now, c.ctx.Rng)
		c.ctx.WantBlink = false
	}
	if c.ctx.HasWantPn {
		c.pn(c.ctx.WantPn[0], c.ctx.WantPn[1])
		c.ctx.HasWantPn = false
	}
	if c.ctx.HasWantBurst {
		c.particles.Burst(c.ctx.WantBurst[0], c.ctx.WantBurst[1], 0, c.currentBelt(), c.Geo.Re)
		c.ctx.WakingBurst = true
		c.ctx.HasWantBurst = false
	}

	c.stepOverlay(now)

	if c.celebrateAt > 0 && now >= c.celebrateAt && c.trick == nil && c.spinTurn == nil {
		c.trick = startTrick("spinWild", now, c.ctx.Rng)
		c.celebrateAt = now + 6200
	}

	if now >= c.trickAt {
		if (V_T[c.state] || B_T[c.state]) && c.spinTurn == nil && c.hopAt < 0 && c.trick == nil {
			z := c.ctx.Rng.Float64()
			if V_T[c.state] {
				if z < 0.55 {
					c.pn(1, signFlip(c.ctx.Rng))
				} else {
					c.trick = startTrick("spinBounce", now, c.ctx.Rng)
				}
			} else {
				if z < 0.34 {
					c.trick = startTrick("spinBounce", now, c.ctx.Rng)
				} else if z < 0.62 {
					c.hop(now)
				} else if z < 0.86 {
					c.trick = startTrick("spinDizzy", now, c.ctx.Rng)
				} else {
					c.pn(1, signFlip(c.ctx.Rng))
				}
			}
		}
		c.trickAt = now + randRange(c.ctx.Rng, 9000, 18000)
	}

	tf := evalTrick(c.trick, now)
	if tf.WantHop {
		c.hop(now)
	}
	if tf.Done {
		c.trick = nil
	}
	hopVal, active := hopY(c.hopAt, now)
	if !active {
		c.hopAt = -1
		hopVal = 0
	}
	turn := 0.0
	if c.spinTurn != nil {
		turn = c.spinTurn.X
		if tf.HasTurn {
			turn += tf.Turn
		}
		if spinTurnSettled(c.spinTurn) {
			c.spinTurn = nil
		}
		tf.HasTurn = true
	} else if tf.HasTurn {
		turn = tf.Turn
	}
	tf.Turn = turn
	tf.Hop = hopVal
	c.extras = tf

	if tf.HasEyeBoost {
		c.eyeScale.T = tf.EyeBoost
	}

	if c.state != "waking" && c.state != "sleeping" && now >= c.eyeUntil {
		list := EYE_PLAYLIST[c.state]
		c.eyeIdx = (c.eyeIdx + 1 + int(randRange(c.ctx.Rng, 0, float64(len(list)-1)))) % len(list)
		stiff := 6.0
		if c.state == "searching" || c.state == "excited" {
			stiff = 10
		}
		c.morphEyes(list[c.eyeIdx], stiff)
		hold := EYE_HOLD_MS[c.state]
		c.eyeUntil = now + randRange(c.ctx.Rng, hold.Lo, hold.Hi)
	}

	if bl := BLINK_MS[c.state]; bl != nil && now >= c.blinkUntil {
		queueBlink(&c.blinkQueue, now, c.ctx.Rng)
		c.blinkUntil = now + randRange(c.ctx.Rng, bl.Lo, bl.Hi)
	}
	if key, found := consumeBlink(&c.blinkQueue, now); found {
		c.blink.T = key
	} else if len(c.blinkQueue) == 0 {
		if tf.HasLidMul {
			c.blink.T = tf.LidMul
		} else {
			c.blink.T = pose.Lid
		}
	}

	if now >= c.gazeUntil {
		gx, gy, hold := nextGaze(c.state, c.ctx.Rng)
		c.gazeX.T = gx
		c.gazeY.T = gy
		c.gazeUntil = now + randRange(c.ctx.Rng, hold.Lo, hold.Hi)
	}

	if WINK_STATES[c.state] && now >= c.winkUntil {
		c.winkAt = now
		if c.ctx.Rng.Float64() < 0.5 {
			c.winkEye = 0
		} else {
			c.winkEye = 1
		}
		c.winkUntil = now + randRange(c.ctx.Rng, 4500, 10000)
	}

	c.emphasisBlend += (boolF(c.emphasis) - c.emphasisBlend) * Rn(0.12)

	if c.emphasis {
		c.eyeScale.T = math.Max(c.eyeScale.T, 1.32)
		c.blink.T = math.Max(c.blink.T, 1.18)
	}

	humming := c.state == "humming"
	loading := c.state == "loading"
	if humming || loading {
		Zt := dtState
		dn := 1.6
		if loading {
			dn = 3
		}
		var on float64
		if Zt < 0.5 {
			on = 7 * K2(Zt/0.5)
		} else if Zt < 1.3 {
			on = 7 + (dn-7)*K2((Zt-0.5)/0.8)
		} else {
			on = dn + 0.3*math.Sin(Zt*0.5)
		}
		c.ovSpin += on * dt
	}

	nSteps := springSteps(dt)
	step := dt / float64(nSteps)
	for i := 0; i < nSteps; i++ {
		stepSpring(&c.eyeMorph, c.eyeStiffness, 1, step)
		if c.spinTurn != nil {
			st := SPRINGS["spinTurn"]
			stepSpring(c.spinTurn, st[0], st[1], step)
		}
		st := SPRINGS["spin"]
		stepSpring(&c.spin, st[0], st[1], step)
		st = SPRINGS["x"]
		stepSpring(&c.tx, st[0], st[1], step)
		st = SPRINGS["y"]
		stepSpring(&c.ty, st[0], st[1], step)
		st = SPRINGS["squash"]
		stepSpring(&c.squash, st[0], st[1], step)
		st = SPRINGS["blink"]
		stepSpring(&c.blink, st[0], st[1], step)
		st = SPRINGS["eyeScale"]
		stepSpring(&c.eyeScale, st[0], st[1], step)
		st = SPRINGS["notify"]
		stepSpring(&c.notify, st[0], st[1], step)
		st = SPRINGS["humDots"]
		stepSpring(&c.humDots, st[0], st[1], step)
		st = SPRINGS["gazeX"]
		stepSpring(&c.gazeX, st[0], st[1], step)
		st = SPRINGS["gazeY"]
		stepSpring(&c.gazeY, st[0], st[1], step)
		st = SPRINGS["overlay"]
		stepSpring(&c.overlay, st[0], st[1], step)
		st = SPRINGS["overlayMix"]
		stepSpring(&c.overlayMix, st[0], st[1], step)
		st = SPRINGS["shape"]
		stepSpring(&c.shapeSpr, st[0], st[1], step)
		st = SPRINGS["overlayTurn"]
		stepSpring(&c.overlayTurn, st[0], st[1], step)
	}
	c.notify.T = boolF(c.state == "notifying")
	c.humDots.T = boolF(c.state == "humming")

	var spinAngle float64
	if c.spinTurn != nil {
		spinAngle = c.spinTurn.X
	} else if tf.HasTurn {
		spinAngle = tf.Turn
	} else if humming || loading {
		spinAngle = c.ovSpin
	}

	c.updatePointer()

	// JS: if (now - pxAt > 500) { w = svg.getBoundingClientRect().width; pxW = w; partScale = clamp(pow(340 / w, 0.7), 1, 2.6); pxAt = now; }
	if c.rectW > 0 && now-c.pxAt > 500 {
		c.pxW = c.rectW
		c.partScale = clamp(math.Pow(340/c.rectW, 0.7), 1, 2.6)
		c.pxAt = now
	}

	c.particles.Update(now, dt, spinAngle, c.partScale,
		(c.trick != nil && c.trick.Kind == "spinWild") || c.wildWide || humming,
		humming || loading,
		c.currentBelt(), c.Geo.Re)

	return c.paint(now)
}

func (c *Character) currentBelt() float64 {
	k := K2(clamp(c.shapeSpr.X, 0, 1))
	to := c.beltOf(c.shapeName)
	je := to
	if k < 0.999 && c.prevBelt != 0 {
		je = c.prevBelt + (to-c.prevBelt)*k
	}
	if c.state == "loading" {
		je += (52 - je) * clamp(c.overlay.X, 0, 1)
	}
	return je
}

func onboardMood(n int) string {
	if n%2 == 0 {
		return "idle"
	}
	idx := ((n - 1) / 2) % len(ONBOARDING)
	return ONBOARDING[idx]
}

func (c *Character) paint(now float64) *PaintResult {
	geo := c.Geo
	R := geo.Re
	shape := geo.Shapes[c.shapeName]
	morphK := K2(clamp(c.shapeSpr.X, 0, 1))
	morphing := morphK < 0.999 && c.prevFace != nil
	var face FaceVals
	if morphing {
		face = lerpFace(*c.prevFace, faceValsOf(shape.Face), morphK)
	} else {
		face = faceValsOf(shape.Face)
	}
	fromTilt := 1.0
	if sh, ok := geo.Shapes[c.prevShape]; ok && sh.TiltScale != 0 {
		fromTilt = sh.TiltScale
	}
	if c.prevTilt != 0 {
		fromTilt = c.prevTilt
	}
	tilt := shape.TiltScale
	if tilt == 0 {
		tilt = 1
	}
	if morphing {
		tilt = fromTilt + (shape.TiltScale-fromTilt)*morphK
	}
	yl := clamp(c.overlay.X, 0, 1)
	mix := clamp(c.overlayMix.X, 0, 1)
	ov := fx_extras(now, c.stateAt, c.overlayAt, c.ovKind, c.ovPrev, yl, mix)
	bodyW := 1 - yl
	ex := c.extras
	rXlift, _, rXtone := fx_dotsPulse(now, c.overlayAt, 1, yl)
	tx := c.tx.X*bodyW + ex.Yi*bodyW + ov.Yre*yl
	ty := (c.ty.X+ex.Hop)*bodyW + ex.Ki*bodyW - rXlift*ov.Lee + ov.AX*yl
	rot := (c.spin.X*bodyW + ex.Kr*bodyW) * tilt
	rot += ex.Yr * bodyW
	rot += ov.WL * yl
	sx := bodyW + ov.WRE*yl
	sy := c.squash.X*bodyW + ov.WRE*yl
	opacity := (1 - (1-rXtone)*ov.Lee) * (1 - ov.Fade)

	restRing := c.rings[c.shapeName]
	if morphing {
		restRing = lerpRing(c.prevRing, restRing, morphK)
	}
	liveRing := restRing
	turned := false
	var turnAt func(float64) []Pt
	spinAmt := ex.Turn
	spinning := ex.HasTurn
	if !morphing && spinning {
		turnAt = c.turnAtOf(c.shapeName)
	}
	if turnAt != nil {
		liveRing = turnAt(spinAmt)
		turned = true
	}
	faceTop := shape.Top
	faceBottom := shape.Bottom
	if morphing || turned {
		faceTop = math.Inf(1)
		faceBottom = math.Inf(-1)
		for _, p := range liveRing {
			if p.Y < faceTop {
				faceTop = p.Y
			}
			if p.Y > faceBottom {
				faceBottom = p.Y
			}
		}
	}

	Jc := clamp(yl/P_BLEND, 0, 1)
	pencil := c.ovKind == "pencil" || c.ovPrev == "pencil"
	tear := geo.Shapes["teardrop"].Path
	var bodyD string
	var bodyRing []Pt
	var bodyIsRaw bool
	if Jc >= 1 {
		var ring []Pt
		if pencil {
			tearRing := polarRing(flattenPath(tear, 4), R, 96)
			ring = rotateRing(tearRing, len(tearRing)/2, R)
		} else {
			ring = circleRingPts(R, 96)
		}
		bodyRing = ring
		bodyD = ""
	} else if Jc <= 0 && !morphing && !turned {
		bodyD = shape.Path
		bodyIsRaw = true
	} else {
		kind := c.ovKind
		if kind == "" {
			kind = c.ovPrev
		}
		var to []Pt
		if kind == "pencil" {
			tearRing := polarRing(flattenPath(tear, 4), R, 96)
			to = rotateRing(tearRing, len(tearRing)/2, R)
		} else {
			to = circleRingPts(R, 96)
		}
		if Jc <= 0 {
			bodyRing = liveRing
		} else {
			bodyRing = lerpRing(liveRing, to, K2(Jc))
		}
		bodyD = ""
	}

	c.fxPaint(now, c.ovKind, c.ovPrev, yl, mix, R)

	shrink := 1 - Dke(clamp((c.partPxW()-44)/90, 0, 1))
	pScale := poseScale(c.shapeName)
	zCur := overlayViewZoom(c.ovKind, pScale)
	zPrev := overlayViewZoom(c.ovPrev, pScale)
	zoom := 1 + (zCur*mix+zPrev*(1-mix)-1)*yl*shrink

	morphT := clamp(c.eyeMorph.X, 0, 1)
	polys := c.currentPolys(morphT)
	var cr *[9]float64
	if c.Opt.LoginWrap {
		m := relRot([3]float64{POSE.Turn, POSE.Tilt, POSE.Roll}, POSE_HOME)
		cr = &m
	}
	overlayLive := yl > 0.001 || math.Abs(c.overlayTurn.T-c.overlayTurn.X) > 0.01
	var cyl float64
	hasCyl := false
	if overlayLive {
		cyl = c.overlayTurn.X
		hasCyl = true
	}
	if ex.HasTurn {
		if !hasCyl {
			cyl = 0
			hasCyl = true
		}
		cyl += ex.Turn
	}
	var ringHint []Pt
	if morphing || turned {
		ringHint = liveRing
	}
	hasPtr := c.pointerRaw != nil
	var ptr [2]float64
	if hasPtr {
		ptr = [2]float64{c.pointer.X, c.pointer.Y}
	}

	eyeIn := &PaintEyesInput{
		Now: now, Polys: polys, Shape: &shape,
		Face: face, FaceTune: c.Opt.LoginWrap,
		UniformEyes: c.Opt.LoginWrap, EyeScaleProp: c.eyeScaleProp,
		BlinkX: c.blink.X, EyeBoostX: c.eyeScale.X,
		MorphT: morphT, VJt: geo.VJt,
		GazeX: c.gazeX.X, GazeY: c.gazeY.X,
		WinkAt: c.winkAt, WinkEye: c.winkEye,
		Turn: cyl, HasTurn: hasCyl, CR: cr,
		Pointer: ptr, HasPointer: hasPtr,
		NotifyX: c.notify.X, OverlayX: c.overlay.X,
		Emphasis: c.emphasisBlend,
		Re:       R, G9e: geo.G9e,
		Extras: ex, RingHint: ringHint, BadgeRing: restRing,
		Top: faceTop, Bottom: faceBottom,
	}
	if morphing || turned {
		eyeIn.LiveSpan = func(y float64) (float64, float64) { return spanPoly(ringHint, y, R) }
	} else {
		eyeIn.LiveSpan = c.spanAt(c.shapeName)
	}
	eyes := PaintEyes(eyeIn)

	badgeAmt := clamp(c.notify.X, 0, 1.4)
	badgePos := restRing[int(math.Round(float64(len(restRing))*7/8))%len(restRing)]

	var inkCopy []Pt
	if len(c.ink) > 0 {
		inkCopy = make([]Pt, len(c.ink))
		copy(inkCopy, c.ink)
	}

	var partsCopy []Particle
	if len(c.particles.Parts) > 0 {
		partsCopy = make([]Particle, len(c.particles.Parts))
		copy(partsCopy, c.particles.Parts)
	}

	px, py, pwig, prot, plift := pencilPose(now, c.stateAt)

	return &PaintResult{
		BodyD: bodyD, BodyRing: bodyRing, BodyIsRaw: bodyIsRaw,
		TX: R + tx, TY: R + ty, Rot: rot, SX: sx, SY: sy,
		Opacity:   clamp(opacity, 0, 1),
		Zoom:      zoom,
		PoseScale: poseScale(c.shapeName),
		Eyes:      eyes,
		EyePolys:  polys,
		OVKind:    c.ovKind, OVPrev: c.ovPrev,
		OVAmount: yl, OVMix: mix, Extras: ov, Trick: ex,
		NotifyAmt:   c.notify.X,
		BadgePos:    badgePos,
		BadgeAmt:    badgeAmt,
		HumDots:     c.humDots.X,
		OvSpin:      c.ovSpin,
		ShapeRadius: shape.Radius,
		Re:          R,
		Ink:         inkCopy,
		Parts:       partsCopy,
		Now:         now,
		StateAt:     c.stateAt,
		OverlayAt:   c.overlayAt,
		RecvDir:     c.recvDir,
		PencilPose:  pencilPoseT{X: px, Y: py, Wig: pwig, Rot: prot, Lift: plift},
		Snap: Snapshot{
			State: c.state, Mode: c.mode, Shape: c.shapeName, Color: c.colorID,
			EyeFrom: c.eyeFrom, EyeTo: c.eyeTo,
			Spin: c.spin.X, TX: c.tx.X, TY: c.ty.X,
			Squash: c.squash.X, Blink: c.blink.X,
			Overlay: c.ovKind,
		},
	}
}

func (c *Character) partPxW() float64 { return c.pxW }

// fxPaint advances overlay-side mutable state (pencil ink trail, receive dir).
func (c *Character) fxPaint(now float64, cur, prev string, yl, mix, R float64) {
	kl := func(name string) float64 { return fx_amount(name, cur, prev, yl, mix) }
	a := kl("pencil")
	if a > 0.004 {
		px, py, pwig, _, lift := pencilPose(now, c.stateAt)
		if a > 0.6 && !lift {
			x := R + px
			y := R + py + pwig + 19
			if len(c.ink) == 0 {
				c.ink = append(c.ink, Pt{X: x, Y: y})
			} else {
				last := &c.ink[len(c.ink)-1]
				d := math.Hypot(x-last.X, y-last.Y)
				if d > 2.4 {
					c.ink = append(c.ink, Pt{X: x, Y: y})
					if len(c.ink) > 64 {
						c.ink = c.ink[1:]
					}
				} else {
					last.X = x
					last.Y = y
				}
			}
		} else if len(c.ink) > 0 {
			c.inkSplice2()
		}
	}
	if kl("receive") > 0.004 {
		Dt := now - c.stateAt
		Mt := math.Floor(Dt / RECV_MS)
		if int(Mt) != c.recvTick {
			c.recvTick = int(Mt)
			c.recvDir = randRange(c.ctx.Rng, -math.Pi*1.25, math.Pi*0.25)
		}
	}
}

func (c *Character) inkSplice2() {
	if len(c.ink) >= 2 {
		c.ink = c.ink[2:]
	} else {
		c.ink = c.ink[:0]
	}
}

// InkPoints exposes the pencil ink trail for rendering.
func (c *Character) InkPoints() []Pt { return c.ink }

// RecvDir exposes the receive particle angle.
func (c *Character) RecvDir() float64 { return c.recvDir }

func circleRingPts(R float64, n int) []Pt {
	out := make([]Pt, n)
	for e := 0; e < n; e++ {
		t := float64(e) / float64(n) * math.Pi * 2
		out[e] = Pt{X: R + math.Cos(t)*R, Y: R + math.Sin(t)*R}
	}
	return out
}

// NewSeededRng creates a mulberry32 deterministic rng (same algorithm the
// parity harness installs over Math.random in the reference page).
func NewSeededRng(seed int64) RandI {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return &seededRng{a: uint32(seed)}
}

type seededRng struct{ a uint32 }

func (r *seededRng) Float64() float64 {
	r.a += 0x6D2B79F5
	t := r.a
	t = (t ^ (t >> 15)) * (t | 1)
	t ^= t + (t^(t>>7))*(t|61)
	return float64(t^(t>>14)) / 4294967296.0
}
