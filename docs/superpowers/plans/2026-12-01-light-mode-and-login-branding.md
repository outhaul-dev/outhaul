# Light mode and sign-in branding Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A light theme that follows the system setting with a per-browser override, and a Settings panel that brands Outhaul's sign-in pages with a logo, name, accent colour and message.

**Architecture:** Light mode is a second set of CSS custom properties chosen by `prefers-color-scheme` or by a `data-theme` attribute the server writes from an `outhaul_theme` cookie. Branding is a new pure package, `internal/branding` (validation, colour maths, logo sniffing), stored in the existing settings table through `internal/store/branding.go`, and rendered by `internal/server` on the login, gate sign-out and gate refused pages.

**Tech Stack:** Go 1.26 standard library (`net/http`, `html/template`, `encoding/xml`, `crypto/sha256`), plain CSS, no JavaScript required.

**Spec:** `docs/superpowers/specs/2026-12-01-light-mode-and-login-branding-design.md`

## Global Constraints

- Cookie name `outhaul_theme`, values `light` or `dark`; absent = System. `Path=/`, `SameSite=Lax`, `Max-Age` one year, not `HttpOnly`, `Secure` when the request is HTTPS (`r.TLS != nil` or the server's existing "is HTTPS" check, whichever the session cookie uses).
- Branded pages: `login` (admin and `/gate/start`), `gate_signout`, `gate_refused`. Never `setup`, `noaccess` or the signed-in UI.
- Display name 1–60 characters after trimming; message ≤ 500 characters; accent `#rrggbb`; logo ≤ 256 KiB (`256 << 10`), PNG, JPEG, WebP or SVG, decided by sniffing the bytes.
- Contrast: button text against accent ≥ 4.5:1; accent against card background ≥ 3:1, in both themes. Card background is `--bg-1`: dark `#101315`, light `#ffffff` (Task 2 must use `#ffffff` for light `--bg-1`).
- Settings keys all start with `branding_`. No migration. Nothing sealed.
- Logo responses: `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`, `Cache-Control: public, max-age=31536000, immutable`, the stored content type; 404 when unset.
- New routes go in `routes()` with an access level. Commit messages: `feat(scope): summary`, body says what the user sees.
- Run Go tests one package at a time (`/tmp` holds `GOCACHE` and has a quota).

## Review Focus

1. Switching theme on `/gate/start?rd=…&n=…` must return to the same URL with `rd` and `n` intact, or the visitor gets "bad link" — Task 1 test `TestThemeSwitchKeepsGateQuery`.
2. A file the browser labels `image/png` whose bytes are HTML must be refused — Task 3 test `TestCheckLogoSniffsBytes`.
3. Saving the panel without choosing a file must keep the current logo — Task 6 test `TestSaveBrandingKeepsLogoWithoutUpload`.
4. A message containing `<b>` and line breaks shows escaped, with the breaks kept — Task 5 test `TestBrandedLoginEscapesMessage`.
5. After "Reset to Outhaul" the sign-in page shows the default mark and title, and the logo URL answers 404 — Task 6 test `TestResetBrandingRestoresDefault`.

---

### Task 1: Theme cookie, `data-theme` and the switch route

**Files:**
- Create: `internal/server/theme.go`
- Modify: `internal/server/server.go` (`render`, add `Theme` and `Back`), `internal/server/routes.go`, `internal/server/templates/base.tmpl` (`<html>` tag only)
- Test: `internal/server/theme_test.go`

**Interfaces:**
- Produces: `const themeCookie = "outhaul_theme"`; `func themeFrom(r *http.Request) string` (returns `"light"`, `"dark"` or `""`); `func safeBack(back string) string` (returns a same-origin path+query or `""`); `func (s *Server) handleSetTheme(w, r)`; template data keys `Theme` (string) and `Back` (string, `r.URL.RequestURI()`) set on every render.

- [ ] **Step 1: Write the failing tests** in `theme_test.go`:
  - `TestRenderWritesDataTheme`: table over cookie values `light`→`data-theme="light"`, `dark`→`data-theme="dark"`, none and `purple`→ page contains no `data-theme`. Use `e.getAs(t, "", "/login")` with the cookie added (write a small helper `getWithCookie`).
  - `TestSetThemeCookie`: `POST /theme` `theme=light` sets `outhaul_theme=light` with `MaxAge > 0`, `SameSite=Lax`, `Path=/`; `theme=system` sets it with `MaxAge < 0`; `theme=blue` → 400.
  - `TestSafeBack`: `"/apps?x=1"`→ same; `"/gate/start?rd=https%3A%2F%2Fwiki.example.com%2F&n=abc"`→ same; `""`, `"//evil.com/x"`, `"/\\evil.com"`, `"https://evil.com/"`, `"apps"`, `"/x\r\nSet-Cookie: a=b"` → `""`.
  - `TestThemeSwitchRedirect`: `back=/apps` → 303 `Location: /apps`; `back=//evil.com` with `Referer: <e.http.URL>/projects?p=2` → `/projects?p=2`; `back` absent and `Referer: https://evil.com/x` → `/`.
  - `TestThemeSwitchKeepsGateQuery`: `back=` + `startPath("https://wiki.example.com/", testNonce)` → `Location` equals that path exactly.

- [ ] **Step 2: Run** `go test ./internal/server -run 'Theme|SafeBack'` — expect compile failure (`themeFrom`, `safeBack` undefined).

- [ ] **Step 3: Implement** `theme.go`. `safeBack` parses with `url.Parse`, requires `Scheme == "" && Host == ""`, a leading single `/`, no `\` and no control characters, and returns `u.RequestURI()`. `handleSetTheme` tries `safeBack(r.FormValue("back"))`, then the `Referer` if its scheme+host equal the request's own origin (compare against `s.publicURL` host and `r.Host`), else `/`; answers 303. Register `{"POST /theme", levelPublic, nil, s.handleSetTheme}`. In `render`, set `data["Theme"] = themeFrom(r)` and `data["Back"] = r.URL.RequestURI()`. In `base.tmpl`: `<html lang="en"{{if .Theme}} data-theme="{{.Theme}}"{{end}}>`.

- [ ] **Step 4: Run** `go test ./internal/server -run 'Theme|SafeBack'` — PASS. Then `go test ./internal/server` — PASS.

- [ ] **Step 5: Commit** `feat(ui): remember a light or dark theme choice per browser`.

### Task 2: Light palette and the switch control

**Files:**
- Modify: `internal/server/static/app.css`, `internal/server/templates/base.tmpl`
- Test: `internal/server/theme_css_test.go`

**Interfaces:**
- Consumes: `Theme`, `Back` from Task 1.
- Produces: a template `{{define "themeswitch"}}` in `base.tmpl` (a form posting to `/theme` with hidden `back` = `.Back` and three buttons `name="theme" value="system|light|dark"`, the active one marked `aria-pressed="true"`); CSS tokens `--accent-dim`, `--on-accent` (text on the accent; dark theme value = current `--text-inverse`), `--shadow-2`, `--backdrop`.

- [ ] **Step 1: Write the failing test** `TestLightThemeDefinesEveryToken`: read `static/app.css` through `staticFS`; collect every `--name:` declared in the first `:root {…}` block; assert each also appears in the block for `:root[data-theme="light"]` and in the `@media (prefers-color-scheme: light)` block. Also assert the light block sets `--bg-1: #ffffff` and `color-scheme: light`, and that `rgba(224,138,60` no longer appears outside `:root`.

- [ ] **Step 2: Run** `go test ./internal/server -run TestLightThemeDefinesEveryToken` — FAIL (no light block).

- [ ] **Step 3: Implement.** Replace the four literal colours with `--accent-dim`, `--shadow-2`, `--backdrop` tokens; `.btn-primary` and `a.btn-primary:hover` use `--on-accent`. Add the light block twice via one shared selector list:
  ```css
  :root[data-theme="light"] { color-scheme: light; /* tokens */ }
  @media (prefers-color-scheme: light) { :root:not([data-theme="dark"]) { color-scheme: light; /* same tokens */ } }
  ```
  (Plain CSS can't share one block across a media query and a non-media selector, so the token list is written twice; the test keeps them in step.) Light accent must give ≥ 4.5:1 for `--accent-text` and `--link` on `#ffffff`. Add `{{template "themeswitch" .}}` in the sidebar footer above Account, and in the `HideChrome` branch in a fixed top-right `.theme-corner` wrapper.

- [ ] **Step 4: Run** `go test ./internal/server -run TestLightTheme` — PASS; `go test ./internal/server` — PASS. Run `sh deploy/dev/run.sh`, open the overview, an app, a deployment log, settings and the sign-in page in both themes with the OS set to each, and check badges, inputs, switches, dialogs and the brand mark.

- [ ] **Step 5: Commit** `feat(ui): add a light theme that follows the system setting`.

### Task 3: `internal/branding` — fields, colours and logos

**Files:**
- Create: `internal/core/branding.go` (the three data types only), `internal/branding/branding.go`, `internal/branding/colour.go`, `internal/branding/logo.go`
- Test: `internal/branding/branding_test.go`, `colour_test.go`, `logo_test.go`

**Interfaces:**
- Produces:
  ```go
  // in internal/core (store depends only on core, so the stored types live there)
  type BrandLogo struct { ContentType string; Data []byte; Hash string } // Hash: first 16 hex of SHA-256
  type BrandAccent struct { Base, Hover, Active, Text, OnAccent string } // all "#rrggbb"; zero value = default
  type Branding struct { Name, Message string; Accent BrandAccent; Logo, LogoDark *BrandLogo }
  func (b Branding) IsDefault() bool
  // in internal/branding
  const MaxLogoBytes = 256 << 10
  const DarkCard, LightCard = "#101315", "#ffffff"
  func CheckName(s string) (string, error)    // trims; "" allowed (default); >60 runes → error
  func CheckMessage(s string) (string, error) // trims; normalises \r\n to \n; >500 runes → error
  func DeriveAccent(hex string) (core.BrandAccent, error) // "" → zero Accent, nil
  type ContrastError struct{ Theme string }   // "light" or "dark"; Error() names it
  func CheckLogo(data []byte) (*core.BrandLogo, error)
  ```

- [ ] **Step 1: Write the failing tests.**
  - `TestCheckName`: `"  Acme  "`→`"Acme"`; 61 runes → error; 60 runes of `é` → ok.
  - `TestCheckMessage`: `"a\r\nb"`→`"a\nb"`; 501 runes → error.
  - `TestDeriveAccent`: `"#1A73E8"` → `Base "#1a73e8"`, `OnAccent "#ffffff"`, `Hover` and `Active` differ from `Base` and are valid `#rrggbb`; `"#ffffff"` → `*ContrastError{Theme: "light"}`; `"#111111"` → `*ContrastError{Theme: "dark"}`; `"blue"`, `"#12345"`, `"#gggggg"` → non-contrast error; `""` → zero, nil.
  - `TestCheckLogoSniffsBytes`: a real 1×1 PNG (encode with `image/png`) → `ContentType "image/png"`; JPEG likewise; `[]byte("<html><body>hi")` → error; `MaxLogoBytes+1` bytes of PNG header padding → error.
  - `TestCheckLogoSVG`: `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>` → `"image/svg+xml"`; each refused: `<script>`, `<circle onload="x"/>`, `<foreignObject>`, `<style>@import url(x)</style>`, `<style>a{fill:url(http://x)}</style>`, `<use href="http://x/a.svg#a"/>`, `<use xlink:href="data:…"/>`; `<use href="#a"/>` accepted; root `<html>` → refused; malformed XML → refused.

- [ ] **Step 2: Run** `go test ./internal/branding` — compile failure.

- [ ] **Step 3: Implement.** Contrast is the WCAG relative-luminance ratio. `OnAccent` is whichever of `#000000`/`#ffffff` contrasts more with `Base`; refuse if that is < 4.5, then check `Base` against `LightCard` and `DarkCard` (≥ 3), light first. `Hover` = mix 10% with white; `Active` = mix 12% with black; `Text` = `Base` (the spec's scoped `--accent-text`). WebP via `http.DetectContentType` (`image/webp`). SVG: walk tokens with `xml.Decoder`; first `StartElement` must be local name `svg`; refuse elements `script`, `foreignObject`, refuse attributes whose local name starts with `on`, refuse `href` (any namespace) not starting with `#`, refuse `<style>` char data containing `@import` or `url(`.

- [ ] **Step 4: Run** `go test ./internal/branding` — PASS.

- [ ] **Step 5: Commit** `feat(branding): validate sign-in branding fields and logos`.

### Task 4: Store branding in settings

**Files:**
- Create: `internal/store/branding.go`
- Modify: `internal/store/settings.go` (add `DeleteSetting`)
- Test: `internal/store/branding_test.go`

**Interfaces:**
- Consumes: `core.Branding`, `core.BrandLogo`, `core.BrandAccent` (Task 3). Do not import `internal/branding` from the store: it depends only on `internal/core`.
- Produces:
  ```go
  func (s *Store) DeleteSetting(ctx context.Context, key string) error
  func (s *Store) GetBranding(ctx context.Context) (core.Branding, error)
  func (s *Store) SaveBranding(ctx context.Context, b core.Branding) error // one tx; empty field deletes its key
  func (s *Store) ClearBranding(ctx context.Context) error                    // deletes every key LIKE 'branding\_%' ESCAPE '\'
  ```
  Keys: `branding_name`, `branding_message`, `branding_accent` (JSON of `Accent`), `branding_logo`, `branding_logo_dark` (each `contentType + "\n" + hash + "\n" + base64(data)`).

- [ ] **Step 1: Write the failing tests:** `TestBrandingRoundTrip` (save all fields incl. both logos, read back equal); `TestSaveBrandingEmptyDeletes` (save name, then save with name "" → `GetSetting("branding_name")` ok=false); `TestClearBrandingLeavesOtherSettings` (set `ssh_addr` and branding; clear; `ssh_addr` still there, `GetBranding().IsDefault()`); `TestGetBrandingIgnoresCorruptLogo` (raw `SetSetting("branding_logo", "junk")` → `Logo == nil`, no error, so a bad row never breaks sign-in).

- [ ] **Step 2: Run** `go test ./internal/store -run Branding` — compile failure.

- [ ] **Step 3: Implement** in `branding.go` using `s.db.BeginTx`.

- [ ] **Step 4: Run** `go test ./internal/store` — PASS.

- [ ] **Step 5: Commit** `feat(store): keep sign-in branding in settings`.

### Task 5: Serve logos and render branded sign-in pages

**Files:**
- Create: `internal/server/branding.go`, `internal/server/templates/authhead.tmpl` (`{{define "authhead"}}`: the mark or logo(s), the title, and the message; add it to the shared-partials list in `parseTemplates` in `server.go`)
- Modify: `internal/server/routes.go`, `auth.go` (login data), `gate_signin.go` (gate login, sign-out and refused data), `templates/login.tmpl`, `templates/gate_signout.tmpl`, `templates/gate_refused.tmpl`, `templates/base.tmpl` (title suffix), `static/app.css` (`.brand-logo`, `.authmsg`, dark/light logo visibility)
- Test: `internal/server/branding_test.go`

**Interfaces:**
- Consumes: `store.GetBranding` (Task 4), `themeFrom` (Task 1).
- Produces:
  ```go
  type brandView struct {
      Name, Message, LogoAlt string
      Style                  template.CSS  // "--accent:#…;--accent-hover:…;--accent-active:…;--accent-text:…;--on-accent:…" or ""
      LogoURL, LogoDarkURL   template.URL  // "" when unset; LogoDarkURL "" means use LogoURL in both themes
  }
  func newBrandView(b core.Branding, logoURL func(*core.BrandLogo, string) template.URL) brandView
  func (s *Server) brandFor(ctx context.Context) brandView // logs and returns the default on a store error
  func (s *Server) handleBrandingLogo(w, r)                 // GET /branding/logo and /branding/logo-dark
  ```
  Template data key `Brand` (`brandView`) on the three pages. `base.tmpl` title becomes `… · {{if and .Brand .Brand.Name}}{{.Brand.Name}}{{else}}Outhaul{{end}}`.

- [ ] **Step 1: Write the failing tests:**
  - `TestBrandingLogoRoute`: unset → 404 for both paths; after `SaveBranding` with a PNG → 200, body equals bytes, the four headers from Global Constraints exactly; a signed-out request works.
  - `TestBrandedLoginShowsBrand`: save name `Acme`, message, accent `#1a73e8`, logo; `GET /login` shows `Acme`, `/branding/logo?v=<hash>`, `alt="Acme"`, `--accent:#1a73e8`, the message, and not `out<span class="haul">haul</span>`; `<title>` ends `· Acme`.
  - `TestBrandedGatePages`: with `seedGateRows`, the `/gate/start` page, `GET /gate/sign-out` and a refused page all show `Acme`.
  - `TestBrandedLoginEscapesMessage`: message `"<b>hi</b>\nthere"` → page has `&lt;b&gt;hi&lt;/b&gt;` and no `<b>hi`; the message element has `white-space: pre-line` styling (class `authmsg`).
  - `TestUnbrandedLoginUnchanged`: default settings → page has the brand mark SVG and `out<span class="haul">haul</span>`, no `authmsg`, no `style="--accent`.
  - `TestDarkLogoFallsBack`: only `Logo` set → one `<img>`; both set → two `<img>` with classes `logo-light` and `logo-dark`.

- [ ] **Step 2: Run** `go test ./internal/server -run 'Branding|Branded|Unbranded|DarkLogo'` — compile failure.

- [ ] **Step 3: Implement.** Register `{"GET /branding/logo", levelPublic, nil, s.handleBrandingLogo}` and `/branding/logo-dark`. In the templates, wrap the card in `<div class="authcard"{{with .Brand.Style}} style="{{.}}"{{end}}>`; show `<img>`s in `.authmark` when set, else the mark; show `Name` as plain text in `.authtitle` when set, else the two-tone word; `<p class="authmsg">{{.Brand.Message}}</p>` after the subtitle. CSS: `.logo-dark` hidden by default and shown in dark (`:root[data-theme="dark"]`, and `@media (prefers-color-scheme: dark) :root:not([data-theme="light"])`), `.logo-light` the reverse; logo `max-height: 64px; max-width: 220px`.

- [ ] **Step 4: Run** `go test ./internal/server` — PASS.

- [ ] **Step 5: Commit** `feat(branding): show the company's logo, name and colour on sign-in pages`.

### Task 6: Settings panel, save and reset

**Files:**
- Modify: `internal/server/branding.go`, `routes.go`, `settings.go` (panel data), `templates/settings.tmpl` (new `<section class="panel" id="branding">` after SSO)
- Test: `internal/server/branding_settings_test.go`

**Interfaces:**
- Consumes: Tasks 3–5.
- Produces:
  ```go
  func (s *Server) brandingFromForm(r *http.Request, current core.Branding) (core.Branding, error) // parses multipart (r.ParseMultipartForm(maxRequestBody)), merges over current
  func (s *Server) handleSaveBranding(w, r)  // POST /settings/branding, levelSystemAdmin
  func (s *Server) handleResetBranding(w, r) // POST /settings/branding/reset, levelSystemAdmin
  ```
  Form fields: `name`, `message`, `accent`, `logo` (file), `logo_dark` (file), `remove_logo`, `remove_logo_dark` (checkboxes). A validation error re-renders Settings with status 400 and the error in the panel (`renderSettingsWith(..., map[string]any{"BrandingError": msg})`), the typed values kept. Success → 303 `/settings#branding`.

- [ ] **Step 1: Write the failing tests** (write a `postMultipart(t, token, path, fields, files)` helper):
  - `TestSaveBranding`: system admin posts all fields + PNG → 303; `GetBranding` matches.
  - `TestSaveBrandingKeepsLogoWithoutUpload`: save logo; post again with only `name` → logo unchanged.
  - `TestSaveBrandingRemovesLogo`: `remove_logo=on` → `Logo == nil`.
  - `TestSaveBrandingRefuses`: each of 61-rune name, `#ffffff` accent (body says "light"), HTML-as-PNG, 300 KiB PNG → 400, error shown, stored branding unchanged.
  - `TestResetBrandingRestoresDefault`: save, reset → `GET /login` shows the default title, `/branding/logo` → 404.
  - `TestBrandingRoutesNeedSystemAdmin`: project admin and viewer get 403 (or the guard's usual refusal) on both POSTs; nothing stored.
  - `TestSettingsShowsBrandingPanel`: `GET /settings` contains `id="branding"`, `enctype="multipart/form-data"`, current name pre-filled.

- [ ] **Step 2: Run** `go test ./internal/server -run 'Branding'` — FAIL.

- [ ] **Step 3: Implement** handlers and the panel (fields, current logo thumbnails via the logo URLs, Remove checkboxes, Save, Preview — wired in Task 7 — and Reset as its own small form posting to `/settings/branding/reset`).

- [ ] **Step 4: Run** `go test ./internal/server` — PASS.

- [ ] **Step 5: Commit** `feat(settings): let a system admin brand the sign-in page`.

### Task 7: Preview before saving

**Files:**
- Modify: `internal/server/branding.go`, `routes.go`, `templates/settings.tmpl` (Preview button: `formaction="/settings/branding/preview" formtarget="_blank"`)
- Create: `internal/server/templates/branding_preview.tmpl` (add `"branding_preview"` to `pages` in `server.go`)
- Test: `internal/server/branding_preview_test.go`

**Interfaces:**
- Consumes: `brandingFromForm`, `newBrandView` (Tasks 5–6).
- Produces: `func (s *Server) handlePreviewBranding(w, r)` — `POST /settings/branding/preview`, `levelSystemAdmin`; renders `branding_preview` with `HideChrome: true`, `Brand` built with a `logoURL` func that returns a `data:` URI for a logo not yet stored (`Hash` differs from the stored one) and the normal URL otherwise; `Error` instead of the cards on a validation failure (status 400).

- [ ] **Step 1: Write the failing tests:**
  - `TestPreviewShowsUnsavedValues`: post name `Preview Co`, accent, PNG → 200; page has `Preview Co`, `data:image/png;base64,`, `Sign in to continue to`, `app.example.com`, a "nothing is saved" notice, no `<form` with an `action`; afterwards `GetBranding().IsDefault()` is true.
  - `TestPreviewKeepsSavedLogo`: save logo, preview with only a name → `/branding/logo?v=` in page, no `data:`.
  - `TestPreviewRefusesWhatSaveRefuses`: `#ffffff` → 400 with the light-theme error.
  - `TestPreviewNeedsSystemAdmin`: project admin refused.

- [ ] **Step 2: Run** `go test ./internal/server -run Preview` — FAIL.

- [ ] **Step 3: Implement.** The preview template shows a banner, then the admin sign-in card and the protected-app card with `GateHost` `app.example.com`, each reusing `{{template "authhead"}}` from Task 5, with inputs and buttons `disabled`. `data:` URIs are built only from bytes that passed `branding.CheckLogo`, and passed as `template.URL`.

- [ ] **Step 4: Run** `go test ./internal/server` — PASS. Then `go vet ./...` and `go test -race -timeout 30m ./internal/server ./internal/branding ./internal/store` — PASS.

- [ ] **Step 5: Commit** `feat(settings): preview sign-in branding before saving it`.

### Task 8: Docs and final check

**Files:**
- Create: `docs/BRANDING.md`
- Modify: `README.md` (one line under features), `AGENTS.md` ("Decisions to keep": one bullet each for themes and branding)

- [ ] **Step 1: Write** `docs/BRANDING.md`: what can be branded and where it shows, the limits, the contrast rule and its error, SVG rules, preview, reset, that branding travels with a state backup; and a section on the theme switch (per browser, cookie, System default).
- [ ] **Step 2: Run** `go build ./... && go vet ./... && go test ./...` (package by package if `/tmp` fills) — all PASS. Manually in `deploy/dev/run.sh`: brand with a PNG and a dark SVG, preview, save, check both themes on `/login` and a protected app's sign-in, reset.
- [ ] **Step 3: Commit** `docs: describe sign-in branding and the theme switch`.
