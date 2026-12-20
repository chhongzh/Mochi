// AmLyricPlayer ports the lyric animation of amll-dev/applemusic-like-lyrics
// (packages/core/src/lyric-player) to Ebiten: the 0.35-aligned line layout,
// the analytic per-line springs and stagger delays, the highlight timeline
// (a sung line stays highlighted until the next line starts), the 0.2 / 0.4 /
// 0.85 alpha model with plus-lighter layers, blur levels by line distance,
// the per-word karaoke mask of WebMaskAnimator (each word's own padded CSS
// mask, a 0.5·height fade front, word 0 moving w+1.5 fades, middle words w,
// the last word w+0.5 fades), the per-word float rise and the per-character
// emphasize glow. Blur and wipe are Kage shaders.
//
// AMLL reads word timings from the song; a chat stream has none, so the
// player schedules them itself. Every karaoke unit gets a reading-speed
// duration (Latin words by length, CJK runes one by one, pauses after
// punctuation and paragraphs) and the clock sweeps that schedule at 1x while
// text is scarce, speeding up to amClockBoostMax as the already-streamed
// backlog grows. The clock never runs past the streamed text, so a slow model
// leaves the highlight resting on its newest word, and a fast model never
// drags the highlight more than about a line behind what is on screen.
//
// Not ported: ruby/roman sub-lines, duet and background vocals, interludes,
// the bottom line, the line balancer, seek/scroll interaction, end-of-song
// highlight flush (the chat answer rests on its highlighted last line).
package main

import (
	"bytes"
	"math"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"golang.org/x/image/font/gofont/goregular"
)

const (
	amFontSize    = 40.0
	amLineHeight  = 1.2  // word box height used for the mask fade (1 line box)
	amPadY        = 0.4  // .lyricLineWrapper padding-block (em)
	amPadX        = 1.0  // --lyric-line-padding-x (em)
	amWordPadEm   = 1.0  // .lyricMainLine span padding: 1em (with margin -1em)
	amAlignPos    = 0.35 // layoutConfig.alignPosition
	amWordFadeW   = 0.5  // wordFadeWidth: fade front = word height * 0.5
	amFloatUp     = 0.05 // float keyframe: translateY(-0.05em)
	amImgPad      = 34   // image padding around the line box for blur/glow bleed
	amAlphaDim    = 0.2  // lyricMainLineDim opacity / dark rest alpha
	amAlphaBase   = 0.4  // --dark-mask-alpha while gradientMask is on
	amAlphaActive = 0.85 // wrapper opacity of highlighted lines
	amInactiveSc  = 0.97 // scale of non-active lines
	amStaggerStep = 0.05 // calcLayout baseDelay (s)
	amNarrowW     = 1024 // resolveBlurLevel scales blur by 0.8 at or below this width

	// Reading-speed schedule (chat clock; AMLL takes these from the song).
	// At 1x: about 3.1 Latin words/s and 5.5 CJK runes/s.
	amCJKUnitMs     = 160.0  // per CJK rune
	amCJKPunctMs    = 70.0   // CJK punctuation attached to a unit
	amLatinBaseMs   = 130.0  // per Latin word
	amLatinCharMs   = 32.0   // per Latin character
	amCJKGapMs      = 20.0   // gap before a CJK unit
	amLatinGapMs    = 30.0   // gap before a Latin unit
	amClausePauseMs = 150.0  // after , ; : 、 ，
	amSentPauseMs   = 300.0  // after . ! ? … 。！？
	amParaPauseMs   = 450.0  // paragraph break
	amMinLineMs     = 1200.0 // shortest time a line stays highlighted (1x schedule)

	// Adaptive catch-up. The clock runs at 1x while the backlog (scheduled
	// text not swept yet) is under amBacklogLowMs and speeds up linearly to
	// amClockBoostMax at amBacklogHighMs.
	amBacklogLowMs  = 400.0
	amBacklogHighMs = 2400.0
	amClockBoostMax = 1.8

	// Thinking chase (SetChase). While the model is thinking the lyrics follow
	// the stream instead of the reading schedule: the clock runs at
	// (backlog + amChaseSlackMs) / amChaseMs times real time, i.e. it closes
	// the backlog of newly streamed text with an amChaseMs time constant (and
	// snaps onto the end once it is within a few milliseconds), up to
	// amChaseMaxRate and never slower than the speed multiplier.
	amChaseMs      = 40.0
	amChaseSlackMs = 40.0
	amChaseMaxRate = 240.0
)

// ---------- easing ----------

type easeFn func(float64) float64

func cubicBezier(x1, y1, x2, y2 float64) easeFn {
	return func(x float64) float64 {
		if x <= 0 {
			return 0
		}
		if x >= 1 {
			return 1
		}
		lo, hi := 0.0, 1.0
		for i := 0; i < 40; i++ {
			t := (lo + hi) / 2
			xt := 3*(1-t)*(1-t)*t*x1 + 3*(1-t)*t*t*x2 + t*t*t
			if xt < x {
				lo = t
			} else {
				hi = t
			}
		}
		t := (lo + hi) / 2
		return 3*(1-t)*(1-t)*t*y1 + 3*(1-t)*t*t*y2 + t*t*t
	}
}

var (
	easeCSS    = cubicBezier(0.25, 0.1, 0.25, 1) // CSS `ease`
	easeOut    = cubicBezier(0, 0, 0.58, 1)      // CSS `ease-out`
	empInEase  = cubicBezier(0.2, 0.4, 0.58, 1)  // emphasize glow in
	empOutEase = cubicBezier(0.3, 0.0, 0.58, 1)  // emphasize glow out
)

func empEasing(x float64) float64 {
	if x < 0.5 {
		return empInEase(x / 0.5)
	}
	return 1 - empOutEase((x-0.5)/0.5)
}

// ---------- transitions (CSS transition equivalent) ----------

type amTrans struct {
	from, to float64
	t0, dur  float64
	ease     easeFn
}

func (tr *amTrans) Value(now float64) float64 {
	if tr.dur <= 0 || now >= tr.t0+tr.dur {
		return tr.to
	}
	if now <= tr.t0 || tr.to == tr.from {
		return tr.from
	}
	return tr.from + (tr.to-tr.from)*tr.ease((now-tr.t0)/tr.dur)
}

func (tr *amTrans) Target(to, dur float64, ease easeFn, now float64) {
	if tr.to == to && tr.ease != nil {
		return
	}
	tr.from = tr.Value(now)
	tr.to = to
	tr.t0 = now
	tr.dur = dur
	tr.ease = ease
}

func (tr *amTrans) Snap(v float64) {
	tr.from, tr.to, tr.t0, tr.dur, tr.ease = v, v, 0, 0, nil
}

// ---------- model ----------

