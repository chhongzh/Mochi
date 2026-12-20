package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"go.uber.org/zap"
)

// Demo app: one large character centered on a plain black background.
// Keys:
//   1-9,0,A..  switch states (see stateKeys)
//   S spin once, B bounce, P particles, E emphasis
//   O toggle onboarding/hold, space cycles shapes, Esc quits.
//
// Parity mode (-frames N) steps both parity characters (big + 64px) on a
// shared mulberry32 stream with a fixed virtual clock and dumps JSON snapshots
// and PNG frames for comparison against the reference page driven by
// harness/parity.mjs.

const (
	winW        = 560
	winH        = 620
	demoCenterY = 330.0
	// demoElemPx is the svg CSS box width of the single demo bot; the reference
	// big preview uses 190.4px (68% of a 280px disk).
	demoElemPx = 320.0
)

type Demo struct {
	geo      *Geo
	ren      *Renderer
	big      *Character
	small    *Character
	bigRes   *PaintResult
	smallRes *PaintResult
	hold     bool
	frame    int
	time     float64
	poke     pokes

	winW, winH int

	parity *parityOpts
	rng    *countingRng
	snaps  []paritySnap
}

type countingRng struct {
	r RandI
	n int
}

func (c *countingRng) Float64() float64 {
	c.n++
	return c.r.Float64()
}

type parityOpts struct {
	frames    int
	dtMs      float64
	snapPath  string
	snapEvery int
	pngDir    string
	pngEvery  int
	pngSize   int
	vnow      float64 // virtual rAF clock, advanced by dtMs per frame like harness __step
	script    []scriptStep
}

type scriptStep struct {
	frame int
	name  string
}

func parseScript(s string) []scriptStep {
	var out []scriptStep
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, fs, ok := strings.Cut(part, "@")
		if !ok {
			continue
		}
		var f int
		if _, err := fmt.Sscanf(fs, "%d", &f); err == nil {
			out = append(out, scriptStep{frame: f, name: name})
		}
	}
	return out
}

