package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

func testLogo(hash string) *core.BrandLogo {
	return &core.BrandLogo{ContentType: "image/png", Data: tinyPNG, Hash: hash}
}

func acmeBranding() core.Branding {
	return core.Branding{
		Name: "Acme", Message: "Staff only.",
		Accent: core.BrandAccent{Base: "#1a73e8", Hover: "#1765cc", Active: "#155bb5", Text: "#1a73e8", OnAccent: "#ffffff"},
		Logo:   testLogo("abcd1234abcd1234"),
	}
}

// saveBranding stores b and drops the server's cached copy, as a save through
// Settings does.
func saveBranding(t *testing.T, e *testEnv, b core.Branding) {
	t.Helper()
	if err := e.store.SaveBranding(context.Background(), b); err != nil {
		t.Fatalf("SaveBranding: %v", err)
	}
	e.srv.forgetBranding()
}

func TestBrandingLogoRoute(t *testing.T) {
	e := newTestEnv(t)
	for _, p := range []string{"/branding/logo", "/branding/logo-dark"} {
		resp := e.themeReq(t, http.MethodGet, p, nil, "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s unset: status %d, want 404", p, resp.StatusCode)
		}
		resp.Body.Close()
	}
	b := acmeBranding()
	b.LogoDark = testLogo("dddd1234dddd1234")
	saveBranding(t, e, b)
	for _, p := range []string{"/branding/logo", "/branding/logo-dark"} {
		hash := "abcd1234abcd1234"
		if p == "/branding/logo-dark" {
			hash = "dddd1234dddd1234"
		}
		resp := e.themeReq(t, http.MethodGet, p+"?v="+hash, nil, "", nil) // no session
		got := body(t, resp)
		if resp.StatusCode != http.StatusOK || !bytes.Equal([]byte(got), tinyPNG) {
			t.Fatalf("%s: status %d, body %d bytes", p, resp.StatusCode, len(got))
		}
		for k, v := range map[string]string{
			"Content-Type":            "image/png",
			"X-Content-Type-Options":  "nosniff",
			"Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; sandbox",
			"Cache-Control":           "public, max-age=31536000, immutable",
		} {
			if resp.Header.Get(k) != v {
				t.Errorf("%s: %s = %q, want %q", p, k, resp.Header.Get(k), v)
			}
		}
	}
}

func TestBrandedLoginShowsBrand(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "root", core.RoleSystemAdmin)
	saveBranding(t, e, acmeBranding())
	b := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	for _, want := range []string{"Acme", "/branding/logo?v=abcd1234abcd1234", `alt="Acme"`, "--accent:#1a73e8", "Staff only."} {
		if !strings.Contains(b, want) {
			t.Errorf("login lacks %q", want)
		}
	}
	if strings.Contains(b, `out<span class="haul">haul</span>`) {
		t.Error("login still shows the Outhaul title")
	}
	if m := regexp.MustCompile(`<title>([^<]*)</title>`).FindStringSubmatch(b); m == nil || !strings.HasSuffix(m[1], "· Acme") {
		t.Errorf("title = %v, want suffix · Acme", m)
	}
}

func TestBrandedGatePages(t *testing.T) {
	e := ssoLoginEnv(t, fakeIdentity("sub", "a@example.com"))
	seedGateRows(t, e)
	saveBranding(t, e, acmeBranding())
	br := newBrowser(e)
	for name, path := range map[string]string{
		"start":    startPath("https://"+gateWikiHost+"/", testNonce),
		"sign-out": "/gate/sign-out",
		"refused":  startPath("https://"+gateWikiHost+"//page", testNonce),
	} {
		resp := br.get(t, path)
		b := body(t, resp)
		if !strings.Contains(b, "Acme") || !strings.Contains(b, "/branding/logo?v=") {
			t.Errorf("%s (%d) is not branded:\n%s", name, resp.StatusCode, b)
		}
		if name == "refused" && !strings.Contains(b, oddPathCopy) {
			t.Errorf("refused page isn't the refused page")
		}
	}
}

