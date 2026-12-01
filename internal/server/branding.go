package server

import (
	"context"
	"encoding/base64"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"

	"github.com/outhaul-dev/outhaul/internal/branding"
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

// brandingPanel is what the Settings panel shows: the saved values, or the
// typed ones again after a refusal.
func (s *Server) brandingPanel(ctx context.Context, typed map[string]string) map[string]any {
	p := map[string]any{}
	b, err := s.store.GetBranding(ctx)
	if err != nil {
		log.Printf("branding: reading settings: %v", err)
	}
	p["Name"], p["Message"], p["Accent"] = b.Name, b.Message, b.Accent.Base
	if b.Logo != nil {
		p["LogoURL"] = storedLogoURL(b.Logo, "logo")
	}
	if b.LogoDark != nil {
		p["LogoDarkURL"] = storedLogoURL(b.LogoDark, "logo-dark")
	}
	for k, val := range typed {
		p[k] = val
	}
	return p
}

// readLogoUpload returns the bytes of an uploaded file field, or nil when
// none was chosen.
func readLogoUpload(r *http.Request, field string) ([]byte, error) {
	f, _, err := r.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, branding.MaxLogoBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	return data, nil
}

// brandingFromForm parses the multipart form and merges it over current. A
// field missing from the form, or an empty file input, keeps what is saved;
// an empty name, message or accent clears it. A refusal is a user-facing
// sentence.
func (s *Server) brandingFromForm(r *http.Request, current core.Branding) (core.Branding, error) {
	if err := r.ParseMultipartForm(maxRequestBody); err != nil {
		return current, errors.New("The form could not be read.")
	}
	out := current
	has := func(k string) bool { _, ok := r.MultipartForm.Value[k]; return ok }
	if has("name") {
		n, err := branding.CheckName(r.FormValue("name"))
		if err != nil {
			return current, err
		}
		out.Name = n
	}
	if has("message") {
		m, err := branding.CheckMessage(r.FormValue("message"))
		if err != nil {
			return current, err
		}
		out.Message = m
	}
	if has("accent") {
		a, err := branding.DeriveAccent(r.FormValue("accent"))
		if err != nil {
			return current, err
		}
		out.Accent = a
	}
	for _, f := range []struct {
		field, remove string
		dst           **core.BrandLogo
	}{{"logo", "remove_logo", &out.Logo}, {"logo_dark", "remove_logo_dark", &out.LogoDark}} {
		data, err := readLogoUpload(r, f.field)
		if err != nil {
			return current, errors.New("The logo file could not be read.")
		}
		switch {
		case data != nil:
			l, err := branding.CheckLogo(data)
			if err != nil {
				return current, err
			}
			*f.dst = l
		case r.FormValue(f.remove) != "":
			*f.dst = nil
		}
	}
	return out, nil
}

// typedBranding is what the person typed, to show again after a refusal.
func typedBranding(r *http.Request) map[string]string {
	return map[string]string{
		"Name":    r.FormValue("name"),
		"Message": r.FormValue("message"),
		"Accent":  r.FormValue("accent"),
	}
}

func (s *Server) handleSaveBranding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cur, err := s.store.GetBranding(ctx)
	if err != nil {
		log.Printf("branding: reading settings to save them: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	next, err := s.brandingFromForm(r, cur)
	if err != nil {
		s.renderSettingsWith(w, r, http.StatusBadRequest, "", map[string]any{
			"BrandingError": err.Error(),
			"Branding":      s.brandingPanel(ctx, typedBranding(r)),
		})
		return
	}
	if err := s.store.SaveBranding(ctx, next); err != nil {
		log.Printf("branding: saving settings: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings#branding", http.StatusSeeOther)
}

func (s *Server) handleResetBranding(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearBranding(r.Context()); err != nil {
		log.Printf("branding: clearing settings: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings#branding", http.StatusSeeOther)
}

// handlePreviewBranding renders the sign-in pages from the form's values
// merged over what is saved, and stores nothing. A logo that is not saved yet
// has no URL, so it is shown inline; its bytes already went through
// branding.CheckLogo in brandingFromForm.
func (s *Server) handlePreviewBranding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	cur, err := s.store.GetBranding(ctx)
	if err != nil {
		log.Printf("branding: reading settings to preview them: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	next, err := s.brandingFromForm(r, cur)
	if err != nil {
		s.render(w, r, http.StatusBadRequest, "branding_preview", map[string]any{
			"Title": "Preview", "HideChrome": true, "NoThemeSwitch": true, "Error": err.Error(),
		})
		return
	}
	saved := func(l *core.BrandLogo, stored *core.BrandLogo) bool {
		return stored != nil && stored.Hash == l.Hash
	}
	logoURL := func(l *core.BrandLogo, route string) template.URL {
		stored := cur.Logo
		if route == "logo-dark" {
			stored = cur.LogoDark
		}
		if saved(l, stored) {
			return storedLogoURL(l, route)
		}
		return template.URL("data:" + l.ContentType + ";base64," + base64.StdEncoding.EncodeToString(l.Data))
	}
	s.render(w, r, http.StatusOK, "branding_preview", map[string]any{
		"Title": "Preview", "HideChrome": true, "NoThemeSwitch": true,
		"Brand": newBrandView(next, logoURL),
	})
}
