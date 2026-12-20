package main

import (
	"testing"

	"github.com/hajimehoshi/ebiten/v2/text/v2"
)

func promptTestFace(t *testing.T) *text.GoTextFace {
	t.Helper()
	src, _, err := loadLyricFont()
	if err != nil {
		t.Fatal(err)
	}
	return &text.GoTextFace{Source: src, Size: chatInputPx}
}

func TestPromptRuneByteOffsets(t *testing.T) {
	rs := []rune("a你😀b") // 1 + 3 + 4 + 1 bytes
	wantByte := []int{0, 1, 4, 8, 9}
	for i, w := range wantByte {
		if got := runeToByte(rs, i); got != w {
			t.Errorf("runeToByte(%d) = %d, want %d", i, got, w)
		}
		if got := byteToRune(rs, w); got != i {
			t.Errorf("byteToRune(%d) = %d, want %d", w, got, i)
		}
	}
	if got := runeToByte(rs, -3); got != 0 {
		t.Errorf("runeToByte(-3) = %d, want 0", got)
	}
	if got := runeToByte(rs, 99); got != len(string(rs)) {
		t.Errorf("runeToByte(99) = %d, want %d", got, len(string(rs)))
	}
	if got := byteToRune(rs, 99); got != len(rs) {
		t.Errorf("byteToRune(99) = %d, want %d", got, len(rs))
	}
}

func TestPromptEditing(t *testing.T) {
	e := newPromptEditor()
	e.text = []rune("abc")
	e.caret = 3

	e.backspace()
	if e.str() != "ab" || e.caret != 2 {
		t.Fatalf("after backspace: %q caret %d, want \"ab\" 2", e.str(), e.caret)
	}
	e.moveCaret(-1) // between 'a' and 'b'
	e.deleteForward()
	if e.str() != "a" || e.caret != 1 {
		t.Fatalf("after deleteForward: %q caret %d, want \"a\" 1", e.str(), e.caret)
	}
	e.deleteForward() // at the end: nothing to delete
	if e.str() != "a" || e.caret != 1 {
		t.Fatalf("deleteForward at end changed text: %q caret %d", e.str(), e.caret)
	}
	e.moveCaret(-5)
	if e.caret != 0 {
		t.Fatalf("moveCaret clamped to %d, want 0", e.caret)
	}
	e.backspace() // at the start: nothing to delete
	if e.str() != "a" || e.caret != 0 {
		t.Fatalf("backspace at start changed text: %q caret %d", e.str(), e.caret)
	}

	// Caret movement and deletion count runes, not bytes, across CJK and emoji.
	e.text = []rune("你好a😀b")
	e.caret = len(e.text)
	e.moveCaret(-10)
	e.moveCaret(99)
	if e.caret != len(e.text) {
		t.Fatalf("caret = %d, want %d", e.caret, len(e.text))
	}
	e.moveCaret(-2) // before '😀'
	e.backspace()   // removes 'a'
	if e.str() != "你好😀b" || e.caret != 2 {
		t.Fatalf("after CJK backspace: %q caret %d, want \"你好😀b\" 2", e.str(), e.caret)
	}
	e.deleteForward() // removes the emoji
	if e.str() != "你好b" || e.caret != 2 {
		t.Fatalf("after emoji deleteForward: %q caret %d, want \"你好b\" 2", e.str(), e.caret)
	}

	e.clear()
	if e.str() != "" || e.caret != 0 || len(e.text) != 0 {
		t.Fatalf("after clear: %q caret %d len %d", e.str(), e.caret, len(e.text))
	}
}

func TestPromptLayoutUnitsAndEntryTimes(t *testing.T) {
	face := promptTestFace(t)
	e := newPromptEditor()
	e.text = []rune("你好 hello")
	e.caret = len(e.text)

	e.layout(face, 1.0, 1.0/60, 600, chatInputPx)
	if len(e.units) != 3 {
		t.Fatalf("units = %d (%+v), want 3: 你 好 hello", len(e.units), e.units)
	}
	wantText := []string{"你", "好", "hello"}
	for i, w := range wantText {
		if e.units[i].text != w {
			t.Errorf("unit %d = %q, want %q", i, e.units[i].text, w)
		}
		if e.units[i].at != 1.0 {
			t.Errorf("unit %d at = %.2f, want 1.0", i, e.units[i].at)
		}
		if !e.units[i].em {
			t.Errorf("unit %d (%q) should be emphasized", i, w)
		}
		if i > 0 && e.units[i].x <= e.units[i-1].x {
			t.Errorf("unit %d x = %.2f does not advance past previous %.2f", i, e.units[i].x, e.units[i-1].x)
		}
		if !near(e.units[i].w, text.Advance(w, face), 1e-6) {
			t.Errorf("unit %d width = %.3f, want %.3f", i, e.units[i].w, text.Advance(w, face))
		}
	}
	// The Latin word starts after the space that separates it from 好.
	if !near(e.units[2].x, e.units[1].x+e.units[1].w+text.Advance(" ", face), 1e-6) {
		t.Errorf("hello x = %.3f, want %.3f", e.units[2].x, e.units[1].x+e.units[1].w+text.Advance(" ", face))
	}
	if !near(e.totalW, text.Advance("你好 hello", face), 1e-6) {
		t.Errorf("totalW = %.3f, want %.3f", e.totalW, text.Advance("你好 hello", face))
	}
	if e.scrollX != 0 {
		t.Errorf("short prompt scrolled to %.2f", e.scrollX)
	}

	// Typing on: existing units keep their appearance time, the new word is
	// stamped with the current clock.
	e.text = []rune("你好 hello world")
	e.caret = len(e.text)
	e.layout(face, 2.5, 1.0/60, 600, chatInputPx)
	if len(e.units) != 4 || e.units[3].text != "world" {
		t.Fatalf("units after typing = %+v, want a 4th unit \"world\"", e.units)
	}
	for i := 0; i < 3; i++ {
		if e.units[i].at != 1.0 {
			t.Errorf("existing unit %d at = %.2f, want 1.0 (unchanged)", i, e.units[i].at)
		}
	}
	if e.units[3].at != 2.5 {
		t.Errorf("new unit at = %.2f, want 2.5", e.units[3].at)
	}

	// Editing earlier text shifts byte offsets; units whose offsets changed are
	// treated as new so they re-enter rather than slide silently.
	e.text = []rune("喂你好 hello world")
	e.caret = len(e.text)
	e.layout(face, 3.0, 1.0/60, 600, chatInputPx)
	for _, u := range e.units {
		if u.at != 3.0 {
			t.Errorf("unit %q kept stale entry time %.2f after earlier insertion", u.text, u.at)
		}
	}
}