func main() {
	frames := flag.Int("frames", 0, "parity mode: run N fixed-dt frames, dump snapshots, then exit")
	seed := flag.Int64("seed", 12345, "parity mode: mulberry32 seed shared by both characters (and the JS harness)")
	dtMs := flag.Float64("dt", 1000.0/60.0, "parity mode: fixed frame step in ms")
	snapPath := flag.String("snap", "", "parity mode: write JSON snapshots to this path")
	snapEvery := flag.Int("snapEvery", 1, "parity mode: snapshot every K frames")
	pngDir := flag.String("png", "", "parity mode: write PNG frames into this directory")
	pngEvery := flag.Int("pngEvery", 30, "parity mode: write a PNG every K frames")
	pngSize := flag.Int("pngSize", 198, "parity mode: square canvas size in px (the clipped #bot rect)")
	rectBig := flag.Float64("rectBig", 190.4*poseScale("blob"), "parity mode: getBoundingClientRect width of #bot (see js_meta.json)")
	rectSmall := flag.Float64("rectSmall", 64*poseScale("blob"), "parity mode: getBoundingClientRect width of #bot64 (see js_meta.json)")
	script := flag.String("script", "", "parity mode: comma list name@frame to force hold+setState after that frame (big then small), e.g. thinking@60,orbit@180")
	demoMode := flag.Bool("demo", false, "run the classic single-bot state demo instead of the chat UI")
	adkURL := flag.String("adk", "", "chat mode: ADK api server base URL (e.g. http://127.0.0.1:8000); when set it takes precedence over -llm")
	adkApp := flag.String("adkApp", "mochi", "chat mode: ADK app name")
	adkUser := flag.String("adkUser", "local", "chat mode: ADK user id")
	adkSession := flag.String("adkSession", "chat", "chat mode: ADK session id")
	llmURL := flag.String("llm", defaultLLMBase, "chat mode: OpenAI-compatible base URL for /chat/completions streaming; empty selects the offline demo replies")
	einoMode := flag.Bool("eino", true, "chat mode: answer through the Eino ReAct agent with its built-in network tools (httprequest, bing_search, wikipedia, sequentialthinking) on the -llm/-model endpoint; -eino=false uses the plain chat backend without tools")
	llmModel := flag.String("model", defaultLLMModel, "chat mode: model id sent to the OpenAI-compatible endpoint")
	llmKey := flag.String("llmKey", "", "chat mode: bearer token for the OpenAI-compatible endpoint (optional)")
	showUI := flag.Bool("ui", true, "chat mode: show the LLM config panel (toggle at runtime with F1)")
	ask := flag.String("ask", "", "chat mode: send this prompt automatically at frame -askAt")
	askAt := flag.Int("askAt", 20, "chat mode: frame at which -ask is sent")
	shot := flag.String("shot", "", "chat mode: write a PNG screenshot to this path and exit after -shotAt frames")
	shotAt := flag.Int("shotAt", 150, "chat mode: frame of the screenshot")
	res := flag.String("res", "auto", "chat mode: render resolution, auto (window physical pixels) or WxH such as 1920x1080; the window/monitor scales the rendered frame")
	logFile := flag.String("log", "", "zap log file path; empty writes to <user cache dir>/mochi/logs/mochi.log, \"stderr\" logs to stderr")
	flag.Parse()

	cleanupLog, logErr := initLogging(*logFile)
	if logErr != nil {
		// Keep a working logger so Fatal still exits and the reason is visible.
		logger = newStderrLogger()
		logger.Error("log file unavailable, logging to stderr", zap.Error(logErr))
	} else {
		defer cleanupLog()
	}
	logger.Info("mochi: start", zap.String("log", logPath), zap.Int("pid", os.Getpid()))

	geo := loadGeo()
	ren := NewRenderer(geo)

	if *frames > 0 {
		cr := &countingRng{r: NewSeededRng(*seed)}
		big := NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "onboarding", LoginWrap: true, Rng: cr, RectW: *rectBig})
		small := NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "onboarding", LoginWrap: true, Rng: cr, RectW: *rectSmall})
		big.moodN = 1
		big.setState("curious", true)
		small.moodN = 1
		small.setState("curious", true)
		po := &parityOpts{
			frames: *frames, dtMs: *dtMs, snapPath: *snapPath, snapEvery: *snapEvery,
			pngDir: *pngDir, pngEvery: *pngEvery, pngSize: *pngSize,
			script: parseScript(*script),
		}
		if po.pngDir != "" {
			if err := os.MkdirAll(po.pngDir, 0o755); err != nil {
				logger.Fatal("parity: create png dir", zap.Error(err))
			}
		}
		d := &Demo{geo: geo, ren: ren, big: big, small: small, parity: po, rng: cr, winW: po.pngSize, winH: po.pngSize}
		ebiten.SetWindowSize(d.winW, d.winH)
		ebiten.SetWindowTitle(appNameEN + " parity")
		// one Update per Draw, so every parity frame is painted exactly once
		ebiten.SetTPS(ebiten.SyncWithFPS)
		if err := ebiten.RunGame(d); err != nil {
			logger.Fatal("parity: run", zap.Error(err))
		}
		return
	}

	if !*demoMode {
		app, err := newChatApp(geo, ren, chatAppOpts{
			adkURL: *adkURL, adkApp: *adkApp, adkUser: *adkUser, adkSession: *adkSession,
			llmURL: *llmURL, llmModel: *llmModel, llmKey: *llmKey, showUI: *showUI,
			eino: *einoMode,
			ask:  *ask, askAt: *askAt, shotPath: *shot, shotAt: *shotAt, resSpec: *res,
		})
		if err != nil {
			logger.Fatal("chat: init", zap.Error(err))
		}
		logger.Info("chat: window",
			zap.String("backend", app.ctrl.BackendName()), zap.String("res", *res),
			zap.Bool("ui", *showUI), zap.String("log", logPath))
		ebiten.SetWindowTitle(appNameEN + " — chat")
		// Free window resizing: Layout keeps the 1120×600 design space centred
		// and letterboxed in whatever size the window has.
		ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
		// One Update per drawn frame at the display's refresh rate, like a
		// browser rAF loop: springs and fades advance every repaint, and a
		// screenshot frame is never skipped between an Update and its Draw.
		// (Screenshot runs step a fixed 1/60 s so frame numbers stay put.)
		ebiten.SetTPS(ebiten.SyncWithFPS)
		if err := ebiten.RunGame(app); err != nil {
			logger.Fatal("chat: run", zap.Error(err))
		}
		logger.Info("chat: exit")
		return
	}

	big := NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "onboarding", LoginWrap: true, Seed: 42})
	// skip the first idle beat like the replica page does
	big.moodN = 1
	big.setState("curious", true)

	ebiten.SetWindowSize(winW, winH)
	ebiten.SetWindowTitle(appNameEN + " character — Ebiten replica (study)")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	d := &Demo{geo: geo, ren: ren, big: big, winW: winW, winH: winH}
	if err := ebiten.RunGame(d); err != nil {
		logger.Fatal("demo: run", zap.Error(err))
	}
}

