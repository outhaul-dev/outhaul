package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

func TestPreviewShowsUnsavedValues(t *testing.T) {
	e, tok := brandingAdmin(t)
	resp := e.postMultipart(t, tok, "/settings/branding/preview",
		map[string]string{"name": "Preview Co", "accent": "#3b82f6"},
		map[string][]byte{"logo": paddedPNG(t, 0)})
	got := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, got)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	for _, want := range []string{"Preview Co", "data:image/png;base64,", "Sign in to continue to", "app.example.com", "Nothing is saved"} {
		if !strings.Contains(got, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// The preview has no forms at all, and no theme switch (its redirect
	// target is POST-only).
	if strings.Contains(got, "<form") || strings.Contains(got, `action="/theme"`) {
		t.Errorf("preview has a form")
	}
	if n := strings.Count(got, "<button"); n != strings.Count(got, "<button type=\"button\" class=\"btn btn-primary\" disabled") || n != 2 {
		t.Errorf("want 2 disabled buttons, page has %d buttons", n)
	}
	b, err := e.store.GetBranding(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !b.IsDefault() {
		t.Fatalf("preview stored something: %+v", b)
	}
}

func TestPreviewKeepsSavedLogo(t *testing.T) {
	e, tok := brandingAdmin(t)
	resp := e.postMultipart(t, tok, "/settings/branding", nil, map[string][]byte{"logo": paddedPNG(t, 0)})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save status %d", resp.StatusCode)
	}
	resp = e.postMultipart(t, tok, "/settings/branding/preview", map[string]string{"name": "Only Name"}, nil)
	got := body(t, resp)
	if !strings.Contains(got, "/branding/logo?v=") || strings.Contains(got, "data:") {
		t.Fatalf("want the saved logo by URL, no data URI: %s", got)
	}
}

func TestPreviewRefusesWhatSaveRefuses(t *testing.T) {
	e, tok := brandingAdmin(t)
	resp := e.postMultipart(t, tok, "/settings/branding/preview", map[string]string{"accent": "#ffffff"}, nil)
	got := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(got, "light") {
		t.Fatalf("status %d: %s", resp.StatusCode, got)
	}
	if strings.Contains(got, "Sign in to continue to") {
		t.Error("cards shown beside the error")
	}
}

func TestPreviewNeedsSystemAdmin(t *testing.T) {
	e := newTestEnv(t)
	tok := e.signInAs(t, "pa", core.RoleProjectAdmin)
	resp := e.postMultipart(t, tok, "/settings/branding/preview", map[string]string{"name": "x"}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestPreviewShowsSVGLogoInline(t *testing.T) {
	e, tok := brandingAdmin(t)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`)
	resp := e.postMultipart(t, tok, "/settings/branding/preview", nil, map[string][]byte{"logo": svg})
	got := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(got, "data:image/svg&#43;xml;base64,") {
		t.Fatalf("status %d: %s", resp.StatusCode, got)
	}
}

func TestLoginKeepsThemeSwitch(t *testing.T) {
	e := newTestEnv(t)
	resp, err := http.Get(e.http.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	if got := body(t, resp); !strings.Contains(got, `action="/theme"`) {
		t.Fatal("login lost its theme switch")
	}
}
