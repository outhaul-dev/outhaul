package branding

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// The card backgrounds (--bg-1) the accent must stand out against.
const DarkCard, LightCard = "#101315", "#ffffff"

// ContrastError says the accent is too close to a theme's card background.
type ContrastError struct{ Theme string } // "light" or "dark"

func (e *ContrastError) Error() string {
	if e.Theme == "dark" {
		return "That colour is too hard to read in the dark theme. Choose a lighter one."
	}
	return "That colour is too hard to read in the light theme. Choose a darker one."
}

func parseHex(s string) (r, g, b uint8, ok bool) {
	if len(s) != 7 || s[0] != '#' {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8(v >> 8), uint8(v), true
}

func luminance(r, g, b uint8) float64 {
	lin := func(c uint8) float64 {
		v := float64(c) / 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

func contrast(a, b float64) float64 {
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

func lum(hex string) float64 {
	r, g, b, _ := parseHex(hex)
	return luminance(r, g, b)
}

// mix moves each channel the given fraction of the way to target.
func mix(r, g, b uint8, target uint8, frac float64) string {
	m := func(c uint8) uint8 {
		return uint8(math.Round(float64(c) + (float64(target)-float64(c))*frac))
	}
	return fmt.Sprintf("#%02x%02x%02x", m(r), m(g), m(b))
}

// DeriveAccent checks an accent colour and derives its hover, active, text and
// on-accent shades. An empty string means the default and returns the zero value.
func DeriveAccent(hex string) (core.BrandAccent, error) {
	hex = strings.ToLower(strings.TrimSpace(hex))
	if hex == "" {
		return core.BrandAccent{}, nil
	}
	r, g, b, ok := parseHex(hex)
	if !ok {
		return core.BrandAccent{}, errors.New("Enter the accent colour as six hex digits, like #1a73e8.")
	}
	l := luminance(r, g, b)
	// White text is preferred whenever it is readable; black is the fallback.
	on := "#ffffff"
	if contrast(l, 1) < 4.5 {
		on = "#000000"
	}
	if contrast(l, lum(on)) < 4.5 {
		// Mid-tone colours that neither black nor white text can read.
		if on == "#ffffff" {
			return core.BrandAccent{}, &ContrastError{Theme: "dark"}
		}
		return core.BrandAccent{}, &ContrastError{Theme: "light"}
	}
	if contrast(l, lum(LightCard)) < 3 {
		return core.BrandAccent{}, &ContrastError{Theme: "light"}
	}
	if contrast(l, lum(DarkCard)) < 3 {
		return core.BrandAccent{}, &ContrastError{Theme: "dark"}
	}
	return core.BrandAccent{
		Base:     hex,
		Hover:    mix(r, g, b, 255, 0.10),
		Active:   mix(r, g, b, 0, 0.12),
		Text:     hex,
		OnAccent: on,
	}, nil
}
