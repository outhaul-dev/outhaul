package server

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/store"
)

// setupLinkTTL is how long a setup link works.
const setupLinkTTL = 7 * 24 * time.Hour

const (
	setupLinkGone  = "This link has expired or has already been used."
	ssoNoPassword  = "This person signs in with SSO, so they have no password to reset."
	lastAdminError = "This is the last system admin who can sign in with a password. Make another password account a system admin first, and wait until they have set their password, or nobody could manage Outhaul if single sign-on stopped working."
)

// userRow is one line of the Users page.
type userRow struct {
	core.UserRow
	Name          string
	Self          bool
	Password      bool
	NoPasswordYet bool // a password account whose owner hasn't set one
	Admin         bool // reaches every project
	FromGroups    bool // the role came from the provider's groups
}

// usersPage renders the Users page. extra carries the error or the one-time
// link of the request that is being answered.
func (s *Server) usersPage(w http.ResponseWriter, r *http.Request, status int, extra map[string]any) {
	list, err := s.store.ListUsers(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	me, _ := userFrom(r)
	rows := make([]userRow, 0, len(list))
	waiting := 0
	for _, u := range list {
		row := userRow{
			UserRow:    u,
			Name:       u.Display(),
			Self:       u.ID == me.ID,
			Password:   u.SignIn == core.SignInPassword,
			Admin:      u.Role == core.RoleSystemAdmin,
			FromGroups: u.RoleFromGroups && len(s.ssoEnv.RoleGroups) > 0,
		}
		row.NoPasswordYet = row.Password && u.PasswordHash == ""
		if u.SignIn == core.SignInSSO && u.Role == core.RoleNone {
			waiting++
		}
		rows = append(rows, row)
	}
	data := map[string]any{
		"Title":     "Users",
		"Active":    "users",
		"Users":     rows,
		"Waiting":   waiting,
		"FormRole":  "",
		"AllRoles":  append([]core.Role{core.RoleNone}, core.AssignableRoles...),
		"SetupDays": int(setupLinkTTL / (24 * time.Hour)),
	}
	if s.gitHTTPOn() {
		tokens, err := s.store.ListPushTokens(r.Context(), time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data["GitHTTP"] = true
		data["PushTokens"] = s.tokenRows(tokens)
	}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, r, status, "users", data)
}

func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	s.usersPage(w, r, http.StatusOK, nil)
}

// baseURL is where people reach Outhaul: the public URL when one is set,
// otherwise the address this request came to.
func (s *Server) baseURL(r *http.Request) string {
	if s.publicURL != "" {
		return strings.TrimRight(s.publicURL, "/")
	}
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// setupLinkFor issues a fresh setup link for the account through issue, which
// stores it. The link is only ever returned to the caller to show once.
func (s *Server) setupLinkFor(r *http.Request, issue func(token string, expires time.Time) error) (string, error) {
	token := NewToken()
	if err := issue(token, time.Now().Add(setupLinkTTL)); err != nil {
		return "", err
	}
	return s.baseURL(r) + "/account/setup?token=" + url.QueryEscape(token), nil
}

// ssoPrefixRefusal refuses a password account's username that looks like an
// SSO account's, on the Users page and at first boot.
const ssoPrefixRefusal = `The username can't start with "sso:".`

// hasSSOPrefix reports whether name starts with "sso:", in any case.
func hasSSOPrefix(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "sso:")
}

