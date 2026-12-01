package server

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

func paddedPNG(t *testing.T, pad int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	// Trailing bytes after IEND keep it a PNG to a sniffer.
	buf.Write(make([]byte, pad))
	return buf.Bytes()
}

// postMultipart sends what a same-origin browser sends for a file form.
func (e *testEnv) postMultipart(t *testing.T, token, path string, fields map[string]string, files map[string][]byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for k, data := range files {
		fw, err := mw.CreateFormFile(k, k+".png")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(data)
	}
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, e.http.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	resp, err := accountClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func brandingAdmin(t *testing.T) (*testEnv, string) {
	e := newTestEnv(t)
	return e, e.signInAs(t, "root", core.RoleSystemAdmin)
}

func TestSaveBranding(t *testing.T) {
	e, tok := brandingAdmin(t)
	resp := e.postMultipart(t, tok, "/settings/branding",
		map[string]string{"name": "Acme", "message": "Hello", "accent": "#3b82f6"},
		map[string][]byte{"logo": paddedPNG(t, 0), "logo_dark": paddedPNG(t, 1)})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/settings#branding" {
		t.Fatalf("status %d loc %q: %s", resp.StatusCode, resp.Header.Get("Location"), body(t, resp))
	}
	b, err := e.store.GetBranding(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Acme" || b.Message != "Hello" || b.Accent.Base != "#3b82f6" || b.Logo == nil || b.LogoDark == nil {
		t.Fatalf("stored = %+v", b)
	}
	if b.Logo.ContentType != "image/png" {
		t.Errorf("content type %q", b.Logo.ContentType)
	}
}

func TestSaveBrandingKeepsLogoWithoutUpload(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Acme"}, map[string][]byte{"logo": paddedPNG(t, 0)}).Body.Close()
	before, _ := e.store.GetBranding(context.Background())
	resp := e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Other"}, nil)
	resp.Body.Close()
	after, _ := e.store.GetBranding(context.Background())
	if after.Name != "Other" || after.Logo == nil || after.Logo.Hash != before.Logo.Hash {
		t.Fatalf("after = %+v", after)
	}
	// An empty file input (browser sends an empty part) keeps it too.
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Third"}, map[string][]byte{"logo": {}}).Body.Close()
	after, _ = e.store.GetBranding(context.Background())
	if after.Name != "Third" || after.Logo == nil {
		t.Fatalf("empty upload dropped the logo: %+v", after)
	}
}

func TestSaveBrandingRemovesLogo(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Acme"}, map[string][]byte{"logo": paddedPNG(t, 0)}).Body.Close()
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"remove_logo": "on"}, nil).Body.Close()
	b, _ := e.store.GetBranding(context.Background())
	if b.Logo != nil || b.Name != "Acme" {
		t.Fatalf("stored = %+v", b)
	}
}

func TestSaveBrandingRefuses(t *testing.T) {
	cases := []struct {
		name   string
		fields map[string]string
		files  map[string][]byte
		want   string
	}{
		{"long name", map[string]string{"name": strings.Repeat("x", 61)}, nil, "60"},
		{"light accent", map[string]string{"accent": "#ffffff"}, nil, "light"},
		{"html as png", nil, map[string][]byte{"logo": []byte("<html><script>alert(1)</script></html>")}, ""},
		{"big png", nil, map[string][]byte{"logo": nil}, "256"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, tok := brandingAdmin(t)
			if c.name == "big png" {
				c.files = map[string][]byte{"logo": paddedPNG(t, 300<<10)}
			}
			resp := e.postMultipart(t, tok, "/settings/branding", c.fields, c.files)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status %d", resp.StatusCode)
			}
			page := body(t, resp)
			if !strings.Contains(page, `class="alert alert-error"`) || !strings.Contains(page, c.want) {
				t.Errorf("error not shown (want %q)", c.want)
			}
			b, _ := e.store.GetBranding(context.Background())
			if !b.IsDefault() {
				t.Errorf("stored = %+v", b)
			}
		})
	}
}

