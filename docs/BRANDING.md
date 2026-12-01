# Sign-in branding and the theme switch

This page is for an install that wants its own name, logo and colour on the
pages where people sign in, for example because a protected app is opened by
people who have never heard of Outhaul. It also describes the light and dark
theme switch every person can use.

## What can be branded

A system admin sets these on Settings, in the "Sign-in page" panel. Every field
is optional, and the page is Outhaul's own wherever one is left empty.

| Field | Limit |
|---|---|
| Display name | 1 to 60 characters after trimming. Replaces "Outhaul" in the page's title and heading |
| Message | Up to 500 characters of plain text, shown under the heading. Line breaks are kept |
| Accent colour | `#rrggbb`. Colours the buttons, the focus ring and the default mark; links keep the page's own link colour. See [Contrast](#contrast) |
| Logo | PNG, JPEG, WebP or SVG, up to 256 KiB |
| Dark-mode logo | The same, shown instead of the logo in the dark theme |

With only a dark-mode logo, it is shown in both themes. The name and message
are text: a `<b>` in the message appears as typed.

## Where it shows

These pages, and only these:

- the Outhaul sign-in page;
- the sign-in page of a protected app (see
  [PROTECTED-ROUTES.md](PROTECTED-ROUTES.md));
- the page a visitor sees after signing out of a protected app;
- the "can't sign you in" page.

It never changes the signed-in UI, the first-run setup page or the "no access"
page, so a branded install still looks like Outhaul to the people who run it.

## Contrast

The accent has to be readable in both themes, and Outhaul checks it when you
save. Button text on the accent must reach a contrast of 4.5 to 1, and the
accent against the card behind it (`#101315` in the dark theme, `#ffffff` in
the light one) must reach 3 to 1. The refusal names the theme that fails:

- "That colour is too hard to read in the dark theme. Choose a lighter one."
- "That colour is too hard to read in the light theme. Choose a darker one."

What is stored is derived on save: the accent, its hover and pressed shades and
the colour of text on a button. The hover and pressed shades move away from the
button's text (darker under white text, lighter under black), so the text stays
readable on them. The focus ring is the accent at 35%. A page never carries
the raw input.

## Logos

The type is decided from the file's bytes, never from its name or the type the
browser sent, so an HTML file called `logo.png` is refused. A file over 256 KiB,
or one that is none of the four types, is refused with a sentence that says so.
A request whose whole body is over about 1 MiB is cut off before the form is
read, so the answer is a plain "request body too large" (413), not the form
sentence.

An SVG is refused when it contains any of these:

- a `<script>`, `<foreignObject>`, `<set>` or `<animate...>` element;
- an event handler attribute (a name starting with `on`);
- a `javascript:` value;
- a DOCTYPE or any processing instruction other than `<?xml ?>`;
- a link (`href`) that is not to a part of the same file (`#id`);
- style text, in a `<style>` element or a `style` attribute, with `url(`,
  `@import` or a backslash.

Saved logos are served at `/branding/logo` and `/branding/logo-dark`, without
signing in, because the sign-in page needs them. Each answer carries
`X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none';
style-src 'unsafe-inline'; sandbox`, so opening the address directly cannot run
anything, even if an SVG got through. The page's link carries a hash of the file
(`?v=<hash>`), so a new logo is fetched at once; a request whose `v` is the
current hash gets `Cache-Control: public, max-age=31536000, immutable`, any
other gets `no-cache`. An address with no saved logo answers 404.

Saving the panel without choosing a file keeps the logo you have. Tick "Remove"
beside a logo to delete it.

## Preview and reset

Preview opens a new tab with the sign-in page made from what is in the form,
saved or not, in your current theme. It stores nothing, and a logo you have just
chosen is shown from the form itself. A refused value shows its sentence in the
tab instead of a page. The preview has no theme switch, so change the theme
before you open it.

Reset to Outhaul deletes every branding setting. The sign-in pages go back to
Outhaul's mark and title, and the logo addresses answer 404.

## Backups

Branding is kept in Outhaul's settings, under keys that start with `branding_`,
and nothing in it is sealed. It travels with a state backup, and `restore-state`
brings it back. See [STATE-BACKUP.md](STATE-BACKUP.md).

Outhaul reads the branding once and keeps it in memory, so a sign-in page
doesn't go to the database each time. Saving or resetting on Settings takes
effect at once. A change made to the database by hand is seen only after
Outhaul restarts.

## The theme switch

Every person can choose System, Light or Dark. The switch is in the footer of the
sidebar, and in the corner of the signed-out pages.

- The choice belongs to the browser, not to the account. It is a cookie named
  `outhaul_theme` with the value `light` or `dark`, for a year, with `Path=/`
  and `SameSite=Lax`. It is marked `Secure` on HTTPS. Nothing is stored on the
  server.
- System is the default, and is no cookie at all: the page follows the browser's
  own light or dark setting. Choosing System removes the cookie.
- Switching returns to the same page. On a protected app's sign-in page that
  keeps the link's query, so the visitor is not told the link is bad.

Both themes apply to branded pages too, which is why the accent is checked
against both.