type amChar struct {
	text    string
	x, w    float64
	baseRel float64 // enable-relative offset (ms) for both clocks below
	gT, fT  float64 // glow / emphasize-float clocks (ms since the char's delay start)
}

type amWord struct {
	text   string
	off    int     // byte offset of text in the visible (tag-stripped) answer
	x, w   float64 // layout position inside the line box (px)
	start  float64
	end    float64
	dur    float64 // scheduled duration (ms) before holdLine extensions
	em     bool
	emAmt  float64
	emBlur float64
	emDu   float64
	emLast bool
	chars  []amChar
	baseT  float64 // word.start relative to the enable moment
	floatT float64 // float clock (ms)
	floatD float64 // float duration (ms)
}

type amLine struct {
	words      []amWord
	width      float64
	start, end float64
	h          float64

	posY  *AmSpring
	scale *AmSpring

	reached  bool // the karaoke clock has reached this line (it entered `added`)
	gradient bool // current renderMode (GRADIENT == highlighted/active)
	enAt     float64
	animMs   float64
	instant  bool // created mid-answer: take the first layout slot at once

	g    amTrans // 0 = solid rest, 1 = gradientMask
	wr   amTrans // wrapper opacity (0.85 highlighted / 1)
	blur amTrans // px

	restImg *ebiten.Image
	restOK  bool
	animImg *ebiten.Image
	glowImg *ebiten.Image
	glowOn  bool
	glowSig float64
}

type AmLyricPlayer struct {
	face text.Face
	sh   *lyricShaders

	k                         float64 // render scale: design px -> render px (1 = design size)
	imgPad                    float64 // image padding around a line box, scaled with k
	F, lh, padY, wordH, fadeW float64
	spaceW                    float64
	ascent, descent           float64
	viewW, viewH              float64
	textX, maxW               float64
	imgW, imgH                int

	colBuf, bufA, bufB *ebiten.Image
	wipeVerts          []ebiten.Vertex
	wipeIdx            []uint16

	raw         string
	pendStart   int // byte offset in raw where uncommitted text begins
	pendWords   int // words appended for the pending (re-scanned) unit
	lines       []*amLine
	streamDone  bool
	started     bool
	layoutDirty bool

	now float64 // real ms since the first word arrived
	t   float64 // karaoke clock (ms): advances in real time, stalls at the last scheduled word

	playing       map[int]bool
	highlighted   map[int]bool
	scrollToIndex int
	latestHigh    int // -1 if none

	// Model-directed cues (cues.go): fired in order when the karaoke clock
	// reaches the word that follows the cue's text offset.
	cues      []amCue
	firedCues int
	OnCue     func(amCue)

	// Presentation controls set by the app: speed multiplies the karaoke
	// clock (thinking lyrics roll faster than answers), chase makes the clock
	// follow the streamed text so the lyrics keep up with the model's output,
	// and opacity scales the whole column when it is composited (the thinking
	// pulse). Zero speed / opacity means 1.
	speed   float64
	opacity float64
	chase   bool
}

func loadLyricFont() (*text.GoTextFaceSource, string, error) {
	files := []struct {
		path       string
		collection bool
	}{
		{`C:/Windows/Fonts/msyh.ttc`, true},
		{`C:/Windows/Fonts/segoeui.ttf`, false},
		{`/System/Library/Fonts/PingFang.ttc`, true},
		{`/System/Library/Fonts/Helvetica.ttc`, true},
		{`/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc`, true},
		{`/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf`, false},
	}
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		if f.collection {
			srcs, err := text.NewGoTextFaceSourcesFromCollection(bytes.NewReader(data))
			if err == nil && len(srcs) > 0 {
				return srcs[0], f.path, nil
			}
			continue
		}
		src, err := text.NewGoTextFaceSource(bytes.NewReader(data))
		if err == nil {
			return src, f.path, nil
		}
	}
	src, err := text.NewGoTextFaceSource(bytes.NewReader(goregular.TTF))
	if err != nil {
		return nil, "", err
	}
	return src, "gofont/goregular", nil
}

func NewAmLyricPlayer(src *text.GoTextFaceSource, viewW, viewH float64, sh *lyricShaders) *AmLyricPlayer {
	return NewAmLyricPlayerScaled(src, viewW, viewH, sh, 1)
}

// NewAmLyricPlayerScaled builds a player for a viewport of viewW x viewH design
// pixels rendered at render scale k: every font, image and layout metric is
// multiplied by k so text is rasterized natively at the render resolution.
// Callers draw the column at the scaled position and size viewW*k x viewH*k.
func NewAmLyricPlayerScaled(src *text.GoTextFaceSource, viewW, viewH float64, sh *lyricShaders, k float64) *AmLyricPlayer {
	p := newAmLyricModelScaled(src, viewW, viewH, sh, k)
	p.colBuf = ebiten.NewImage(int(math.Ceil(p.viewW)), int(math.Ceil(p.viewH)))
	p.bufA = ebiten.NewImage(p.imgW, p.imgH)
	p.bufB = ebiten.NewImage(p.imgW, p.imgH)
	return p
}

// newAmLyricModel builds the timeline/layout state without GPU images so the
// animation logic can be driven headlessly in tests.
func newAmLyricModel(src *text.GoTextFaceSource, viewW, viewH float64, sh *lyricShaders) *AmLyricPlayer {
	return newAmLyricModelScaled(src, viewW, viewH, sh, 1)
}

func newAmLyricModelScaled(src *text.GoTextFaceSource, viewW, viewH float64, sh *lyricShaders, k float64) *AmLyricPlayer {
	if k <= 0 {
		k = 1
	}
	F := amFontSize * k
	face := &text.GoTextFace{Source: src, Size: F}
	m := face.Metrics()
	pad := math.Ceil(amImgPad * k)
	p := &AmLyricPlayer{
		face:        face,
		sh:          sh,
		k:           k,
		imgPad:      pad,
		F:           F,
		lh:          F * amLineHeight,
		padY:        amPadY * F,
		wordH:       F * amLineHeight,
		viewW:       viewW * k,
		viewH:       viewH * k,
		textX:       amPadX * F,
		ascent:      m.HAscent,
		descent:     m.HDescent,
		playing:     map[int]bool{},
		highlighted: map[int]bool{},
		latestHigh:  -1,
		layoutDirty: true,
		speed:       1,
		opacity:     1,
	}
	p.spaceW = text.Advance(" ", face)
	p.fadeW = p.wordH * amWordFadeW
	p.maxW = p.viewW - 2*p.textX
	p.imgW = int(math.Ceil(p.viewW)) + 2*int(pad)
	p.imgH = int(math.Ceil(p.linePitch())) + 2*int(pad)
	return p
}

func (p *AmLyricPlayer) linePitch() float64 { return p.lh + 2*p.padY }
func (p *AmLyricPlayer) textTop() float64   { return p.imgPad + p.padY + (p.lh-(p.ascent+p.descent))/2 }

