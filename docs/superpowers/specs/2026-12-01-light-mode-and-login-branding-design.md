# Light mode and sign-in branding — design

Date: 2026-12-01. Status: draft for approval.

Two independent features that touch the same pages. They can ship in either
order; light mode goes first because branding's colour check uses both themes.

## Intent

1. **Light mode.** Outhaul's UI is dark only. People who work in a light
   desktop want it to match. The default follows the browser/OS setting, and
   anyone can override it.
2. **Sign-in branding.** A company running Outhaul wants the pages its staff
   see before they are signed in to look like its own, so the sign-in screen
   in front of a protected app reads as "Acme", not as an unfamiliar product.

## Goals

- A complete light theme for every page, not just the sign-in page.
- Three-way choice: System (default), Light, Dark. No flash of the wrong
  theme on load, including on the sign-in page before anyone is signed in.
- A system admin can set, on Settings, a logo, a display name, an accent
  colour and a short message for the sign-in pages, preview them before
  saving, and reset to Outhaul's defaults.

## Non-goals

- Branding the signed-in admin UI (sidebar, pages). Only the sign-in pages.
- Free-form custom CSS or HTML.
- Branding from environment variables or files on disk (possible later, on
  top of this, like `OUTHAUL_SSO_*`).
- Per-account theme stored in the database.
- Branding the first-run `/setup` page (it is seen once, by the installer).

## Anti-goals

- A brand colour that makes the sign-in button unreadable in either theme.
- An uploaded logo that can run script on Outhaul's origin.
- Anything that lets the page an unauthenticated visitor sees leak which
  apps exist, or anything else beyond what it shows today.

## Approaches considered

Light mode:
- **A. Cookie + server-rendered `data-theme` (chosen).** No flash, works
  signed out, no migration. Choice is per browser.
- B. Per-account column. Follows a person across browsers, but the sign-in
  page can't know it and it needs a migration.
- C. `localStorage` + blocking head script. Same outcome as A with more
  moving parts.

Branding:
- **A. A fixed set of fields on Settings (chosen).** Logo (with optional
  dark-mode variant), display name, accent colour, message. Safe to keep
  working across releases.
- B. A plus a custom CSS box. Any change to Outhaul's markup could break a
  company's page; hard to support.
- C. Environment/files only. Suits scripted installs, but nobody can change
  it from the UI.

## Design: light mode

**Tokens.** `internal/server/static/app.css` already draws almost every colour
from the `:root` custom properties. Add a light set of the same tokens
(backgrounds, borders, text, accent, link, danger, and all seven `state-*`
triples) and the four literal colours outside `:root` become tokens. The
light accent is a darker orange than the dark theme's so that it has
sufficient contrast with white (WCAG AA 4.5:1 for `--accent-text` and links on
`--bg-1`; 3:1 for the button background against its text).

**Selection.**
```css
:root { color-scheme: dark; /* dark tokens */ }
@media (prefers-color-scheme: light) {
  :root:not([data-theme="dark"]) { color-scheme: light; /* light tokens */ }
}
:root[data-theme="light"] { color-scheme: light; /* light tokens */ }
```
The light block is written once; the builder may avoid duplicating it (for
example with a shared selector list), but must not depend on a preprocessor.

**Choice.** A cookie `outhaul_theme` with value `light` or `dark`; absent
means System. `render` reads it (any other value is ignored) and passes
`Theme` to `base.tmpl`, which writes `<html lang="en" data-theme="{{.Theme}}">`
only when it is set. Cookie: `Path=/`, `SameSite=Lax`, one year, not
`HttpOnly` (harmless, and lets the switch update without a reload if the
builder wants), `Secure` when the request is HTTPS.

**Switch.** A route `POST /theme` (level public, covered by the existing
cross-origin protection) takes `theme=system|light|dark`, sets or clears the
cookie and redirects back. The form carries a hidden `back` field with the
page's own path and query (so `/gate/start?rd=…&n=…` and `/setup?token=…`
survive); it is used only when it starts with one `/`, not `//` or `/\`,
and has no scheme or host. Otherwise the `Referer`'s path and query when its
origin is ours, else `/`. *(Builder check: keeping the query is needed, or the
gate sign-in page breaks.)* In the sidebar footer, a small
three-option control above Account. On the `HideChrome` pages (sign-in,
gate pages, no-access, setup) a compact version in the corner of the page.
It works without JavaScript (a form per option or one form with three
buttons).

**Brand mark.** The SVG already uses `var(--text-primary)` and
`var(--accent)`, so it follows the theme.

**Favicon** stays as it is.

## Design: sign-in branding

**Which pages.** `login` (both the admin sign-in and the protected-route
sign-in at `/gate/sign-in`, which is served on Outhaul's public URL, not
the app's host), `gate_signout` and `gate_refused`. Not `setup` or
`noaccess`.

**Fields** (all optional; an empty field means Outhaul's default):

| Field | Rule | Replaces |
|-------|------|----------|
| Display name | 1–60 chars, plain text, trimmed | the "outhaul" title; also the `<title>` suffix on these pages |
| Logo | PNG, JPEG, WebP or SVG, ≤ 256 KiB | the brand mark |
| Logo for dark mode | same | the logo, when the dark theme is active |
| Accent colour | `#rrggbb` | `--accent` and its hover/active/focus shades on these pages |
| Message | ≤ 500 chars, plain text, line breaks kept | nothing; shown under the subtitle |

