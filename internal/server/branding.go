package server

import (
	"context"
	"html/template"
	"log"
	"net/http"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// brandView is what the sign-in pages show in place of Outhaul's own mark.
// Everything in it was produced by Outhaul: the colours are the validated,
// derived values, never the raw input.
type brandView struct {
	Name, Message, LogoAlt string
	Style                  template.CSS // "--accent:#…;…" or ""
	LogoURL, LogoDarkURL   template.URL // "" when unset; LogoDarkURL "" means LogoURL in both themes
}

// newBrandView turns stored branding into template data. logoURL maps a logo
// and its route ("logo" or "logo-dark") to the address the page links.
func newBrandView(b core.Branding, logoURL func(*core.BrandLogo, string) template.URL) brandView {
	v := brandView{Name: b.Name, Message: b.Message}
	if b.Accent.Base != "" {
		v.Style = template.CSS("--accent:" + b.Accent.Base +
			";--accent-hover:" + b.Accent.Hover +
			";--accent-active:" + b.Accent.Active +
			";--accent-text:" + b.Accent.Text +
			";--on-accent:" + b.Accent.OnAccent)
	}
	if b.Logo != nil {
		v.LogoURL = logoURL(b.Logo, "logo")
		v.LogoAlt = b.Name
		if v.LogoAlt == "" {
			v.LogoAlt = "Logo"
		}
	}
	if b.LogoDark != nil {
		v.LogoDarkURL = logoURL(b.LogoDark, "logo-dark")
		if v.LogoURL == "" {
			// Only a dark logo: show it in both themes.
			v.LogoURL, v.LogoDarkURL = v.LogoDarkURL, ""
			v.LogoAlt = b.Name
			if v.LogoAlt == "" {
				v.LogoAlt = "Logo"
			}
		}
	}
	return v
}

// storedLogoURL is the address of a saved logo; the hash busts caches.
func storedLogoURL(l *core.BrandLogo, route string) template.URL {
	return template.URL("/branding/" + route + "?v=" + l.Hash)
}

// brandFor reads the branding for one render. A store error is logged and the
// default shown: a sign-in page must still work.
func (s *Server) brandFor(ctx context.Context) brandView {
	b, err := s.store.GetBranding(ctx)
	if err != nil {
		log.Printf("branding: reading settings: %v", err)
		return brandView{}
	}
	return newBrandView(b, storedLogoURL)
}

// handleBrandingLogo serves the stored logo at /branding/logo and
// /branding/logo-dark. The headers make opening the URL directly safe even
// for an SVG.
func (s *Server) handleBrandingLogo(w http.ResponseWriter, r *http.Request) {
	b, err := s.store.GetBranding(r.Context())
	if err != nil {
		log.Printf("branding: reading logo: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	logo := b.Logo
	if r.URL.Path == "/branding/logo-dark" {
		logo = b.LogoDark
	}
	if logo == nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", logo.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(logo.Data)
}