// demoRectW is the getBoundingClientRect width of the demo svg: the CSS box
// scaled by the CSS transform scale(poseScale).
func (d *Demo) demoRectW() float64 {
	return demoElemPx * poseScale(d.big.shapeName)
}

func (d *Demo) Update() error {
	if d.parity != nil {
		return d.updateParity()
	}
	dt := 1.0 / 60.0
	d.frame++
	d.time += dt
	d.big.SetRectWidth(d.demoRectW())

	// pointer follow: normalized offset from the bot centre, in rect-width units
	mx, my := ebiten.CursorPosition()
	cx, cy := float64(d.winW)/2, demoCenterY
	w := d.demoRectW()
	if mx != 0 || my != 0 {
		d.big.SetPointer((float64(mx)-cx)/w, (float64(my)-cy)/w)
	} else {
		d.big.ClearPointer()
	}

	// clicking the character pokes it
	overBot := inCircle(float64(mx), float64(my), cx, cy, botHitRadius(demoElemPx))
	if overBot && inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		d.poke.poke(d.big, d.time)
	}
	d.poke.expire(d.big, d.time)
	if overBot {
		ebiten.SetCursorShape(ebiten.CursorShapePointer)
	} else {
		ebiten.SetCursorShape(ebiten.CursorShapeDefault)
	}

	if inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
		return ebiten.Termination
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyO) {
		d.hold = !d.hold
		mode := "onboarding"
		if d.hold {
			mode = "hold"
		}
		d.big.SetMode(mode)
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyS) {
		d.big.SpinOnce(1)
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyB) {
		d.big.BounceOnce()
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyP) {
		d.big.BurstOnce()
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyE) {
		d.big.SetEmphasis(!d.big.emphasis)
	}
	if k, ok := pressedStateKey(); ok {
		d.big.SetMode("hold")
		d.hold = true
		d.big.setState(k, false)
	}
	if inpututil.IsKeyJustPressed(ebiten.KeySpace) {
		names := make([]string, 0, len(d.geo.Shapes))
		for n := range d.geo.Shapes {
			names = append(names, n)
		}
		slices.Sort(names)
		next := names[0]
		for i, n := range names {
			if n == d.big.shapeName && i+1 < len(names) {
				next = names[i+1]
			}
		}
		d.big.SetShape(next)
	}
	if inpututil.IsKeyJustPressed(ebiten.KeyC) {
		d.big.BurstOnce()
	}

	d.bigRes = d.big.Tick(dt)
	return nil
}

