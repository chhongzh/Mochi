package main

import "testing"

func TestBotHitCircle(t *testing.T) {
	r := botHitRadius(chatBotPx)
	if !inCircle(chatBotCx, chatBotCy, chatBotCx, chatBotCy, r) {
		t.Fatal("centre of the character is not clickable")
	}
	if !inCircle(chatBotCx+r-0.5, chatBotCy, chatBotCx, chatBotCy, r) {
		t.Fatal("point just inside the radius is not clickable")
	}
	if inCircle(chatBotCx+r+1, chatBotCy, chatBotCx, chatBotCy, r) {
		t.Fatal("point outside the radius is clickable")
	}
}

func TestOverBotSkipsConfigPanel(t *testing.T) {
	a := &ChatApp{}
	a.view.layout(chatWinW, chatWinH)
	if !a.overBot(int(chatBotCx), int(chatBotCy)) {
		t.Fatal("click on the character centre should hit")
	}
	if a.overBot(0, 0) {
		t.Fatal("click in the corner should miss")
	}
	// (205, 175) is on the character's upper edge and under the config panel.
	if !a.overBot(205, 175) {
		t.Fatal("panel-hidden click on the character edge should hit")
	}
	a.ui.visible = true
	if a.overBot(205, 175) {
		t.Fatal("click on the visible config panel must not poke the character")
	}
}

func TestPokeCyclesReactionsAndRestoresFace(t *testing.T) {
	c := NewCharacter(loadGeo(), CharOpts{Shape: "blob", Mode: "hold", Seed: 42})
	c.setState("thinking", true)
	var p pokes

	p.poke(c, 10)
	if c.state != "surprised" {
		t.Fatalf("first poke face = %q, want surprised", c.state)
	}
	if c.hopAt < 0 {
		t.Fatal("poke did not start a hop")
	}
	if !p.active || p.until != 10+pokeHoldSec {
		t.Fatalf("poke state = %+v, want active until %.2f", p, 10+pokeHoldSec)
	}
	// A second click before the reaction ends switches face and extends it.
	p.poke(c, 10.5)
	if c.state != "happy" {
		t.Fatalf("second poke face = %q, want happy", c.state)
	}
	if p.until != 10.5+pokeHoldSec {
		t.Fatalf("second poke until = %.2f", p.until)
	}
	if p.expire(c, 11.9) {
		t.Fatal("poke expired before its hold ended")
	}
	if !p.expire(c, 10.5+pokeHoldSec) {
		t.Fatal("poke did not expire at the end of its hold")
	}
	if c.state != "thinking" {
		t.Fatalf("face after poke = %q, want thinking restored", c.state)
	}
	if p.expire(c, 100) {
		t.Fatal("expired poke reported a second expiry")
	}
}

func TestPokeCancelKeepsNewFace(t *testing.T) {
	c := NewCharacter(loadGeo(), CharOpts{Shape: "blob", Mode: "hold", Seed: 42})
	c.setState("idle", true)
	var p pokes
	p.poke(c, 5)
	p.cancel()
	c.setState("curious", false) // a model cue takes over
	if p.expire(c, 100) {
		t.Fatal("cancelled poke expired")
	}
	if c.state != "curious" {
		t.Fatalf("cancelled poke overwrote the new face: %q", c.state)
	}
	// A fresh poke after cancel restores the face it interrupted.
	p.poke(c, 200)
	if p.prev != "curious" {
		t.Fatalf("prev after cancel = %q, want curious", p.prev)
	}
}
