package server

import (
	"context"
	"net/http"
	"regexp"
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
	// The theme switch posts to /theme; the preview cards themselves are inert.
	for _, m := range regexp.MustCompile(`<form[^>]*>`).FindAllString(got, -1) {
		if strings.Contains(m, "action=") && !strings.Contains(m, `action="/theme"`) {
			t.Errorf("live form in preview: %s", m)
		}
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
