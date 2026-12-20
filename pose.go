package main

import (
	"math"
)

// applyPose mirrors replica/src/pose.js applyPose. mt: state-agnostic clock
// (seconds since app start), dtState: seconds since state began.
func applyPose(state string, mt, dtState float64, now float64, ctx *CharCtx, extra PoseExtra) Pose {
	pt := 0.0
	lid := 1.0
	eyeBoost := 1.0
	spin, tx, ty, squash := pt, 0.0, 0.0, 1.0

	switch state {
	case "sleeping":
		En := math.Min(dtState/2, 1)
		Zt := math.Sin(clamp(dtState/0.5, 0, 1) * math.Pi)
		spin = pt + 4*En + math.Sin(mt*0.25)*2
		tx = -2 * En
		ty = 8*En + math.Sin(mt*0.55)*3 - Zt*5
		squash = 1 + math.Sin(mt*0.55)*0.016 + Zt*0.05
		if containsInt(EYE_PLAYLIST["sleeping"], extra.EyeTo) {
			if extra.EyeMorphX > 0.85 {
				lid = 1
			} else {
				lid = 0.08
			}
		} else if dtState < 1.2 {
			dn := math.Min(1, dtState/1)
			lid = math.Max(0.08, 1-dn*(1+0.15*math.Sin(dtState*6.5)))
		} else {
			lid = 0.08
			if extra.BlinkX < 0.18 {
				ctx.ForceSleepEye = true
			}
		}
	case "waking":
		if dtState < 0.5 {
			lid = 0.07
			ty = 6
			ctx.WakeEye = [2]float64{3, 12}
			ctx.HasWakeEye = true
		} else if dtState < 1.2 {
			lid = 1
			eyeBoost = 1.12
			ty = -5
			tx = 0
			spin = pt
			squash = 1.04
			if !ctx.WakingBurst {
				ctx.WantBurst = [2]float64{randRange(ctx.Rng, 9, 13), 0.8}
				ctx.HasWantBurst = true
			}
		} else if dtState < 2.2 {
			ty = 0
			squash = 1
			ctx.WakeEye = [2]float64{0, 7}
			ctx.HasWakeEye = true
			if dtState < 1.4 {
				ctx.WakeBlink = true
			}
		} else {
			Et := math.Min((dtState-2.2)/0.8, 1)
			ctx.WakeEye = [2]float64{0, 7}
			ctx.HasWakeEye = true
			spin = pt + math.Sin(Et*math.Pi*3)*6*(1-Et)
			ty = math.Sin(mt*0.9) * 2
		}
	case "idle":
		spin = pt + math.Sin(mt*0.5)*1.5 + math.Sin(mt*0.17)*0.6
		tx = math.Sin(mt*0.27) * 1
		ty = math.Sin(mt*0.85) * 1.2
		squash = 1 + math.Sin(mt*0.85)*0.007
	case "listening":
		spin = pt + 8 + math.Sin(mt*0.5)*1.5
		tx = 2
		ty = -2 + math.Sin(mt*0.8)*0.8
		squash = 1.015
		if now >= ctx.NodUntil {
			ctx.NodUntil = now + randRange(ctx.Rng, 1800, 3200)
			ctx.NodEnd = now + 380
		}
		if now < ctx.NodEnd {
			Et := 1 - (ctx.NodEnd-now)/380
			ty += math.Sin(Et*math.Pi) * 4.5
			spin += math.Sin(Et*math.Pi) * 2
		}
	case "thinking":
		spin = pt - 9 + math.Sin(mt*0.35)*5
		tx = math.Sin(mt*0.3) * 5
		ty = math.Sin(mt*0.6) * 2.5
		squash = 1
	case "searching":
		Et := math.Sin(mt * 1.3)
		spin = pt + Et*13
		tx = Et * 7
		ty = math.Sin(mt*1.7) * 3
		squash = 1
		if now >= ctx.StAt {
			ctx.WantPn = [2]float64{1, signFlip(ctx.Rng)}
			ctx.HasWantPn = true
			ctx.StAt = now + randRange(ctx.Rng, 4000, 7000)
		}
	case "working":
		Et := math.Sin(mt * math.Pi * 2 * 1.6)
		spin = pt + 4 + Et*2.5
		tx = 3
		ty = 1.5 + math.Max(0, Et)*3
		squash = 1 - math.Max(0, Et)*0.02
		if now >= ctx.StAt {
			ctx.WantPn = [2]float64{1, 1}
			ctx.HasWantPn = true
			ctx.StAt = now + randRange(ctx.Rng, 6000, 9000)
		}
	case "excited":
		Et := math.Mod(mt*2.2, 1)
		En := math.Sin(Et * math.Pi)
		ty = -En*10 + 2
		if Et < 0.1 {
			squash = 0.92
		} else if Et < 0.3 {
			squash = 1.05
		} else {
			squash = 1
		}
		tx = math.Sin(mt*1.1) * 4
		eyeBoost = 1.06
		spin = pt + math.Sin(mt*math.Pi*2*1.1)*7
		if now >= ctx.StAt {
			ctx.WantPn = [2]float64{1, signFlip(ctx.Rng)}
			ctx.HasWantPn = true
			ctx.StAt = now + randRange(ctx.Rng, 2800, 5000)
		}
	case "surprised":
		Et := math.Min(dtState/1.2, 1)
		tx = -4 * (1 - Et)
		ty = -8 * (1 - Et)
		if dtState < 0.2 {
			squash = 1.08
		}
		eyeBoost = 1.15 - Et*0.08
		spin = pt + math.Sin(mt*11)*1.5*(1-Et)
	case "suspicious":
		spin = pt - 6 + math.Sin(mt*0.3)*3
		tx = math.Sin(mt*0.25) * -4
		ty = 1 + math.Sin(mt*0.45)*1.2
		squash = 1
		lid = 0.85
		if now >= ctx.ImpulseAt {
			ctx.SpinKick = 30
			ctx.ImpulseAt = now + randRange(ctx.Rng, 4000, 7000)
		}
	case "angry":
		if now >= ctx.ImpulseAt {
			ctx.AngryShakeUntil = now + 420
			ctx.TyKick = 70
			ctx.ImpulseAt = now + randRange(ctx.Rng, 1800, 3200)
		}
		if now < ctx.AngryShakeUntil {
			spin = pt + math.Sin(now*0.05)*4.5
		} else {
			spin = pt
		}
		tx = 0
		ty = 3.5
		squash = 0.975
	case "drowsy":
		spin = pt + math.Sin(mt*0.32)*2.5
		tx = math.Sin(mt*0.2) * 1.5
		ty = 6 + math.Sin(mt*0.36)*2.2
		squash = 1 + math.Sin(mt*0.36)*0.022
		lid = 0.34 + math.Sin(mt*0.8)*0.07
		if now >= ctx.NodUntil && ctx.SlumpAt == 0 {
			ctx.SlumpAt = now
		}
		if ctx.SlumpAt != 0 {
			En := (now - ctx.SlumpAt) / 1000
			Zt, dn, on := 1.7, 0.3, 1.5
			if En < Zt {
				bn := En / Zt
				Cn := bn * bn
				bi := math.Sin(bn*math.Pi*2.5) * 2.2 * (1 - bn)
				ty = 6 + Cn*19 + bi
				spin = pt + Cn*10
				lid = 0.34 - Cn*(0.34-0.04)
				squash = 1 - Cn*0.045
			} else if En < Zt+dn {
				bn := (En - Zt) / dn
				Cn := math.Sin(bn * math.Pi)
				ty = 25 - Cn*7
				spin = pt + 10 - Cn*4
				lid = 0.04 + Cn*0.42
			} else if En < Zt+dn+on {
				bn := (En - Zt - dn) / on
				Cn := 1 - math.Pow(1-bn, 2.2)
				ty = 25 - 19*Cn
				spin = pt + 10*(1-Cn)
				lid = 0.46 + (0.34-0.46)*Cn
				if bn > 0.32 && bn < 0.46 {
					lid = 0.05
				}
			} else {
				ctx.SlumpAt = 0
				ctx.NodUntil = now + randRange(ctx.Rng, 1500, 3500)
			}
		}
	case "happy":
		Et := math.Sin(mt * 2.4)
		spin = pt + math.Sin(mt*1.2)*3
		tx = math.Sin(mt*1.1) * 2.5
		ty = -math.Abs(Et) * 3
		squash = 1 + Et*0.02
		eyeBoost = 1.05
	case "curious":
		spin = pt + 10 + math.Sin(mt*0.7)*6
		tx = math.Sin(mt*0.6) * 5
		ty = -2 + math.Sin(mt*0.9)*1.5
		squash = 1.01
		eyeBoost = 1.08
		if now >= ctx.NodUntil {
			ctx.NodUntil = now + randRange(ctx.Rng, 1600, 2800)
			ctx.NodEnd = now + 440
		}
		if now < ctx.NodEnd {
			Et := 1 - (ctx.NodEnd-now)/440
			tx += math.Sin(Et*math.Pi) * 8
			spin += math.Sin(Et*math.Pi) * 5
		}
	case "confused":
		Et := math.Sin(mt * 0.8)
		spin = pt + Et*12
		tx = Et * 3
		ty = math.Sin(mt*0.5) * 2
		squash = 1
		lid = 0.9
		if now >= ctx.ImpulseAt {
			ctx.SpinKick = 22
			ctx.ImpulseAt = now + randRange(ctx.Rng, 2600, 4200)
		}
	case "bored":
		spin = pt - 3 + math.Sin(mt*0.25)*4
		tx = math.Sin(mt*0.2) * 4
		ty = 5 + math.Sin(mt*0.35)*1.5
		squash = 0.99
		lid = 0.6
		eyeBoost = 0.98
		if now >= ctx.ImpulseAt {
			ctx.NodEnd = now + 600
			ctx.ImpulseAt = now + randRange(ctx.Rng, 4000, 7000)
		}
		if now < ctx.NodEnd {
			Et := 1 - (ctx.NodEnd-now)/600
			squash = 1 + math.Sin(Et*math.Pi)*0.05
			ty += math.Sin(Et*math.Pi) * 3
		}
	case "proud":
		spin = pt + math.Sin(mt*0.4)*2.5
		tx = math.Sin(mt*0.35) * 2
		ty = -4 + math.Sin(mt*0.6)
		squash = 1.03
		eyeBoost = 1.02
		lid = 0.9
	case "shy":
		spin = pt - 8 + math.Sin(mt*0.5)*3
		tx = -3 + math.Sin(mt*0.4)*2
		ty = 3
		squash = 0.98
		eyeBoost = 0.95
		lid = 0.85
	case "sad":
		spin = pt + 3 + math.Sin(mt*0.3)*2
		tx = math.Sin(mt*0.25) * 1.5
		ty = 7 + math.Sin(mt*0.4)
		squash = 0.97
		lid = 0.7
		eyeBoost = 0.97
	case "laughing":
		Et := math.Sin(mt * math.Pi * 2 * 3.2)
		spin = pt + Et*4
		tx = math.Sin(mt*2) * 2
		ty = -math.Abs(Et) * 5
		squash = 1 + Et*0.03
		lid = 0.7
	case "scared":
		spin = pt + math.Sin(now*0.04)*2
		tx = -2 + math.Sin(now*0.05)*1.5
		ty = 2 + math.Sin(mt*1.5)
		squash = 0.97
		eyeBoost = 1.12
		lid = 1.05
	case "playful":
		spin = pt + math.Sin(mt*1.4)*8
		tx = math.Sin(mt*1.1) * 4
		ty = -math.Abs(math.Sin(mt*2.2)) * 3
		squash = 1 + math.Sin(mt*2.2)*0.015
		eyeBoost = 1.06
		if now >= ctx.StAt {
			ctx.WantPn = [2]float64{1, signFlip(ctx.Rng)}
			ctx.HasWantPn = true
			ctx.StAt = now + randRange(ctx.Rng, 3500, 6000)
		}
	case "celebrate":
		spin = pt
		tx = 0
		ty = -math.Abs(math.Sin(mt*1.6)) * 2.5
		squash = 1
		eyeBoost = 1.1
		lid = 1.1
	case "dragging":
		En := math.Mod(dtState, 3.4) / 3.4
		if En < 0.12 {
			tx = -16
			ty = -22
			spin = pt - 5
		} else if En < 0.62 {
			dn := (En - 0.12) / 0.5
			tx = -16 + 32*K2(dn)
			ty = -22 + math.Sin(mt*1.4)*2
			spin = pt + math.Sin(mt*2.6)*6
			eyeBoost = 1.06
		} else {
			cycle := int(math.Floor(dtState / 3.4))
			if cycle != ctx.DragCycle {
				ctx.DragCycle = cycle
				ctx.TyKick = 90
			}
			tx = 16
			ty = 0
			spin = pt
		}
		squash = 1
	case "humming":
		spin = pt + math.Sin(mt*0.4)*2
		tx = math.Sin(mt*0.3) * 1.5
		ty = math.Sin(mt*0.7) * 1.5
		squash = 1
	case "notifying":
		if !ctx.NotifyPop && dtState > 0.12 {
			ctx.NotifyPop = true
			ctx.TyKick = -26
			ctx.WantBlink = true
		}
		eyeBoost = 1 + 0.05*math.Exp(-dtState*3)
		spin = pt + 3
		tx = 2
		ty = -1
		squash = 1
	default:
		spin = pt
		tx = 0
		ty = 0
		squash = 1
	}
	return Pose{Spin: spin, TX: tx, TY: ty, Squash: squash, Lid: lid, EyeBoost: eyeBoost}
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// nextGaze mirrors pose.js nextGaze.
func nextGaze(state string, rng RandI) (float64, float64, eyeHold) {
	switch state {
	case "idle":
		return 0, 0, eyeHold{2500, 5500}
	case "listening":
		return randRange(rng, -0.3, 0.3) * 15, randRange(rng, -0.25, 0.25) * 9, eyeHold{2200, 4200}
	case "thinking":
		return signFlip(rng) * randRange(rng, 0.5, 1) * 15, -randRange(rng, 0.4, 1) * 9, eyeHold{1500, 2800}
	case "searching":
		return signFlip(rng) * randRange(rng, 0.7, 1) * 15, randRange(rng, -1, 1) * 9, eyeHold{550, 1150}
	case "working":
		return randRange(rng, -0.4, 0.4) * 15, randRange(rng, 0.4, 1) * 9, eyeHold{1200, 2400}
	case "excited":
		return randRange(rng, -1, 1) * 15, randRange(rng, -1, 0.3) * 9, eyeHold{700, 1400}
	case "surprised":
		return 0, 0, eyeHold{1600, 2600}
	case "suspicious":
		return signFlip(rng) * 15, 0.3 * 9, eyeHold{2200, 4200}
	case "angry":
		return randRange(rng, -0.2, 0.2) * 15, 0.2 * 9, eyeHold{1800, 3200}
	case "drowsy":
		return randRange(rng, -0.4, 0.4) * 15, randRange(rng, 0.4, 1) * 9, eyeHold{2500, 4500}
	case "happy":
		return randRange(rng, -0.7, 0.7) * 15, -randRange(rng, 0, 0.6) * 9, eyeHold{1800, 3400}
	case "curious":
		return signFlip(rng) * randRange(rng, 0.6, 1) * 15, randRange(rng, -1, 1) * 9, eyeHold{950, 1900}
	case "confused":
		return signFlip(rng) * randRange(rng, 0.5, 1) * 15, randRange(rng, -0.6, 1) * 9, eyeHold{1100, 2300}
	case "bored":
		return signFlip(rng) * randRange(rng, 0.7, 1) * 15, randRange(rng, 0.4, 0.9) * 9, eyeHold{3000, 6000}
	case "proud":
		return randRange(rng, -0.3, 0.3) * 15, -randRange(rng, 0.3, 0.7) * 9, eyeHold{2600, 4600}
	case "shy":
		return signFlip(rng) * randRange(rng, 0.6, 1) * 15, randRange(rng, 0.5, 1) * 9, eyeHold{2000, 4000}
	case "sad":
		return randRange(rng, -0.3, 0.3) * 15, randRange(rng, 0.6, 1) * 9, eyeHold{2800, 5000}
	case "laughing":
		return randRange(rng, -0.5, 0.5) * 15, -randRange(rng, 0.2, 0.6) * 9, eyeHold{800, 1700}
	case "scared":
		return signFlip(rng) * randRange(rng, 0.7, 1) * 15, randRange(rng, -0.6, 0.6) * 9, eyeHold{450, 1050}
	case "playful":
		return signFlip(rng) * randRange(rng, 0.5, 1) * 15, -randRange(rng, 0, 0.6) * 9, eyeHold{900, 1800}
	case "notifying":
		if rng.Float64() < 0.72 {
			return 0.45 * 15, -0.3 * 9, eyeHold{1200, 2400}
		}
		return 0.1 * 15, -0.05 * 9, eyeHold{1200, 2400}
	default:
		return randRange(rng, -0.4, 0.4) * 15, randRange(rng, -0.3, 0.3) * 9, eyeHold{2500, 5000}
	}
}
