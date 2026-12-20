package main

import (
	_ "embed"
	"encoding/json"
)

// Geometry extracted from Grok Bot.app v0.18.0 (study replica geometry-data.js).
//
//go:embed assets/geo.json
var geoJSON []byte

type Pt struct{ X, Y float64 }

// UnmarshalJSON reads a point encoded as [x, y].
func (p *Pt) UnmarshalJSON(b []byte) error {
	var a [2]float64
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	p.X, p.Y = a[0], a[1]
	return nil
}

type Face struct {
	X, Y, SX, SY, Eye float64
	LeftDX            float64
	HasLeftDX         bool
}

type Shape struct {
	Label     string  `json:"label"`
	Path      string  `json:"path"`
	Face      Face    `json:"-"`
	RawFace   rawFace `json:"face"`
	Radius    float64 `json:"radius"`
	TiltScale float64 `json:"tiltScale"`
	Top       float64 `json:"top"`
	Bottom    float64 `json:"bottom"`
}

type rawFace struct {
	X      float64  `json:"x"`
	Y      float64  `json:"y"`
	SX     float64  `json:"sx"`
	SY     float64  `json:"sy"`
	Eye    float64  `json:"eye"`
	LeftDX *float64 `json:"leftDX"`
}

type EyePair [2][]Pt // [left, right] polys

type Geo struct {
	Re        float64 `json:"Re"`
	G9e       float64 `json:"G9e"`
	VJt       float64 `json:"VJt"`
	StarPath  string  `json:"starPath"`
	StarColor string  `json:"starColor"`
	Palette   map[string]struct {
		Light string `json:"light"`
		Dark  string `json:"dark"`
	} `json:"palette"`
	Eyes   []EyePair              `json:"eyes"`
	Shapes map[string]Shape       `json:"shapes"`
	Solids map[string][][]float64 `json:"solids"`
}

func loadGeo() *Geo {
	var g Geo
	if err := json.Unmarshal(geoJSON, &g); err != nil {
		panic(err)
	}
	for name, sh := range g.Shapes {
		f := sh.RawFace
		sh.Face = Face{X: f.X, Y: f.Y, SX: f.SX, SY: f.SY, Eye: f.Eye}
		if f.LeftDX != nil {
			sh.Face.LeftDX = *f.LeftDX
			sh.Face.HasLeftDX = true
		}
		sh.RawFace = rawFace{}
		g.Shapes[name] = sh
	}
	return &g
}
