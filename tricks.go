package main

import "math"

// CharCtx holds per-state scratch state (mirrors _freshCtx fields).
type CharCtx struct {
	Rng             RandI
	NodUntil        float64
	NodEnd          float64
	AngryShakeUntil float64
	ImpulseAt       float64
	TyKick          float64
	SpinKick        float64
	ForceSleepEye   bool
	WakeEye         [2]float64 // [index, stiffness]; index<0 = none
	HasWakeEye      bool
	WakeBlink       bool
	WakingBlinked   bool
	SlumpAt         float64
	StAt            float64
	WantPn          [2]float64
	HasWantPn       bool
	WantBlink       bool
	DragCycle       int
	NotifyPop       bool
	WantBurst       [2]float64
	HasWantBurst    bool
	WakingBurst     bool
}

type Pose struct {
	Spin, TX, TY, Squash, Lid, EyeBoost float64
}

type PoseExtra struct {
	EyeTo     int
	EyeMorphX float64
	BlinkX    float64
}

// Tricks (mirrors tricks.js).

var HOP_SEGS = []struct {
	H float64
	D float64
}{
	{48, 0.5}, {28, 0.382}, {14, 0.27}, {6, 0.177},
}

var HOP_DUR = func() float64 {
	s := 0.0
	for _, x := range HOP_SEGS {
		s += x.D
	}
	return s
}()

func hopY(hopAt, now float64) (float64, bool) {
	if hopAt < 0 {
		return 0, true // "zero, not expired"
	}
	Et := (now - hopAt) / 1000
	if Et >= HOP_DUR {
		return 0, false // expired
	}
	En := 0.0
	for _, seg := range HOP_SEGS {
		if Et < En+seg.D {
			bn := (Et - En) / seg.D
			return -4 * seg.H * bn * (1 - bn), true
		}
		En += seg.D
	}
	return 0, true
}

type Trick struct {
	Kind  string
	T0    float64
	Dir   float64
	Turns int
}

func startTrick(kind string, now float64, rng RandI) *Trick {
	dir := signFlip(rng)
	turns := 1
	if kind == "spinDizzy" {
		turns = int(math.Round(randRange(rng, 3, 4)))
	} else if kind == "spinWild" {
		turns = 9
	}
	return &Trick{Kind: kind, T0: now, Dir: dir, Turns: turns}
}

type TrickFrame struct {
	Turn                   float64
	HasTurn                bool
	Kr, Yi, Ki, Yr, Zr, Wi float64
	LidMul                 float64
	HasLidMul              bool
	EyeBoost               float64
	HasEyeBoost            bool
	Hop                    float64
	Done                   bool
	WantHop                bool
}

func emptyTrickFrame() TrickFrame {
	return TrickFrame{}
}

func evalTrick(trick *Trick, now float64) TrickFrame {
	if trick == nil {
		return emptyTrickFrame()
	}
	Et := (now - trick.T0) / 1000
	kind, dir, turns := trick.Kind, trick.Dir, trick.Turns
	var f TrickFrame
	switch kind {
	case "spinDizzy":
		on := 0.55 + float64(turns)*0.16
		bn := 1.5
		if Et < on {
			Cn := Et / on
			f.Turn = float64(turns) * math.Pi * 2 * dir * (Cn * Cn)
			f.HasTurn = true
		} else if Et < on+bn {
			Cn := Et - on
			bi := math.Pow(1-Cn/bn, 1.3)
			f.Kr = math.Sin(Cn*10) * 17 * dir * bi
			f.Yi = math.Cos(Cn*10) * 10 * dir * bi
			f.Ki = math.Sin(Cn*20) * 3 * bi
			f.LidMul = 0.46 + 0.14*math.Sin(Cn*21)
			f.HasLidMul = true
			f.EyeBoost = 1.03
			f.HasEyeBoost = true
		} else {
			f.Done = true
		}
	case "spinWild":
		ud := 2.3 - 0.3
		Pc := 0.5
		Go := math.Pi * 2
		si := 0.24 + 2.3 + 1.25
		gm := (float64(turns)*Go + Pc) / (0.3/2 + ud + 1.25/4)
		if Et < si+1.7 {
			var cr float64
			if Et < 0.24 {
				cr = -Pc * (1 - math.Cos((Et/0.24)*math.Pi)) / 2
			} else if Et < 0.24+0.3 {
				Ua := Et - 0.24
				cr = -Pc + gm*Ua*Ua/(2*0.3)
			} else if Et < 0.24+2.3 {
				cr = -Pc + gm*(0.3/2+(Et-0.24-0.3))
			} else if Et < si {
				Ua := (Et - 0.24 - 2.3) / 1.25
				cr = -Pc + gm*(0.3/2+ud) + gm*1.25*(1-math.Pow(1-Ua, 4))/4
			} else {
				cr = float64(turns) * Go
			}
			f.Turn = cr * dir
			f.HasTurn = true
			pl := 0.0
			if Et > 0.24+2.3 {
				Ua := math.Min((Et-0.24-2.3)/1.25, 1)
				if Ua < 0.4 {
					pl = 0
				} else {
					pl = math.Pow((Ua-0.4)/0.6, 2)
				}
				if Et >= si {
					pl = math.Pow(1-(Et-si)/1.7, 1.6)
				}
			}
			Yl := math.Max(Et-0.24-2.3, 0)
			f.Yr = cr / (float64(turns) * Go) * 3 * 360 * dir
			f.Kr = math.Sin(Yl*9.2) * 11 * dir * pl
			f.Yi = (math.Cos(Yl*9.2) - 1) * 6 * dir * pl
			f.Ki = math.Sin(Yl*18.4) * 2.6 * pl
			f.Zr = math.Sin(Yl*11.5) * 13 * dir * pl
			f.Wi = (math.Cos(Yl*9) - 1) * 3.5 * pl
			f.LidMul = 1.14 - 0.44*pl + 0.1*math.Sin(Yl*16)*pl
			f.HasLidMul = true
			f.EyeBoost = 1.12 - 0.09*pl
			f.HasEyeBoost = true
		} else {
			f.Done = true
		}
	case "spinBounce":
		if Et < 0.7 {
			f.Turn = float64(turns) * math.Pi * 2 * dir * K2(Et/0.7)
			f.HasTurn = true
		} else {
			f.WantHop = true
			f.Done = true
		}
	}
	return f
}

func makeSpinTurn(turns, dir float64) Spring {
	s := NewSpring(0)
	s.T = turns * math.Pi * 2 * dir
	return s
}

func spinTurnSettled(s *Spring) bool {
	return math.Abs(s.T-s.X) < 0.004 && math.Abs(s.V) < 0.015
}
