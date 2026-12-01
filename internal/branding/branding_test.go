package branding

import (
	"strings"
	"testing"
)

func TestCheckName(t *testing.T) {
	got, err := CheckName("  Acme  ")
	if err != nil || got != "Acme" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := CheckName(strings.Repeat("a", 61)); err == nil {
		t.Fatal("61 runes accepted")
	}
	if _, err := CheckName(strings.Repeat("é", 60)); err != nil {
		t.Fatalf("60 runes refused: %v", err)
	}
	if got, err := CheckName("   "); err != nil || got != "" {
		t.Fatalf("empty: %q, %v", got, err)
	}
}

func TestCheckMessage(t *testing.T) {
	got, err := CheckMessage(" a\r\nb ")
	if err != nil || got != "a\nb" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := CheckMessage(strings.Repeat("a", 501)); err == nil {
		t.Fatal("501 runes accepted")
	}
	if _, err := CheckMessage(strings.Repeat("é", 500)); err != nil {
		t.Fatalf("500 runes refused: %v", err)
	}
}
