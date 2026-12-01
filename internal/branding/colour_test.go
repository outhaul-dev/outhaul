package branding

import (
	"errors"
	"regexp"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

var hexRE = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func TestDeriveAccent(t *testing.T) {
	a, err := DeriveAccent("#1A73E8")
	if err != nil {
		t.Fatal(err)
	}
	if a.Base != "#1a73e8" || a.Text != a.Base || a.OnAccent != "#ffffff" {
		t.Fatalf("got %+v", a)
	}
	for _, c := range []string{a.Hover, a.Active} {
		if c == a.Base || !hexRE.MatchString(c) {
			t.Fatalf("bad derived colour %q in %+v", c, a)
		}
	}

	var ce *ContrastError
	if _, err := DeriveAccent("#ffffff"); !errors.As(err, &ce) || ce.Theme != "light" {
		t.Fatalf("white: %v", err)
	}
	if _, err := DeriveAccent("#111111"); !errors.As(err, &ce) || ce.Theme != "dark" {
		t.Fatalf("near-black: %v", err)
	}
	for _, bad := range []string{"blue", "#12345", "#gggggg"} {
		_, err := DeriveAccent(bad)
		if err == nil || errors.As(err, &ce) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	z, err := DeriveAccent("")
	if err != nil || z != (core.BrandAccent{}) {
		t.Fatalf("empty: %+v, %v", z, err)
	}
}

// Hover and pressed shades move away from the button's text, so the text stays
// readable on them.
func TestDeriveAccentShadesKeepContrast(t *testing.T) {
	for _, hex := range []string{"#1a73e8", "#2563eb", "#0b6bcb", "#d97706", "#2f9e44", "#0e9f9f", "#3b82f6"} {
		a, err := DeriveAccent(hex)
		if err != nil {
			t.Fatalf("%s: %v", hex, err)
		}
		for name, shade := range map[string]string{"base": a.Base, "hover": a.Hover, "active": a.Active} {
			if c := contrast(lum(shade), lum(a.OnAccent)); c < 4.5 {
				t.Errorf("%s %s %s: %.2f:1 against %s", hex, name, shade, c, a.OnAccent)
			}
		}
		if a.Hover == a.Base || a.Active == a.Hover {
			t.Errorf("%s: shades not distinct: %+v", hex, a)
		}
	}
}