// ValidUsername reports whether name may be a password account's username.
func ValidUsername(name string) error {
	if len(name) < 3 {
		return errors.New("The username must be at least 3 characters.")
	}
	if len(name) > 64 {
		return errors.New("The username must be at most 64 characters.")
	}
	if hasSSOPrefix(name) {
		return errors.New(ssoPrefixRefusal)
	}
	for _, c := range name {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return errors.New("The username can't contain spaces.")
		}
	}
	return nil
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.FormValue("username"))
	role, ok := core.ParseRole(r.FormValue("role"))
	fail := func(status int, msg string) {
		s.usersPage(w, r, status, map[string]any{
			"Error": msg, "OpenDialog": "user-dialog", "FormUsername": username, "FormRole": r.FormValue("role"),
		})
	}
	if !ok {
		fail(http.StatusBadRequest, "Choose a role from the list.")
		return
	}
	if err := ValidUsername(username); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.GetUserByName(r.Context(), username); err == nil {
		fail(http.StatusBadRequest, "There is already an account with that username.")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	user, err := s.store.CreatePasswordAccount(r.Context(), username, role)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			fail(http.StatusBadRequest, "There is already an account with that username.")
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	link, err := s.setupLinkFor(r, func(token string, expires time.Time) error {
		return s.store.CreateSetupLink(r.Context(), user.ID, token, expires)
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.showSetupLink(w, r, user, link)
}

// showSetupLink answers the request that issued a link. It is the only place
// the link is shown: it is neither stored in readable form nor put in a URL.
func (s *Server) showSetupLink(w http.ResponseWriter, r *http.Request, user core.User, link string) {
	w.Header().Set("Cache-Control", "no-store")
	s.usersPage(w, r, http.StatusOK, map[string]any{"NewLink": link, "NewLinkFor": user.Username})
}

// targetUser loads the account named in the path, answering 404 itself when
// there is none.
func (s *Server) targetUser(w http.ResponseWriter, r *http.Request) (core.User, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return core.User{}, false
	}
	u, err := s.store.GetUser(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return core.User{}, false
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return core.User{}, false
	}
	return u, true
}

// refuse re-renders the Users page with the reason a change was refused.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, store.ErrLastPasswordAdmin):
		s.usersPage(w, r, http.StatusBadRequest, map[string]any{"Error": lastAdminError})
	case errors.Is(err, store.ErrNotPasswordAccount):
		s.usersPage(w, r, http.StatusBadRequest, map[string]any{"Error": ssoNoPassword})
	case errors.Is(err, sql.ErrNoRows):
		// Removed since targetUser found it.
		http.NotFound(w, r)
	default:
		log.Printf("server: change account: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return true
}

func (s *Server) handleSetUserRole(w http.ResponseWriter, r *http.Request) {
	u, ok := s.targetUser(w, r)
	if !ok {
		return
	}
	role, valid := core.ParseRole(r.FormValue("role"))
	if !valid {
		s.usersPage(w, r, http.StatusBadRequest, map[string]any{"Error": "Choose a role from the list."})
		return
	}
	if s.refuse(w, r, s.store.SetUserRole(r.Context(), u.ID, role)) {
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	u, ok := s.targetUser(w, r)
	if !ok {
		return
	}
	if s.refuse(w, r, s.store.DeleteUser(r.Context(), u.ID)) {
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (s *Server) handleResetUserPassword(w http.ResponseWriter, r *http.Request) {
	u, ok := s.targetUser(w, r)
	if !ok {
		return
	}
	if me, _ := userFrom(r); me.ID == u.ID {
		s.usersPage(w, r, http.StatusBadRequest, map[string]any{
			"Error": "You can't reset your own password here. Change it on your account page, /account.",
		})
		return
	}
	if u.SignIn != core.SignInPassword {
		s.usersPage(w, r, http.StatusBadRequest, map[string]any{"Error": ssoNoPassword})
		return
	}
	link, err := s.setupLinkFor(r, func(token string, expires time.Time) error {
		return s.store.ResetUserPassword(r.Context(), u.ID, token, expires)
	})
	if s.refuse(w, r, err) {
		return
	}
	s.showSetupLink(w, r, u, link)
}

// --- the page a setup link opens ---

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request, status int, data map[string]any) {
	data["Title"] = "Set your password"
	data["HideChrome"] = true
	// The link is a secret in the address bar: keep it out of caches and Referer.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.render(w, r, status, "account_setup", data)
}

func setupToken(r *http.Request) string {
	return r.FormValue("token")
}

func (s *Server) handleAccountSetupForm(w http.ResponseWriter, r *http.Request) {
	token := setupToken(r)
	user, err := s.store.SetupLinkUser(r.Context(), token)
	if errors.Is(err, sql.ErrNoRows) {
		s.setupPage(w, r, http.StatusGone, map[string]any{"Invalid": true, "Message": setupLinkGone})
		return
	}
	if err != nil {
		log.Printf("server: look up setup link: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setupPage(w, r, http.StatusOK, map[string]any{"Token": token, "Username": user.Username})
}

func (s *Server) handleAccountSetupSubmit(w http.ResponseWriter, r *http.Request) {
	token := setupToken(r)
	user, err := s.store.SetupLinkUser(r.Context(), token)
	if errors.Is(err, sql.ErrNoRows) {
		s.setupPage(w, r, http.StatusGone, map[string]any{"Invalid": true, "Message": setupLinkGone})
		return
	}
	if err != nil {
		log.Printf("server: look up setup link: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	again := func(status int, msg string) {
		s.setupPage(w, r, status, map[string]any{"Token": token, "Username": user.Username, "Error": msg})
	}
	password := r.FormValue("password")
	if err := ValidateCredentials(user.Username, password); err != nil {
		again(http.StatusBadRequest, err.Error())
		return
	}
	var hash string
	if busy := s.withHashSlot(r.Context(), func() { hash, err = HashPassword(password) }); busy != nil {
		again(http.StatusServiceUnavailable, busyMessage)
		return
	}
	if err != nil {
		log.Printf("server: hash password for user %d: %v", user.ID, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	done, err := s.store.CompleteSetupLink(r.Context(), token, hash)
	if errors.Is(err, sql.ErrNoRows) {
		s.setupPage(w, r, http.StatusGone, map[string]any{"Invalid": true, "Message": setupLinkGone})
		return
	}
	if err != nil {
		log.Printf("server: complete setup link for user %d: %v", user.ID, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if s.signIn != nil {
		s.signIn.clear(done.Username)
	}
	s.recordSecurity(r, core.SecurityChange, done.Display(), "own password set, with a setup link")
	if err := s.login(w, r, done); err != nil {
		log.Printf("server: sign in user %d after setup: %v", done.ID, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
