package main

import (
	"strings"
	"testing"
	"time"
)

// TestControllerContextEditing covers the context operations the debug panel
// exposes: edit, delete, delete last, clear (idle and mid-stream).
func TestControllerContextEditing(t *testing.T) {
	fb := &fakeBackend{name: "A", reply: "reply"}
	c := newChatController(fb)
	c.Send("q1")
	waitChat(t, c, chatDone)
	c.Send("q2")
	waitChat(t, c, chatDone)

	hist := c.History()
	if len(hist) != 4 || hist[0].Text != "q1" || hist[1].Role != "assistant" || hist[2].Text != "q2" {
		t.Fatalf("history = %+v", hist)
	}

	if !c.EditMessage(1, "  edited answer  ") {
		t.Fatal("EditMessage(1) returned false")
	}
	if got := c.History()[1]; got.Text != "edited answer" || got.Role != "assistant" {
		t.Fatalf("after edit: %+v", got)
	}
	if c.EditMessage(0, "   ") || c.EditMessage(-1, "x") || c.EditMessage(99, "x") {
		t.Fatal("EditMessage accepted blank text or a bad index")
	}
	if c.History()[0].Text != "q1" {
		t.Fatal("rejected edit changed the history")
	}

	if !c.DeleteMessage(2) {
		t.Fatal("DeleteMessage(2) returned false")
	}
	if hist = c.History(); len(hist) != 3 || hist[1].Text != "edited answer" || hist[2].Text != "reply" {
		t.Fatalf("after delete: %+v", hist)
	}
	if c.DeleteMessage(99) || c.DeleteMessage(-1) {
		t.Fatal("DeleteMessage accepted a bad index")
	}

	// The next prompt is sent with the edited context.
	c.Send("q3")
	waitChat(t, c, chatDone)
	fb.mu.Lock()
	sent := append([]chatMsg(nil), fb.lastMsgs...)
	fb.mu.Unlock()
	if len(sent) != 4 || sent[0].Text != "q1" || sent[1].Text != "edited answer" || sent[2].Text != "reply" || sent[3].Text != "q3" {
		t.Fatalf("backend received %+v, want the edited context plus q3", sent)
	}

	if !c.DeleteLastMessage() {
		t.Fatal("DeleteLastMessage returned false")
	}
	if hist = c.History(); len(hist) != 4 || hist[3].Text != "q3" {
		t.Fatalf("after delete last: %+v", hist)
	}
	c.DeleteLastMessage()
	c.DeleteLastMessage()
	if hist = c.History(); len(hist) != 2 {
		t.Fatalf("after three delete-last calls: %+v", hist)
	}

	// Clearing while idle empties the history and leaves the view alone.
	before := c.Snapshot()
	c.ClearHistory()
	if len(c.History()) != 0 {
		t.Fatalf("history after clear = %+v", c.History())
	}
	if after := c.Snapshot(); after.Status != before.Status || after.Answer != before.Answer || after.Gen != before.Gen {
		t.Fatalf("idle clear changed the view: %+v -> %+v", before, after)
	}
	if c.DeleteLastMessage() || c.DeleteMessage(0) {
		t.Fatal("delete on empty history reported success")
	}
}

func TestControllerClearHistoryCancelsInFlight(t *testing.T) {
	fb := &fakeBackend{name: "A", block: true, started: make(chan struct{})}
	c := newChatController(fb)
	c.Send("slow question")
	select {
	case <-fb.started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend never started")
	}
	gen := c.Snapshot().Gen
	c.ClearHistory()
	s := c.Snapshot()
	if s.Status != chatIdle || s.Answer != "" || s.Err != nil || s.Gen == gen {
		t.Fatalf("after clear mid-stream: %+v (gen was %d)", s, gen)
	}
	time.Sleep(50 * time.Millisecond)
	if hist := c.History(); len(hist) != 0 {
		t.Fatalf("cancelled answer landed in the cleared history: %+v", hist)
	}
}

func TestContextPreviewAndChars(t *testing.T) {
	if got := contextPreview("  hello\n\n  world  ", 100); got != "hello world" {
		t.Errorf("preview collapse = %q", got)
	}
	long := strings.Repeat("麻薯", 150) // 300 runes
	got := contextPreview(long, 240)
	r := []rune(got)
	if len(r) != 240 || !strings.HasSuffix(got, "…") {
		t.Errorf("preview = %d runes ending %q, want 240 ending in …", len(r), string(r[len(r)-1]))
	}
	hist := []chatMsg{{Role: "user", Text: "你好"}, {Role: "assistant", Text: "hello"}}
	if n := historyChars(hist); n != 2+5 {
		t.Errorf("historyChars = %d, want 7", n)
	}
}