func TestBrandedLoginEscapesMessage(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "root", core.RoleSystemAdmin)
	b := acmeBranding()
	b.Message = "<b>hi</b>\nthere"
	saveBranding(t, e, b)
	page := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	if !strings.Contains(page, "&lt;b&gt;hi&lt;/b&gt;\nthere") || strings.Contains(page, "<b>hi") {
		t.Errorf("message not escaped with its line break kept:\n%s", page)
	}
	if !strings.Contains(page, `class="authmsg"`) {
		t.Error("message lacks the authmsg class")
	}
	css, err := staticFS.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\.authmsg[^}]*white-space:\s*pre-line`).Match(css) {
		t.Error("authmsg is not styled white-space: pre-line")
	}
}

func TestUnbrandedLoginUnchanged(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "root", core.RoleSystemAdmin)
	page := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	for _, want := range []string{`out<span class="haul">haul</span>`, `class="brand-mark"`} {
		if !strings.Contains(page, want) {
			t.Errorf("default login lacks %q", want)
		}
	}
	for _, bad := range []string{"authmsg", `style="--accent`, "<img"} {
		if strings.Contains(page, bad) {
			t.Errorf("default login has %q", bad)
		}
	}
	if !strings.Contains(page, "<title>Sign in · Outhaul</title>") {
		t.Error("default title changed")
	}
}

func TestDarkLogoFallsBack(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "root", core.RoleSystemAdmin)
	b := acmeBranding()
	saveBranding(t, e, b)
	page := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	if n := strings.Count(page, "<img"); n != 1 {
		t.Errorf("one logo: %d <img>, want 1", n)
	}
	b.LogoDark = testLogo("dddd1234dddd1234")
	saveBranding(t, e, b)
	page = body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	if strings.Count(page, "<img") != 2 || !strings.Contains(page, "logo-light") || !strings.Contains(page, "logo-dark") ||
		!strings.Contains(page, "/branding/logo-dark?v=dddd1234dddd1234") {
		t.Errorf("two logos not rendered:\n%s", page)
	}
}

func TestNewBrandViewDataURI(t *testing.T) {
	v := newBrandView(core.Branding{Logo: testLogo("h")}, func(*core.BrandLogo, string) template.URL {
		return "data:image/png;base64,AAAA"
	})
	if v.LogoURL != "data:image/png;base64,AAAA" || v.LogoAlt != "Logo" {
		t.Errorf("view = %+v", v)
	}
}

func plainLogoURL(l *core.BrandLogo, route string) template.URL { return storedLogoURL(l, route) }

func TestNewBrandViewAccentStyle(t *testing.T) {
	v := newBrandView(acmeBranding(), plainLogoURL)
	if !strings.Contains(string(v.Style), "--accent-dim:rgba(26,115,232,0.35)") {
		t.Errorf("no branded focus ring: %q", v.Style)
	}
}

func TestNewBrandViewDropsUnsafeAccent(t *testing.T) {
	for _, field := range []string{"Base", "Hover", "Active", "Text", "OnAccent"} {
		b := acmeBranding()
		bad := "red;background:url(//evil)"
		switch field {
		case "Base":
			b.Accent.Base = bad
		case "Hover":
			b.Accent.Hover = bad
		case "Active":
			b.Accent.Active = bad
		case "Text":
			b.Accent.Text = bad
		case "OnAccent":
			b.Accent.OnAccent = "#FFFFFF"
		}
		if v := newBrandView(b, plainLogoURL); v.Style != "" {
			t.Errorf("%s: style = %q, want none", field, v.Style)
		}
	}
}

func TestBrandingLogoCacheOnlyForCurrentHash(t *testing.T) {
	e := newTestEnv(t)
	saveBranding(t, e, acmeBranding())
	for q, want := range map[string]string{
		"?v=abcd1234abcd1234": "public, max-age=31536000, immutable",
		"?v=old":              "no-cache",
		"":                    "no-cache",
	} {
		resp := e.themeReq(t, http.MethodGet, "/branding/logo"+q, nil, "", nil)
		resp.Body.Close()
		if got := resp.Header.Get("Cache-Control"); got != want {
			t.Errorf("%q: Cache-Control = %q, want %q", q, got, want)
		}
	}
}
