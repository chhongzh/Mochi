package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCueStatesCoverCharacter(t *testing.T) {
	if len(cueStates) != len(EYE_PLAYLIST) {
		t.Fatalf("cueStates has %d states, EYE_PLAYLIST has %d", len(cueStates), len(EYE_PLAYLIST))
	}
	for name := range EYE_PLAYLIST {
		if !isCueState(name) {
			t.Fatalf("state %q is in EYE_PLAYLIST but not offered to the model", name)
		}
		if cueGloss[name] == "" {
			t.Fatalf("state %q has no model-facing gloss", name)
		}
	}
	for a := range cueActions {
		if isCueState(a) {
			t.Fatalf("action %q collides with a state name", a)
		}
	}
}

func TestSplitCues(t *testing.T) {
	type wantCue struct {
		kind cueKind
		name string
		off  int
	}
	cases := []struct {
		in      string
		visible string
		cues    []wantCue
	}{
		{`<emo name="happy"/>Hi there`, "Hi there", []wantCue{{cueState, "happy", 0}}},
		{`<happy/>Hi there`, "Hi there", []wantCue{{cueState, "happy", 0}}},
		{`<emo name='sad' />one two`, "one two", []wantCue{{cueState, "sad", 0}}},
		{`<emo name=proud>one two`, "one two", []wantCue{{cueState, "proud", 0}}},
		{`<thinking/>one <spin/>two <burst/>three`, "one two three", []wantCue{
			{cueState, "thinking", 0}, {cueAction, "spin", 4}, {cueAction, "burst", 8},
		}},
		{`<celebrate/>太棒了<emo name="happy"/> 替你开心`, "太棒了替你开心", []wantCue{
			{cueState, "celebrate", 0}, {cueState, "happy", len("太棒了")},
		}},
		{`<celebrate/>Great. <happy/> You too`, "Great. You too", []wantCue{
			{cueState, "celebrate", 0}, {cueState, "happy", len("Great. ")},
		}},
		{`<emo name="bogus"/>kept <dance/>text <emo/>plain </emo>`, "kept text plain ", nil},
		{`a < b and 1<2`, "a < b and 1<2", nil},
		{`<emo name="sad">line one</emo>
<laughing/>line two`, "line one\nline two", []wantCue{
			{cueState, "sad", 0}, {cueState, "laughing", len("line one\n")},
		}},
		{`x <happy`, "x <happy", nil}, // a partial tag that never completes is text once the answer ends
	}
	for _, c := range cases {
		vis, cues := splitCuesFinal(c.in)
		if vis != c.visible {
			t.Fatalf("splitCuesFinal(%q) visible = %q, want %q", c.in, vis, c.visible)
		}
		if len(cues) != len(c.cues) {
			t.Fatalf("splitCuesFinal(%q) cues = %+v, want %+v", c.in, cues, c.cues)
		}
		for i, w := range c.cues {
			if cues[i] != (amCue{kind: w.kind, name: w.name, off: w.off}) {
				t.Fatalf("splitCuesFinal(%q) cue %d = %+v, want %+v", c.in, i, cues[i], w)
			}
		}
	}
	// While streaming, a trailing fragment that may still become a tag is held.
	if vis, cues := splitCues("x <happy"); vis != "x " || len(cues) != 0 {
		t.Fatalf("streaming splitCues(\"x <happy\") = %q, %+v; want \"x \" held", vis, cues)
	}
	if vis, cues := splitCues("<sad/>hello"); vis != "hello" || len(cues) != 1 {
		t.Fatalf("streaming splitCues(\"<sad/>hello\") = %q, %+v", vis, cues)
	}
}

// TestSplitCuesStreamingPrefixStable streams raw text byte by byte (and in
// two-byte chunks) and checks that every intermediate visible text is a
// prefix of the final one and every cue seen early is still there with the
// same offset: SetText during streaming relies on append-only text.
func TestSplitCuesStreamingPrefixStable(t *testing.T) {
	inputs := []string{
		"<celebrate/>太棒了，终于交上去了！<emo name=\"happy\"/> 替你开心。<spin/>\n<proud/>今天值得好好犒劳一下自己。",
		"<excited/> A hash table is like a set of boxes. <thinking/> It uses a hash function. a < b and 1<2 stay text. <burst/>Done<x",
		"<emo name=\"sad\"/>听到这个消息我很难过。 <emo name=\"thinking\"/>先别放弃，今晚安静时去找找。",
	}
	for _, raw := range inputs {
		finalVis, finalCues := splitCues(raw)
		for step := 1; step <= 2; step++ {
			prevLen := 0
			for n := 0; n <= len(raw); n += step {
				vis, cues := splitCues(raw[:n])
				if !strings.HasPrefix(finalVis, vis) {
					t.Fatalf("raw[:%d]: visible %q is not a prefix of final %q", n, vis, finalVis)
				}
				if len(vis) < prevLen {
					t.Fatalf("raw[:%d]: visible text shrank %d -> %d", n, prevLen, len(vis))
				}
				prevLen = len(vis)
				if len(cues) > len(finalCues) {
					t.Fatalf("raw[:%d]: %d cues, final has %d", n, len(cues), len(finalCues))
				}
				for i, c := range cues {
					if c != finalCues[i] {
						t.Fatalf("raw[:%d]: cue %d = %+v, final %+v", n, i, c, finalCues[i])
					}
				}
			}
		}
	}
}

