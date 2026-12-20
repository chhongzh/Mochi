package main

import (
	"math"
	"testing"
)

// TestRelRotMatchesJS pins relRot to the reference math.js formula: entry (r,c)
// is row r of gn dotted with row c of Gn (NOT column c of Gn).
func TestRelRotMatchesJS(t *testing.T) {
	pose := [3]float64{POSE.Turn, POSE.Tilt, POSE.Roll}
	m := relRot(pose, POSE_HOME)
	want := [9]float64{
		0.98179, 0.05643, -0.18139,
		-0.09480, 0.97303, -0.21034,
		0.16463, 0.22370, 0.96066,
	}
	for i := range want {
		if math.Abs(m[i]-want[i]) > 2e-3 {
			t.Errorf("relRot[%d] = %.4f, want %.4f", i, m[i], want[i])
		}
	}
}

// TestEyesSitOnFace drives the engine headlessly (no Ebiten window) and checks
// the eye placement lands on the face, not clamped at the top of the blob.
func TestEyesSitOnFace(t *testing.T) {
	geo := loadGeo()
	cr := NewSeededRng(12345)
	big := NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "onboarding", LoginWrap: true, Rng: cr, RectW: 190.4 * poseScale("blob")})
	big.moodN = 1
	big.setState("curious", true)
	var res *PaintResult
	for i := 0; i < 10; i++ {
		res = big.Tick(1.0 / 60.0)
	}
	t.Logf("group: TX=%.2f TY=%.2f Rot=%.2f SX=%.4f SY=%.4f opacity=%.3f zoom=%.3f poseScale=%.4f",
		res.TX, res.TY, res.Rot, res.SX, res.SY, res.Opacity, res.Zoom, res.PoseScale)
	for i, e := range res.Eyes {
		t.Logf("eye %d: D=%.2f Yj=%.2f Mat=%v Centroid=(%.1f,%.1f) Hidden=%v",
			i, e.D, e.Yj, e.Mat, e.Centroid.X, e.Centroid.Y, e.Hidden)
		if e.Hidden {
			t.Errorf("eye %d hidden", i)
		}
		if e.Yj < 40 || e.Yj > 190 {
			t.Errorf("eye %d Yj=%.1f looks misplaced (face centre is ~114)", i, e.Yj)
		}
	}
	t.Logf("state=%s eye %d->%d overlay=%q hopAt=%.0f winkAt=%.0f", big.state, big.eyeFrom, big.eyeTo, big.ovKind, big.hopAt, big.winkAt)
}
