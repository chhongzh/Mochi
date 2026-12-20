package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/compose"
)

// TestOpenAIBackendEmitsThinking checks that delta.reasoning_content is
// streamed as thinking events ahead of the answer text and stays out of the
// answer and the chat history.
func TestOpenAIBackendEmitsThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"choices":[{"delta":{"role":"assistant","content":"","reasoning_content":""}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"Let me "}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"think. 1+1=2."}}]}`,
			`{"choices":[{"delta":{"content":"<happy/>答案"}}]}`,
			`{"choices":[{"delta":{"content":"是 2。"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	b := newOpenAIBackend(srv.URL+"/v1", "m", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: "1+1?"}})
	if err != nil {
		t.Fatal(err)
	}
	var think, text strings.Builder
	var order []string
	for ev := range ch {
		if ev.Err != nil {
			t.Fatalf("stream error: %v", ev.Err)
		}
		if ev.Thinking != "" {
			think.WriteString(ev.Thinking)
			order = append(order, "t")
		}
		if ev.Text != "" {
			text.WriteString(ev.Text)
			order = append(order, "a")
		}
	}
	if think.String() != "Let me think. 1+1=2." {
		t.Errorf("thinking = %q", think.String())
	}
	if text.String() != "<happy/>答案是 2。" {
		t.Errorf("answer = %q", text.String())
	}
	if strings.Join(order, "") != "ttaa" {
		t.Errorf("event order = %v, want thinking before the answer", order)
	}

	// Through the controller: thinking is exposed for display, the history
	// stores only the answer.
	c := newChatController(b)
	c.Send("1+1?")
	s := waitChat(t, c, chatDone)
	if s.Thinking != "Let me think. 1+1=2." {
		t.Errorf("snapshot thinking = %q", s.Thinking)
	}
	if s.Answer != "<happy/>答案是 2。" {
		t.Errorf("snapshot answer = %q", s.Answer)
	}
	hist := c.History()
	if len(hist) != 2 || hist[1].Role != "assistant" || hist[1].Text != "<happy/>答案是 2。" {
		t.Errorf("history = %+v, want the answer only", hist)
	}
}

// TestOpenAIBackendNonStreamingThinking covers the non-streaming fallback.
func TestOpenAIBackendNonStreamingThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"hi","reasoning_content":"pondering"}}]}`)
	}))
	defer srv.Close()
	b := newOpenAIBackend(srv.URL+"/v1", "m", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	think, text := "", ""
	for ev := range ch {
		think += ev.Thinking
		text += ev.Text
	}
	if think != "pondering" || text != "hi" {
		t.Errorf("thinking = %q, text = %q", think, text)
	}
}

// TestControllerThinkingLifecycle checks thinking accumulates in the
// snapshot, is reset by the next prompt, and never leaks into the answer.
func TestControllerThinkingLifecycle(t *testing.T) {
	fb := &fakeBackend{name: "A", thinking: "\n\nfirst thought", reply: "<happy/>reply"}
	c := newChatController(fb)
	c.Send("q1")
	s := waitChat(t, c, chatDone)
	if s.Thinking != "first thought" {
		t.Errorf("thinking = %q, want leading newlines trimmed", s.Thinking)
	}
	if s.Answer != "<happy/>reply" {
		t.Errorf("answer = %q", s.Answer)
	}
	fb.mu.Lock()
	fb.thinking = "second thought"
	fb.mu.Unlock()
	c.Send("q2")
	s = waitChat(t, c, chatDone)
	if s.Thinking != "second thought" {
		t.Errorf("thinking after next send = %q, want the old thinking reset", s.Thinking)
	}
}

// TestDemoThinkingPrecedesReply checks the offline demo streams thinking text
// before its first answer chunk.
func TestDemoThinkingPrecedesReply(t *testing.T) {
	for _, prompt := range []string{"你好呀", "今天适合做点什么", "Hello there"} {
		if strings.TrimSpace(demoThinking(prompt)) == "" {
			t.Fatalf("empty demo thinking for %q", prompt)
		}
	}
	b := &demoBackend{}
	ch, err := b.Stream(context.Background(), []chatMsg{{Role: "user", Text: "你好"}})
	if err != nil {
		t.Fatal(err)
	}
	var think, text strings.Builder
	sawText := false
	thinkBeforeText := true
	done := false
	for f := 0; f < 3000 && !done; f++ {
		b.Tick(1000.0 / 60.0)
	drain:
		for {
			select {
			case ev := <-ch:
				if ev.Thinking != "" {
					think.WriteString(ev.Thinking)
					if sawText {
						thinkBeforeText = false
					}
				}
				if ev.Text != "" {
					sawText = true
					text.WriteString(ev.Text)
				}
				if ev.Done {
					done = true
				}
			default:
				break drain
			}
		}
	}
	if !done {
		t.Fatal("demo stream never finished")
	}
	if think.Len() == 0 || !thinkBeforeText {
		t.Errorf("demo thinking = %q (before text: %v)", think.String(), thinkBeforeText)
	}
	if text.String() != b.reply("你好") {
		t.Errorf("demo answer changed: %q", text.String())
	}
	if !strings.Contains(think.String(), "\n") {
		t.Errorf("demo thinking should have several lyric lines: %q", think.String())
	}
}

// TestLyricContentPicksThinkingOrAnswer covers what the lyric column shows:
// thinking (cue tags stripped, stream open) while there is no answer, then
// the answer with its cues.
func TestLyricContentPicksThinkingOrAnswer(t *testing.T) {
	// Thinking only: shown with tags stripped, not marked done.
	text, cues, done, thinking := lyricContent(chatSnapshot{Status: chatWaiting, Thinking: "先想想<curious/>再回答"})
	if text != "先想想再回答" || len(cues) != 0 || done || !thinking {
		t.Errorf("thinking-only: text=%q cues=%v done=%v thinking=%v", text, cues, done, thinking)
	}
	// Both: the answer wins.
	text, cues, done, thinking = lyricContent(chatSnapshot{Status: chatStreaming, Answer: "<happy/>答案", Thinking: "先想想"})
	if text != "答案" || len(cues) != 1 || cues[0].name != "happy" || done || thinking {
		t.Errorf("answer wins: text=%q cues=%+v done=%v thinking=%v", text, cues, done, thinking)
	}
	// Done with an answer: final split, done flag set.
	text, _, done, thinking = lyricContent(chatSnapshot{Status: chatDone, Answer: "<happy/>答案", Thinking: "先想想"})
	if text != "答案" || !done || thinking {
		t.Errorf("done: text=%q done=%v thinking=%v", text, done, thinking)
	}
	// Nothing at all.
	text, cues, done, thinking = lyricContent(chatSnapshot{Status: chatWaiting})
	if text != "" || len(cues) != 0 || done || thinking {
		t.Errorf("empty: text=%q cues=%v done=%v thinking=%v", text, cues, done, thinking)
	}
	// Error with no answer keeps the thinking visible.
	text, _, _, thinking = lyricContent(chatSnapshot{Status: chatDone, Thinking: "想了一半", Err: fmt.Errorf("boom")})
	if text != "想了一半" || !thinking {
		t.Errorf("error with thinking: text=%q thinking=%v", text, thinking)
	}
}

// TestToolNotes checks the thinking lines the Eino middleware narrates for
// tool calls.
func TestToolNotes(t *testing.T) {
	if got := toolCallNote("request_get", `{"url":"https://example.com"}`); got != "\n正在调用 request_get · {\"url\":\"https://example.com\"}\n" {
		t.Errorf("toolCallNote = %q", got)
	}
	if got := toolCallNote("request_get", "{}"); got != "\n正在调用 request_get\n" {
		t.Errorf("toolCallNote empty args = %q", got)
	}
	long := strings.Repeat("a", 300)
	if got := toolCallNote("x", long); strings.Count(got, "a") != 79 || !strings.HasPrefix(got, "\n正在调用 x · ") || !strings.HasSuffix(got, "…\n") {
		t.Errorf("toolCallNote long args not truncated to 80: %q", got)
	}
	if got := toolResultNote("request_get", "<html>Example Domain</html>", nil); got != "request_get 返回了结果 · <html>Example Domain</html>\n" {
		t.Errorf("toolResultNote = %q", got)
	}
	if got := toolResultNote("request_get", "", fmt.Errorf("connection refused")); got != "request_get 出错了 · connection refused\n" {
		t.Errorf("toolResultNote error = %q", got)
	}
	if got := toolResultNote("request_get", "   ", nil); got != "request_get 执行完毕\n" {
		t.Errorf("toolResultNote empty = %q", got)
	}
}

// TestToolAuditMiddlewareNarrates checks the middleware forwards the call and
// result notes to the thinking sink in order (and tolerates a nil sink).
func TestToolAuditMiddlewareNarrates(t *testing.T) {
	a := newToolAudit()
	var notes []string
	mw := toolAuditMiddleware(a, func(s string) { notes = append(notes, s) })
	ep := mw.Invokable(func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
		return &compose.ToolOutput{Result: "ok"}, nil
	})
	if _, err := ep(context.Background(), &compose.ToolInput{Name: "request_get", Arguments: `{"url":"u"}`}); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || !strings.HasPrefix(notes[0], "\n正在调用 request_get") || !strings.HasPrefix(notes[1], "request_get 返回了结果 · ok") {
		t.Errorf("notes = %q", notes)
	}
	// nil sink is fine
	mw2 := toolAuditMiddleware(newToolAudit(), nil)
	if _, err := mw2.Invokable(func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
		return &compose.ToolOutput{Result: "ok"}, nil
	})(context.Background(), &compose.ToolInput{Name: "x"}); err != nil {
		t.Fatal(err)
	}
}

// thinkTestBackend lets a test push events into a controller by hand.
type thinkTestBackend struct{ ch chan chatEvent }

func (b *thinkTestBackend) Name() string { return "think-test" }
func (b *thinkTestBackend) Stream(context.Context, []chatMsg) (<-chan chatEvent, error) {
	return b.ch, nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestThinkingLyricsPresentation covers the thinking presentation controls:
// the karaoke clock runs thinkClockSpeed times faster, the column's opacity
// breathes between thinkOpacityMin and 1, and syncChat applies both while the
// thinking text (including its hold) is on stage and restores speed 1 and
// full opacity for the answer.
func TestThinkingLyricsPresentation(t *testing.T) {
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}

	// Speed: the karaoke clock advances speed times faster on the same text.
	advance := func(mul float64) float64 {
		p := newAmLyricModel(src, chatViewW, chatViewH, nil)
		p.SetSpeed(mul)
		p.SetText(strings.Repeat("这是一段用于测试滚动速度的思考文字。", 8))
		p.SetStreamDone(true)
		for i := 0; i < 10; i++ {
			p.Update(1000.0 / 60.0)
		}
		return p.t
	}
	base := advance(1)
	fast := advance(thinkClockSpeed)
	if base <= 0 {
		t.Fatalf("clock did not advance: %v", base)
	}
	if ratio := fast / base; math.Abs(ratio-thinkClockSpeed) > 0.05 {
		t.Errorf("clock ratio = %.3f, want %.1f", ratio, thinkClockSpeed)
	}

	// Clamping and defaults.
	p := newAmLyricModel(src, chatViewW, chatViewH, nil)
	if p.speed != 1 || p.opacity != 1 {
		t.Errorf("defaults: speed %v opacity %v", p.speed, p.opacity)
	}
	p.SetSpeed(100)
	if p.speed != 8 {
		t.Errorf("SetSpeed(100) = %v, want 8", p.speed)
	}
	p.SetSpeed(0.01)
	if p.speed != 0.25 {
		t.Errorf("SetSpeed(0.01) = %v, want 0.25", p.speed)
	}
	p.SetSpeed(-1)
	if p.speed != 1 {
		t.Errorf("SetSpeed(-1) = %v, want 1", p.speed)
	}
	p.SetOpacity(0.5)
	if p.opacity != 0.5 {
		t.Errorf("SetOpacity(0.5) = %v", p.opacity)
	}
	for _, v := range []float64{0, -3, 5} {
		p.SetOpacity(v)
		if p.opacity != 1 {
			t.Errorf("SetOpacity(%v) = %v, want 1", v, p.opacity)
		}
	}

	// The breathing pulse: dim at the start, opaque halfway, dim again after
	// one period, always within [thinkOpacityMin, 1].
	a := &ChatApp{}
	a.animTime = 0
	if got := a.thinkOpacity(); math.Abs(got-thinkOpacityMin) > 1e-9 {
		t.Errorf("pulse at 0 = %v, want %v", got, thinkOpacityMin)
	}
	a.animTime = thinkPulsePeriod / 2
	if got := a.thinkOpacity(); math.Abs(got-1) > 1e-9 {
		t.Errorf("pulse at half period = %v, want 1", got)
	}
	a.animTime = thinkPulsePeriod
	if got := a.thinkOpacity(); math.Abs(got-thinkOpacityMin) > 1e-9 {
		t.Errorf("pulse at full period = %v, want %v", got, thinkOpacityMin)
	}
	for step := 0; step <= 100; step++ {
		a.animTime = thinkPulsePeriod * float64(step) / 100
		if got := a.thinkOpacity(); got < thinkOpacityMin-1e-9 || got > 1+1e-9 {
			t.Fatalf("pulse out of range at step %d: %v", step, got)
		}
	}

	// syncChat: thinking (fast, pulsing) -> hold when the answer starts
	// (still fast, pulsing) -> answer (speed 1, opaque).
	p = newAmLyricModel(src, chatViewW, chatViewH, nil)
	tb := &thinkTestBackend{ch: make(chan chatEvent, 8)}
	c := newChatController(tb)
	c.Send("q")
	tb.ch <- chatEvent{Thinking: "先想一想这个问题"}
	waitFor(t, "thinking", func() bool { return c.Snapshot().Thinking != "" })
	app := &ChatApp{lyric: p, ctrl: c, prevStat: chatWaiting, time: 10, animTime: 0.35, cued: true, lastGen: 1}
	app.syncChat()
	if p.speed != thinkClockSpeed || !p.chase {
		t.Errorf("thinking speed = %v chase = %v, want %v / true", p.speed, p.chase, thinkClockSpeed)
	}
	if want := app.thinkOpacity(); p.opacity != want || p.opacity <= thinkOpacityMin || p.opacity >= 1 {
		t.Errorf("thinking opacity = %v, want pulsing value %v", p.opacity, want)
	}
	tb.ch <- chatEvent{Text: "<happy/>答案"}
	waitFor(t, "answer", func() bool { return c.Snapshot().Answer != "" })
	app.animTime = 0
	app.syncChat()
	if p.speed != thinkClockSpeed || p.opacity != thinkOpacityMin || !p.chase {
		t.Errorf("hold: speed %v opacity %v chase %v, want %v / %v / true", p.speed, p.opacity, p.chase, thinkClockSpeed, thinkOpacityMin)
	}
	app.time = 10 + thinkMinShow + 0.1
	app.animTime = 0.35
	app.syncChat()
	if p.speed != 1 || p.opacity != 1 || p.chase {
		t.Errorf("answer: speed %v opacity %v chase %v, want 1 / 1 / false", p.speed, p.opacity, p.chase)
	}
}

// TestThinkingLyricsChase checks that the chase clock follows the streamed
// text: it closes a long backlog within a fraction of a second (far faster
// than the reading schedule), keeps the newest line highlighted and focused
// even when it steps over lines, and follows text that keeps arriving.
func TestThinkingLyricsChase(t *testing.T) {
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("这是一段用于测试滚动速度的思考文字。", 8)
	mk := func(chase bool) *AmLyricPlayer {
		p := newAmLyricModel(src, chatViewW, chatViewH, nil)
		p.SetSpeed(thinkClockSpeed)
		p.SetChase(chase)
		p.SetText(long)
		p.SetStreamDone(true)
		return p
	}
	chase, plain := mk(true), mk(false)
	for i := 0; i < 45; i++ { // 0.75 s
		chase.Update(1000.0 / 60.0)
		plain.Update(1000.0 / 60.0)
	}
	if end := chase.maxEnd(); chase.t < end-1e-6 {
		t.Errorf("chase clock at %.0f ms after 45 frames, maxEnd %.0f ms: it should have caught up", chase.t, end)
	}
	if plain.t > plain.maxEnd()*0.25 {
		t.Errorf("non-chase clock at %.0f of %.0f ms after 45 frames; test text is too short", plain.t, plain.maxEnd())
	}
	// A small backlog (one new line, ~3 s of reading schedule) is closed in a
	// few frames (~0.15 s), far quicker than the speed multiplier alone.
	line := mk(true)
	line.SetText("这是一段用于测试滚动速度的思考文字。")
	for i := 0; i < 12; i++ {
		line.Update(1000.0 / 60.0)
	}
	if end := line.maxEnd(); line.t < end-1e-6 {
		t.Errorf("one-line chase clock at %.0f ms after 12 frames, maxEnd %.0f ms", line.t, end)
	}
	// Caught up: the newest line is the focal line and stays highlighted, so
	// the column sits on the text that was just streamed.
	last := len(chase.lines) - 1
	if chase.scrollToIndex != last || !chase.highlighted[last] {
		t.Errorf("after catch-up: scrollToIndex %d highlighted %v, want line %d lit", chase.scrollToIndex, chase.highlighted, last)
	}
	if !chase.AtRest() {
		t.Error("chase clock at maxEnd should be at rest once the stream is done")
	}

	// Text keeps arriving: after a short burst the clock is back at the front
	// and the focus has moved to the newest line.
	firstLines := len(chase.lines)
	chase.SetStreamDone(false)
	chase.SetText(long + "\n新的一段思考内容刚刚到达，歌词应该立刻滚到这里来。" + long)
	for i := 0; i < 60; i++ {
		chase.Update(1000.0 / 60.0)
	}
	if chase.t < chase.maxEnd()-1e-6 {
		t.Errorf("chase clock at %.0f ms, new maxEnd %.0f ms: it did not follow the new text", chase.t, chase.maxEnd())
	}
	if len(chase.lines) <= firstLines {
		t.Fatalf("new text did not add lines: %d -> %d", firstLines, len(chase.lines))
	}
	if last := len(chase.lines) - 1; chase.scrollToIndex != last || !chase.highlighted[last] {
		t.Errorf("after new text: scrollToIndex %d highlighted %v, want line %d lit", chase.scrollToIndex, chase.highlighted, last)
	}

	// A big clock step can jump over whole lines; the focus must still land on
	// the newest reached line and something must stay highlighted.
	jump := newAmLyricModel(src, chatViewW, chatViewH, nil)
	jump.SetSpeed(thinkClockSpeed)
	jump.SetChase(true)
	jump.SetText(long)
	jump.SetStreamDone(true)
	jump.Update(100) // dt is capped at 100 ms; chase rate is capped at amChaseMaxRate
	jump.Update(100)
	if jump.t <= 0 {
		t.Fatal("jump clock did not advance")
	}
	want := 0
	for i, ln := range jump.lines {
		if ln.start <= jump.t {
			want = i
		}
	}
	if jump.scrollToIndex != want {
		t.Errorf("after a jump: scrollToIndex %d, want the newest reached line %d", jump.scrollToIndex, want)
	}
	if len(jump.highlighted) == 0 {
		t.Error("after a jump nothing is highlighted")
	}
}