// textLeft is the text origin inside a line image. colGeoM maps a line image
// point x to viewport x = textX + s*(x - imgPad), so putting the text at
// imgPad places line x=0 at viewport x=textX, the left padding of the column.
func (p *AmLyricPlayer) textLeft() float64 { return p.imgPad }

// ---------- streaming text ingestion ----------

func (p *AmLyricPlayer) Reset() { p.resetModel() }

func (p *AmLyricPlayer) resetModel() {
	p.raw = ""
	p.pendStart = 0
	p.pendWords = 0
	p.streamDone = false
	p.started = false
	p.now = 0
	p.t = 0
	p.lines = nil
	p.playing = map[int]bool{}
	p.highlighted = map[int]bool{}
	p.scrollToIndex = 0
	p.latestHigh = -1
	p.cues = nil
	p.firedCues = 0
	p.layoutDirty = true
}

func isTrailingQuote(r rune) bool {
	switch r {
	case '”', '’', '）', '】', '》', '」', '』', '〉', '〕', '］', '｝', '"', '\'', ')', ']', '}':
		return true
	}
	return false
}

// isPunctPause is the extra silence a unit's trailing punctuation asks for.
func isPunctPause(word string) float64 {
	rs := []rune(strings.TrimSpace(word))
	i := len(rs) - 1
	for i >= 0 && isTrailingQuote(rs[i]) {
		i--
	}
	if i < 0 {
		return 0
	}
	switch rs[i] {
	case '.', '!', '?', '…', '。', '！', '？':
		return amSentPauseMs
	case ',', ';', ':', '，', '；', '：', '、', '—':
		return amClausePauseMs
	}
	return 0
}

func clampF(x, a, b float64) float64 {
	if x < a {
		return a
	}
	if x > b {
		return b
	}
	return x
}

// isWideRune reports East Asian wide / emoji runes: karaoke units are single
// runes for these and words for Latin text.
func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x11FF) || (r >= 0x2E80 && r <= 0xA4CF) || (r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0xFE30 && r <= 0xFE4F) || (r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) || (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x20000 && r <= 0x3FFFD)
}

func emCurve(v float64) float64 {
	if v > 1 {
		return math.Sqrt(v)
	}
	return v * v * v
}

func isCJKText(s string) bool {
	for _, r := range s {
		if isWideRune(r) && r < 0x1F000 {
			return true
		}
	}
	return false
}

// ---------- tokenizer ----------

func isClosePunct(r rune) bool {
	switch r {
	case '。', '，', '、', '；', '：', '！', '？', '）', '】', '》', '」', '』', '”', '’', '〉', '〕', '］', '｝', '…', '—', '．', '｡', '､':
		return true
	}
	return false
}

func isOpenPunct(r rune) bool {
	switch r {
	case '（', '【', '《', '「', '『', '“', '‘', '〈', '〔', '［', '｛':
		return true
	}
	return false
}

func isCJKPunctRune(r rune) bool { return isClosePunct(r) || isOpenPunct(r) }

// amUnit is one karaoke unit of streamed text with the whitespace that
// preceded it.
type amUnit struct {
	text        string
	start, end  int // byte offsets inside the scanned slice
	spaceBefore bool
	breakBefore bool // a newline preceded the unit
}

