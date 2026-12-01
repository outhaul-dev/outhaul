package server

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// themeReq sends one request with no jar, the given cookie and headers.
func (e *testEnv) themeReq(t *testing.T, method, path string, form url.Values, cookie string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, e.http.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: themeCookie, Value: cookie})
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := accountClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func TestRenderWritesDataTheme(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "someone", core.RoleSystemAdmin) // /login sends to /setup until an account exists
	for _, tc := range []struct{ cookie, want string }{
		{"light", `data-theme="light"`},
		{"dark", `data-theme="dark"`},
		{"", ""},
		{"purple", ""},
	} {
		resp := e.themeReq(t, http.MethodGet, "/login", nil, tc.cookie, nil)
		b := body(t, resp)
		if tc.want == "" {
			if strings.Contains(b, "data-theme") {
				t.Errorf("cookie %q: page has data-theme", tc.cookie)
			}
		} else if !strings.Contains(b, tc.want) {
			t.Errorf("cookie %q: page lacks %s", tc.cookie, tc.want)
		}
	}
}

func TestSetThemeCookie(t *testing.T) {
	e := newTestEnv(t)
	find := func(resp *http.Response) *http.Cookie {
		for _, c := range resp.Cookies() {
			if c.Name == themeCookie {
				return c
			}
		}
		return nil
	}
	resp := e.themeReq(t, http.MethodPost, "/theme", url.Values{"theme": {"light"}}, "", nil)
	c := find(resp)
	if c == nil || c.Value != "light" || c.MaxAge <= 0 || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.HttpOnly {
		t.Errorf("light cookie = %+v", c)
	}
	resp = e.themeReq(t, http.MethodPost, "/theme", url.Values{"theme": {"system"}}, "dark", nil)
	c = find(resp)
	if c == nil || c.MaxAge >= 0 {
		t.Errorf("system cookie = %+v", c)
	}
	resp = e.themeReq(t, http.MethodPost, "/theme", url.Values{"theme": {"blue"}}, "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("blue: status %d", resp.StatusCode)
	}
}

func TestSafeBack(t *testing.T) {
	same := []string{"/apps?x=1", startPath("https://wiki.example.com/", testNonce)}
	for _, in := range same {
		if got := safeBack(in); got != in {
			t.Errorf("safeBack(%q) = %q", in, got)
		}
	}
	for _, in := range []string{"", "//evil.com/x", "/\\evil.com", "https://evil.com/", "apps", "/x\r\nSet-Cookie: a=b"} {
		if got := safeBack(in); got != "" {
			t.Errorf("safeBack(%q) = %q, want empty", in, got)
		}
	}
}

func TestThemeSwitchRedirect(t *testing.T) {
	e := newTestEnv(t)
	loc := func(form url.Values, hdr map[string]string) string {
		resp := e.themeReq(t, http.MethodPost, "/theme", form, "", hdr)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("status %d", resp.StatusCode)
		}
		return resp.Header.Get("Location")
	}
	if got := loc(url.Values{"theme": {"dark"}, "back": {"/apps"}}, nil); got != "/apps" {
		t.Errorf("back=/apps: %q", got)
	}
	if got := loc(url.Values{"theme": {"dark"}, "back": {"//evil.com"}}, map[string]string{"Referer": e.http.URL + "/projects?p=2"}); got != "/projects?p=2" {
		t.Errorf("referer: %q", got)
	}
	if got := loc(url.Values{"theme": {"dark"}}, map[string]string{"Referer": "https://evil.com/x"}); got != "/" {
		t.Errorf("foreign referer: %q", got)
	}
}

func TestThemeSwitchKeepsGateQuery(t *testing.T) {
	e := newTestEnv(t)
	p := startPath("https://wiki.example.com/", testNonce)
	resp := e.themeReq(t, http.MethodPost, "/theme", url.Values{"theme": {"light"}, "back": {p}}, "", nil)
	if got := resp.Header.Get("Location"); got != p {
		t.Errorf("Location = %q, want %q", got, p)
	}
}

// A page rendered by a POST must not send the theme switch back to that POST's
// own address: a GET there is a 405 (or a lost sign-in link).
func TestThemeBackAfterFailedGateSignIn(t *testing.T) {
	e := gateSignInEnv(t)
	passwordAccount(t, e, "nora", core.RoleNone, "supersecret")
	rd := "https://wiki.example.com/page?x=1"
	resp := newBrowser(e).post(t, "/gate/sign-in", signInForm("nora", "wrong password", rd, testNonce))
	page := body(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	want := startPath(rd, testNonce)
	back := html.UnescapeString(attrAfter(page, `name="back" value="`))
	if back != want {
		t.Fatalf("back = %q, want %q", back, want)
	}
	resp = e.themeReq(t, http.MethodPost, "/theme", url.Values{"theme": {"dark"}, "back": {back}}, "", nil)
	if got := resp.Header.Get("Location"); got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
}

func TestThemeBackAfterPostedSettingsRefusal(t *testing.T) {
	e, tok := brandingAdmin(t)
	resp := e.postMultipart(t, tok, "/settings/branding", map[string]string{"accent": "#ffffff"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if back := attrAfter(body(t, resp), `name="back" value="`); back != "/" {
		t.Errorf("back = %q, want / (not the POST's address)", back)
	}
}
