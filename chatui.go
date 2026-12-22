package main

import (
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"go.uber.org/zap"
)

const (
	// Design space the layout is authored in.
	chatWinW = 1120
	chatWinH = 600

	// Default window size in physical pixels; view.go maps it to Ebiten's
	// screen coordinates and letterboxes the design space inside it.
	chatWindowW = 1920
	chatWindowH = 1080

	chatBotCx = 205.0
	chatBotCy = 300.0
	chatBotPx = 262.0

	// lyric column: text starts at chatColX+amPadX*amFontSize = 430
	chatColX    = 390.0
	chatColY    = 62.0
	chatViewW   = 700.0
	chatViewH   = 424.0
	chatInputX  = 430.0
	chatInputW  = 600.0
	chatInputY  = 516.0
	chatInputPx = 26.0

	// Settings link under the prompt box; it opens the debugui settings panel.
	configLinkX = 968.0
	configLinkY = 560.0
	configLinkW = 74.0
	configLinkH = 24.0
	chatUIPx    = 15.0
)

type chatAppOpts struct {
	adkURL, adkApp, adkUser, adkSession string
	llmURL, llmModel, llmKey            string
	eino                                bool // Eino ReAct agent backend (network tools only); on by default
	offline                             bool // use the offline demo replies
	showUI                              bool
	ask                                 string
	askAt                               int
	shotPath                            string
	shotAt                              int
	resSpec                             string
}

type ChatApp struct {
	geo     *Geo
	ren     *Renderer
	bot     *Character
	res     *PaintResult
	lyric   *AmLyricPlayer
	font    *text.GoTextFaceSource // lyric font source; inputFace is its prompt size
	sh      *lyricShaders
	ctrl    *chatController
	demo    *demoBackend // non-nil when the local demo backend drives the stream
	ui      llmPanel     // debugui window for the LLM endpoint
	view    view         // design space -> render buffer mapping (render resolution)
	editor  *promptEditor
	persist bool // write API settings to disk on Apply

	winW, winH  int
	windowSized bool // default window size applied on the first Layout
	opts        chatAppOpts

	focusKnown bool
	winFocused bool
	inputBuf   []rune // AppendInputChars scratch buffer

	inputFace    *text.GoTextFace // prompt font at chatInputPx * view.scale
	uiFace       *text.GoTextFace // settings button label at chatUIPx * view.scale
	appliedScale float64          // view.scale the lyric player / inputFace were built for
	animSpeed    float64          // debug panel: animation speed multiplier
	animTime     float64          // animation clock (seconds), advances at animSpeed
	glowA, glowB *ebiten.Image    // prompt glow blur scratch buffers
	configHover  bool

	// Last lyric content, replayed when the render resolution rebuilds the
	// lyric player at a new scale.
	lastVisible string
	lastCues    []amCue
	lastDone    bool

	time         float64
	frame        int
	lastNow      time.Time
	fixedDT      bool // screenshot runs step a fixed 1/60 s so frames are reproducible
	lastGen      int
	prevStat     chatStatus
	cued         bool // the model's cues own the face for the current answer
	relaxAt      float64
	relaxing     bool // waiting for the karaoke sweep to rest before idling
	relaxPending bool // holding the last expression until relaxAt
	showingThink bool // lyric column currently rolls the thinking text
	thinkAt      float64
	poke         pokes
	shotDone     bool
}

