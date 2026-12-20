package main

import (
	"image"
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/exp/textinput"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"go.uber.org/zap"
)

// The prompt box. Text arrives through Ebiten's experimental exp/textinput
// Composer, which drives the platform input method on every supported OS
// (Windows IMM, macOS NSTextInputClient, X11 XIM, iOS and Android soft
// keyboards, browser IMEs), so CJK composition works and the preedit is drawn
// inline. The committed text is drawn with AMLL's typography and motion
// language: the same unit scanner (Latin words whole, CJK runes one by one),
// the same font, the float-up entry and the emphasize glow of the lyric
// player, plus horizontal scrolling when the prompt outgrows the box.

const (
	promptBoxPadX = 12.0 // design px around the text inside the rounded box
	promptBoxPadY = 6.0
	promptBoxH    = 44.0
	promptRise    = 0.26 // seconds: a newly typed unit floats up into place
	promptGlow    = 0.9  // seconds: emphasize glow sweep on a new word
)

// promptUnit is one laid-out unit of the committed prompt text. x/w are render
// pixels relative to the text origin (before scrolling); at is the animation
// clock (seconds) when the unit appeared.
type promptUnit struct {
	text       string
	start, end int // byte offsets in the committed text
	x, w       float64
	at         float64
	em         bool // gets the AMLL emphasize glow while fresh
}

type promptEditor struct {
	text  []rune
	caret int // rune index into text

	// IME state (exp/textinput Composer).
	comp      string // preedit; empty when not composing
	compSelLo int    // byte range of the IME-side selection inside comp
	compSelHi int
	imeStart  int // byte bounds in text of the surrounding text given to the IME
	imeEnd    int
	composer  textinput.Composer

	units   []promptUnit
	totalW  float64 // committed text width, render px
	scrollX float64 // horizontal scroll, render px

	// caretRect reports the caret's rectangle in render/logical pixels for
	// the IME candidate window; ChatApp sets it (it needs the view and font).
	caretRect func() image.Rectangle
}

