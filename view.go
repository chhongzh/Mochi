package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
)

// resolutionPreset is one entry of the render-resolution dropdown. w/h == 0
// means Auto: render at the window's physical pixel size (in fullscreen that
// is the monitor's native resolution). Ebiten draws the game into an offscreen
// buffer of this size and scales it to the window or monitor, so a 4K display
// can render at 1080p and vice versa.
type resolutionPreset struct {
	label string
	w, h  int
}

var renderResolutions = []resolutionPreset{
	{"Auto (window)", 0, 0},
	{"1120 × 600", 1120, 600},
	{"1280 × 720", 1280, 720},
	{"1600 × 900", 1600, 900},
	{"1920 × 1080", 1920, 1080},
	{"2560 × 1440", 2560, 1440},
	{"3840 × 2160", 3840, 2160},
}

// view maps the 1120×600 design space onto the offscreen render buffer. The
// buffer size is what Layout returns; Ebiten scales it to the window or
// fullscreen monitor and maps cursor/IME coordinates back into it.
type view struct {
	rw, rh     int     // render buffer size in pixels
	scale      float64 // design px -> render px
	ox, oy     float64 // render px of the design origin (letterbox centring)
	debugScale int     // integer scale for debugui, whose widgets scale in whole steps
}

func (v *view) layout(rw, rh int) {
	if rw < 1 {
		rw = 1
	}
	if rh < 1 {
		rh = 1
	}
	v.rw, v.rh = rw, rh
	v.scale = math.Min(float64(rw)/chatWinW, float64(rh)/chatWinH)
	v.ox = (float64(rw) - chatWinW*v.scale) / 2
	v.oy = (float64(rh) - chatWinH*v.scale) / 2
	ds := int(math.Round(v.scale))
	if ds < 1 {
		ds = 1
	}
	if ds > 8 {
		ds = 8
	}
	v.debugScale = ds
}

// X, Y and Len convert design coordinates and lengths to render pixels.
func (v *view) X(x float64) float64   { return v.ox + x*v.scale }
func (v *view) Y(y float64) float64   { return v.oy + y*v.scale }
func (v *view) Len(l float64) float64 { return l * v.scale }

// toDesign converts render-buffer coordinates (cursor position) to design px.
func (v *view) toDesign(px, py float64) (float64, float64) {
	return (px - v.ox) / v.scale, (py - v.oy) / v.scale
}

// parseResolution reads a -res value: "auto" or "WxH" (e.g. 1920x1080).
func parseResolution(spec string) (resolutionPreset, bool) {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" || s == "auto" {
		return renderResolutions[0], true
	}
	ws, hs, ok := strings.Cut(s, "x")
	if !ok {
		return resolutionPreset{}, false
	}
	w, errW := strconv.Atoi(ws)
	h, errH := strconv.Atoi(hs)
	if errW != nil || errH != nil || w < 160 || h < 120 || w > 16384 || h > 16384 {
		return resolutionPreset{}, false
	}
	return resolutionPreset{label: fmt.Sprintf("%d × %d", w, h), w: w, h: h}, true
}

// resolutionIndex returns the dropdown index for p, appending a custom preset
// when p is not one of the built-ins.
func resolutionIndex(p resolutionPreset) int {
	for i, r := range renderResolutions {
		if r.w == p.w && r.h == p.h {
			return i
		}
	}
	renderResolutions = append(renderResolutions, p)
	return len(renderResolutions) - 1
}

// renderSize picks the offscreen resolution: a fixed preset, or Auto, which
// follows the window's physical pixels (outside is in device-independent
// pixels, so multiply by the monitor's device scale factor).
func (a *ChatApp) renderSize(outsideW, outsideH int) (int, int) {
	p := renderResolutions[clampInt(a.ui.resIdx, 0, len(renderResolutions)-1)]
	if p.w > 0 && p.h > 0 {
		return p.w, p.h
	}
	dsf := 1.0
	if m := ebiten.Monitor(); m != nil {
		dsf = m.DeviceScaleFactor()
	}
	rw := int(math.Round(float64(outsideW) * dsf))
	rh := int(math.Round(float64(outsideH) * dsf))
	if rw < 1 || rh < 1 {
		return chatWinW, chatWinH
	}
	return rw, rh
}

// Layout returns the render resolution (not the window size): Ebiten renders
// the game into an offscreen buffer of this size and scales it to fit the
// window or fullscreen monitor.
func (a *ChatApp) Layout(outsideWidth, outsideHeight int) (int, int) {
	if !a.windowSized {
		a.windowSized = true
		a.applyDefaultWindowSize()
	}
	rw, rh := a.renderSize(outsideWidth, outsideHeight)
	a.view.layout(rw, rh)
	return rw, rh
}

// applyDefaultWindowSize opens the chat window at chatWindowW × chatWindowH
// physical pixels. Ebiten sizes windows in screen coordinates (DIPs), so on a
// high-DPI display the size is divided by the monitor's device scale factor
// (on a 4K screen at 200% that is 960×540 DIP = 1920×1080 pixels). It runs on
// the first Layout because the monitor is only known once RunGame has started.
func (a *ChatApp) applyDefaultWindowSize() {
	w, h := chatWindowW, chatWindowH
	if m := ebiten.Monitor(); m != nil {
		if dsf := m.DeviceScaleFactor(); dsf > 0 {
			w = int(math.Round(float64(w) / dsf))
			h = int(math.Round(float64(h) / dsf))
		}
	}
	ebiten.SetWindowSize(w, h)
}