// scanUnits splits streamed text into karaoke units. Latin words stay whole;
// each CJK rune is its own unit. Closing punctuation attaches to the unit on
// its left and opening punctuation to the unit on its right, so when a line
// wraps it never starts with a closing mark or ends with an opening one.
func scanUnits(s string) []amUnit {
	var out []amUnit
	i, n := 0, len(s)
	space, brk := false, false
	open, openStart := "", -1
	for i < n {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			if open != "" {
				break // opening mark left without its unit: keep it pending
			}
			if c == '\n' || c == '\r' {
				brk = true
			} else {
				space = true
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		// closing mark glued to the unit on its left
		if isClosePunct(r) && open == "" && len(out) > 0 && !space && !brk && out[len(out)-1].end == i {
			j := i + sz
			for j < n {
				r3, sz3 := utf8.DecodeRuneInString(s[j:])
				if isClosePunct(r3) {
					j += sz3
				} else {
					break
				}
			}
			last := &out[len(out)-1]
			last.text = s[last.start:j]
			last.end = j
			i = j
			continue
		}
		if isOpenPunct(r) {
			if open == "" {
				openStart = i
			}
			open += s[i : i+sz]
			i += sz
			continue
		}
		u0 := i
		sb, bb := space, brk
		switch {
		case isCJKPunctRune(r):
			// standalone punctuation with nothing to attach to
			i += sz
			for i < n {
				r3, sz3 := utf8.DecodeRuneInString(s[i:])
				if isClosePunct(r3) {
					i += sz3
				} else {
					break
				}
			}
		case isWideRune(r):
			i += sz
			for i < n {
				r3, sz3 := utf8.DecodeRuneInString(s[i:])
				if isClosePunct(r3) {
					i += sz3
				} else {
					break
				}
			}
		default:
			for i < n {
				c2 := s[i]
				if c2 == ' ' || c2 == '\t' || c2 == '\n' || c2 == '\r' {
					break
				}
				r2, sz2 := utf8.DecodeRuneInString(s[i:])
				if isWideRune(r2) || isCJKPunctRune(r2) {
					break
				}
				i += sz2
			}
		}
		text, start := s[u0:i], u0
		if open != "" {
			text = open + text
			start = openStart
			open, openStart = "", -1
		}
		out = append(out, amUnit{text: text, start: start, end: i, spaceBefore: sb, breakBefore: bb})
		space, brk = false, false
	}
	return out
}

// shouldEmphasize mirrors LyricLineBase.shouldEmphasize.
func shouldEmphasize(word string, durMs float64) bool {
	if durMs < 1000 {
		return false
	}
	tr := strings.TrimSpace(word)
	if isCJKText(tr) {
		return true
	}
	n := utf8.RuneCountInString(tr)
	return n <= 7 && n > 1
}

// unitDurMs is the 1x reading duration of one karaoke unit: CJK runes are
// counted one by one, Latin words by their length, attached CJK punctuation
// adds a short tail.
func unitDurMs(tok string) float64 {
	cjk, punct, other := 0, 0, 0
	for _, r := range tok {
		switch {
		case isCJKPunctRune(r):
			punct++
		case isWideRune(r):
			cjk++
		default:
			other++
		}
	}
	var d float64
	if cjk > 0 {
		d = amCJKUnitMs*float64(cjk) + amCJKPunctMs*float64(punct)
		if other > 0 {
			d += amLatinBaseMs + amLatinCharMs*float64(other)
		}
	} else {
		d = amLatinBaseMs + amLatinCharMs*float64(other) + amCJKPunctMs*float64(punct)
	}
	return clampF(d, 140, 1500)
}

func unitIsCJK(tok string) bool {
	for _, r := range tok {
		if isWideRune(r) && !isCJKPunctRune(r) {
			return true
		}
	}
	return false
}

// unitGapMs is the silence before a unit: the inter-word gap for its script,
// the pause the previous unit's trailing punctuation asks for, and the
// paragraph pause after a line break.
func unitGapMs(tok string, breakBefore bool, prev string) float64 {
	g := amLatinGapMs
	if unitIsCJK(tok) {
		g = amCJKGapMs
	}
	if prev != "" {
		g += isPunctPause(prev)
	}
	if breakBefore {
		g += amParaPauseMs
	}
	return g
}

func (p *AmLyricPlayer) makeWord(tok string) amWord {
	dur := unitDurMs(tok)
	w := amWord{text: tok, end: dur, dur: dur}
	w.w = text.Advance(tok, p.face)
	if shouldEmphasize(tok, dur) {
		w.em = true
		du := math.Max(1000, dur)
		amt := emCurve(du/2000) * 0.6
		bl := emCurve(du/3000) * 0.5
		w.emAmt = math.Min(1.2, amt)
		w.emBlur = math.Min(0.8, bl)
		w.emDu = du
		for _, r := range tok {
			cs := string(r)
			cw := text.Advance(cs, p.face)
			cx := 0.0
			if n := len(w.chars); n > 0 {
				last := w.chars[n-1]
				cx = last.x + last.w
			}
			w.chars = append(w.chars, amChar{text: cs, x: cx, w: cw})
		}
	}
	return w
}

func (p *AmLyricPlayer) lastWord() *amWord {
	if len(p.lines) == 0 {
		return nil
	}
	ln := p.lines[len(p.lines)-1]
	if len(ln.words) == 0 {
		return nil
	}
	return &ln.words[len(ln.words)-1]
}

func (p *AmLyricPlayer) wordCount() int {
	n := 0
	for _, ln := range p.lines {
		n += len(ln.words)
	}
	return n
}

func (p *AmLyricPlayer) maxEnd() float64 {
	if w := p.lastWord(); w != nil {
		return w.end
	}
	return 0
}

func (p *AmLyricPlayer) newLine() *amLine {
	ln := &amLine{h: p.linePitch()}
	ln.posY = NewAmSpring(p.viewH*2, 90, 15, 0.9)
	ln.scale = NewAmSpring(1, 100, 25, 2)
	ln.g.Snap(0)
	ln.wr.Snap(1)
	ln.blur.Snap(0)
	// The first lines of an answer fly in from below like AMLL's initial
	// layout. Lines that stream in later already have the answer column on
	// screen, so they take their layout slot at once and fade in with the
	// wrapper's 0.4s opacity transition instead of flying across it.
	if len(p.highlighted) > 0 {
		ln.instant = true
		ln.wr.Snap(0)
	}
	p.lines = append(p.lines, ln)
	return ln
}

// appendWord places w on the last line. spaceBefore inserts a word space
// between Latin words; breakBefore forces a new line (paragraph break).
// CJK units sit next to each other with no space, as in CSS text layout.
// w.start / w.end are scheduled here, after any holdLine extension of the
// previous line, so the schedule stays contiguous.
func (p *AmLyricPlayer) appendWord(w amWord, gap float64, spaceBefore, breakBefore bool, off int) {
	w.off = off
	sep := 0.0
	if spaceBefore {
		sep = p.spaceW
	}
	var ln *amLine
	wrap := false
	if len(p.lines) == 0 {
		ln = p.newLine()
	} else {
		ln = p.lines[len(p.lines)-1]
		if len(ln.words) > 0 && (breakBefore || ln.width+sep+w.w > p.maxW+0.01) {
			p.holdLine(ln)
			wrap = true
		}
	}
	// Schedule from the last word on the previous line (lastWord reads the
	// last line's words, so it must be read before the new line is added).
	w.start = 0
	if lw := p.lastWord(); lw != nil {
		w.start = lw.end + gap
	}
	w.end = w.start + w.dur
	if wrap {
		ln = p.newLine()
		sep = 0
	}
	if len(ln.words) > 0 {
		w.x = ln.width + sep
	} else {
		w.x = 0
		ln.start = w.start
	}
	ln.width = w.x + w.w
	if w.end > ln.end {
		ln.end = w.end
	}
	ln.words = append(ln.words, w)
	ln.restOK = false // the cached rest text no longer matches the line
	p.layoutDirty = true
}

// holdLine stretches a finished line that wrapped short (a trailing word or
// two) so every line stays highlighted for at least amMinLineMs of the 1x
// schedule. The extension goes on the last word; the next word is scheduled
// from that end, so the whole rest of the timeline shifts with it. Calling it
// again is a no-op.
func (p *AmLyricPlayer) holdLine(ln *amLine) {
	if len(ln.words) == 0 {
		return
	}
	if span := ln.end - ln.start; span < amMinLineMs {
		extra := amMinLineMs - span
		ln.words[len(ln.words)-1].end += extra
		ln.end += extra
	}
}

// appendUnit appends one karaoke unit, wrapping at the column width. A unit
// wider than the whole column (a URL, a long run without spaces) is cut into
// rune pieces that each fit a line.
func (p *AmLyricPlayer) appendUnit(tok string, gap float64, spaceBefore, breakBefore bool, off int) {
	for {
		if text.Advance(tok, p.face) <= p.maxW+0.01 {
			p.appendWord(p.makeWord(tok), gap, spaceBefore, breakBefore, off)
			return
		}
		cut := 0
		for i := range tok {
			if i == 0 || text.Advance(tok[:i], p.face) <= p.maxW+0.01 {
				cut = i
				continue
			}
			break
		}
		if cut == 0 {
			_, sz := utf8.DecodeRuneInString(tok)
			cut = sz
		}
		piece, rest := tok[:cut], tok[cut:]
		p.appendWord(p.makeWord(piece), gap, spaceBefore, breakBefore, off)
		tok, gap, spaceBefore, breakBefore, off = rest, amLatinGapMs, false, false, off+cut
	}
}

// dropLastWord removes the trailing word. A line left empty is removed with
// its timeline entries so the re-scanned unit starts from a clean state.
func (p *AmLyricPlayer) dropLastWord() *amWord {
	if len(p.lines) == 0 {
		return nil
	}
	ln := p.lines[len(p.lines)-1]
	if len(ln.words) == 0 {
		return nil
	}
	old := ln.words[len(ln.words)-1]
	ln.words = ln.words[:len(ln.words)-1]
	if len(ln.words) == 0 {
		id := len(p.lines) - 1
		p.lines = p.lines[:id]
		delete(p.playing, id)
		delete(p.highlighted, id)
		p.layoutDirty = true
		return &old
	}
	ln.width = ln.words[len(ln.words)-1].x + ln.words[len(ln.words)-1].w
	ln.end = 0
	for i := range ln.words {
		if ln.words[i].end > ln.end {
			ln.end = ln.words[i].end
		}
	}
	ln.restOK = false
	p.layoutDirty = true
	return &old
}

// transferClocks hands the animation clocks of a dropped pending word to its
// re-added version so it does not restart its float every chunk.
func (p *AmLyricPlayer) transferClocks(old *amWord) {
	if old == nil {
		return
	}
	w := p.lastWord()
	if w == nil {
		return
	}
	w.floatT, w.baseT, w.floatD = old.floatT, old.baseT, old.floatD
	for i := range w.chars {
		if i < len(old.chars) {
			w.chars[i].gT = old.chars[i].gT
			w.chars[i].fT = old.chars[i].fT
			w.chars[i].baseRel = old.chars[i].baseRel
		}
	}
}

// SetText ingests the current full answer text (append-only during streaming).
func (p *AmLyricPlayer) SetText(s string) {
	if s == p.raw {
		return
	}
	if !strings.HasPrefix(s, p.raw) {
		p.resetModel()
	}
	p.raw = s
	p.ingest()
}

func (p *AmLyricPlayer) SetStreamDone(done bool) {
	if p.streamDone == done {
		return
	}
	p.streamDone = done
	if done {
		p.ingest()
	}
}

// SetSpeed multiplies the karaoke clock rate (1 = normal reading pace). The
// app speeds the thinking lyrics up; values are clamped to [0.25, 8] and a
// non-positive value resets to 1.
func (p *AmLyricPlayer) SetSpeed(mul float64) {
	if mul <= 0 {
		mul = 1
	}
	p.speed = clampF(mul, 0.25, 8)
}

// SetChase makes the karaoke clock follow the stream: instead of sweeping at
// the reading schedule, it closes the backlog of newly streamed text within
// amChaseMs (capped at amChaseMaxRate), so the highlight and scroll stay on
// the newest words as the model outputs them. The speed multiplier is the
// floor. The app turns it on for thinking lyrics.
func (p *AmLyricPlayer) SetChase(on bool) { p.chase = on }

// SetOpacity scales the whole column when it is composited (1 = opaque). The
// app pulses it while the model is thinking; a non-positive value resets to 1.
func (p *AmLyricPlayer) SetOpacity(a float64) {
	if a <= 0 {
		a = 1
	}
	p.opacity = clampF(a, 0.02, 1)
}

// SetCues installs the model-directed cues for the current answer (see
// cues.go). Cues are append-only while the answer streams; already fired ones
// keep their index. Reset clears the list.
func (p *AmLyricPlayer) SetCues(cues []amCue) { p.cues = cues }

// AtRest reports whether the stream is done and the karaoke clock has swept
// every scheduled word.
func (p *AmLyricPlayer) AtRest() bool {
	return p.streamDone && len(p.lines) > 0 && p.t >= p.maxEnd()
}

// cueTime is the karaoke-clock time at which the cue at visible byte offset
// off fires: the start of the first word that begins at or past that offset.
// ok is false while that word has not been streamed yet.
func (p *AmLyricPlayer) cueTime(off int) (float64, bool) {
	last := -1.0
	for _, ln := range p.lines {
		for wi := range ln.words {
			w := &ln.words[wi]
			if w.off+len(w.text) > off {
				return w.start, true
			}
			last = w.end
		}
	}
	// A trailing cue after the last word fires when the sweep reaches the end.
	if p.streamDone && last >= 0 {
		return last, true
	}
	return 0, false
}

func (p *AmLyricPlayer) fireCues() {
	for p.firedCues < len(p.cues) {
		c := p.cues[p.firedCues]
		at, ok := p.cueTime(c.off)
		if !ok || p.t < at {
			return
		}
		p.firedCues++
		if p.OnCue != nil {
			p.OnCue(c)
		}
	}
}

// ingest re-scans the uncommitted tail of the answer. Only the trailing unit
// can still change as chunks arrive (a growing word, a punctuation mark that
// attaches to it), so at most that one unit is dropped and rebuilt; every
// word before it keeps its schedule and its animation clocks.
func (p *AmLyricPlayer) ingest() {
	var old *amWord
	for p.pendWords > 0 {
		w := p.dropLastWord()
		if w == nil {
			break
		}
		old = w
		p.pendWords--
	}
	s := p.raw[p.pendStart:]
	units := scanUnits(s)
	lastBefore := -1
	for ui, u := range units {
		if ui == len(units)-1 {
			lastBefore = p.wordCount()
		}
		gap := 0.0
		if lw := p.lastWord(); lw != nil {
			gap = unitGapMs(u.text, u.breakBefore, lw.text)
		}
		p.appendUnit(u.text, gap, u.spaceBefore && !u.breakBefore, u.breakBefore, p.pendStart+u.start)
	}
	if p.streamDone {
		p.pendStart = len(p.raw)
		return
	}
	if len(units) == 0 {
		return
	}
	lastU := units[len(units)-1]
	if strings.IndexAny(s[lastU.end:], " \t\n\r") >= 0 {
		// whitespace follows the last unit: it is final
		p.pendStart += lastU.end
		return
	}
	// The last unit is still open: keep it pending. The pending region starts
	// right after the previous unit so the whitespace in front of the pending
	// unit is re-scanned with it (it carries spaceBefore / breakBefore).
	regionStart := 0
	if len(units) >= 2 {
		regionStart = units[len(units)-2].end
	}
	p.pendStart += regionStart
	p.pendWords = p.wordCount() - lastBefore
	p.transferClocks(old)
}

// ---------- timeline + layout ----------

func posYSpringPolicy(intervalMs float64) (k, c float64) {
	if intervalMs < 0 {
		return 90, 15
	}
	ci := clampF(intervalMs, 100, 800)
	ratio := math.Pow(1-(ci-100)/700, 0.2)
	k = 170 + ratio*50
	c = math.Sqrt(k) * 2.2
	return
}

// clockRate is the karaoke clock speed relative to the 1x reading schedule.
// It is 1 while the unswept backlog is short and rises linearly to
// amClockBoostMax once the backlog reaches amBacklogHighMs, so a fast stream
// keeps the highlight within about a line of the newest text while a slow
// stream lets the clock rest on its newest word (the clock never passes
// maxEnd).
func (p *AmLyricPlayer) clockRate() float64 {
	speed := p.speed
	if speed <= 0 {
		speed = 1
	}
	backlog := p.maxEnd() - p.t
	if p.chase {
		return clampF((backlog+amChaseSlackMs)/amChaseMs, speed, amChaseMaxRate)
	}
	rate := 1.0
	if backlog > amBacklogLowMs {
		x := clampF((backlog-amBacklogLowMs)/(amBacklogHighMs-amBacklogLowMs), 0, 1)
		rate = 1 + (amClockBoostMax-1)*x
	}
	return rate * speed
}

// empSettleMs is AMLL's EMPHASIZE_SETTLE_MS: a disabled line glides its
// per-char glow back to rest within this long.
const empSettleMs = 250.0

// settleEmChar reverses or finishes one character's glow clock after its
// line leaves the highlighted state (LyricLineEl.disable).
func settleEmChar(c *amChar, du, dtMs float64) {
	if c.gT > 0 && c.gT < du {
		forward := c.gT > du/2
		remaining := c.gT
		if forward {
			remaining = du - c.gT
		}
		rate := math.Max(1, remaining/empSettleMs)
		if forward {
			c.gT = math.Min(du, c.gT+dtMs*rate)
		} else {
			c.gT = math.Max(0, c.gT-dtMs*rate)
		}
	}
	if c.fT > 0 {
		c.fT = math.Max(0, c.fT-dtMs)
	}
}

// Update advances the player by dtMs (real milliseconds).
func (p *AmLyricPlayer) Update(dtMs float64) {
	if dtMs > 100 {
		dtMs = 100
	}
	n := len(p.lines)
	if n == 0 {
		return
	}
	p.started = true
	p.now += dtMs
	oldT := p.t
	p.t = math.Min(p.t+dtMs*p.clockRate(), p.maxEnd())
	// mediaDt drives the word animations so the float rise stays tied to the
	// karaoke front: when the clock waits for the stream, they wait too.
	mediaDt := p.t - oldT

	// TimelineController.performPlayback
	changed := false
	var added []int
	for i, ln := range p.lines {
		// A line is reached once the clock passes its start. With a fast
		// chase the clock can step over a whole line, so the test is on the
		// start only and a skipped line is still reported in `added` (it is
		// not kept as playing).
		if !ln.reached && ln.start <= p.t {
			ln.reached = true
			if p.t < ln.end {
				p.playing[i] = true
			}
			added = append(added, i)
			changed = true
		}
	}
	for id := range p.playing {
		if id >= n || !(p.lines[id].start <= p.t && p.t < p.lines[id].end) {
			delete(p.playing, id)
			changed = true
		}
	}
	if len(added) > 0 {
		for _, id := range added {
			p.highlighted[id] = true
		}
		// old highlights are cleared only when a new line starts playing
		for id := range p.highlighted {
			if !p.playing[id] {
				delete(p.highlighted, id)
			}
		}
		if len(p.highlighted) == 0 {
			// The clock stepped over the newly reached line into a gap or to
			// the end of the text: keep the newest reached line lit and
			// focused so a fast chase still scrolls with the stream instead
			// of going dark between lines.
			p.highlighted[added[len(added)-1]] = true
		}
		minH := 1 << 30
		for id := range p.highlighted {
			if id < minH {
				minH = id
			}
		}
		if minH != p.scrollToIndex {
			p.scrollToIndex = minH
		}
	}
	latest := -1
	for id := range p.highlighted {
		if id > latest {
			latest = id
		}
	}
	if latest != p.latestHigh {
		p.latestHigh = latest
		changed = true
	}
	if changed || p.layoutDirty {
		p.calcLayoutTargets()
	}

	for i, ln := range p.lines {
		if i >= n {
			break
		}
		ln.posY.Update(dtMs)
		ln.scale.Update(dtMs)
		if ln.gradient {
			ln.animMs += mediaDt
		}
		for wi := range ln.words {
			w := &ln.words[wi]
			if w.em {
				for ci := range w.chars {
					c := &w.chars[ci]
					if ln.gradient {
						// Clamp at the animation end like WAAPI fill: both
						// clocks stop at their last keyframe, so the disable
						// reversal (settleEmChar) starts from a bounded value.
						c.gT = clampF(c.baseRel+ln.animMs, 0, w.emDu)
						c.fT = clampF(c.baseRel+ln.animMs, 0, w.emDu*1.4)
					} else {
						settleEmChar(c, w.emDu, dtMs)
					}
				}
			} else if ln.gradient {
				w.floatT = clampF(w.baseT+ln.animMs, 0, w.floatD)
			} else if w.floatT > 0 {
				// disable(): float-word plays in reverse at its original rate
				w.floatT = math.Max(0, w.floatT-dtMs)
			}
		}
	}
	p.fireCues()
}

func (p *AmLyricPlayer) enableLine(ln *amLine) {
	ln.enAt = p.t
	ln.animMs = 0
	for wi := range ln.words {
		w := &ln.words[wi]
		if w.em {
			n := float64(len(w.chars))
			if n < 1 {
				n = 1
			}
			for ci := range w.chars {
				c := &w.chars[ci]
				de := (w.start - ln.start) + (w.emDu/2.5/n)*float64(ci)
				base := (ln.enAt - ln.start) - de
				c.baseRel = base
				c.gT = base
				c.fT = base
			}
		} else {
			w.baseT = ln.enAt - w.start
			w.floatD = math.Max(1000, w.end-w.start)
			w.floatT = w.baseT
		}
	}
}

// calcLayoutTargets ports LayoutCalculator.commit + the per-line visual state
// derivation of LyricPlayerBase.calcLayout.
func (p *AmLyricPlayer) calcLayoutTargets() {
	n := len(p.lines)
	if n == 0 {
		return
	}
	p.layoutDirty = false
	prefix := make([]float64, n+1)
	for i, ln := range p.lines {
		prefix[i+1] = prefix[i] + ln.h
	}
	focal := p.scrollToIndex
	if focal < 0 {
		focal = 0
	}
	if focal >= n {
		focal = n - 1
	}
	latest := p.latestHigh
	if latest < 0 {
		latest = p.scrollToIndex
	}
	base := p.viewH*amAlignPos - p.lines[focal].h/2 - prefix[focal]
	interval := -1.0
	if focal > 0 {
		interval = p.lines[focal].start - p.lines[focal-1].start
	}
	k, c := posYSpringPolicy(interval)

	delay := 0.0
	baseDelay := amStaggerStep
	for i, ln := range p.lines {
		top := base + prefix[i]
		if ln.instant {
			ln.instant = false
			ln.posY.SetParams(k, c)
			ln.posY.SetPosition(top)
		} else {
			ln.posY.SetParams(k, c)
			ln.posY.SetTargetDelayed(top, delay)
		}
		if top+ln.h >= 0 {
			delay += baseDelay
			if i >= focal {
				baseDelay /= 1.05
			}
		}
		active := p.highlighted[i] || (i >= p.scrollToIndex && i < latest)
		if active {
			if !ln.gradient {
				ln.gradient = true
				ln.g.Target(1, 300, easeOut, p.now)
				p.enableLine(ln)
			}
			ln.scale.SetTarget(1.0)
		} else {
			if ln.gradient {
				ln.gradient = false
				ln.g.Target(0, 450, easeOut, p.now)
			}
			ln.scale.SetTarget(amInactiveSc)
		}
		wrT := 1.0
		if p.highlighted[i] {
			wrT = amAlphaActive
		}
		ln.wr.Target(wrT, 400, easeCSS, p.now)

		bt := 0.0
		if !active {
			var dist float64
			if i < p.scrollToIndex {
				dist = math.Abs(float64(p.scrollToIndex-i)) + 1
			} else {
				dist = math.Abs(float64(i - latest))
			}
			level := 1 + dist
			if p.viewW/p.k <= amNarrowW {
				level *= 0.8 // resolveBlurLevel: isNarrowViewport
			}
			bt = math.Min(5, level)
		}
		ln.blur.Target(bt, 400, easeCSS, p.now)
	}
}

// ---------- drawing ----------

func (p *AmLyricPlayer) buildRest(ln *amLine) {
	if ln.restImg == nil {
		ln.restImg = ebiten.NewImage(p.imgW, p.imgH)
	}
	ln.restImg.Clear()
	ty := p.textTop()
	for wi := range ln.words {
		w := &ln.words[wi]
		op := &text.DrawOptions{}
		op.GeoM.Translate(p.textLeft()+w.x, ty)
		op.ColorScale.Scale(1, 1, 1, 1)
		text.Draw(ln.restImg, w.text, p.face, op)
	}
	ln.restOK = true
}

func (p *AmLyricPlayer) lineAnimating(ln *amLine) bool {
	for wi := range ln.words {
		w := &ln.words[wi]
		if w.em {
			for ci := range w.chars {
				c := &w.chars[ci]
				if c.fT > 0 || (c.gT > 0 && c.gT < w.emDu) {
					return true
				}
			}
		} else if w.floatT > 0 {
			return true
		}
	}
	return false
}

func (p *AmLyricPlayer) buildAnim(ln *amLine) {
	if ln.animImg == nil {
		ln.animImg = ebiten.NewImage(p.imgW, p.imgH)
		ln.glowImg = ebiten.NewImage(p.imgW, p.imgH)
	}
	ln.animImg.Clear()
	ln.glowImg.Clear()
	ln.glowOn = false
	ln.glowSig = 0
	ty := p.textTop()
	left := p.textLeft()
	for wi := range ln.words {
		w := &ln.words[wi]
		bx := left + w.x
		if w.em {
			du := w.emDu
			total := float64(len(w.chars))
			for ci := range w.chars {
				c := &w.chars[ci]
				x := clampF(c.gT/du, 0, 1)
				tx := empEasing(x)
				yp := clampF(c.fT/(du*1.4), 0, 1)
				fy := -(math.Sin(yp*math.Pi)*0.05 + yp*0.05) * p.F
				glow := tx * w.emBlur
				if glow > 0.004 {
					gop := &text.DrawOptions{}
					gop.GeoM.Translate(bx+c.x, ty+fy)
					ga := float32(clampF(glow, 0, 1))
					gop.ColorScale.Scale(ga, ga, ga, ga)
					text.Draw(ln.glowImg, c.text, p.face, gop)
					ln.glowOn = true
					if sg := math.Min(0.3, w.emBlur*0.3) * p.F * 0.5; sg > ln.glowSig {
						ln.glowSig = sg
					}
				}
				op := &text.DrawOptions{}
				if tx > 0.0005 {
					s := 1 + tx*0.1*w.emAmt
					offX := -tx * 0.03 * w.emAmt * (total/2 - float64(ci)) * p.F
					offY := -tx * 0.025 * w.emAmt * p.F
					cx, cy := c.w/2, (p.ascent+p.descent)/2
					op.GeoM.Translate(bx+c.x+cx*(1-s)+s*offX, ty+cy*(1-s)+s*offY+fy)
					op.GeoM.Scale(s, s)
				} else {
					op.GeoM.Translate(bx+c.x, ty+fy)
				}
				op.ColorScale.Scale(1, 1, 1, 1)
				text.Draw(ln.animImg, c.text, p.face, op)
			}
			continue
		}
		ph := 0.0
		if w.floatD > 0 {
			ph = clampF(w.floatT/w.floatD, 0, 1)
		}
		fy := -amFloatUp * p.F * easeOut(ph)
		op := &text.DrawOptions{}
		op.GeoM.Translate(bx, ty+fy)
		op.ColorScale.Scale(1, 1, 1, 1)
		text.Draw(ln.animImg, w.text, p.face, op)
	}
}

// frontX is the cumulative karaoke front M(t) of WebMaskAnimator in line-local
// px (before the per-word clamp): it starts 1.5·fade left of the line, the
// first word moves w + 1.5·fade, middle words w, the last word w + 0.5·fade,
// and it rests during pauses between words. Words advance it by their widths
// only; word spaces do not move it.
func (p *AmLyricPlayer) frontX(ln *amLine) float64 {
	fw := p.fadeW
	ws := ln.words
	if len(ws) == 0 {
		return -1e6
	}
	if p.t <= ws[0].start {
		return -1.5 * fw
	}
	front := -1.5 * fw
	for wi := range ws {
		w := &ws[wi]
		move := w.w
		if wi == 0 {
			move += 1.5 * fw
		}
		if wi == len(ws)-1 {
			move += 0.5 * fw
		}
		if p.t >= w.end {
			front += move
			continue
		}
		if d := w.end - w.start; p.t > w.start && d > 0 {
			front += move * (p.t - w.start) / d
		}
		break
	}
	return front
}

// maskCenterX is the fade centre of word wi at the cumulative front, in
// line-local px. WebMaskAnimator gives every word its own CSS mask: a span
// padded by 1em, a fade of width fadeW, and a mask-position
// p = clamp(initialPos + M(t), minOffset, 0). With d = w + 2·pad the fade in
// the word's own box spans [d + p, d + p + fw]; the box starts at word.x - pad,
// so the centre in line coordinates is word.x + w + pad + p + fw/2.
func (p *AmLyricPlayer) maskCenterX(ln *amLine, wi int, front float64) float64 {
	ws := ln.words
	w := &ws[wi]
	pad := p.F * amWordPadEm
	fw := p.fadeW
	// widthBeforeSelf = sum of earlier word widths + fadeWidth (words[0] exists)
	widthBefore := fw
	for j := 0; j < wi; j++ {
		widthBefore += ws[j].w
	}
	initialPos := -widthBefore - w.w - pad - fw
	minOffset := -(w.w + 2*pad + fw)
	pos := initialPos + (front + 1.5*fw) // initialPos + M(t), M = front + 1.5·fw
	if pos < minOffset {
		pos = minOffset
	}
	if pos > 0 {
		pos = 0
	}
	return w.x + w.w + pad + pos + fw/2
}

func (p *AmLyricPlayer) colGeoM(ln *amLine, s float64) ebiten.GeoM {
	top := ln.posY.Pos()
	cx, cy := p.textX, top+ln.h/2
	var g ebiten.GeoM
	g.Translate(p.textX-p.imgPad, top-p.imgPad)
	g.Translate(-cx, -cy)
	g.Scale(s, s)
	g.Translate(cx, cy)
	return g
}

func (p *AmLyricPlayer) blurTo(src *ebiten.Image, sigma float64) {
	h := &ebiten.DrawRectShaderOptions{
		Blend:    ebiten.BlendCopy,
		Images:   [4]*ebiten.Image{src},
		Uniforms: map[string]any{"Dir": []float32{1, 0}, "Radius": float32(sigma)},
	}
	p.bufB.DrawRectShader(p.imgW, p.imgH, p.sh.blur, h)
	v := &ebiten.DrawRectShaderOptions{
		Blend:    ebiten.BlendCopy,
		Images:   [4]*ebiten.Image{p.bufB},
		Uniforms: map[string]any{"Dir": []float32{0, 1}, "Radius": float32(sigma)},
	}
	p.bufA.DrawRectShader(p.imgW, p.imgH, p.sh.blur, v)
}

func (p *AmLyricPlayer) drawLayer(ln *amLine, src *ebiten.Image, blur, s, alpha float64, wipe bool, front, base float64) {
	img := src
	if blur > 0.12 {
		p.blurTo(src, blur)
		img = p.bufA
	}
	geo := p.colGeoM(ln, s)
	// The bright layer (masked) and the dim copy are mix-blend-mode:
	// plus-lighter siblings in AMLL, so the bright pass adds onto the copy.
	if wipe {
		// WebMaskAnimator masks every word on its own (a padded span with its
		// own mask-position), so the karaoke gradient is drawn word by word:
		// one quad per word sampling that word's slice of the line image. The
		// slice runs between the midpoints of the neighbouring word gaps, where
		// no glyph ink lives, and Custom0 carries the word's fade centre.
		ws := ln.words
		front := p.frontX(ln)
		verts := p.wipeVerts[:0]
		indices := p.wipeIdx[:0]
		for wi := range ws {
			w := &ws[wi]
			lo, hi := w.x, w.x+w.w
			if wi > 0 {
				lo = (ws[wi-1].x + ws[wi-1].w + w.x) / 2
			} else {
				lo -= p.fadeW
			}
			if wi < len(ws)-1 {
				hi = (w.x + w.w + ws[wi+1].x) / 2
			} else {
				hi += p.fadeW
			}
			loImg := math.Floor(p.textLeft() + lo)
			hiImg := math.Ceil(p.textLeft() + hi)
			if loImg < 0 {
				loImg = 0
			}
			if hiImg > float64(p.imgW) {
				hiImg = float64(p.imgW)
			}
			if hiImg <= loImg {
				continue
			}
			wipeX := float32(p.textX + s*p.maskCenterX(ln, wi, front))
			first := uint16(len(verts))
			for _, c := range [4][2]float64{
				{loImg, 0}, {hiImg, 0}, {loImg, float64(p.imgH)}, {hiImg, float64(p.imgH)},
			} {
				dx, dy := geo.Apply(c[0], c[1])
				verts = append(verts, ebiten.Vertex{
					DstX: float32(dx), DstY: float32(dy),
					SrcX: float32(c[0]), SrcY: float32(c[1]),
					ColorR: float32(alpha), ColorG: float32(alpha), ColorB: float32(alpha), ColorA: float32(alpha),
					Custom0: wipeX,
				})
			}
			indices = append(indices, first, first+1, first+2, first+1, first+3, first+2)
		}
		p.wipeVerts, p.wipeIdx = verts, indices
		if len(indices) == 0 {
			return
		}
		op := &ebiten.DrawTrianglesShaderOptions{
			Blend:    ebiten.BlendLighter,
			Images:   [4]*ebiten.Image{img},
			Uniforms: map[string]any{"Edge": float32(p.fadeW * s), "Base": float32(base)},
		}
		p.colBuf.DrawTrianglesShader(verts, indices, p.sh.wipe, op)
		return
	}
	op := &ebiten.DrawImageOptions{GeoM: geo}
	op.ColorScale.Scale(float32(alpha), float32(alpha), float32(alpha), float32(alpha))
	p.colBuf.DrawImage(img, op)
}

func (p *AmLyricPlayer) drawGlow(ln *amLine, blur, s, alpha float64) {
	p.blurTo(ln.glowImg, math.Max(0.5, ln.glowSig))
	if blur > 0.12 {
		p.blurTo(p.bufA, blur)
	}
	op := &ebiten.DrawRectShaderOptions{
		Blend:    ebiten.BlendLighter,
		GeoM:     p.colGeoM(ln, s),
		Images:   [4]*ebiten.Image{p.bufA},
		Uniforms: map[string]any{"Dir": []float32{0, 0}, "Radius": float32(0)},
	}
	op.ColorScale.Scale(float32(alpha), float32(alpha), float32(alpha), float32(alpha))
	p.colBuf.DrawRectShader(p.imgW, p.imgH, p.sh.blur, op)
}

// Draw composites the lyric column with its top-left at (x0, y0).
func (p *AmLyricPlayer) Draw(dst *ebiten.Image, x0, y0 float64) {
	if len(p.lines) == 0 {
		return
	}
	p.colBuf.Clear()
	for _, ln := range p.lines {
		top := ln.posY.Pos()
		if top+ln.h < -p.imgPad || top > p.viewH+p.imgPad {
			continue
		}
		if !ln.restOK {
			p.buildRest(ln)
		}
		g := ln.g.Value(p.now)
		wr := ln.wr.Value(p.now)
		b := ln.blur.Value(p.now) * p.k // blur level is in design px
		s := ln.scale.Pos()
		animating := p.lineAnimating(ln)
		needAnim := g > 0.003 || animating
		if needAnim {
			p.buildAnim(ln)
		}
		if g > 0.003 {
			// dim copy underneath, glow, then the masked bright copy
			if a := amAlphaDim * (1 - g) * wr; a > 0.003 {
				p.drawLayer(ln, ln.restImg, b, s, a, false, 0, 0)
			}
			if ln.glowOn {
				p.drawGlow(ln, b, s, g*wr)
			}
			p.drawLayer(ln, ln.animImg, b, s, g*wr, true, p.frontX(ln), amAlphaBase)
			continue
		}
		src := ln.restImg
		if animating {
			src = ln.animImg
		}
		p.drawLayer(ln, src, b, s, amAlphaDim*wr, false, 0, 0)
	}
	// AMLL clips the player viewport (overflow: hidden) with no edge fade.
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(x0, y0)
	if a := p.opacity; a > 0 && a < 1 {
		op.ColorScale.Scale(float32(a), float32(a), float32(a), float32(a))
	}
	dst.DrawImage(p.colBuf, op)
}
