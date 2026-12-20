package main

// Tables mirrored from replica/src/tables.js (g1e VBe w_t cSe SPRINGS etc).

type eyeHold struct{ Lo, Hi float64 }

var EYE_PLAYLIST = map[string][]int{
	"sleeping": {13, 22, 4}, "waking": {13}, "idle": {0, 8}, "listening": {10, 1, 19},
	"thinking": {8, 16, 14, 17, 5}, "searching": {15, 9, 3, 20, 12, 18},
	"working": {7, 16, 11, 10}, "excited": {2, 17, 21, 3, 11}, "surprised": {3, 21},
	"suspicious": {14, 5, 23}, "angry": {7, 16}, "drowsy": {4, 22, 13},
	"happy": {2, 11, 17, 19}, "curious": {3, 21, 0, 15}, "confused": {14, 5, 8},
	"bored": {4, 22, 0}, "proud": {15, 8, 2}, "shy": {0, 24, 13}, "sad": {4, 13, 22},
	"laughing": {2, 11, 17}, "scared": {3, 21}, "playful": {2, 17, 11, 8},
	"celebrate": {2, 8, 17}, "orbit": {0, 8}, "radar": {0, 8}, "progress": {0, 8},
	"spawning": {3, 0}, "humming": {0, 8}, "loading": {0, 8}, "dictating": {10, 1, 19},
	"sending": {0, 8}, "receiving": {19, 0, 8}, "uploading": {15, 9, 8}, "writing": {15, 9},
	"notifying": {3, 21, 0}, "alerting": {3, 21}, "bouncing": {2, 17},
	"dragging": {3, 15, 0}, "powering-down": {13, 22},
}

var EYE_HOLD_MS = map[string]eyeHold{
	"sleeping": {6000, 10000}, "waking": {800, 800}, "idle": {9000, 16000},
	"listening": {2800, 5000}, "thinking": {2000, 3600}, "searching": {1000, 1800},
	"working": {1800, 3200}, "excited": {1100, 2000}, "surprised": {2500, 4000},
	"suspicious": {2600, 4500}, "angry": {2200, 3800}, "drowsy": {4000, 8000},
	"happy": {2500, 4500}, "curious": {1800, 3200}, "confused": {2200, 3800},
	"bored": {3500, 6000}, "proud": {3500, 6000}, "shy": {3000, 5500},
	"sad": {4000, 7000}, "laughing": {1200, 2400}, "scared": {900, 1800},
	"playful": {1500, 3000}, "celebrate": {1400, 2600}, "orbit": {4000, 8000},
	"radar": {4000, 8000}, "progress": {4000, 8000}, "spawning": {1200, 1200},
	"humming": {5000, 9000}, "loading": {6000, 10000}, "dictating": {4000, 8000},
	"sending": {4000, 8000}, "receiving": {4000, 8000}, "uploading": {4000, 8000},
	"writing": {4000, 8000}, "notifying": {1500, 2600}, "alerting": {2000, 3600},
	"bouncing": {3000, 6000}, "dragging": {1600, 3000}, "powering-down": {6000, 9000},
}

// BLINK_MS: nil blink window = no blinking.
var BLINK_MS = map[string]*eyeHold{
	"sleeping": nil, "waking": nil, "idle": {6000, 14000}, "listening": {3000, 7000},
	"thinking": {3500, 7000}, "searching": {1600, 4000}, "working": {2800, 5500},
	"excited": {2000, 4000}, "surprised": {1800, 3500}, "suspicious": {4500, 8000},
	"angry": {3500, 7000}, "drowsy": nil, "happy": {2500, 5000}, "curious": {2500, 5500},
	"confused": {2800, 5500}, "bored": {4000, 8000}, "proud": {3500, 7000},
	"shy": {3000, 6000}, "sad": {4000, 8000}, "laughing": {2500, 5000},
	"scared": {1200, 3000}, "playful": {2000, 4500}, "celebrate": {2200, 4500},
	"orbit": nil, "radar": nil, "progress": nil, "spawning": nil, "humming": {4000, 8000},
	"loading": nil, "dictating": nil, "sending": nil, "receiving": nil, "uploading": nil,
	"writing": nil, "notifying": {2000, 4000}, "alerting": nil, "bouncing": nil,
	"dragging": {2200, 4500}, "powering-down": nil,
}

var ONBOARDING = []string{"curious", "happy", "playful", "excited", "listening", "proud", "laughing", "shy"}

const ONBOARDING_MS = 1200.0

var SPRINGS = map[string][2]float64{
	"spin":        {5, 0.9},
	"x":           {3.5, 1},
	"y":           {4, 1},
	"squash":      {10, 0.8},
	"blink":       {26, 1},
	"eyeScale":    {9, 0.85},
	"gazeX":       {13, 1},
	"gazeY":       {13, 1},
	"notify":      {9, 0.55},
	"humDots":     {6, 1},
	"overlay":     {14, 1},
	"overlayMix":  {11, 1},
	"shape":       {10, 1},
	"overlayTurn": {14, 1},
	"spinTurn":    {6.2, 1},
}

// FACE_TUNE raw fields: size 0.86, gap 1.18, height 1, eyeWidth 0.96, eyeHeight 0.92.
const (
	TUNE_SIZE       = 0.86
	TUNE_GAP        = 1.18
	TUNE_HEIGHT     = 1.0
	TUNE_EYE_WIDTH  = 0.96
	TUNE_EYE_HEIGHT = 0.92
)

var POSE = struct {
	Turn, Tilt, Roll float64
	Scale            float64
}{Turn: 17, Tilt: -14, Roll: 29, Scale: 1}

var POSE_HOME = [3]float64{33, -19, 38}

var V_T = map[string]bool{"happy": true, "excited": true, "proud": true}
var B_T = map[string]bool{"playful": true}
var WINK_STATES = map[string]bool{"idle": true, "happy": true, "excited": true, "curious": true, "playful": true}

var SHAPE_ZOOM = map[string]float64{
	"blob": 0.92, "pebble": 0.96, "squircle": 0.84, "tablet": 1, "wedge": 0.94, "hex": 0.94, "cloud": 1, "teardrop": 1,
}

const VIEW_SCALE = 259.0 / 229.0

func shapeZoom(name string) float64 {
	if z, ok := SHAPE_ZOOM[name]; ok {
		return z
	}
	return 1
}

func poseScale(name string) float64 { return shapeZoom(name) * VIEW_SCALE }

func shapeEyeScale(name string) float64 { return SHAPE_ZOOM["blob"] / shapeZoom(name) }

type ViewBox struct{ MinX, MinY, W, H float64 }

var VIEW = ViewBox{MinX: -15, MinY: -15, W: 259, H: 259}

var OVERLAY_ZOOM = map[string]float64{
	"dots": 1.5, "orbit": 1.14, "radar": 1.14, "progress": 1.32, "gather": 1.15,
	"wave": 1.42, "send": 1.12, "receive": 1.12, "dock": 1.3, "ball": 1.22,
	"whirl": 1.45, "pencil": 1.18, "bang": 1.28, "standby": 1.75,
}

func overlayViewZoom(kind string, scale float64) float64 {
	if kind == "" {
		return 1
	}
	z, ok := OVERLAY_ZOOM[kind]
	if !ok {
		z = 1
	}
	return max(z/max(scale, 1), 1)
}