// A refused save leaves everything as it was: nothing is half-written.
func TestSaveBrandingRefusalKeepsSavedState(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Old"}, nil).Body.Close()
	resp := e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "New", "accent": "#ffffff"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp.Body.Close()
	b, err := e.store.GetBranding(context.Background())
	if err != nil || b.Name != "Old" || b.Accent.Base != "" {
		t.Fatalf("stored = %+v, err %v", b, err)
	}
}

func TestResetBrandingRestoresDefault(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Acme Portal"}, map[string][]byte{"logo": paddedPNG(t, 0)}).Body.Close()
	if page := body(t, e.get(t, "/login")); !strings.Contains(page, "Acme Portal") {
		t.Fatalf("branded name missing from login")
	}
	resp := e.postAs(t, tok, "/settings/branding/reset", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("reset status %d", resp.StatusCode)
	}
	if page := body(t, e.get(t, "/login")); strings.Contains(page, "Acme Portal") || !strings.Contains(page, "Outhaul") {
		t.Errorf("login still branded")
	}
	if r := e.get(t, "/branding/logo"); r.StatusCode != http.StatusNotFound {
		t.Errorf("logo status %d", r.StatusCode)
	}
}

func TestBrandingRoutesNeedSystemAdmin(t *testing.T) {
	e := newTestEnv(t)
	p := seedProject(t, e, "p")
	for name, tok := range map[string]string{
		"project admin": e.signInAs(t, "pa", core.RoleProjectAdmin, p.Project.ID),
		"viewer":        e.signInAs(t, "v", core.RoleProjectViewer, p.Project.ID),
	} {
		for _, path := range []string{"/settings/branding", "/settings/branding/reset"} {
			resp := e.postMultipart(t, tok, path, map[string]string{"name": "Evil"}, nil)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s: status %d", name, path, resp.StatusCode)
			}
		}
	}
	if b, _ := e.store.GetBranding(context.Background()); !b.IsDefault() {
		t.Errorf("stored = %+v", b)
	}
}

func TestSettingsShowsBrandingPanel(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Acme Portal", "accent": "#3b82f6"}, nil).Body.Close()
	page := body(t, e.getAs(t, tok, "/settings"))
	for _, want := range []string{`id="branding"`, `enctype="multipart/form-data"`, `value="Acme Portal"`, `value="#3b82f6"`, `/settings/branding/reset`} {
		if !strings.Contains(page, want) {
			t.Errorf("settings page lacks %q", want)
		}
	}
}

// Sign-in pages read the branding from memory: a change made behind the
// server's back is not seen, while a save or reset through Settings is seen at
// once.
func TestBrandingIsCachedUntilSavedOrReset(t *testing.T) {
	e, tok := brandingAdmin(t)
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Acme"}, map[string][]byte{"logo": paddedPNG(t, 0)}).Body.Close()
	if page := body(t, e.getAs(t, "", "/login")); !strings.Contains(page, "Acme") {
		t.Fatalf("after save, login lacks the name:\n%s", page)
	}

	// Behind the server's back: the cached copy stays in use.
	if err := e.store.SaveBranding(context.Background(), core.Branding{Name: "Sneaky"}); err != nil {
		t.Fatal(err)
	}
	if page := body(t, e.getAs(t, "", "/login")); !strings.Contains(page, "Acme") || strings.Contains(page, "Sneaky") {
		t.Fatalf("login did not use the cached branding:\n%s", page)
	}
	if resp := e.getAs(t, "", "/branding/logo"); resp.StatusCode != http.StatusOK {
		t.Fatalf("cached logo = %d, want 200", resp.StatusCode)
	}

	// A reset through Settings is seen at once.
	e.postAs(t, tok, "/settings/branding/reset", nil).Body.Close()
	if page := body(t, e.getAs(t, "", "/login")); strings.Contains(page, "Acme") || strings.Contains(page, "Sneaky") {
		t.Fatalf("after reset, login still branded:\n%s", page)
	}
	if resp := e.getAs(t, "", "/branding/logo"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("logo after reset = %d, want 404", resp.StatusCode)
	}

	// So is a save.
	e.postMultipart(t, tok, "/settings/branding", map[string]string{"name": "Globex"}, nil).Body.Close()
	if page := body(t, e.getAs(t, "", "/login")); !strings.Contains(page, "Globex") {
		t.Fatalf("after second save, login lacks the name:\n%s", page)
	}
}