// TestCuesFireOnKaraokeClock runs the demo streaming pace (or a custom raw
// text) and checks that cues fire once, in order, when the karaoke clock
// reaches the word that follows the tag, not when the bytes arrive.
func TestCuesFireOnKaraokeClock(t *testing.T) {
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	raw := "<sad/>one two three <excited/>four five six\n<playful/>seven eight nine <burst/>ten <spin/>"
	runes := []rune(raw)
	p := newAmLyricModel(src, chatViewW, chatViewH, nil)

	type firing struct {
		cue amCue
		t   float64
	}
	var fired []firing
	p.OnCue = func(c amCue) { fired = append(fired, firing{c, p.t}) }

	idx, sim, nextAt := 0, 0.0, 700.0
	done := false
	const dt = 1000.0 / 60.0
	for f := 0; f < 1500; f++ {
		sim += dt
		for !done && sim >= nextAt {
			if idx >= len(runes) {
				done = true
				break
			}
			n := 2
			if runes[idx] == '\n' {
				n = 1
			}
			if idx+n > len(runes) {
				n = len(runes) - idx
			}
			idx += n
			nextAt += 26
			if runes[idx-1] == '\n' {
				nextAt += 214
			}
		}
		vis, cues := splitCues(string(runes[:idx]))
		p.SetCues(cues)
		p.SetText(vis)
		p.SetStreamDone(done)
		before := len(fired)
		p.Update(dt)
		// A cue may only fire once the word that follows its tag is scheduled.
		for _, fr := range fired[before:] {
			at, ok := p.cueTime(fr.cue.off)
			if !ok {
				t.Fatalf("frame %d: cue %+v fired before the text after it was scheduled", f, fr.cue)
			}
			if fr.t < at-1e-9 {
				t.Fatalf("frame %d: cue %+v fired at t=%.1f before its word starts at %.1f", f, fr.cue, fr.t, at)
			}
			if fr.t-at > dt*amClockBoostMax+1e-6 {
				t.Fatalf("frame %d: cue %+v fired %.1fms late (t=%.1f word start %.1f)", f, fr.cue, fr.t-at, fr.t, at)
			}
		}
	}
	want := []amCue{
		{cueState, "sad", 0},
		{cueState, "excited", len("one two three ")},
		{cueState, "playful", len("one two three four five six\n")},
		{cueAction, "burst", len("one two three four five six\nseven eight nine ")},
		{cueAction, "spin", len("one two three four five six\nseven eight nine ten ")},
	}
	if len(fired) != len(want) {
		t.Fatalf("fired %d cues %+v, want %d", len(fired), fired, len(want))
	}
	for i, w := range want {
		if fired[i].cue != w {
			t.Fatalf("fired[%d] = %+v, want %+v", i, fired[i].cue, w)
		}
	}
	// The first cue fires with the first word; later cues fire exactly when
	// their word starts playing, i.e. strictly later than the cue before.
	for i := 1; i < len(fired); i++ {
		if fired[i].t <= fired[i-1].t {
			t.Fatalf("cue %d fired at %.1f, not after cue %d at %.1f", i, fired[i].t, i-1, fired[i-1].t)
		}
	}
	// The spin tag trails the last word: it fires when the sweep ends.
	if !p.AtRest() {
		t.Fatalf("sweep did not finish: t=%.1f maxEnd=%.1f", p.t, p.maxEnd())
	}
	if fired[len(fired)-1].t < p.maxEnd()-1e-9 {
		t.Fatalf("trailing cue fired at %.1f before the sweep end %.1f", fired[len(fired)-1].t, p.maxEnd())
	}
}