func (d *Demo) updateParity() error {
	po := d.parity
	if d.frame >= po.frames {
		// the last frame has been painted by Draw; finish
		return ebiten.Termination
	}
	d.frame++
	po.vnow += po.dtMs
	d.bigRes = d.big.TickAt(po.vnow)
	d.smallRes = d.small.TickAt(po.vnow)
	f := d.frame
	for _, st := range po.script {
		if st.frame == f {
			d.big.SetMode("hold")
			d.big.setState(st.name, false)
			d.small.SetMode("hold")
			d.small.setState(st.name, false)
		}
	}
	if po.snapPath != "" && (f%po.snapEvery == 0 || f == po.frames) {
		d.snaps = append(d.snaps, paritySnap{
			Frame: f,
			Big:   snapBot(d.ren, d.big, d.bigRes, d.rng.n),
			Small: snapBot(d.ren, d.small, d.smallRes, d.rng.n),
		})
	}
	if f == po.frames && po.snapPath != "" {
		data, err := json.Marshal(d.snaps)
		if err != nil {
			return err
		}
		if err := os.WriteFile(po.snapPath, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

type parityEye struct {
	Hidden   bool       `json:"hidden"`
	D        float64    `json:"d"`
	Yj       float64    `json:"yj"`
	Mat      [4]float64 `json:"mat"`
	Centroid [2]float64 `json:"centroid"`
}

type parityBotSnap struct {
	State       string  `json:"state"`
	Mode        string  `json:"mode"`
	Shape       string  `json:"shape"`
	EyeFrom     int     `json:"eyeFrom"`
	EyeTo       int     `json:"eyeTo"`
	EyeMorph    float64 `json:"eyeMorph"`
	Blink       float64 `json:"blink"`
	Spin        float64 `json:"spin"`
	TX          float64 `json:"tx"`
	TY          float64 `json:"ty"`
	Squash      float64 `json:"squash"`
	GazeX       float64 `json:"gazeX"`
	GazeY       float64 `json:"gazeY"`
	Overlay     float64 `json:"overlay"`
	OverlayMix  float64 `json:"overlayMix"`
	OverlayTurn float64 `json:"overlayTurn"`
	Notify      float64 `json:"notify"`
	HumDots     float64 `json:"humDots"`
	ShapeSpr    float64 `json:"shapeSpring"`
	EyeScale    float64 `json:"eyeScale"`
	OvSpin      float64 `json:"ovSpin"`
	WinkAt      float64 `json:"winkAt"`
	WinkEye     int     `json:"winkEye"`
	RecvDir     float64 `json:"recvDir"`
	EmphasisB   float64 `json:"emphasisBlend"`
	RandCount   int     `json:"randCount"`
	TrickAt     float64 `json:"trickAt"`
	CtxStAt     float64 `json:"ctxStAt"`
	CtxWantPn   bool    `json:"ctxWantPn"`

	OVKind    string `json:"ovKind"`
	OVPrev    string `json:"ovPrev"`
	TrickKind string `json:"trickKind"`
	// extras
	ExHasTurn   bool    `json:"exHasTurn"`
	ExTurn      float64 `json:"exTurn"`
	ExKr        float64 `json:"exKr"`
	ExYi        float64 `json:"exYi"`
	ExKi        float64 `json:"exKi"`
	ExYr        float64 `json:"exYr"`
	ExZr        float64 `json:"exZr"`
	ExHop       float64 `json:"exHop"`
	HasHopAt    bool    `json:"hasHopAt"`
	HasSpinTurn bool    `json:"hasSpinTurn"`
	SpinTurnX   float64 `json:"spinTurnX"`

	// paint outputs (group transform / opacity / zoom)
	GroupX    float64 `json:"groupX"`
	GroupY    float64 `json:"groupY"`
	GroupRot  float64 `json:"groupRot"`
	GroupSX   float64 `json:"groupSX"`
	GroupSY   float64 `json:"groupSY"`
	Opacity   float64 `json:"opacity"`
	ViewW     float64 `json:"viewW"`
	Zoom      float64 `json:"zoom"`
	PoseScale float64 `json:"poseScale"`

	Eyes      [2]parityEye `json:"eyes"`
	BadgeAmt  float64      `json:"badgeAmt"`
	BadgeX    float64      `json:"badgeX"`
	BadgeY    float64      `json:"badgeY"`
	OVAmount  float64      `json:"ovAmount"`
	OVMix     float64      `json:"ovMix"`
	Particles int          `json:"particles"`
	FirstP    []float64    `json:"firstP"`
	InkLen    int          `json:"inkLen"`

	// renderer-independent geometry check: body ring / d selection
	BodyKind string `json:"bodyKind"`

	OV parityOv `json:"ov"`
}

type parityOvDot struct {
	X, Y, R, O float64
}

type parityOvRing struct {
	X, Y, R, W, O, Arc float64
}

type parityOvPart struct {
	X, Y, R, O float64
}

type parityOvGlyph struct {
	Kind   int
	TX, TY float64
	Rot    float64
	Scale  float64
	O      float64
	InkLen int
}

type parityOv struct {
	Dots   [2]*parityOvDot   `json:"dots"`
	Rings  [7]*parityOvRing  `json:"rings"`
	Parts  [7]*parityOvPart  `json:"parts"`
	Glyphs [3]*parityOvGlyph `json:"glyphs"`
}

func ovSnap(sl *ovSlots) parityOv {
	// Snapshots mirror the DOM attributes the JS harness scrapes, which the
	// reference page writes with toFixed(1/2/3).
	r1 := func(x float64) float64 { return math.Round(x*10) / 10 }
	r2 := func(x float64) float64 { return math.Round(x*100) / 100 }
	r3 := func(x float64) float64 { return math.Round(x*1000) / 1000 }
	var ov parityOv
	for i, s := range sl.dots {
		if s.set {
			ov.Dots[i] = &parityOvDot{X: r1(s.x), Y: r1(s.y), R: r2(s.r), O: r3(s.a)}
		}
	}
	for i, s := range sl.rings {
		if s.set {
			arc := -1.0
			if s.arc >= 0 {
				arc = s.arc
			}
			ov.Rings[i] = &parityOvRing{X: r1(s.x), Y: r1(s.y), R: r1(s.r), W: r2(s.w), O: r3(s.a), Arc: arc}
		}
	}
	for i, s := range sl.parts {
		if s.set {
			ov.Parts[i] = &parityOvPart{X: r1(s.x), Y: r1(s.y), R: r2(s.r), O: r3(s.a)}
		}
	}
	for i, g := range sl.glyphs {
		if g.set {
			rot := r1(g.rot)
			if g.kind == 2 { // bang glyph writes rotate(..) with toFixed(2)
				rot = r2(g.rot)
			}
			ov.Glyphs[i] = &parityOvGlyph{Kind: g.kind, TX: r1(g.tx), TY: r1(g.ty), Rot: rot, Scale: r3(g.scale), O: r3(g.a), InkLen: len(g.ink)}
		}
	}
	return ov
}

type paritySnap struct {
	Frame int           `json:"frame"`
	Big   parityBotSnap `json:"big"`
	Small parityBotSnap `json:"small"`
}

func snapBot(ren *Renderer, c *Character, res *PaintResult, randCount int) parityBotSnap {
	sl := ren.buildSlots(res)
	s := parityBotSnap{
		OV:    ovSnap(&sl),
		State: c.state, Mode: c.mode, Shape: c.shapeName,
		EyeFrom: c.eyeFrom, EyeTo: c.eyeTo,
		EyeMorph: c.eyeMorph.X, Blink: c.blink.X, Spin: c.spin.X,
		TX: c.tx.X, TY: c.ty.X, Squash: c.squash.X,
		GazeX: c.gazeX.X, GazeY: c.gazeY.X,
		Overlay: c.overlay.X, OverlayMix: c.overlayMix.X, OverlayTurn: c.overlayTurn.X,
		Notify: c.notify.X, HumDots: c.humDots.X, ShapeSpr: c.shapeSpr.X,
		EyeScale: c.eyeScale.X, OvSpin: c.ovSpin, WinkAt: c.winkAt, WinkEye: c.winkEye,
		RecvDir: c.recvDir, EmphasisB: c.emphasisBlend, RandCount: randCount,
		TrickAt: c.trickAt, CtxStAt: c.ctx.StAt, CtxWantPn: c.ctx.HasWantPn,
		OVKind: c.ovKind, OVPrev: c.ovPrev,
		ExHasTurn: res.Trick.HasTurn, ExTurn: res.Trick.Turn,
		ExKr: res.Trick.Kr, ExYi: res.Trick.Yi, ExKi: res.Trick.Ki,
		ExYr: res.Trick.Yr, ExZr: res.Trick.Zr, ExHop: res.Trick.Hop,
		HasHopAt: c.hopAt >= 0, HasSpinTurn: c.spinTurn != nil,
		GroupX: res.TX, GroupY: res.TY, GroupRot: res.Rot, GroupSX: res.SX, GroupSY: res.SY,
		Opacity: res.Opacity, Zoom: res.Zoom, PoseScale: res.PoseScale,
		ViewW:    vbSize / res.Zoom,
		BadgeAmt: clamp(res.NotifyAmt, 0, 1.4),
		OVAmount: res.OVAmount, OVMix: res.OVMix,
		Particles: len(res.Parts), InkLen: len(res.Ink),
	}
	// JS reports badge cx/cy as 0 unless the badge is displayed (notify > 0.01)
	if s.BadgeAmt > 0.01 {
		s.BadgeX, s.BadgeY = res.BadgePos.X, res.BadgePos.Y
	}
	// The JS snapshot reads fx.ink at snapshot time, which setState may have
	// reset after the last paint.
	s.InkLen = len(c.ink)
	if s.OV.Glyphs[1] != nil {
		s.OV.Glyphs[1].InkLen = len(c.ink)
	}
	if c.trick != nil {
		s.TrickKind = c.trick.Kind
	}
	if c.spinTurn != nil {
		s.SpinTurnX = c.spinTurn.X
	}
	for i := 0; i < 2; i++ {
		e := res.Eyes[i]
		s.Eyes[i] = parityEye{Hidden: e.Hidden, D: e.D, Yj: e.Yj, Mat: e.Mat, Centroid: [2]float64{e.Centroid.X, e.Centroid.Y}}
	}
	for i := 0; i < len(res.Parts) && i < 4; i++ {
		p := res.Parts[i]
		s.FirstP = append(s.FirstP, p.X, p.Y, p.Life, p.Ret, p.TrailW)
	}
	switch {
	case res.BodyRing != nil:
		s.BodyKind = "ring"
	case res.BodyIsRaw:
		s.BodyKind = "raw"
	default:
		s.BodyKind = "other"
	}
	return s
}

var stateKeys = []struct {
	Key   ebiten.Key
	State string
}{
	{ebiten.Key1, "sleeping"}, {ebiten.Key2, "waking"}, {ebiten.Key3, "idle"},
	{ebiten.Key4, "listening"}, {ebiten.Key5, "thinking"}, {ebiten.Key6, "searching"},
	{ebiten.Key7, "working"}, {ebiten.Key8, "excited"}, {ebiten.Key9, "surprised"},
	{ebiten.Key0, "suspicious"}, {ebiten.KeyA, "angry"}, {ebiten.KeyD, "drowsy"},
	{ebiten.KeyH, "happy"}, {ebiten.KeyU, "curious"}, {ebiten.KeyF, "confused"},
	{ebiten.KeyR, "bored"}, {ebiten.KeyT, "proud"}, {ebiten.KeyY, "shy"},
	{ebiten.KeyG, "sad"}, {ebiten.KeyL, "laughing"}, {ebiten.KeyX, "scared"},
	{ebiten.KeyW, "playful"}, {ebiten.KeyZ, "celebrate"}, {ebiten.KeyK, "bouncing"},
	{ebiten.KeyI, "orbit"}, {ebiten.KeyN, "radar"}, {ebiten.KeyM, "progress"},
	{ebiten.KeyComma, "spawning"}, {ebiten.KeyPeriod, "humming"}, {ebiten.KeySlash, "loading"},
	{ebiten.KeySemicolon, "dictating"}, {ebiten.KeyQuote, "writing"}, {ebiten.KeyMinus, "sending"},
	{ebiten.KeyEqual, "receiving"},
}

func pressedStateKey() (string, bool) {
	for _, sk := range stateKeys {
		if inpututil.IsKeyJustPressed(sk.Key) {
			return sk.State, true
		}
	}
	return "", false
}

func (d *Demo) Draw(screen *ebiten.Image) {
	if d.parity != nil {
		d.drawParity(screen)
		return
	}
	// one bot, one black background: the reference's dark scheme (black ink ->
	// #FFFFFF, eyes cut out in the background colour).
	bg := color.RGBA{0, 0, 0, 255}
	vector.DrawFilledRect(screen, 0, 0, float32(d.winW), float32(d.winH), bg, false)

	white := hexColor("#ffffff")
	d.ren.Draw(screen, d.bigRes, float64(d.winW)/2, demoCenterY, demoElemPx, white, bg)

	snap := d.bigRes.Snap
	ebitenutil.DebugPrint(screen, fmt.Sprintf(
		"state: %s   eye: %d->%d   spin: %.2f  squash: %.3f  overlay: %s\n"+
			"[1-0,A..] state  [O]nboard  [S]pin  [B]ounce  [P]articles  [E]mph  [Space]shape  [click]poke  [Esc]quit",
		snap.State, snap.EyeFrom, snap.EyeTo, snap.Spin, snap.Squash, snap.Overlay))
}

// drawParity renders the big character alone on a square canvas that mirrors a
// clipped screenshot of the reference page's #bot <svg> box: the screenshot rect
// is the CSS box (190.4px) scaled by poseScale, so the 259-unit viewBox maps to
// pngSize/poseScale CSS px and the poseScale transform then fills pngSize.
func (d *Demo) drawParity(screen *ebiten.Image) {
	po := d.parity
	bg := hexColor("#f3efe6")
	vector.DrawFilledRect(screen, 0, 0, float32(d.winW), float32(d.winH), bg, false)
	ink := hexColor("#111111")
	sz := float64(po.pngSize)
	d.ren.Draw(screen, d.bigRes, sz/2, sz/2, sz/d.bigRes.PoseScale, ink, bg)

	if po.pngDir != "" && d.frame%po.pngEvery == 0 {
		d.savePNG(screen)
	}
}

func (d *Demo) savePNG(screen *ebiten.Image) {
	po := d.parity
	w, h := d.winW, d.winH
	pix := make([]byte, 4*w*h)
	screen.ReadPixels(pix)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := 4 * (y*w + x)
			// ebiten returns premultiplied RGBA; the canvas is opaque so copy directly
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pix[i], pix[i+1], pix[i+2], 255
		}
	}
	name := filepath.Join(po.pngDir, fmt.Sprintf("go_%04d.png", d.frame))
	f, err := os.Create(name)
	if err != nil {
		logger.Error("parity: write png", zap.String("path", name), zap.Error(err))
		return
	}
	defer f.Close()
	_ = png.Encode(f, img)
}

func (d *Demo) Layout(outsideWidth, outsideHeight int) (int, int) {
	return d.winW, d.winH
}