func newChatApp(geo *Geo, ren *Renderer, opts chatAppOpts) (*ChatApp, error) {
	if opts.adkURL == "" && !opts.offline && opts.llmURL == "" && opts.llmModel == "" && opts.llmKey == "" {
		s, err := loadSettings()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Warn("settings: load failed", zap.Error(err))
		}
		if s.Base != "" && s.Model != "" {
			opts.llmURL, opts.llmModel, opts.llmKey = s.Base, s.Model, s.Key
			logger.Info("settings: loaded", zap.String("base", s.Base), zap.String("model", s.Model))
		}
	}
	src, _, err := loadLyricFont()
	if err != nil {
		return nil, err
	}
	sh, err := newLyricShaders()
	if err != nil {
		return nil, err
	}
	bot := NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "hold", LoginWrap: true, Seed: 42})
	bot.setState("idle", true)

	var backend chatBackend
	var demo *demoBackend
	if opts.adkURL == "" && opts.llmURL != "" && opts.llmModel == "" {
		return nil, errors.New("-model is required together with -llm")
	}
	switch {
	case opts.adkURL != "":
		backend = newADKBackend(opts.adkURL, opts.adkApp, opts.adkUser, opts.adkSession)
	case opts.offline:
		demo = &demoBackend{}
		backend = demo
	case opts.llmURL != "" && opts.eino:
		eb, err := buildEinoBackend(opts.llmURL, opts.llmModel, opts.llmKey)
		if err != nil {
			return nil, err
		}
		backend = eb
	case opts.llmURL != "":
		backend = newOpenAIBackend(opts.llmURL, opts.llmModel, opts.llmKey)
	default:
		backend = &setupBackend{}
	}
	a := &ChatApp{
		geo:          geo,
		ren:          ren,
		bot:          bot,
		lyric:        NewAmLyricPlayer(src, chatViewW, chatViewH, sh),
		font:         src,
		sh:           sh,
		inputFace:    &text.GoTextFace{Source: src, Size: chatInputPx},
		uiFace:       &text.GoTextFace{Source: src, Size: chatUIPx},
		ctrl:         newChatController(backend),
		demo:         demo,
		winW:         chatWinW,
		winH:         chatWinH,
		opts:         opts,
		fixedDT:      opts.shotPath != "",
		prevStat:     chatIdle,
		ui:           newLLMPanel(opts.llmURL, opts.llmModel, opts.llmKey, opts.showUI),
		editor:       newPromptEditor(),
		animSpeed:    1,
		appliedScale: 1,
		persist:      true,
	}
	a.view.layout(chatWinW, chatWinH)
	a.ui.eino = opts.eino && opts.adkURL == ""
	a.lyric.OnCue = a.applyCue
	a.editor.caretRect = a.promptCaretRect
	if opts.resSpec != "" {
		if p, ok := parseResolution(opts.resSpec); ok {
			a.ui.resIdx = resolutionIndex(p)
		} else {
			logger.Warn("invalid -res, using auto", zap.String("res", opts.resSpec))
		}
	}
	if opts.llmURL != "" {
		a.fetchModels()
	}
	return a, nil
}

// applyCue runs a model-directed cue (cues.go) when the karaoke clock reaches
// the text after the tag.
func (a *ChatApp) applyCue(c amCue) {
	a.cued = true
	if c.kind == cueAction {
		switch c.name {
		case "spin":
			a.bot.SpinOnce(1)
		case "bounce":
			a.bot.BounceOnce()
		case "burst":
			a.bot.BurstOnce()
		}
		return
	}
	a.poke.cancel()
	a.bot.setState(c.name, false)
}

// overBot reports whether the cursor at (mx, my) in render-buffer coordinates
// is on the character. A visible config panel sits above it and owns its clicks.
func (a *ChatApp) overBot(mx, my int) bool {
	if a.ui.visible {
		ds := a.view.debugScale
		panel := image.Rect(llmPanelRect.Min.X*ds, llmPanelRect.Min.Y*ds, llmPanelRect.Max.X*ds, llmPanelRect.Max.Y*ds)
		if image.Pt(mx, my).In(panel) {
			return false
		}
	}
	dx, dy := a.view.toDesign(float64(mx), float64(my))
	return inCircle(dx, dy, chatBotCx, chatBotCy, botHitRadius(chatBotPx))
}

func (a *ChatApp) overConfig(mx, my int) bool {
	dx, dy := a.view.toDesign(float64(mx), float64(my))
	return dx >= configLinkX && dx <= configLinkX+configLinkW &&
		dy >= configLinkY && dy <= configLinkY+configLinkH
}

