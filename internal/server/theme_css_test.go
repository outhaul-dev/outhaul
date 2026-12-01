package server

import (
	"github.com/outhaul-dev/outhaul/internal/core"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// cssBlock returns the body of the first block whose selector starts at the
// first occurrence of open (the text up to and including its "{").
func cssBlock(t *testing.T, css, open string) string {
	t.Helper()
	i := strings.Index(css, open)
	if i < 0 {
		t.Fatalf("app.css has no %q block", open)
	}
	start := i + len(open)
	depth := 1
	for j := start; j < len(css); j++ {
		switch css[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[start:j]
			}
		}
	}
	t.Fatalf("unterminated %q block", open)
	return ""
}

func TestLightThemeDefinesEveryToken(t *testing.T) {
	b, err := staticFS.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	dark := cssBlock(t, css, ":root {")
	names := regexp.MustCompile(`(--[a-z0-9-]+)\s*:`).FindAllStringSubmatch(dark, -1)
	if len(names) < 30 {
		t.Fatalf("found only %d tokens in :root", len(names))
	}
	explicit := cssBlock(t, css, `:root[data-theme="light"] {`)
	auto := cssBlock(t, css, `@media (prefers-color-scheme: light) {`)
	for name, block := range map[string]string{"data-theme=light": explicit, "prefers-color-scheme: light": auto} {
		if strings.TrimSpace(block) == "" {
			t.Fatalf("light block (%s) is empty", name)
		}
		for _, m := range names {
			if !regexp.MustCompile(regexp.QuoteMeta(m[1]) + `\s*:`).MatchString(block) {
				t.Errorf("light block (%s) does not define %s", name, m[1])
			}
		}
		if !strings.Contains(block, "--bg-1: #ffffff") {
			t.Errorf("light block (%s) must set --bg-1: #ffffff", name)
		}
		if !strings.Contains(block, "color-scheme: light") {
			t.Errorf("light block (%s) must set color-scheme: light", name)
		}
	}
	if !strings.Contains(auto, `:root:not([data-theme="dark"])`) {
		t.Error("the media block must yield to an explicit dark choice")
	}
	inner := cssBlock(t, auto, `:root:not([data-theme="dark"]) {`)
	if strings.TrimSpace(inner) == "" {
		t.Fatal("the light block inside the media query is empty")
	}
	if strings.Join(strings.Fields(explicit), " ") != strings.Join(strings.Fields(inner), " ") {
		t.Error("the two light blocks have drifted apart; keep their bodies identical")
	}
	outside := strings.Replace(css, dark, "", 1)
	if strings.Contains(outside, "rgba(224,138,60") {
		t.Error("the accent colour as a literal rgba is left outside :root; use --accent-dim")
	}
}

func TestThemeSwitchMarkup(t *testing.T) {
	e := newTestEnv(t)
	e.signInAs(t, "someone", core.RoleSystemAdmin)
	// The sign-in page hides the chrome; the switch is in the corner.
	login := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "dark", nil))
	for _, want := range []string{`class="theme-corner"`, `action="/theme"`, `name="back" value="/login"`,
		`value="system" aria-pressed="false"`, `value="light" aria-pressed="false"`, `value="dark" aria-pressed="true"`} {
		if !strings.Contains(login, want) {
			t.Errorf("/login lacks %s", want)
		}
	}
	// With no cookie, System is the pressed one.
	plain := body(t, e.themeReq(t, http.MethodGet, "/login", nil, "", nil))
	if !strings.Contains(plain, `value="system" aria-pressed="true"`) {
		t.Error("System should be pressed with no cookie")
	}
}

func TestThemeSwitchInSidebar(t *testing.T) {
	e := newTestEnv(t)
	tok := e.signInAs(t, "someone", core.RoleSystemAdmin)
	b := body(t, e.getAs(t, tok, "/account"))
	sw := strings.Index(b, `class="themeswitch"`)
	acct := strings.Index(b, `href="/account"`)
	if sw < 0 || strings.Contains(b, "theme-corner") {
		t.Fatalf("sidebar switch missing (at %d) or corner used", sw)
	}
	foot := strings.Index(b, `class="sidebar-foot"`)
	if !(foot < sw && sw < strings.LastIndex(b[:strings.Index(b, "Sign out")], `href="/account"`)) {
		t.Errorf("switch should sit in the footer above Account (foot %d, switch %d, account %d)", foot, sw, acct)
	}
}
