package main

// Poking the character: a click on it makes it hop with a small confetti
// burst and cycles through these faces. The face it wore before the poke
// comes back when the reaction ends.

var pokeReactions = []string{"surprised", "happy", "playful", "shy", "laughing", "proud", "excited"}

const pokeHoldSec = 1.6

// botHitRadius is the clickable radius around a character drawn elemPx wide:
// the blob body fills most of that box.
func botHitRadius(elemPx float64) float64 { return elemPx * 0.48 }

func inCircle(px, py, cx, cy, r float64) bool {
	dx, dy := px-cx, py-cy
	return dx*dx+dy*dy <= r*r
}

// pokes tracks one sequence of clicks on a character. prev is the face to
// restore when the reaction ends; n cycles the reaction playlist so repeated
// clicks keep changing the expression.
type pokes struct {
	active bool
	prev   string
	n      int
	until  float64
}

// poke starts or extends a reaction on c at time now.
func (p *pokes) poke(c *Character, now float64) {
	if !p.active {
		p.prev = c.state
		p.active = true
	}
	p.n++
	c.setState(pokeReactions[(p.n-1)%len(pokeReactions)], false)
	c.BounceOnce()
	c.BurstOnce()
	p.until = now + pokeHoldSec
}

// expire restores the previous face once the reaction has played out and
// reports whether it did.
func (p *pokes) expire(c *Character, now float64) bool {
	if !p.active || now < p.until {
		return false
	}
	p.active = false
	prev := p.prev
	if prev == "" {
		prev = "idle"
	}
	c.setState(prev, false)
	return true
}

// cancel drops an active reaction without restoring the previous face, for
// when a newer face takes over (a model cue or a new prompt).
func (p *pokes) cancel() { p.active = false }