// drawConfigLink paints the settings link under the prompt box. It brightens
// on hover, and stays bright while no endpoint is configured so the way out of
// the guide reply is visible.
func (a *ChatApp) drawConfigLink(screen *ebiten.Image) {
	v := &a.view
	x, y := v.X(configLinkX), v.Y(configLinkY)
	w, h := v.Len(configLinkW), v.Len(configLinkH)
	label := "API 设置"
	if a.ui.visible {
		label = "收起设置"
	}
	col := color.RGBA{128, 134, 148, 255}
	if a.ctrl.BackendName() == "unconfigured" {
		col = color.RGBA{214, 220, 232, 255}
	}
	if a.configHover {
		col = color.RGBA{255, 255, 255, 255}
	}
	m := a.uiFace.Metrics()
	lw := text.Advance(label, a.uiFace)
	op := &text.DrawOptions{}
	op.GeoM.Translate(x+w-lw, y+(h-(m.HAscent+m.HDescent))/2+m.HAscent)
	op.ColorScale.ScaleWithColor(col)
	text.Draw(screen, label, a.uiFace, op)
}

// pokeBot hops, bursts confetti and shows a reaction face that holds briefly
// before the previous face returns.
func (a *ChatApp) pokeBot() {
	a.poke.poke(a.bot, a.time)
}

func (a *ChatApp) botRectW() float64 {
	return chatBotPx * poseScale(a.bot.shapeName)
}

// applyViewScale rebuilds the scale-dependent lyric player and prompt font
// when the render resolution changed.
func (a *ChatApp) applyViewScale() {
	s := a.view.scale
	if s == a.appliedScale {
		return
	}
	a.appliedScale = s
	a.inputFace = &text.GoTextFace{Source: a.font, Size: chatInputPx * s}
	a.uiFace = &text.GoTextFace{Source: a.font, Size: chatUIPx * s}
	p := NewAmLyricPlayerScaled(a.font, chatViewW, chatViewH, a.sh, s)
	p.OnCue = a.applyCue
	if a.lastVisible != "" || len(a.lastCues) > 0 || a.lastDone {
		p.SetCues(a.lastCues)
		p.SetText(a.lastVisible)
		p.SetStreamDone(a.lastDone)
	}
	a.lyric = p
	a.glowA, a.glowB = nil, nil
}

// promptCaretRect is where the IME anchors its candidate window: the caret in
// render pixels, one line tall.
func (a *ChatApp) promptCaretRect() image.Rectangle {
	e := a.editor
	x := a.view.X(chatInputX) - e.scrollX + e.caretX(a.inputFace, runeToByte(e.text, e.caret))
	if e.comp != "" {
		x += text.Advance(e.comp[:clampInt(e.compSelLo, 0, len(e.comp))], a.inputFace)
	}
	y := a.view.Y(chatInputY)
	return image.Rect(int(x), int(y), int(x)+1, int(y)+int(math.Ceil(a.view.Len(chatInputPx))))
}

