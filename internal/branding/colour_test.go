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
