package main

import (
	"fmt"

	"github.com/hajimehoshi/ebiten/v2"
)

// Shaders run in pixel units, so src0Pos / dstPos are image coordinates.
//
// blurKage: Radius is the Gaussian sigma in px (matching CSS filter: blur);
// Radius 0 is a plain tinted sample.
// wipeKage: AMLL per-word karaoke mask. Edge is the fade width in px and Base
// the far-side alpha (0.4); custom.x is the word's fade centre in destination px.
const blurKage = `//kage:unit pixels

package main

var Dir vec2
var Radius float

func Fragment(dstPos vec4, src0Pos vec2, color vec4) vec4 {
	if Radius <= 0.0 {
		return imageSrc0At(src0Pos) * color
	}
	// Source images live in an atlas region: valid taps run from
	// imageSrc0Origin() for imageSrc0Size() pixels, not from (0, 0).
	lo := imageSrc0Origin()
	hi := lo + imageSrc0Size() - vec2(1, 1)
	sum := vec4(0)
	wsum := 0.0
	for i := -8; i <= 8; i++ {
		fi := float(i)
		w := exp(-fi * fi * 0.0528)
		p := clamp(src0Pos+Dir*Radius*(fi*2.6/8.0), lo, hi)
		sum += imageSrc0At(p) * w
		wsum += w
	}
	return (sum / wsum) * color
}
`

const wipeKage = `//kage:unit pixels

package main

var Edge float
var Base float

func Fragment(dstPos vec4, src0Pos vec2, color vec4, custom vec4) vec4 {
	c := imageSrc0At(src0Pos)
	x := dstPos.x - imageDstOrigin().x
	t := clamp((custom.x-x)/Edge+0.5, 0.0, 1.0)
	return c * (Base + (1.0-Base)*t) * color
}
`

type lyricShaders struct {
	blur *ebiten.Shader
	wipe *ebiten.Shader
}

func newLyricShaders() (*lyricShaders, error) {
	blur, err := ebiten.NewShader([]byte(blurKage))
	if err != nil {
		return nil, fmt.Errorf("compile blur shader: %w", err)
	}
	wipe, err := ebiten.NewShader([]byte(wipeKage))
	if err != nil {
		return nil, fmt.Errorf("compile wipe shader: %w", err)
	}
	return &lyricShaders{blur: blur, wipe: wipe}, nil
}