func (a *ChatApp) Update() error {
	// TPS is synced to the display, so dt comes from the real clock.
	dt := 1.0 / 60.0
	if !a.fixedDT {
		now := time.Now()
		if !a.lastNow.IsZero() {
			dt = now.Sub(a.lastNow).Seconds()
			if dt < 0 {
				dt = 0
			}
			if dt > 0.1 {
				dt = 0.1
			}
		}
		a.lastNow = now
	}
	a.time += dt
	a.frame++
	animDt := dt * a.animSpeed
	a.animTime += animDt

	if a.shotDone {
		return ebiten.Termination
	}
	if a.opts.shotPath != "" && a.opts.shotAt > 0 && a.frame > a.opts.shotAt {
		return ebiten.Termination
	}

	// Layout ran before Update, so scaled resources can be rebuilt here.
	a.applyViewScale()

	if inpututil.IsKeyJustPressed(ebiten.KeyF11) {
		ebiten.SetFullscreen(!ebiten.IsFullscreen())
	}

	if a.opts.ask != "" && a.frame == a.opts.askAt {
		a.send(a.opts.ask)
	}

	// debugui config panel; a focused text field owns the keyboard
	a.updateUI()

	mx, my := ebiten.CursorPosition()
	overBot := a.overBot(mx, my)
	if overBot && inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		a.pokeBot()
	}
	a.configHover = a.overConfig(mx, my)
	if a.configHover && inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		a.ui.visible = !a.ui.visible
		a.ui.focused = false
		logger.Info("panel: toggle", zap.Bool("visible", a.ui.visible))
	}
	a.updateCursorShape(mx, my, overBot)

	focused := ebiten.IsFocused()
	if !a.focusKnown || focused != a.winFocused {
		a.focusKnown, a.winFocused = true, focused
		logger.Info("ime: window focus", zap.Bool("focused", focused), zap.Int("frame", a.frame))
	}

	// The IME owns text entry; when it consumed the tick the prompt ignores
	// Enter, Backspace and Esc so editing keys never leak into the chat. The
	// session is only held while the prompt owns the keyboard: starting one in
	// a window that cannot take keys yet leaves a session the OS never feeds.
	editing := !a.ui.focused && a.winFocused
	imeHandled := false
	if editing {
		imeHandled = a.editor.update(true)
		// Plain-keyboard fallback. Ebitengine's own char stream carries typed
		// text whenever the IME session is not the active input target (the two
		// share one first responder, so a key never reaches both). Drain it every
		// tick so late characters cannot surface later, and apply it only when
		// the IME left this tick untouched: a commit (even one whose key also
		// passes through) or a live preedit means the composer already inserted
		// it, and inserting the chars too would double the text.
		a.inputBuf = ebiten.AppendInputChars(a.inputBuf[:0])
		if !imeHandled && !a.editor.committed && a.editor.comp == "" {
			a.editor.typeRunes(a.inputBuf)
		}
		if !imeHandled {
			if inpututil.IsKeyJustPressed(ebiten.KeyBackspace) {
				a.editor.backspace()
			}
			if inpututil.IsKeyJustPressed(ebiten.KeyDelete) {
				a.editor.deleteForward()
			}
			if inpututil.IsKeyJustPressed(ebiten.KeyLeft) {
				a.editor.moveCaret(-1)
			}
			if inpututil.IsKeyJustPressed(ebiten.KeyRight) {
				a.editor.moveCaret(1)
			}
			if inpututil.IsKeyJustPressed(ebiten.KeyHome) {
				a.editor.moveCaret(-len(a.editor.text))
			}
			if inpututil.IsKeyJustPressed(ebiten.KeyEnd) {
				a.editor.moveCaret(len(a.editor.text))
			}
			if (inpututil.IsKeyJustPressed(ebiten.KeyEnter) || inpututil.IsKeyJustPressed(ebiten.KeyNumpadEnter)) && len(a.editor.text) > 0 {
				a.editor.confirm()
				prompt := a.editor.str()
				a.editor.clear()
				a.send(prompt)
			}
		}
	} else {
		// The debug panel owns the keyboard, or the window is unfocused;
		// release the IME session and drop plain-keyboard input.
		a.editor.update(false)
		a.inputBuf = ebiten.AppendInputChars(a.inputBuf[:0])
	}
	if !imeHandled && inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
		return ebiten.Termination
	}
	// The AMLL unit scanner lays out the prompt; scroll follows the caret in
	// real time so typing stays responsive at any animation speed.
	a.editor.layout(a.inputFace, a.animTime, dt, a.view.Len(chatInputW), a.view.Len(chatInputPx))

	if a.demo != nil {
		a.demo.Tick(dt * 1000)
	}
	a.syncChat()
	a.lyric.Update(animDt * 1000)
	// After the answer: wait for the karaoke sweep to rest, hold the last
	// expression for 3s, then settle back to idle.
	if a.relaxing && a.lyric.AtRest() && !a.showingThink {
		a.relaxing = false
		a.relaxPending = true
		a.relaxAt = a.time + 3.0
	}
	if a.relaxPending && a.time >= a.relaxAt && !a.poke.active {
		a.relaxPending = false
		a.bot.setState("idle", false)
	}
	// A poke restores the face it interrupted; if the answer already rested,
	// give the restored expression a beat before settling to idle.
	if a.poke.expire(a.bot, a.time) && a.relaxPending {
		a.relaxAt = a.time + 1.5
	}

	// pointer gaze (normalized to the bot's rect width like the reference)
	w := a.botRectW()
	if mx != 0 || my != 0 {
		dx, dy := a.view.toDesign(float64(mx), float64(my))
		a.bot.SetPointer((dx-chatBotCx)/w, (dy-chatBotCy)/w)
	} else {
		a.bot.ClearPointer()
	}
	a.bot.SetRectWidth(w)
	a.res = a.bot.Tick(animDt)
	return nil
}

