package main

import (
	"context"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

// amllHarness feeds text into the lyric model at a streamed pace and steps
// Update at 60fps, mirroring how ChatApp drives the player.
type amllHarness struct {
	p       *AmLyricPlayer
	runes   []rune
	idx     int
	sim     float64
	nextAt  float64
	stepMs  float64 // ms between chunks
	chunk   int     // runes per chunk
	paraMs  float64 // extra pause after a newline chunk
	sentEnd bool
	frame   int
	dt      float64
}

func newAmllHarness(t *testing.T, answer string) *amllHarness {
	t.Helper()
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	p := newAmLyricModel(src, chatViewW, chatViewH, nil)
	return &amllHarness{p: p, runes: []rune(answer), nextAt: 700, dt: 1000.0 / 60.0, chunk: 2, stepMs: 26, paraMs: 214}
}

// step streams at the configured pace, then syncs the player like
// ChatApp.syncChat does.
func (h *amllHarness) step() {
	h.frame++
	h.sim += h.dt
	for !h.sentEnd && h.sim >= h.nextAt {
		if h.idx >= len(h.runes) {
			h.sentEnd = true
			break
		}
		n := h.chunk
		if h.runes[h.idx] == '\n' {
			n = 1
		}
		if h.idx+n > len(h.runes) {
			n = len(h.runes) - h.idx
		}
		last := h.runes[h.idx+n-1]
		h.idx += n
		h.nextAt += h.stepMs
		if last == '\n' {
			h.nextAt += h.paraMs
		}
	}
	h.p.SetText(string(h.runes[:h.idx]))
	h.p.SetStreamDone(h.sentEnd)
	h.p.Update(h.dt)
}

const demoEN = "Hi! I'm Mochi, a small animated face that lives on your screen.\nI answer in real time, and the lyrics roll across the wall as I speak, one highlighted word at a time.\nAsk me anything and watch the lines blur away as the next one takes the spotlight."

func TestDemoStreamIsDeterministic(t *testing.T) {
	run := func() (string, int) {
		b := &demoBackend{}
		ch, err := b.Stream(context.Background(), []chatMsg{{Role: "user", Text: "Hello there"}})
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		done := false
		frames := 0
		for f := 0; f < 2000 && !done; f++ {
			frames++
			b.Tick(1000.0 / 60.0)
		drain:
			for {
				select {
				case ev := <-ch:
					if ev.Done {
						done = true
					}
					sb.WriteString(ev.Text)
				default:
					break drain
				}
			}
		}
		if !done {
			t.Fatal("demo stream never finished")
		}
		return sb.String(), frames
	}
	a, fa := run()
	b, fb := run()
	if a != b || fa != fb {
		t.Fatalf("non-deterministic demo stream: %d vs %d frames", fa, fb)
	}
	visible, cues := splitCues(a)
	if !strings.HasPrefix(visible, "Hi! I'm Mochi") {
		t.Fatalf("unexpected demo reply: %q", visible)
	}
	if len(cues) < 2 || cues[0].kind != cueState || cues[0].off != 0 {
		t.Fatalf("demo reply should open with a state cue and carry more: %+v", cues)
	}
}

func TestScanUnits(t *testing.T) {
	type want struct {
		text       string
		space, brk bool
	}
	cases := []struct {
		in   string
		want []want
	}{
		{
			in: "你好！我是 Mochi，一个",
			want: []want{
				{"你", false, false}, {"好！", false, false}, {"我", false, false}, {"是", false, false},
				{"Mochi，", true, false}, {"一", false, false}, {"个", false, false},
			},
		},
		{
			in: "row.\n（试试）“引号”",
			want: []want{
				{"row.", false, false}, {"（试", false, true}, {"试）", false, false},
				{"“引", false, false}, {"号”", false, false},
			},
		},
		{
			in:   "a  b\tc",
			want: []want{{"a", false, false}, {"b", true, false}, {"c", true, false}},
		},
	}
	for _, c := range cases {
		got := scanUnits(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("scanUnits(%q) = %d units %+v, want %d", c.in, len(got), got, len(c.want))
		}
		for i, w := range c.want {
			u := got[i]
			if u.text != w.text || u.spaceBefore != w.space || u.breakBefore != w.brk {
				t.Fatalf("scanUnits(%q)[%d] = %q space=%v brk=%v, want %+v", c.in, i, u.text, u.spaceBefore, u.breakBefore, w)
			}
		}
	}
}

func TestAmllTimelineHighlightsAndScroll(t *testing.T) {
	h := newAmllHarness(t, demoEN)

	sawLines := false
	prevHighlight := -1
	for f := 0; f < 1200; f++ {
		h.step()
		p := h.p
		if len(p.lines) == 0 {
			continue
		}
		sawLines = true
		// Highlight invariant: at most one highlighted line, it never moves
		// backwards, and the scroll target has always started playing.
		if len(p.highlighted) > 1 {
			t.Fatalf("frame %d: %d highlighted lines", f, len(p.highlighted))
		}
		hi := -1
		for id := range p.highlighted {
			hi = id
		}
		if hi < prevHighlight {
			t.Fatalf("frame %d: highlight moved backwards %d -> %d", f, prevHighlight, hi)
		}
		prevHighlight = hi
		if hi >= 0 {
			ln := p.lines[hi]
			if hi == p.scrollToIndex && p.t < ln.start {
				t.Fatalf("frame %d: scroll line %d not started (t=%.1f start=%.1f)", f, hi, p.t, ln.start)
			}
			if !ln.gradient {
				t.Fatalf("frame %d: highlighted line %d not in gradient mode", f, hi)
			}
			if ln.wr.to != amAlphaActive {
				t.Fatalf("frame %d: highlighted line %d wrapper target %.2f", f, hi, ln.wr.to)
			}
		}
		for id, ln := range p.lines {
			if id == hi {
				continue
			}
			if ln.gradient {
				t.Fatalf("frame %d: non-highlighted line %d in gradient mode", f, id)
			}
			// Blur target by distance from the active/scroll lines, scaled by
			// 0.8 because the 700px column is a narrow viewport (<= 1024px).
			latest := p.latestHigh
			if latest < 0 {
				latest = p.scrollToIndex
			}
			var dist float64
			if id < p.scrollToIndex {
				dist = float64(p.scrollToIndex-id) + 1
			} else {
				dist = float64(id - latest)
			}
			want := min(5.0, (1+dist)*0.8)
			if diff := ln.blur.to - want; diff > 1e-9 || diff < -1e-9 {
				t.Fatalf("frame %d: line %d blur target %.3f want %.3f (scroll=%d latest=%d)", f, id, ln.blur.to, want, p.scrollToIndex, latest)
			}
		}
	}
	if !sawLines {
		t.Fatal("no lyric lines were built")
	}
	p := h.p
	if len(p.lines) < 4 {
		t.Fatalf("expected wrapped answer to produce >=4 lines, got %d: %q", len(p.lines), lineTexts(p))
	}
	for i, ln := range p.lines {
		if ln.width > p.maxW+0.01 {
			t.Fatalf("line %d wider than maxW: %.1f > %.1f", i, ln.width, p.maxW)
		}
	}
	// Clock stalls at the last word: the final line stays highlighted and the
	// column rests with it at the 0.35 align position.
	last := len(p.lines) - 1
	if !p.highlighted[last] || p.scrollToIndex != last {
		t.Fatalf("end state: highlighted=%v scroll=%d last=%d", p.highlighted, p.scrollToIndex, last)
	}
	if p.t != p.maxEnd() {
		t.Fatalf("clock %.1f should stall at maxEnd %.1f", p.t, p.maxEnd())
	}
	// The focal line's top is always viewH*0.35 - h/2 (alignAnchor Center,
	// alignPosition 0.35): base + prefix[last] cancels prefix[last].
	wantTop := p.viewH*amAlignPos - p.lines[last].h/2
	if got := p.lines[last].posY.Target(); absF(got-wantTop) > 0.01 {
		t.Fatalf("last line posY target %.2f want %.2f", got, wantTop)
	}
	if absF(p.lines[last].posY.Pos()-wantTop) > 1.0 {
		t.Fatalf("last line did not settle at %.2f: pos %.2f", wantTop, p.lines[last].posY.Pos())
	}
	if !strings.Contains(strings.Join(lineTexts(p), " "), "spotlight.") {
		t.Fatalf("final word missing from lines: %q", lineTexts(p))
	}
	// Active line scale is back to 1 and the rest sit at 97% (AMLL scale spring).
	if sc := p.lines[last].scale.Pos(); absF(sc-1) > 0.005 {
		t.Fatalf("active line scale %.4f, want 1", sc)
	}
	if sc := p.lines[0].scale.Pos(); absF(sc-amInactiveSc) > 0.005 {
		t.Fatalf("inactive line scale %.4f, want %.2f", sc, amInactiveSc)
	}
}

// TestHighlightedLineReachesFocalSlotWhileStreaming guards the scroll
// regression where the stagger target of a line was re-queued on every
// streamed chunk, so the posY spring never started and the highlighted line
// stayed off-screen (at 2×viewH) for the whole answer.
func TestHighlightedLineReachesFocalSlotWhileStreaming(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	prevHi, hiSince := -1, -1
	checked := 0
	for f := 0; f < 700; f++ {
		h.step()
		p := h.p
		if len(p.lines) == 0 {
			continue
		}
		hi := -1
		for id := range p.highlighted {
			hi = id
		}
		if hi != prevHi {
			prevHi, hiSince = hi, f
		}
		if hi < 0 || p.lines[hi].end <= p.t || f-hiSince < 44 {
			continue
		}
		checked++
		want := p.viewH*amAlignPos - p.lines[hi].h/2
		if got := p.lines[hi].posY.Pos(); absF(got-want) > 3 {
			t.Fatalf("frame %d: highlighted line %d at y=%.1f, want focal %.1f", f, hi, got, want)
		}
	}
	if checked == 0 {
		t.Fatal("no highlighted line stayed active long enough to check")
	}
}

func TestChineseUnitsStayWholeAndWrap(t *testing.T) {
	answer := "你好！我是 Mochi，一个住在屏幕里的小家伙。\n你问我答，我会把回答像歌词一样一句一句唱出来，高亮扫过的部分就是我已经说出口的话。\n试试问我别的吧，比如今天适合做点什么。"
	h := newAmllHarness(t, answer)
	h.chunk = 1
	h.stepMs = 10
	for f := 0; f < 900; f++ {
		h.step()
	}
	p := h.p
	if len(p.lines) < 4 {
		t.Fatalf("expected wrapped Chinese answer to produce >=4 lines, got %d: %q", len(p.lines), lineTexts(p))
	}
	noWS := func(s string) string {
		return strings.Join(strings.Fields(s), "")
	}
	var concat strings.Builder
	for i, ln := range p.lines {
		if ln.width > p.maxW+0.01 {
			t.Fatalf("line %d wider than maxW: %.1f > %.1f (%q)", i, ln.width, p.maxW, lineTexts(p)[i])
		}
		if len(ln.words) == 0 {
			t.Fatalf("line %d empty", i)
		}
		for _, w := range ln.words {
			concat.WriteString(w.text)
			rs := []rune(w.text)
			// A unit is a Latin word or a single CJK rune (+ closing marks /
			// opening marks), never a whole phrase.
			if len(rs) > 1 {
				cjk := 0
				for _, r := range rs {
					if isWideRune(r) && !isCJKPunctRune(r) {
						cjk++
					}
				}
				if cjk > 1 {
					t.Fatalf("unit %q merges %d CJK runes", w.text, cjk)
				}
			}
		}
		// CJK units sit flush against each other; a space appears only where
		// the source had whitespace (before "Mochi").
		for j := 1; j < len(ln.words); j++ {
			gap := ln.words[j].x - (ln.words[j-1].x + ln.words[j-1].w)
			if gap > 0.01 && absF(gap-p.spaceW) > 0.01 {
				t.Fatalf("line %d gap before %q is %.2f, want 0 or %.2f", i, ln.words[j].text, gap, p.spaceW)
			}
		}
		// kinsoku: a wrapped line never starts with a closing mark
		if r, _ := utf8.DecodeRuneInString(ln.words[0].text); !isOpenPunct(r) && isClosePunct(r) {
			t.Fatalf("line %d starts with closing mark %q", i, ln.words[0].text)
		}
	}
	if got, want := concat.String(), noWS(answer); got != want {
		t.Fatalf("units do not reconstruct the answer:\n got %q\nwant %q", got, want)
	}
}

func TestStreamingOneRuneKeepsSpaces(t *testing.T) {
	answer := "Alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau"
	h := newAmllHarness(t, answer)
	h.chunk = 1
	h.stepMs = 10
	for f := 0; f < 900; f++ {
		h.step()
	}
	p := h.p
	var lines []string
	for i, ln := range p.lines {
		if ln.width > p.maxW+0.01 {
			t.Fatalf("line %d wider than maxW: %.1f > %.1f", i, ln.width, p.maxW)
		}
		for j := 1; j < len(ln.words); j++ {
			gap := ln.words[j].x - (ln.words[j-1].x + ln.words[j-1].w)
			if absF(gap-p.spaceW) > 0.01 {
				t.Fatalf("line %d word %q: gap %.2f, want one space %.2f", i, ln.words[j].text, gap, p.spaceW)
			}
		}
		parts := make([]string, len(ln.words))
		for j, w := range ln.words {
			parts[j] = w.text
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	if got := strings.Join(lines, " "); got != answer {
		t.Fatalf("streamed layout lost text:\n got %q\nwant %q", got, answer)
	}
}

func TestLineRestCacheInvalidatedWhenTextChanges(t *testing.T) {
	h := newAmllHarness(t, "alpha beta gamma")
	h.p.SetText("alpha be")
	if len(h.p.lines) != 1 {
		t.Fatalf("lines=%d", len(h.p.lines))
	}
	h.p.lines[0].restOK = true
	h.p.SetText("alpha beta")
	if h.p.lines[0].restOK {
		t.Fatal("rest image cache survived a change of the pending word")
	}
	h.p.lines[0].restOK = true
	h.p.SetStreamDone(true)
	if h.p.lines[0].restOK {
		t.Fatal("rest image cache survived the final commit")
	}
}

func TestClockWaitsForSlowStream(t *testing.T) {
	answer := "one two three four five six seven eight nine"
	h := newAmllHarness(t, answer)
	h.chunk = 1
	h.stepMs = 120 // a rune every 120ms: far slower than the 1x pace
	for f := 0; f < 700; f++ {
		h.step()
		p := h.p
		if len(p.lines) == 0 {
			continue
		}
		if p.t > p.maxEnd()+1e-9 {
			t.Fatalf("frame %d: clock %.2f ran past streamed text %.2f", f, p.t, p.maxEnd())
		}
		if r := p.clockRate(); r != 1 {
			t.Fatalf("frame %d: slow stream should stay at 1x pace, got %.3f", f, r)
		}
	}
	if lp := h.p.lines[len(h.p.lines)-1]; !h.p.highlighted[len(h.p.lines)-1] || lp.end != h.p.maxEnd() {
		t.Fatalf("last streamed word should be highlighted while waiting")
	}
}

func TestClockBoostsWhenStreamOutrunsReader(t *testing.T) {
	// The whole answer is already on screen after one chunk burst; the clock
	// should speed up so the sweep finishes well inside the 1x duration.
	h := newAmllHarness(t, demoEN)
	h.p.SetText(demoEN)
	h.p.SetStreamDone(true)
	natural := h.p.maxEnd()
	seenBoost := false
	frames := 0
	for ; frames < 2000; frames++ {
		h.p.Update(1000.0 / 60.0)
		if h.p.clockRate() > 1.5 {
			seenBoost = true
		}
		if h.p.t >= natural {
			break
		}
	}
	if !seenBoost {
		t.Fatal("clock never boosted on a full backlog")
	}
	elapsed := float64(frames) / 60.0
	// Ramp-down at the tail costs a little extra over the pure max-boost time.
	limit := natural/1000.0/amClockBoostMax*1.05 + 0.6
	if elapsed > limit || elapsed < natural/1000.0/amClockBoostMax {
		t.Fatalf("sweep took %.2fs, want within [%.2fs, %.2fs] (natural %.2fs, max boost %.1fx)", elapsed, natural/1000.0/amClockBoostMax, limit, natural/1000.0, amClockBoostMax)
	}
	// Verify the boost phase matches the documented ramp at a sample backlog.
	p := newAmllModelForRate(t)
	if r := p.clockRate(); absF(r-amClockBoostMax) > 1e-9 {
		t.Fatalf("rate at full backlog %.3f, want %.2f", r, amClockBoostMax)
	}
}

// newAmllModelForRate builds a model with a schedule whose frontier sits far
// ahead of the clock (a large backlog).
func newAmllModelForRate(t *testing.T) *AmLyricPlayer {
	t.Helper()
	h := newAmllHarness(t, demoEN)
	h.p.SetText(demoEN)
	h.p.SetStreamDone(true)
	return h.p
}

// TestScrollMovesWithoutTeleport guards the posY spring regression where a
// queued target (the stagger delay of the next focal line) was applied by
// overwriting the spring target before reading its current position, so the
// solver evaluated the new target against stale state and teleported the line
// tens of pixels in a single frame.
func TestScrollMovesWithoutTeleport(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	prevHi := -1
	firstSwitch := -1
	prev := map[int]float64{}
	prevStep := map[int]float64{}
	maxStep, maxAccel, moved := 0.0, 0.0, 0.0
	for f := 0; f < 1000; f++ {
		h.step()
		p := h.p
		hi := -1
		for id := range p.highlighted {
			hi = id
		}
		if hi != prevHi {
			if prevHi == 0 && hi == 1 && firstSwitch < 0 {
				// Skip the initial fly-in of the first lines (848 -> slot, by
				// design as fast as AMLL's); measure from the first scroll on.
				firstSwitch = f
				prev = map[int]float64{}
				prevStep = map[int]float64{}
			}
			prevHi = hi
		}
		if firstSwitch < 0 {
			continue
		}
		for i, ln := range p.lines {
			y := ln.posY.Pos()
			if py, ok := prev[i]; ok {
				step := y - py
				if d := absF(step); d > maxStep {
					maxStep = d
				}
				if absF(step) > moved {
					moved = absF(step)
				}
				if ps, ok := prevStep[i]; ok {
					if a := absF(step - ps); a > maxAccel {
						maxAccel = a
					}
				}
				prevStep[i] = step
			}
			prev[i] = y
		}
	}
	if firstSwitch < 0 {
		t.Fatal("highlight never moved from line 0 to line 1")
	}
	if moved < 3 {
		t.Fatalf("lines never scrolled after the first switch (max frame step %.2f)", moved)
	}
	// An 80px line pitch at 60fps peaks around 7px/frame; the teleport bug
	// stepped 48px in one frame.
	if maxStep > 14 {
		t.Fatalf("scroll teleported: %.1fpx in a single frame", maxStep)
	}
	if maxAccel > 6 {
		t.Fatalf("scroll jumped: frame-to-frame velocity change %.1fpx", maxAccel)
	}
}

// TestPreviousLineFadeOutIsAnimated checks that the line leaving the
// highlighted state crossfades out (gradient mask 1 -> 0 over 0.45s) and
// blurs in (0 -> level over 0.4s) instead of snapping.
func TestPreviousLineFadeOutIsAnimated(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	prevHi := -1
	for f := 0; f < 300; f++ {
		h.step()
		p := h.p
		hi := -1
		for id := range p.highlighted {
			hi = id
		}
		if prevHi == 0 && hi == 1 {
			break
		}
		prevHi = hi
	}
	p := h.p
	if len(p.lines) < 2 || p.highlighted[0] {
		t.Fatalf("line 0 never left the highlight: %v", p.highlighted)
	}
	ln := p.lines[0]
	if g := ln.g.Value(p.now); g < 0.95 {
		t.Fatalf("fade-out started at g=%.3f, want ~1", g)
	}
	if b := ln.blur.Value(p.now); b > 0.3 {
		t.Fatalf("blur started at %.2f, want ~0", b)
	}
	var gs, bs, wr []float64
	for k := 0; k < 36; k++ {
		h.step()
		gs = append(gs, ln.g.Value(p.now))
		bs = append(bs, ln.blur.Value(p.now))
		wr = append(wr, ln.wr.Value(p.now))
	}
	interG, interB, interW := 0, 0, 0
	for k := range gs {
		if gs[k] > 0.05 && gs[k] < 0.95 {
			interG++
		}
		if k > 0 && gs[k] > gs[k-1]+1e-9 {
			t.Fatalf("fade-out g not monotonic at frame %d: %.3f -> %.3f", k, gs[k-1], gs[k])
		}
		if k > 0 && gs[k-1]-gs[k] > 0.25 {
			t.Fatalf("fade-out g snapped at frame %d: %.3f -> %.3f", k, gs[k-1], gs[k])
		}
		if bs[k] > 0.05 && bs[k] < ln.blur.to-0.05 {
			interB++
		}
		if wr[k] > amAlphaActive+0.01 && wr[k] < 0.99 {
			interW++
		}
	}
	if interG < 8 {
		t.Fatalf("fade-out g had only %d intermediate frames: %v", interG, gs)
	}
	if gs[len(gs)-1] > 0.01 {
		t.Fatalf("fade-out did not finish within 36 frames: g=%.3f", gs[len(gs)-1])
	}
	if interB < 6 {
		t.Fatalf("blur-in had only %d intermediate frames: %v", interB, bs)
	}
	if absF(bs[len(bs)-1]-ln.blur.to) > 0.05 {
		t.Fatalf("blur did not reach %.2f: %.3f", ln.blur.to, bs[len(bs)-1])
	}
	if interW < 6 {
		t.Fatalf("wrapper opacity had only %d intermediate frames: %v", interW, wr)
	}
}

// TestWordClocksSettleAfterLineLeaves: AMLL's disable() plays the float
// animations in reverse at their original rate, so a line that left the
// highlight must stop animating once the reverse finishes (at most one float
// duration later) instead of decaying from an unbounded clock.
func TestWordClocksSettleAfterLineLeaves(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	prevHi := -1
	for f := 0; f < 300; f++ {
		h.step()
		hi := -1
		for id := range h.p.highlighted {
			hi = id
		}
		if prevHi == 0 && hi == 1 {
			break
		}
		prevHi = hi
	}
	p := h.p
	ln := p.lines[0]
	if !p.lineAnimating(ln) {
		t.Fatal("line 0 should still be animating right after leaving the highlight")
	}
	for k := 0; k < 70; k++ { // 1.17s > the 1000ms float duration
		h.step()
	}
	if p.lineAnimating(ln) {
		t.Fatalf("line 0 still animating %.2fs after leaving the highlight", 70/60.0)
	}
	for i, w := range ln.words {
		if w.floatT != 0 {
			t.Fatalf("word %d %q float clock %.1f not settled", i, w.text, w.floatT)
		}
	}
}

// amllMaskCursor is a line-for-line port of WebMaskAnimator's keyframe
// generator (generateWordKeyframes / advancePauseTimeline /
// advancePlainWordTimeline / advanceTimelineStep / pushClampedKeyframe) for
// one word, evaluated at relative time relMs since the line start. It returns
// the mask-position in px, which the shader turns into the fade centre at
// word.x + word.w + pad + pos + fw/2.
func amllMaskCursor(ln *amLine, wi int, pad, fw, relMs float64) float64 {
	ws := ln.words
	lineStart := ln.start
	total := math.Max(ln.end-ln.start, 1)
	widthBefore := fw
	for j := 0; j < wi; j++ {
		widthBefore += ws[j].w
	}
	minOffset := -(ws[wi].w + 2*pad + fw)
	initialPos := -widthBefore - ws[wi].w - pad - fw

	type kf struct{ offset, pos float64 }
	var frames []kf
	curPos, lastPos := initialPos, initialPos
	timeOffset, lastTime, lastTimeStamp := 0.0, 0.0, 0.0
	pushClamped := func() {
		moveOffset := curPos - lastPos
		time := math.Min(1, math.Max(0, timeOffset))
		duration := time - lastTime
		msPerPixel := 0.0
		if moveOffset != 0 {
			msPerPixel = math.Abs(duration / moveOffset)
		}
		if curPos > minOffset && lastPos < minOffset {
			staticTime := math.Abs(lastPos-minOffset) * msPerPixel
			frames = append(frames, kf{lastTime + staticTime, math.Min(math.Max(lastPos, minOffset), 0)})
		}
		if curPos > 0 && lastPos < 0 {
			staticTime := math.Abs(lastPos) * msPerPixel
			frames = append(frames, kf{lastTime + staticTime, math.Min(math.Max(curPos, minOffset), 0)})
		}
		frames = append(frames, kf{time, math.Min(math.Max(curPos, minOffset), 0)})
		lastPos = curPos
		lastTime = time
	}
	advance := func(duration, movePx float64) {
		timeOffset += duration / total
		curPos += movePx
		if duration > 0 {
			pushClamped()
		}
	}
	pushClamped()
	for j := range ws {
		// advancePauseTimeline
		curTimeStamp := ws[j].start - lineStart
		if staticDuration := curTimeStamp - lastTimeStamp; staticDuration > 0 {
			advance(staticDuration, 0)
		}
		lastTimeStamp = curTimeStamp
		// advancePlainWordTimeline
		fadeDuration := math.Max(0, ws[j].end-ws[j].start)
		movePx := ws[j].w
		if j == 0 {
			movePx += fw * 1.5
		}
		if j == len(ws)-1 {
			movePx += fw * 0.5
		}
		advance(fadeDuration, movePx)
		lastTimeStamp += fadeDuration
	}
	frac := math.Min(1, math.Max(0, relMs/total))
	// Web Animations linear interpolation between keyframes of offset frac.
	if frac <= frames[0].offset {
		return frames[0].pos
	}
	for k := 1; k < len(frames); k++ {
		if frac <= frames[k].offset {
			a, b := frames[k-1], frames[k]
			if b.offset <= a.offset {
				return b.pos
			}
			x := (frac - a.offset) / (b.offset - a.offset)
			return a.pos + (b.pos-a.pos)*x
		}
	}
	return frames[len(frames)-1].pos
}

// TestMaskMatchesAmllKeyframes compares the Go mask centre against the ported
// WebMaskAnimator keyframes for every word of a line at many times, including
// pauses, word boundaries and the end of the line.
func TestMaskMatchesAmllKeyframes(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	h.p.SetText(demoEN)
	h.p.SetStreamDone(true)
	p := h.p
	pad := p.F * amWordPadEm
	checked := 0
	for li, ln := range p.lines {
		if len(ln.words) < 2 {
			continue
		}
		for step := 0.0; step <= ln.end-ln.start+200; step += 5 {
			now := ln.start + step
			p.t = now
			front := p.frontX(ln)
			for wi, w := range ln.words {
				refPos := amllMaskCursor(ln, wi, pad, p.fadeW, step)
				want := w.x + w.w + pad + refPos + p.fadeW/2
				got := p.maskCenterX(ln, wi, front)
				if absF(got-want) > 0.02 {
					t.Fatalf("line %d word %d %q at +%.0fms: mask centre %.3f, WebMaskAnimator keyframes give %.3f", li, wi, w.text, step, got, want)
				}
				checked++
			}
		}
	}
	if checked < 1000 {
		t.Fatalf("only %d mask samples checked", checked)
	}
}

// TestLastWordReachesFullBrightness: with the per-word masks every word,
// including the last one of a line, is swept completely by the time its own
// playback ends (and at rest), which the earlier single global front missed by
// the width of the word spaces.
func TestLastWordReachesFullBrightness(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	h.p.SetText(demoEN)
	h.p.SetStreamDone(true)
	p := h.p
	fw := p.fadeW
	for li, ln := range p.lines {
		// End of the line (and rest): every word fully bright.
		p.t = ln.end
		front := p.frontX(ln)
		for wi, w := range ln.words {
			c := p.maskCenterX(ln, wi, front)
			if c-fw/2 < w.x+w.w-0.01 {
				t.Fatalf("line %d word %d %q: fade centre %.2f leaves %.2fpx of the word dark at line end", li, wi, w.text, c, w.x+w.w-(c-fw/2))
			}
		}
		// End of each non-final word's own time: its fade centre sits on its
		// right edge (AMLL keyframe: the word sweeps its width over its time).
		for wi, w := range ln.words {
			if wi == len(ln.words)-1 {
				continue
			}
			p.t = w.end
			c := p.maskCenterX(ln, wi, p.frontX(ln))
			if absF(c-(w.x+w.w)) > 0.05 {
				t.Fatalf("line %d word %d %q: fade centre %.2f at word end, want right edge %.2f", li, wi, w.text, c, w.x+w.w)
			}
		}
	}
}

// TestTextOriginAlignsWithMask: the text raster in the line image and the
// karaoke mask use the same origin, so line x=0 lands at viewport x=textX and
// the fade centres computed in line coordinates sit on the rendered glyphs.
func TestTextOriginAlignsWithMask(t *testing.T) {
	h := newAmllHarness(t, demoEN)
	h.p.SetText(demoEN)
	h.p.SetStreamDone(true)
	p := h.p
	ln := p.lines[len(p.lines)-1]
	p.t = ln.end
	g := p.colGeoM(ln, 1)
	x, _ := g.Apply(p.textLeft(), 0)
	if absF(x-p.textX) > 1e-6 {
		t.Fatalf("text origin maps to viewport x=%.2f, want textX=%.2f (mask WipeX is textX+centre)", x, p.textX)
	}
	if p.textX+ln.width > p.viewW-p.textX+0.01 {
		t.Fatalf("line width %.2f overflows the padded column", ln.width)
	}
}

func lineTexts(p *AmLyricPlayer) []string {
	out := make([]string, len(p.lines))
	for i, ln := range p.lines {
		parts := make([]string, len(ln.words))
		for j, w := range ln.words {
			parts[j] = w.text
		}
		out[i] = strings.Join(parts, " ")
	}
	return out
}

func absF(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