func newPromptEditor() *promptEditor {
	e := &promptEditor{}
	e.composer.OnNewSession = e.onNewSession
	e.composer.OnComposition = e.onComposition
	e.composer.OnCommit = e.onCommit
	return e
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func runeToByte(rs []rune, idx int) int {
	idx = clampInt(idx, 0, len(rs))
	n := 0
	for _, r := range rs[:idx] {
		n += runeLen(r)
	}
	return n
}

func byteToRune(rs []rune, off int) int {
	n := 0
	for i, r := range rs {
		if n >= off {
			return i
		}
		n += runeLen(r)
	}
	return len(rs)
}

func runeLen(r rune) int {
	switch {
	case r < 0x80:
		return 1
	case r < 0x800:
		return 2
	case r < 0x10000:
		return 3
	default:
		return 4
	}
}

func (e *promptEditor) str() string { return string(e.text) }

// ---------- IME callbacks ----------

func (e *promptEditor) onNewSession() *textinput.SessionOptions {
	cb := runeToByte(e.text, e.caret)
	s := e.str()
	e.imeStart, e.imeEnd = 0, len(s)
	var bounds image.Rectangle
	if e.caretRect != nil {
		bounds = e.caretRect()
	}
	return &textinput.SessionOptions{
		CaretBounds:     bounds,
		TextBeforeCaret: s[:cb],
		TextAfterCaret:  s[cb:],
	}
}

func (e *promptEditor) onComposition(c *textinput.Composition) {
	e.comp = c.Text()
	if e.comp == "" {
		e.compSelLo, e.compSelHi = 0, 0
		return
	}
	e.compSelLo, e.compSelHi = c.SelectionRangeInBytes()
	e.compSelLo = clampInt(e.compSelLo, 0, len(e.comp))
	e.compSelHi = clampInt(e.compSelHi, 0, len(e.comp))
}

func (e *promptEditor) onCommit(c *textinput.Commit) {
	s := e.str()
	if before, after := c.IsSurroundingTextReplaced(); before || after {
		nb, na := c.SurroundingText()
		newText := s[:e.imeStart] + nb + c.Text() + na + s[e.imeEnd:]
		e.text = []rune(newText)
		e.caret = byteToRune(e.text, e.imeStart+len(nb)+len(c.Text()))
		return
	}
	cb := runeToByte(e.text, e.caret)
	newText := s[:cb] + c.Text() + s[cb:]
	e.text = []rune(newText)
	e.caret = byteToRune(e.text, cb+len(c.Text()))
}

// update pumps one tick of IME events. When active is false (the debug panel
// owns the keyboard) any live session is confirmed and closed. The result
// reports whether the IME consumed this tick's input; when it did, the caller
// must not also act on the keys.
func (e *promptEditor) update(active bool) (handled bool) {
	if !active {
		e.composer.Confirm()
		return false
	}
	handled, err := e.composer.Update()
	if err != nil {
		logger.Error("textinput: update", zap.Error(err))
	}
	return handled
}

// ---------- editing (only when the IME did not consume the tick) ----------

// confirm ends any IME session first, committing an in-progress composition,
// as every caller-driven edit must (the session's captured bounds would go
// stale otherwise).
func (e *promptEditor) confirm() { e.composer.Confirm() }

func (e *promptEditor) backspace() {
	e.confirm()
	if e.caret > 0 {
		e.text = append(e.text[:e.caret-1], e.text[e.caret:]...)
		e.caret--
	}
}

func (e *promptEditor) deleteForward() {
	e.confirm()
	if e.caret < len(e.text) {
		e.text = append(e.text[:e.caret], e.text[e.caret+1:]...)
	}
}

func (e *promptEditor) moveCaret(delta int) {
	e.confirm()
	e.caret = clampInt(e.caret+delta, 0, len(e.text))
}

func (e *promptEditor) clear() {
	e.confirm()
	e.text = e.text[:0]
	e.caret = 0
}

// ---------- layout + animation ----------

// layout re-scans the committed text with AMLL's unit scanner and places the
// units in render pixels. Units that survive from the previous frame keep
// their appearance time; new or changed units start their entry animation at
// now. The horizontal scroll follows the caret smoothly (real time dtSec).
func (e *promptEditor) layout(face text.Face, now, dtSec, innerW, emPx float64) {
	s := e.str()
	units := scanUnits(s)
	spaceW := text.Advance(" ", face)
	old := e.units
	nu := make([]promptUnit, 0, len(units))
	x := 0.0
	for i, u := range units {
		if u.spaceBefore {
			x += spaceW
		}
		w := text.Advance(u.text, face)
		at := now
		if i < len(old) && old[i].text == u.text && old[i].start == u.start {
			at = old[i].at
		}
		nu = append(nu, promptUnit{
			text: u.text, start: u.start, end: u.end, x: x, w: w, at: at,
			em: shouldEmphasize(u.text, 1500),
		})
		x += w
	}
	e.units = nu
	e.totalW = text.Advance(s, face)

	// Keep the caret visible: scroll just enough that it sits inside the box
	// with a little margin on the right.
	cb := runeToByte(e.text, e.caret)
	caretX := e.caretX(face, cb)
	compW := 0.0
	if e.comp != "" {
		compW = text.Advance(e.comp, face)
		caretX += text.Advance(e.comp[:clampInt(e.compSelLo, 0, len(e.comp))], face)
	}
	total := e.totalW + compW
	target := 0.0
	if total > innerW {
		target = clampF(caretX-innerW+0.6*emPx, 0, total-innerW)
	}
	k := 1 - math.Exp(-dtSec*14)
	if k > 1 {
		k = 1
	}
	e.scrollX += (target - e.scrollX) * k
	if math.Abs(target-e.scrollX) < 0.05 {
		e.scrollX = target
	}
}

// caretX is the caret position in committed-text coordinates (render px) for
// the caret at byte offset cb.
func (e *promptEditor) caretX(face text.Face, cb int) float64 {
	s := e.str()
	for _, u := range e.units {
		if cb <= u.start {
			return u.x
		}
		if cb < u.end {
			return u.x + text.Advance(s[u.start:cb], face)
		}
	}
	return e.totalW
}

// ---------- drawing ----------

func roundRectPath(x, y, w, h, r float32) *vector.Path {
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	p := &vector.Path{}
	p.MoveTo(x+r, y)
	p.LineTo(x+w-r, y)
	p.QuadTo(x+w, y, x+w, y+r)
	p.LineTo(x+w, y+h-r)
	p.QuadTo(x+w, y+h, x+w-r, y+h)
	p.LineTo(x+r, y+h)
	p.QuadTo(x, y+h, x, y+h-r)
	p.LineTo(x, y+r)
	p.QuadTo(x, y, x+r, y)
	p.Close()
	return p
}

// drawPrompt paints the rounded prompt box, the committed text with its AMLL
// entry and glow animations, the IME preedit and the caret. Everything is
// placed in render pixels through a.view.
func (a *ChatApp) drawPrompt(screen *ebiten.Image) {
	e, v := a.editor, &a.view
	face := a.inputFace
	emPx := v.Len(chatInputPx)

	// rounded box
	bx := float32(v.X(chatInputX - promptBoxPadX))
	by := float32(v.Y(chatInputY - promptBoxPadY))
	bw := float32(v.Len(chatInputW + 2*promptBoxPadX))
	bh := float32(v.Len(promptBoxH))
	r := float32(v.Len(10))
	vector.FillPath(screen, roundRectPath(bx, by, bw, bh, r), nil, &vector.DrawPathOptions{ColorScale: colorScaleOf(color.RGBA{18, 19, 24, 255}, 1), AntiAlias: true})
	border := color.RGBA{52, 54, 64, 255}
	if a.ui.focused {
		border = color.RGBA{36, 38, 46, 255}
	}
	vector.StrokePath(screen, roundRectPath(bx, by, bw, bh, r), &vector.StrokeOptions{Width: float32(math.Max(1, v.Len(1.2))), LineJoin: vector.LineJoinRound}, &vector.DrawPathOptions{ColorScale: colorScaleOf(border, 1), AntiAlias: true})

	// text area (clipped so a long prompt scrolls inside the box)
	clip := image.Rect(int(math.Floor(v.X(chatInputX))), int(math.Floor(v.Y(chatInputY-4))), int(math.Ceil(v.X(chatInputX+chatInputW))), int(math.Ceil(v.Y(chatInputY+chatInputPx+8))))
	dst := screen.SubImage(clip).(*ebiten.Image)
	x0 := v.X(chatInputX) - e.scrollX
	y0 := v.Y(chatInputY)

	if len(e.text) == 0 && e.comp == "" {
		op := &text.DrawOptions{}
		op.GeoM.Translate(x0, y0)
		op.ColorScale.Scale(0.42, 0.44, 0.5, 1)
		text.Draw(dst, askPlaceholder, face, op)
	} else {
		s := e.str()
		cb := runeToByte(e.text, e.caret)
		caretX := e.caretX(face, cb)
		compW := 0.0
		if e.comp != "" {
			compW = text.Advance(e.comp, face)
		}
		now := a.animTime
		// committed units: each rises into place and emphasized words glow
		for _, u := range e.units {
			age := now - u.at
			if age < 0 {
				age = 0
			}
			p := clampF(age/promptRise, 0, 1)
			dy := (1 - easeOut(p)) * 0.16 * emPx
			alpha := 0.45 + 0.55*p
			if u.em && age < promptGlow {
				gp := age / promptGlow
				env := empEasing(clampF(gp/0.5, 0, 1)) * (1 - easeOut(clampF((gp-0.5)/0.5, 0, 1)))
				if env > 0.01 {
					a.promptGlowText(dst, clip, u.text, x0+u.x, y0+dy, v.Len(2.4+1.6*env), 0.55*env)
				}
			}
			drawUnit := func(txt string, ux float64) {
				op := &text.DrawOptions{}
				op.GeoM.Translate(x0+ux, y0+dy)
				op.ColorScale.Scale(float32(alpha), float32(alpha), float32(alpha), float32(alpha))
				text.Draw(dst, txt, face, op)
			}
			switch {
			case cb > u.start && cb < u.end:
				// the caret splits this unit: the preedit sits between the halves
				left := s[u.start:cb]
				drawUnit(left, u.x)
				drawUnit(s[cb:u.end], u.x+text.Advance(left, face)+compW)
			case cb <= u.start:
				drawUnit(u.text, u.x+compW)
			default:
				drawUnit(u.text, u.x)
			}
		}
		// IME preedit: tinted text, active clause underlined (whole preedit
		// when the IME marks no selection)
		if e.comp != "" {
			px := x0 + caretX
			op := &text.DrawOptions{}
			op.GeoM.Translate(px, y0)
			op.ColorScale.Scale(0.62, 0.74, 1.0, 1)
			text.Draw(dst, e.comp, face, op)
			lo, hi := e.compSelLo, e.compSelHi
			if hi <= lo {
				lo, hi = 0, len(e.comp)
			}
			ux0 := px + text.Advance(e.comp[:lo], face)
			ux1 := px + text.Advance(e.comp[:hi], face)
			uy := float32(v.Y(chatInputY + chatInputPx + 3))
			vector.StrokeLine(screen, float32(ux0), uy, float32(ux1), uy, float32(math.Max(1.5, v.Len(1.6))), color.RGBA{130, 165, 255, 255}, true)
		}
		// caret at the IME selection start, solid while composing, blinking idle
		if e.comp != "" || int(a.time*2)%2 == 0 {
			cx := x0 + caretX
			if e.comp != "" {
				cx += text.Advance(e.comp[:clampInt(e.compSelLo, 0, len(e.comp))], face)
			}
			cw := math.Max(2, v.Len(2))
			vector.DrawFilledRect(screen, float32(cx+cw*0.5), float32(v.Y(chatInputY+4)), float32(cw), float32(v.Len(chatInputPx+4)), color.RGBA{255, 255, 255, 255}, false)
		}
	}
}

// promptGlowText blurs txt and adds it onto dst (a clipped sub-image) with
// the given alpha — the prompt's take on AMLL's emphasize glow, using the
// same separable blur shader as the lyric player.
func (a *ChatApp) promptGlowText(dst *ebiten.Image, clip image.Rectangle, txt string, x, y, sigma, alpha float64) {
	w, h := clip.Dx(), clip.Dy()
	if w <= 0 || h <= 0 || alpha <= 0.004 {
		return
	}
	if a.glowA == nil || a.glowA.Bounds().Dx() != w || a.glowA.Bounds().Dy() != h {
		a.glowA = ebiten.NewImage(w, h)
		a.glowB = ebiten.NewImage(w, h)
	}
	a.glowA.Clear()
	op := &text.DrawOptions{}
	op.GeoM.Translate(x-float64(clip.Min.X), y-float64(clip.Min.Y))
	text.Draw(a.glowA, txt, a.inputFace, op)
	hopt := &ebiten.DrawRectShaderOptions{
		Blend:    ebiten.BlendCopy,
		Images:   [4]*ebiten.Image{a.glowA},
		Uniforms: map[string]any{"Dir": []float32{1, 0}, "Radius": float32(sigma)},
	}
	a.glowB.DrawRectShader(w, h, a.sh.blur, hopt)
	vopt := &ebiten.DrawRectShaderOptions{
		Blend:    ebiten.BlendCopy,
		Images:   [4]*ebiten.Image{a.glowB},
		Uniforms: map[string]any{"Dir": []float32{0, 1}, "Radius": float32(sigma)},
	}
	a.glowA.DrawRectShader(w, h, a.sh.blur, vopt)
	dop := &ebiten.DrawImageOptions{Blend: ebiten.BlendLighter}
	dop.GeoM.Translate(float64(clip.Min.X), float64(clip.Min.Y))
	dop.ColorScale.Scale(float32(alpha), float32(alpha), float32(alpha), float32(alpha))
	dst.DrawImage(a.glowA, dop)
}