func (a *ChatApp) send(prompt string) {
	if prompt == "" {
		return
	}
	a.poke.cancel()
	a.bot.SetMode("hold")
	a.ctrl.Send(prompt)
}

// updateCursorShape shows a pointer over clickable targets and a text caret
// over the prompt box.
func (a *ChatApp) updateCursorShape(mx, my int, overBot bool) {
	v := &a.view
	inInput := float64(mx) >= v.X(chatInputX-promptBoxPadX) && float64(mx) <= v.X(chatInputX+chatInputW+promptBoxPadX) &&
		float64(my) >= v.Y(chatInputY-promptBoxPadY) && float64(my) <= v.Y(chatInputY-promptBoxPadY+promptBoxH)
	switch {
	case overBot || a.configHover:
		ebiten.SetCursorShape(ebiten.CursorShapePointer)
	case inInput && !a.ui.focused:
		ebiten.SetCursorShape(ebiten.CursorShapeText)
	default:
		ebiten.SetCursorShape(ebiten.CursorShapeDefault)
	}
}

func (a *ChatApp) syncChat() {
	s := a.ctrl.Snapshot()
	if s.Gen != a.lastGen {
		a.lastGen = s.Gen
		a.lyric.Reset()
		a.cued = false
		a.relaxing = false
		a.relaxPending = false
		a.poke.cancel()
		a.showingThink = false
		a.thinkAt = 0
	}
	visible, cues, done, thinking := lyricContent(s)
	if thinking {
		// No answer yet: the reasoning text and tool notes roll through the
		// lyric column in the same AMLL style.
		if !a.showingThink || visible != a.lastVisible {
			a.thinkAt = a.time
		}
		a.showingThink = true
		a.lastVisible, a.lastCues, a.lastDone = visible, nil, false
		a.lyric.SetCues(nil)
		a.lyric.SetText(visible)
		a.lyric.SetStreamDone(false)
		a.lyric.SetSpeed(thinkClockSpeed)
		a.lyric.SetChase(true)
		a.lyric.SetOpacity(a.thinkOpacity())
	} else if hold := a.showingThink && s.Thinking != "" && a.time-a.thinkAt < thinkMinShow; hold {
		// The answer started while a fresh thinking note is still on stage: let
		// it stay for a beat so it does not flash by unread. SetText then resets
		// the player because the new text is not a prefix of the old.
		thinkText, _ := splitCues(s.Thinking)
		a.lastVisible, a.lastCues, a.lastDone = thinkText, nil, true
		a.lyric.SetStreamDone(true)
		a.lyric.SetText(thinkText)
		a.lyric.SetSpeed(thinkClockSpeed)
		a.lyric.SetChase(true)
		a.lyric.SetOpacity(a.thinkOpacity())
	} else {
		a.showingThink = false
		a.lastVisible, a.lastCues, a.lastDone = visible, cues, done
		a.lyric.SetCues(cues)
		a.lyric.SetText(visible)
		a.lyric.SetStreamDone(done)
		a.lyric.SetSpeed(1)
		a.lyric.SetChase(false)
		a.lyric.SetOpacity(1)
	}
	if s.Status == a.prevStat {
		return
	}
	a.prevStat = s.Status
	switch s.Status {
	case chatWaiting:
		a.bot.SetMode("hold")
		a.bot.setState("thinking", false)
	case chatStreaming:
		if !a.cued {
			// Fallback for backends that send no cues; model cues own the face
			// once they appear.
			a.bot.setState("working", false)
		}
	case chatDone:
		if s.Err != nil {
			a.bot.setState("confused", false)
			a.relaxPending = true
			a.relaxAt = a.time + 3.0
		} else if !a.cued {
			a.bot.setState("happy", false)
		}
		a.relaxing = s.Err == nil
	}
}

