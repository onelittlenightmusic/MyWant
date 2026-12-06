package server

// want_type_color.go — the colour a want type's block is filled with.
//
// One colour for a type wherever it is drawn as a block with its white glyph
// on it — the board's tiles, the share sheet's row of people on the phone,
// a client that draws the type at all — said by the API (GET /want-types'
// `color`, /hear/outside's `color`), so no client works it out for itself:
//
//   - the type's own colour (its type-tone-color label), else its category's
//     — the built-in light palette, else the first colour of the category's
//     category-bg-light label — turned a little round the colour wheel by the
//     type's name, so the types of one category are not one colour;
//   - made vivid at the depth a white glyph reads on: saturated, its
//     lightness walked down until its luminance is low enough.
//
// (The same rule mywant-gui's WantCardFace solidTypeColor draws the board's
// tiles by.)

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	mywant "mywant/engine/core"
)

// categoryLightHex is each built-in category's colour on a light surface.
var categoryLightHex = map[string]string{
	"system": "#cbd5e1", "travel": "#bae6fd", "queue": "#ddd6fe", "mathematics": "#a7f3d0", "math": "#a7f3d0",
	"approval": "#fde68a", "transport": "#a5f3fc", "effect": "#f5d0fe", "ui": "#c7d2fe", "utility": "#99f6e4", "web": "#bfdbfe",
}

var firstHex = regexp.MustCompile(`#[0-9a-fA-F]{6}`)

// wantTypeColors is every type's block colour, by type name.
func wantTypeColors(defs []*mywant.WantTypeDefinition) map[string]string {
	categoryBg := map[string]string{}
	for _, d := range defs {
		c := strings.ToLower(d.Metadata.Category)
		if bg := d.Metadata.Labels["category-bg-light"]; bg != "" && categoryBg[c] == "" {
			categoryBg[c] = firstHex.FindString(bg)
		}
	}
	out := make(map[string]string, len(defs))
	for _, d := range defs {
		out[d.Metadata.Name] = wantTypeColor(d, categoryBg)
	}
	return out
}

// wantTypeColor is one type's block colour (categoryBg: each category's
// category-bg-light colour, by category).
func wantTypeColor(d *mywant.WantTypeDefinition, categoryBg map[string]string) string {
	base := d.Metadata.Labels["type-tone-color"]
	if !firstHex.MatchString(base) {
		c := strings.ToLower(d.Metadata.Category)
		cat := categoryLightHex[c]
		if cat == "" {
			cat = categoryBg[c]
		}
		if cat == "" {
			cat = "#94a3b8"
		}
		base = rotateHue(cat, typeHueOffset(d.Metadata.Name))
	}
	return vividOnLight(base)
}

// typeHueOffset is a stable turn for a type with no colour of its own: nine
// steps across ±40°, from its name.
func typeHueOffset(name string) float64 {
	var h int32
	for _, r := range name {
		if r > 0xFFFF { // as the board counts it: UTF-16 units
			r1, r2 := surrogates(r)
			h = h*31 + int32(r1)
			h = h*31 + int32(r2)
			continue
		}
		h = h*31 + int32(r)
	}
	a := int64(h)
	if a < 0 {
		a = -a
	}
	return float64(a%9-4) * 10
}

func surrogates(r rune) (rune, rune) {
	r -= 0x10000
	return 0xD800 + (r>>10)&0x3FF, 0xDC00 + r&0x3FF
}

func hexRGB(hex string) (float64, float64, float64, bool) {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return float64((n>>16)&255) / 255, float64((n>>8)&255) / 255, float64(n&255) / 255, true
}

func toHSL(r, g, b float64) (h, s, l float64) {
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (mx + mn) / 2
	d := mx - mn
	if d == 0 {
		return 0, 0, l
	}
	s = d / (1 - math.Abs(2*l-1))
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s, l
}

func hslRGB(h, s, l float64) (float64, float64, float64) {
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	return r + m, g + m, b + m
}

func rgbHex(r, g, b float64) string {
	to := func(v float64) int { return int(math.Round(v * 255)) }
	return fmt.Sprintf("#%02x%02x%02x", to(r), to(g), to(b))
}

// rotateHue is hex turned deg round the colour wheel (a grey is given the
// turn itself as its hue, at half saturation).
func rotateHue(hex string, deg float64) string {
	r, g, b, ok := hexRGB(hex)
	if !ok || deg == 0 {
		return hex
	}
	h, s, l := toHSL(r, g, b)
	if s == 0 {
		return rgbHex(hslRGB(math.Mod(deg+360, 360), 0.5, l))
	}
	return rgbHex(hslRGB(math.Mod(h+deg+360, 360), s, l))
}

// vividOnLight is hex made vivid at the depth a white glyph reads on.
func vividOnLight(hex string) string {
	r, g, b, ok := hexRGB(hex)
	if !ok {
		return hex
	}
	h, s, l := toHSL(r, g, b)
	S := math.Min(1, s*1.35+0.35)
	L := math.Min(0.48, math.Max(0.38, l))
	lum := func(L float64) float64 {
		rr, gg, bb := hslRGB(h, S, L)
		ch := func(v float64) float64 {
			if v <= 0.03928 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(rr) + 0.7152*ch(gg) + 0.0722*ch(bb)
	}
	for i := 0; i < 24 && lum(L) > 0.22; i++ {
		L = math.Max(0.16, L-0.02)
	}
	return rgbHex(hslRGB(h, S, L))
}
