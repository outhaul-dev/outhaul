package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

func TestBrandingRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	want := core.Branding{
		Name: "Acme", Message: "Hello\nthere",
		Accent:   core.BrandAccent{Base: "#112233", Hover: "#223344", Active: "#334455", Text: "#445566", OnAccent: "#ffffff"},
		Logo:     &core.BrandLogo{ContentType: "image/png", Data: []byte{1, 2, 3, '\n'}, Hash: "abcd1234abcd1234"},
		LogoDark: &core.BrandLogo{ContentType: "image/svg+xml", Data: []byte("<svg/>"), Hash: "0123456789abcdef"},
	}
	if err := s.SaveBranding(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBranding(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestSaveBrandingEmptyDeletes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SaveBranding(ctx, core.Branding{Name: "Acme"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBranding(ctx, core.Branding{}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.GetSetting(ctx, "branding_name"); ok {
		t.Fatal("branding_name still set")
	}
}

func TestClearBrandingLeavesOtherSettings(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SetSetting(ctx, "brandingX", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, "other", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBranding(ctx, core.Branding{Name: "Acme", Message: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearBranding(ctx); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"other", "brandingX"} {
		if _, ok, _ := s.GetSetting(ctx, k); !ok {
			t.Fatalf("%s was removed", k)
		}
	}
	b, err := s.GetBranding(ctx)
	if err != nil || !b.IsDefault() {
		t.Fatalf("b=%+v err=%v", b, err)
	}
}

func TestGetBrandingIgnoresCorruptRows(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for _, k := range []string{"branding_logo", "branding_logo_dark", "branding_accent"} {
		if err := s.SetSetting(ctx, k, "junk"); err != nil {
			t.Fatal(err)
		}
	}
	b, err := s.GetBranding(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b.Logo != nil || b.LogoDark != nil || b.Accent != (core.BrandAccent{}) {
		t.Fatalf("got %+v", b)
	}
}

func TestGetBrandingIgnoresLogoWithBadHash(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	// "AAAA" is valid base64; the hash is what ends up in a page's address.
	for _, h := range []string{"x", "\"><script>", "ABCD1234ABCD1234", "abcd1234abcd123", "abcd1234abcd12345"} {
		if err := s.SetSetting(ctx, "branding_logo", "image/png\n"+h+"\nAAAA"); err != nil {
			t.Fatal(err)
		}
		b, err := s.GetBranding(ctx)
		if err != nil || b.Logo != nil {
			t.Errorf("hash %q: logo %+v err %v", h, b.Logo, err)
		}
	}
	if err := s.SetSetting(ctx, "branding_logo", "image/png\nabcd1234abcd1234\nAAAA"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetBranding(ctx); b.Logo == nil {
		t.Error("a well-formed logo was dropped")
	}
}