// TestSplitCuesDemoReplies checks the built-in demo answers: every paragraph
// opens with a state cue, expressions switch often (no two consecutive state
// cues repeat), an action cue is present, and Chinese markup does not leave
// stray spaces.
func TestSplitCuesDemoReplies(t *testing.T) {
	d := &demoBackend{}
	for _, prompt := range []string{"Hello there", "你好呀", "今天天气怎么样"} {
		raw := d.reply(prompt)
		vis, cues := splitCues(raw)
		if strings.Contains(vis, "<") || strings.Contains(vis, ">") {
			t.Fatalf("%q: markup leaked into visible text: %q", prompt, vis)
		}
		paras := strings.Split(raw, "\n")
		if len(cues) < len(paras)+1 {
			t.Fatalf("%q: want more than one cue per paragraph, got %+v", prompt, cues)
		}
		if cues[0].kind != cueState || cues[0].off != 0 {
			t.Fatalf("%q: first cue %+v, want a state at offset 0", prompt, cues[0])
		}
		prevState, actions := "", 0
		for _, c := range cues {
			switch c.kind {
			case cueState:
				if !isCueState(c.name) {
					t.Fatalf("%q: unknown state %q", prompt, c.name)
				}
				if c.name == prevState {
					t.Fatalf("%q: consecutive state cues repeat %q", prompt, c.name)
				}
				prevState = c.name
			case cueAction:
				if !cueActions[c.name] {
					t.Fatalf("%q: unknown action %q", prompt, c.name)
				}
				actions++
			}
		}
		if actions == 0 {
			t.Fatalf("%q: demo reply has no action cue: %+v", prompt, cues)
		}
		for i, para := range paras {
			if !strings.HasPrefix(para, "<") {
				t.Fatalf("%q: paragraph %d does not open with a cue: %q", prompt, i, para)
			}
		}
	}
}

// TestSystemPromptAsksForFrequentSwitches guards the instruction that makes
// the model tag every sentence and vary consecutive expressions.
func TestSystemPromptAsksForFrequentSwitches(t *testing.T) {
	for _, want := range []string{appNameZH, appNameEN, "每一句话的开头都必须放一个状态标签", "相邻两句话的状态必须不同", "不要整段回答只用一个表情"} {
		if !strings.Contains(chatSystemPrompt, want) {
			t.Fatalf("system prompt is missing %q", want)
		}
	}
	for _, s := range cueStates {
		if !strings.Contains(chatSystemPrompt, s+" "+cueGloss[s]) {
			t.Fatalf("system prompt does not offer state %q", s)
		}
	}
	for a := range cueActions {
		if !strings.Contains(chatSystemPrompt, "<"+a+"/>") {
			t.Fatalf("system prompt does not offer action %q", a)
		}
	}
}

// TestLiveModelDirectsExpressions sends the real system prompt to the local
// OpenAI-compatible provider and checks that the reply carries cue tags that
// split cleanly, leaving plain visible text. Skipped without a provider.
func TestLiveModelDirectsExpressions(t *testing.T) {
	const base = "http://127.0.0.1:8001/v1"
	probe := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := probe.Get(base + "/models")
	if err != nil {
		t.Skipf("local OpenAI-compatible provider not reachable at %s: %v", base, err)
	}
	resp.Body.Close()

	b := newOpenAIBackend(base, "deepseek-v4.1-flash", "")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: "我今天终于把拖了一个月的项目交上去了！"}})
	if err != nil {
		t.Fatal(err)
	}
	var raw strings.Builder
	for ev := range ch {
		if ev.Err != nil {
			t.Fatalf("stream error: %v", ev.Err)
		}
		raw.WriteString(ev.Text)
	}
	vis, cues := splitCues(raw.String())
	t.Logf("raw: %q", raw.String())
	t.Logf("visible: %q", vis)
	t.Logf("cues: %+v", cues)
	if strings.TrimSpace(vis) == "" {
		t.Fatal("empty visible text")
	}
	if strings.ContainsAny(vis, "<>") {
		t.Fatalf("tag markup leaked into visible text: %q", vis)
	}
	if len(cues) == 0 {
		t.Fatalf("model reply carried no cues: %q", raw.String())
	}
	valid := 0
	stateCues, actions, prevState := 0, 0, ""
	for _, c := range cues {
		if c.kind == cueState && isCueState(c.name) || c.kind == cueAction && cueActions[c.name] {
			valid++
		}
		if c.kind == cueState {
			stateCues++
			if c.name == prevState {
				t.Fatalf("consecutive state cues repeat %q: %+v", c.name, cues)
			}
			prevState = c.name
		} else {
			actions++
		}
		if c.off < 0 || c.off > len(vis) {
			t.Fatalf("cue offset %d out of range for %d-byte visible text", c.off, len(vis))
		}
	}
	if valid != len(cues) {
		t.Fatalf("reply has cues with unknown names: %+v", cues)
	}
	// The prompt asks for a state tag on every sentence and an action tag, so
	// an answer should visibly switch expressions more than once.
	if stateCues < 2 {
		t.Fatalf("want >=2 state cues (more expression switching), got %+v", cues)
	}
	if actions == 0 {
		t.Fatalf("want at least one action cue, got %+v", cues)
	}
}