// thinkMinShow is how long (animation-clock seconds) the newest thinking text
// stays on stage before the answer may replace it.
const thinkMinShow = 1.0

// The player chases the stream while thinking, so the highlight follows the
// model's output speed instead of the reading schedule, never slower than
// thinkClockSpeed. The column breathes in opacity over thinkPulsePeriod to
// read as "still thinking"; the answer takes over at speed 1, full opacity.
const (
	thinkClockSpeed  = 2.5
	thinkOpacityMin  = 0.45
	thinkPulsePeriod = 1.4
)

func (a *ChatApp) thinkOpacity() float64 {
	phase := math.Mod(a.animTime/thinkPulsePeriod, 1)
	return thinkOpacityMin + (1-thinkOpacityMin)*(0.5-0.5*math.Cos(2*math.Pi*phase))
}

// lyricContent picks what the lyric column shows: the answer once there is
// text, otherwise the thinking text with cue tags stripped. thinking reports
// which of the two is shown.
func lyricContent(s chatSnapshot) (text string, cues []amCue, done, thinking bool) {
	visible, cues := splitCues(s.Answer)
	if s.Status == chatDone {
		visible, cues = splitCuesFinal(s.Answer)
	}
	if visible == "" && s.Thinking != "" {
		think, _ := splitCues(s.Thinking)
		return think, nil, false, true
	}
	return visible, cues, s.Status == chatDone, false
}

func (a *ChatApp) Draw(screen *ebiten.Image) {
	b := screen.Bounds()
	bg := color.RGBA{0, 0, 0, 255}
	vector.DrawFilledRect(screen, 0, 0, float32(b.Dx()), float32(b.Dy()), bg, false)

	white := hexColor("#ffffff")
	v := &a.view
	a.ren.Draw(screen, a.res, v.X(chatBotCx), v.Y(chatBotCy), v.Len(chatBotPx), white, bg)

	a.lyric.Draw(screen, v.X(chatColX), v.Y(chatColY))

	a.drawPrompt(screen)
	a.drawConfigLink(screen)
	if a.ui.visible {
		a.ui.ui.Draw(screen)
	}

	if a.opts.shotPath != "" && a.frame == a.opts.shotAt && !a.shotDone {
		a.saveShot(screen)
		a.shotDone = true
	}
}

func (a *ChatApp) saveShot(screen *ebiten.Image) {
	b := screen.Bounds()
	w, h := b.Dx(), b.Dy()
	pix := make([]byte, 4*w*h)
	screen.ReadPixels(pix)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := 4 * (y*w + x)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pix[i], pix[i+1], pix[i+2], 255
		}
	}
	f, err := os.Create(a.opts.shotPath)
	if err != nil {
		logger.Error("shot: create png", zap.String("path", a.opts.shotPath), zap.Error(err))
		return
	}
	defer f.Close()
	_ = png.Encode(f, img)
}
