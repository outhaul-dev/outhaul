package server

import (
	"net/http"
	"net/url"
	"strings"
)

// themeCookie remembers a browser's light or dark choice. Absent means the
// browser's own setting (System).
const themeCookie = "outhaul_theme"

const themeMaxAge = 365 * 24 * 60 * 60

// themeFrom is the theme the browser chose: "light", "dark", or "" for none
// (or for any value this server didn't write).
func themeFrom(r *http.Request) string {
	c, err := r.Cookie(themeCookie)
	if err != nil {
		return ""
	}
	switch c.Value {
	case "light", "dark":
		return c.Value
	}
	return ""
}

// safeBack returns back as a same-origin path and query, or "" when it is
// anything else. It is what a redirect may follow, so it refuses a host, a
// scheme, a backslash and any control character.
func safeBack(back string) string {
	if back == "" || back[0] != '/' || strings.HasPrefix(back, "//") || strings.ContainsRune(back, '\\') {
		return ""
	}
	for _, c := range back {
		if c < 0x20 || c == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(back)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") {
		return ""
	}
	return u.RequestURI()
}

// handleSetTheme stores the choice in a cookie and returns to the page the
// switch was on. "system" clears the cookie.
func (s *Server) handleSetTheme(w http.ResponseWriter, r *http.Request) {
	choice := r.FormValue("theme")
	c := &http.Cookie{
		Name:     themeCookie,
		Path:     "/",
		SameSite: http.SameSiteLaxMode,
		Secure:   requestIsHTTPS(r) || (s.publicURLIsHTTPS() && s.onPublicHost(r)),
	}
	switch choice {
	case "light", "dark":
		c.Value = choice
		c.MaxAge = themeMaxAge
	case "system":
		c.MaxAge = -1
	default:
		http.Error(w, "unknown theme", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, c)
	http.Redirect(w, r, s.themeReturn(r), http.StatusSeeOther)
}

// themeReturn is where to go after a switch: the form's back path, else the
// Referer when it names this server, else the front page. The gate's sign-in
// page keeps its query, which is why the Referer may carry one.
func (s *Server) themeReturn(r *http.Request) string {
	if b := safeBack(r.FormValue("back")); b != "" {
		return b
	}
	return s.refererBack(r)
}

// refererBack is the Referer's path and query when it names this server, else
// "/".
func (s *Server) refererBack(r *http.Request) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host == "" || (ref.Scheme != "http" && ref.Scheme != "https") {
		return "/"
	}
	own := ref.Host == r.Host
	if !own && s.publicURLSet() {
		if pub, err := url.Parse(s.publicURL); err == nil && pub.Host != "" {
			own = ref.Scheme == pub.Scheme && ref.Host == pub.Host
		}
	}
	if !own {
		return "/"
	}
	if b := safeBack(ref.RequestURI()); b != "" {
		return b
	}
	return "/"
}