func TestPromptCaretXAndScrollFollowsCaret(t *testing.T) {
	face := promptTestFace(t)
	e := newPromptEditor()
	e.text = []rune("hello world")
	e.caret = 0

	e.layout(face, 0, 1.0/60, 600, chatInputPx)
	// caret at start, between "he" and "llo", and at end of the Latin word
	if got := e.caretX(face, 0); !near(got, 0, 1e-6) {
		t.Errorf("caretX(0) = %.3f, want 0", got)
	}
	if got, want := e.caretX(face, 2), text.Advance("he", face); !near(got, want, 1e-6) {
		t.Errorf("caretX(2) = %.3f, want %.3f", got, want)
	}
	// the caret at the end of "hello" sits after the space, before "world"
	if got, want := e.caretX(face, 5), text.Advance("hello ", face); !near(got, want, 1e-6) {
		t.Errorf("caretX(5) = %.3f, want %.3f", got, want)
	}
	if got, want := e.caretX(face, 11), text.Advance("hello world", face); !near(got, want, 1e-6) {
		t.Errorf("caretX(end) = %.3f, want %.3f", got, want)
	}

	// A prompt wider than the box scrolls so the caret stays visible.
	e.text = []rune("the quick brown fox jumps over the lazy dog again and again")
	e.caret = len(e.text)
	innerW := 160.0
	for i := 0; i < 240; i++ {
		e.layout(face, float64(i)/60, 1.0/60, innerW, chatInputPx)
	}
	if e.totalW <= innerW {
		t.Fatalf("test prompt is only %.1f px wide, want > %.1f", e.totalW, innerW)
	}
	caret := e.caretX(face, runeToByte(e.text, e.caret))
	if caret-e.scrollX > innerW+1e-6 || caret-e.scrollX < 0 {
		t.Errorf("caret at %.1f is outside the visible window [%.1f, %.1f]", caret, e.scrollX, e.scrollX+innerW)
	}
	if e.scrollX > e.totalW-innerW+1e-6 {
		t.Errorf("scrollX = %.1f overshoots max %.1f", e.scrollX, e.totalW-innerW)
	}

	// Moving the caret back to the start scrolls back to the beginning.
	e.caret = 0
	for i := 0; i < 240; i++ {
		e.layout(face, 10+float64(i)/60, 1.0/60, innerW, chatInputPx)
	}
	if e.scrollX > 0.5 {
		t.Errorf("scrollX after caret moved home = %.2f, want ~0", e.scrollX)
	}

	// Deleting down to a short prompt resets the scroll fully.
	e.text = []rune("short")
	e.caret = len(e.text)
	for i := 0; i < 240; i++ {
		e.layout(face, 20+float64(i)/60, 1.0/60, innerW, chatInputPx)
	}
	if e.scrollX != 0 {
		t.Errorf("scrollX for short prompt = %.2f, want 0", e.scrollX)
	}
}

func TestPromptPreeditCountsTowardScroll(t *testing.T) {
	face := promptTestFace(t)
	e := newPromptEditor()
	e.text = []rune("hello")
	e.caret = len(e.text)
	e.comp = "这是一段很长的输入法预编辑文本，用来把输入框撑开"
	e.compSelLo, e.compSelHi = len(e.comp), len(e.comp) // caret at the end of the preedit
	innerW := 120.0
	for i := 0; i < 240; i++ {
		e.layout(face, float64(i)/60, 1.0/60, innerW, chatInputPx)
	}
	total := e.totalW + text.Advance(e.comp, face)
	if e.scrollX <= 0 || e.scrollX > total-innerW+1e-6 {
		t.Errorf("scrollX with preedit = %.1f, want in (0, %.1f]", e.scrollX, total-innerW)
	}
	caret := e.totalW + text.Advance(e.comp, face)
	if caret-e.scrollX > innerW+1e-6 {
		t.Errorf("preedit caret at %.1f is outside the visible window [%.1f, %.1f]", caret, e.scrollX, e.scrollX+innerW)
	}
}
