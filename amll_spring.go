package main

import "math"

// Analytic damped spring ported from AMLL packages/core/src/utils/spring.ts
// (itself MIT-licensed github.com/pushkine). AMLL evaluates a closed-form
// solution from the moment the target changes instead of integrating per frame.

type AmSpring struct {
	pos    float64 // currentPosition
	target float64 // targetPosition
	t      float64 // seconds since solver started

	k, c, m float64 // stiffness, damping, mass

	// solver: x(t) = to - (cos(t*dfm)*delta + sin(t*dfm)*leftover) * exp(t*dm)
	// or overdamped: x(t) = to - (delta + t*leftover) * exp(t*w)
	from, vel float64
	over      bool
	dfm, dm   float64 // underdamped
	w, lo     float64 // overdamped (w<0)

	qPos  float64 // queued target position
	qTime float64 // seconds until queued target applies
	hasQ  bool
}

// NewAmSpring creates a spring at pos with stiffness k, damping c and mass m.
func NewAmSpring(pos, k, c, m float64) *AmSpring {
	if m <= 0 {
		m = 1
	}
	s := &AmSpring{k: k, c: c, m: m}
	s.SetPosition(pos)
	return s
}

// SetParams updates stiffness and damping; mass is kept, as AMLL's
// updateParams only overrides the fields it is given.
func (s *AmSpring) SetParams(k, c float64) {
	if s.k == k && s.c == c {
		return
	}
	s.k, s.c = k, c
	s.reset(s.Pos(), s.Vel())
}

func (s *AmSpring) Target() float64 { return s.target }

func (s *AmSpring) SetPosition(p float64) {
	s.pos = p
	s.target = p
	s.t = 0
	s.from = p
	s.vel = 0
	s.over = true
	s.w = 0
	s.lo = 0
	s.hasQ = false
}

func (s *AmSpring) SetTarget(p float64) {
	if math.Abs(s.target-p) < 0.001 {
		s.hasQ = false
		return
	}
	// Read the state before the target moves: Pos and Vel evaluate the solver
	// against s.target, so overwriting it first would make a resting spring
	// report the new target as its position and skip the whole displacement.
	pos, vel := s.Pos(), s.Vel()
	s.target = p
	s.hasQ = false
	s.reset(pos, vel)
}

// SetTargetDelayed mirrors setTargetPosition(target, delay). Unlike AMLL's
// version it keeps an already-running delay when the same target is requested
// again: the chat player re-runs its layout whenever a streamed word lands, and
// re-arming the stagger delay on every chunk would stall the spring forever.
func (s *AmSpring) SetTargetDelayed(p float64, delaySecs float64) {
	if delaySecs <= 0 {
		s.qPos = 0
		s.qTime = 0
		s.hasQ = false
		if math.Abs(s.target-p) < 0.001 {
			return
		}
		s.SetTarget(p)
		return
	}
	if s.hasQ {
		if math.Abs(s.qPos-p) < 0.001 {
			return
		}
	} else if math.Abs(s.target-p) < 0.001 {
		return
	}
	s.qPos = p
	s.qTime = delaySecs
	s.hasQ = true
}

func (s *AmSpring) reset(from, vel float64) {
	s.from = from
	s.vel = vel
	s.t = 0
	if s.c/(2*math.Sqrt(s.k*s.m)) >= 1 {
		s.over = true
		s.w = -math.Sqrt(s.k / s.m)
		s.lo = -s.w*(s.target-from) - vel
		return
	}
	s.over = false
	df := math.Sqrt(4*s.m*s.k - s.c*s.c)
	s.dfm = 0.5 * df / s.m
	s.dm = -0.5 * s.c / s.m
	s.lo = (s.c*(s.target-from) - 2*s.m*vel) / df
}

func (s *AmSpring) eval(t float64) (float64, float64) {
	d := s.target - s.from
	if s.over {
		e := math.Exp(t * s.w)
		x := s.target - (d+t*s.lo)*e
		v := -(s.lo + (d+t*s.lo)*s.w) * e
		return x, v
	}
	ct, st := math.Cos(t*s.dfm), math.Sin(t*s.dfm)
	e := math.Exp(t * s.dm)
	x := s.target - (ct*d+st*s.lo)*e
	v := -(s.dfm*(-st*d+ct*s.lo) + s.dm*(ct*d+st*s.lo)) * e
	return x, v
}

func (s *AmSpring) Pos() float64 {
	if s.over && s.w == 0 && s.lo == 0 && s.t == 0 {
		return s.target
	}
	x, _ := s.eval(s.t)
	return x
}

func (s *AmSpring) Vel() float64 {
	if s.over && s.w == 0 && s.lo == 0 && s.t == 0 {
		return 0
	}
	_, v := s.eval(s.t)
	return v
}

func (s *AmSpring) arrived() bool {
	if math.Abs(s.target-s.pos) >= 0.01 || s.hasQ {
		return false
	}
	x, v := s.eval(s.t)
	const h = 1e-4
	x1, _ := s.eval(s.t + h)
	x0, _ := s.eval(s.t - h)
	if math.Abs(s.target-x) >= 0.01 || math.Abs(v) >= 0.01 {
		return false
	}
	return math.Abs((x1-2*x+x0)/(h*h)) < 0.01
}

// Update advances by deltaMs milliseconds.
func (s *AmSpring) Update(deltaMs float64) {
	dt := deltaMs / 1000
	s.t += dt
	x, _ := s.eval(s.t)
	s.pos = x
	if s.hasQ {
		s.qTime -= dt
		if s.qTime <= 0 {
			q := s.qPos
			s.hasQ = false
			s.SetTarget(q)
		}
	}
	if s.arrived() {
		p := s.target
		s.SetPosition(p)
		return
	}
}