When both a logo and a display name are set, both show: the logo in place
of the mark, the name in place of the title. When a logo is set but no dark-mode logo is, the one logo is used in both
themes. When a display name is set the "out**haul**" two-tone styling is
dropped and the name is shown plainly. The subtitle ("Sign in to continue to
**host**") and every form stay as they are.

**Accent colour check.** On save the server derives hover/active shades
and the text colour on the button (black or white, whichever contrasts
more), and refuses a colour whose button text contrast is under 4.5:1 or
whose contrast against the card background is under 3:1 in *either* theme.
The error says which theme fails. One brand accent is used in both themes.
The button's text colour needs its own token (today `.btn-primary` uses the
shared `--text-inverse`), and the page also gets a scoped `--accent-text`.
These derived values are computed on save
and stored, so rendering does no colour maths.

**Storage.** In the existing settings table (`GetSetting`/`SetSetting`), keys
under `branding_`: `branding_name`, `branding_message`, `branding_accent`
(plus derived shades), `branding_logo`, `branding_logo_dark`. A logo is
stored as its content type and bytes (base64) and a short content hash. No
migration. Nothing is sealed (none of it is secret). It travels with a state
backup like any other setting.

**Serving logos.** `GET /branding/logo` and `GET /branding/logo-dark`, level
public, answer 404 when unset. The page links them with `?v=<hash>` so they
can be cached for a long time (`Cache-Control: public, max-age=31536000,
immutable`). Every response carries `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline';
sandbox`, and the content type that was stored. An SVG shown through
`<img>` can't run script, and the CSP makes opening its URL directly safe
too.

**Validating uploads.** The content type is decided by sniffing the bytes,
not the browser's claim: PNG, JPEG and WebP by `http.DetectContentType`;
SVG when the bytes parse as XML whose root element is `svg`. Anything else
is refused. An SVG containing `<script>`, `<foreignObject>`, `on*`
attributes, a `<style>` with `@import` or `url()`, or an `href`/`xlink:href`
that isn't a `#fragment` is refused, as a second guard behind the CSP. The upload goes through
the existing 1 MiB request cap (over that, the existing plain 413); the
256 KiB limit below it is a form error. The form is `multipart/form-data`.

**Rendering.** A helper reads the branding settings once per render of these
pages (one query; the builder may cache in memory and drop the cache on save).
The pages get `Brand` with name, message, logo URLs and accent values. The
accent goes in a `style` attribute on the auth card's wrapper as custom
properties (`--accent: #…; --accent-hover: …`), values Outhaul itself
produced, never the raw input. The logo is an `<img>` with `alt` set to the
display name (or "Logo"); with both logos set, a `<picture>` is not
enough because the theme can be overridden by the cookie, so render both
`<img>`s and let CSS show the one for the active theme.

**Settings panel.** A "Sign-in page" panel on `/settings` (system admin
only): the fields, the current logo(s) each with a "Remove" checkbox, and
three buttons: "Save", "Preview" and "Reset to Outhaul". Routes, all
`levelSystemAdmin`: `POST /settings/branding` (save),
`POST /settings/branding/preview` and `POST /settings/branding/reset` (clears
every `branding_` key). Saving changes only the fields in the form; an empty
file input keeps the current logo.

**Preview before saving.** "Preview" posts the same form (with
`formtarget="_blank"`) to `/settings/branding/preview`, which runs the same
validation as save and renders the sign-in page from the form's values merged
over what is saved, storing nothing. A validation failure renders the error
instead. An unsaved logo is shown inline as a `data:` URI (it has no URL yet),
after the same sniffing and SVG checks; a saved one by its normal URL. The
preview shows both variants on one page: the admin sign-in and a sample
protected-app sign-in ("Sign in to continue to **app.example.com**"), with
their forms inert (no `action`, disabled buttons), and a bar at the top saying
it is a preview and nothing is saved. *(Decided with the maintainer: an admin
should see a brand before staff do.)*

**Docs.** A short `docs/BRANDING.md` and a line in `README.md`.

## Testing

- Render tests: `data-theme` present for valid cookie values, absent for
  none or junk; `POST /theme` sets/clears the cookie and never redirects off
  origin.
- CSS: a test that each token defined in the dark `:root` also appears in the
  light block, so a new token can't be forgotten.
- Branding: save/reset round trip; each field's limits; accent refused in
  each theme; upload sniffing (PNG accepted, HTML renamed `.png` refused, SVG
  with script refused, oversize refused); logo route headers and 404 when
  unset; preview renders the posted values and stores nothing (settings
  unchanged afterwards), and refuses the same bad input as save; the login, gate sign-in, sign-out and refused pages show the name,
  message and logo; a viewer or project admin can't reach the routes.
- Manual: look at every page in both themes in a browser.

## Left to the builder

- The four literal colours in `app.css` (the `rgba(224,138,60,0.35)` focus
  fallback and three black shadows) become tokens or are checked in light.
- The exact light palette, within the contrast rules above.
- The look of the theme switch.
- How the light token block avoids duplication in plain CSS.
- Whether the branding settings are cached in memory.
