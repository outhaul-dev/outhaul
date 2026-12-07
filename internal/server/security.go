package server

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/githttp"
	"github.com/outhaul-dev/outhaul/internal/seclog"
)

// securityPageSize is how many events the Security page shows at once.
const securityPageSize = 100

// SetSecurityLog turns the security log on. clientAddr is the address an event
// is recorded under; nil takes the connection's own. Call before Handler.
func (s *Server) SetSecurityLog(rec *seclog.Recorder, clientAddr func(*http.Request) netip.Addr) {
	if clientAddr == nil {
		clientAddr = githttp.Proxies{}.ClientAddr
	}
	s.security, s.securityAddr = rec, clientAddr
}

// recordSecurity records one event about r. It does nothing while the security
// log is off.
func (s *Server) recordSecurity(r *http.Request, kind, account, detail string) {
	if s.security == nil {
		return
	}
	s.security.Record(r.Context(), kind, account, s.securityAddr(r), detail)
}

// recordPasswordRefused records a refused password sign-in. typed is kept only
// when it is an account's name: people type their password into that box.
func (s *Server) recordPasswordRefused(r *http.Request, typed, detail string) {
	if s.security == nil {
		return
	}
	u, err := s.store.GetUserByName(r.Context(), typed)
	if err != nil {
		s.recordSecurity(r, core.SecuritySignInFailed, "", detail+"; no account has that name")
		return
	}
	s.recordSecurity(r, core.SecuritySignInFailed, u.Display(), detail)
}

// describeChange is called before a request's handler, so it can read what is
// about to change. The function it returns is called after, with the answer's
// status, and says what changed; "" means nothing did. Neither may return a
// secret.
type describeChange func(s *Server, r *http.Request) func(status int) string

// recordedChanges are the routes whose changes go in the security log: who can
// get in, what they may do, what is open to the internet, and what is removed
// for good. TestEveryChangingRouteIsRecordedOrExempt makes a new route choose.
var recordedChanges = map[string]describeChange{
	"POST /users":             createdUser,
	"POST /users/{id}/role":   changedRole,
	"POST /users/{id}/reset":  aboutUser("password of %s reset, and a setup link made"),
	"POST /users/{id}/delete": aboutUser("account %s removed"),

	"POST /users/{id}/push-tokens/{tokenID}/delete": removedPushToken("tokenID"),
	"POST /account/push-tokens":                     addedPushCredential("push token %q created"),
	"POST /account/push-tokens/{id}/delete":         removedPushToken("id"),
	"POST /account/push-keys":                       addedPushCredential("push key %q added"),
	"POST /account/push-keys/{id}/delete":           removedPushKey,
	"POST /account/password":                        always("own password changed"),

	"POST /projects/{id}/members":                 changedMember("user_id", (*http.Request).FormValue),
	"POST /projects/{id}/members/{userID}/delete": changedMember("userID", (*http.Request).PathValue),

	"POST /apps/{id}/domains":                   addedDomain,
	"POST /apps/{id}/domains/{domainID}":        changedDomain,
	"POST /apps/{id}/domains/{domainID}/delete": changedDomain,
	"POST /apps/{id}/previews":                  changedForkPreviews,
	"POST /apps/{id}/webhook/secret":            aboutApp("webhook secret of app %s replaced"),

	"POST /apps/{id}/delete":      aboutApp("app %s removed"),
	"POST /projects/{id}/delete":  aboutProject("project %s removed"),
	"POST /databases/{id}/delete": aboutDatabase("database %s removed"),
	"POST /backups/{id}/restore":  restoredBackup,
	"POST /volumes/reclaim":       aboutForm("name", "volume %q removed"),

	"POST /settings/sso":                      aboutForm("issuer", "single sign-on saved, with issuer %q"),
	"POST /settings/sso/delete":               always("single sign-on removed"),
	"POST /settings/ssh":                      aboutForm("ssh_addr", "git-push SSH address set to %q"),
	"POST /settings/tunnel/enable":            always("Cloudflare Tunnel turned on"),
	"POST /settings/tunnel/disable":           always("Cloudflare Tunnel turned off"),
	"POST /settings/destinations":             aboutForm("name", "backup destination %q added"),
	"POST /settings/destinations/{id}/delete": removedDestination,
	"POST /settings/git-sources/{id}/delete":  removedGitSource,
	"POST /settings/update":                   always("Outhaul update requested"),
}

// recordChange wraps the handler of a route in recordedChanges. guard has put
// the signed-in account on the request by the time it runs.
func (s *Server) recordChange(describe describeChange, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Parsed here, so the copy below shares the form. Parsing it on the
		// copy would use up the body, and the handler would find no fields.
		_ = r.FormValue("")
		// The change may outlive the browser's request, and so must reading
		// what it was.
		after := describe(s, r.WithContext(context.WithoutCancel(r.Context())))
		sw := &statusWriter{ResponseWriter: w}
		next(sw, r)
		if detail := after(sw.code()); detail != "" {
			me, _ := userFrom(r)
			s.recordSecurity(r, core.SecurityChange, me.Display(), detail)
		}
	}
}

// statusWriter remembers the status of the answer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) code() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// nothing is the answer when there is no such thing to change.
func nothing(int) string { return "" }

// done says detail when the request succeeded.
func done(detail string) func(int) string {
	return func(status int) string {
		if status >= http.StatusBadRequest {
			return ""
		}
		return detail
	}
}

func always(detail string) describeChange {
	return func(*Server, *http.Request) func(int) string { return done(detail) }
}

// aboutForm puts one form field, never a secret one, in format.
func aboutForm(field, format string) describeChange {
	return func(_ *Server, r *http.Request) func(int) string {
		return done(fmt.Sprintf(format, logText(r.FormValue(field))))
	}
}

func pathID(r *http.Request, name string) int64 {
	id, _ := parseID(r.PathValue(name)) // 0 names nothing
	return id
}

func aboutUser(format string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		u, err := s.store.GetUser(r.Context(), pathID(r, "id"))
		if err != nil {
			return nothing
		}
		return done(fmt.Sprintf(format, u.Display()))
	}
}

func aboutApp(format string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		a, err := s.store.GetApp(r.Context(), pathID(r, "id"))
		if err != nil {
			return nothing
		}
		return done(fmt.Sprintf(format, a.Name))
	}
}

func aboutProject(format string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		p, err := s.store.GetProject(r.Context(), pathID(r, "id"))
		if err != nil {
			return nothing
		}
		return done(fmt.Sprintf(format, p.Name))
	}
}

func aboutDatabase(format string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		d, err := s.store.GetDatabase(r.Context(), pathID(r, "id"))
		if err != nil {
			return nothing
		}
		return done(fmt.Sprintf(format, d.Name))
	}
}

func createdUser(_ *Server, r *http.Request) func(int) string {
	role, _ := core.ParseRole(r.FormValue("role"))
	return done(fmt.Sprintf("password account %q created with the role %s", logText(r.FormValue("username")), role.Label()))
}

func changedRole(s *Server, r *http.Request) func(int) string {
	was, err := s.store.GetUser(r.Context(), pathID(r, "id"))
	if err != nil {
		return nothing
	}
	return func(int) string {
		now, err := s.store.GetUser(r.Context(), was.ID)
		if err != nil || now.Role == was.Role {
			return ""
		}
		return fmt.Sprintf("role of %s changed from %s to %s", was.Display(), was.Role.Label(), now.Role.Label())
	}
}

func removedPushToken(param string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		t, err := s.store.GetPushToken(r.Context(), pathID(r, param))
		if err != nil {
			return nothing
		}
		owner, err := s.store.GetUser(r.Context(), t.UserID)
		if err != nil {
			return nothing
		}
		return func(int) string {
			// Another account's token id removes nothing.
			if _, err := s.store.GetPushToken(r.Context(), t.ID); err == nil {
				return ""
			}
			return fmt.Sprintf("push token %q of %s revoked", t.Label, owner.Display())
		}
	}
}

func removedPushKey(s *Server, r *http.Request) func(int) string {
	me, _ := userFrom(r)
	keys, err := s.store.ListPushKeysForUser(r.Context(), me.ID)
	if err != nil {
		return nothing
	}
	for _, k := range keys {
		if k.ID == pathID(r, "id") {
			return done(fmt.Sprintf("push key %q removed", k.Label))
		}
	}
	return nothing
}

// changedMember compares who is on the project, so adding someone already on
// it, or removing someone who isn't, says nothing.
func changedMember(param string, value func(*http.Request, string) string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		ctx := r.Context()
		userID, _ := parseID(value(r, param))
		p, err := s.store.GetProject(ctx, pathID(r, "id"))
		if err != nil {
			return nothing
		}
		u, err := s.store.GetUser(ctx, userID)
		if err != nil {
			return nothing
		}
		was, err := s.store.IsProjectMember(ctx, p.ID, u.ID)
		if err != nil {
			return nothing
		}
		return func(int) string {
			now, err := s.store.IsProjectMember(ctx, p.ID, u.ID)
			switch {
			case err != nil || now == was:
				return ""
			case now:
				return fmt.Sprintf("%s added to project %s", u.Display(), p.Name)
			}
			return fmt.Sprintf("%s removed from project %s", u.Display(), p.Name)
		}
	}
}

func signInText(protected bool) string {
	if protected {
		return "sign-in required"
	}
	return "open to anyone"
}

// The domain routes can answer with an error after the row was saved, when the
// deploy that applies it couldn't be queued. So these compare the rows and
// don't look at the status.

func addedDomain(s *Server, r *http.Request) func(int) string {
	ctx := r.Context()
	app, err := s.store.GetApp(ctx, pathID(r, "id"))
	if err != nil {
		return nothing
	}
	before, err := s.store.ListDomains(ctx, app.ID)
	if err != nil {
		return nothing
	}
	had := map[int64]bool{}
	for _, d := range before {
		had[d.ID] = true
	}
	return func(int) string {
		now, err := s.store.ListDomains(ctx, app.ID)
		if err != nil {
			return ""
		}
		for _, d := range now {
			if !had[d.ID] {
				return fmt.Sprintf("domain %s%s added to app %s: %s", d.Host, d.Path, app.Name, signInText(d.Protected))
			}
		}
		return ""
	}
}

func changedDomain(s *Server, r *http.Request) func(int) string {
	ctx := r.Context()
	app, err := s.store.GetApp(ctx, pathID(r, "id"))
	if err != nil {
		return nothing
	}
	was, err := s.store.GetDomain(ctx, app.ID, pathID(r, "domainID"))
	if err != nil {
		return nothing
	}
	return func(int) string {
		name := was.Host + was.Path
		list, err := s.store.ListDomains(ctx, app.ID)
		if err != nil {
			return ""
		}
		for _, now := range list {
			if now.ID != was.ID {
				continue
			}
			detail := ""
			if now.Host+now.Path != name {
				detail = fmt.Sprintf("domain %s of app %s moved to %s%s", name, app.Name, now.Host, now.Path)
			}
			if now.Protected != was.Protected {
				if detail == "" {
					detail = fmt.Sprintf("domain %s of app %s changed", name, app.Name)
				}
				if now.Protected {
					detail += ": sign-in now required"
				} else {
					detail += ": sign-in no longer required"
				}
			}
			return detail
		}
		return fmt.Sprintf("domain %s removed from app %s", name, app.Name)
	}
}

func changedForkPreviews(s *Server, r *http.Request) func(int) string {
	ctx := r.Context()
	app, err := s.store.GetApp(ctx, pathID(r, "id"))
	if err != nil {
		return nothing
	}
	was, err := s.store.GetPreviewConfig(ctx, app.ID)
	if err != nil {
		return nothing
	}
	return func(int) string {
		now, err := s.store.GetPreviewConfig(ctx, app.ID)
		switch {
		case err != nil || now.AllowForkPRs == was.AllowForkPRs:
			return ""
		case now.AllowForkPRs:
			return fmt.Sprintf("previews of pull requests from forks turned on for app %s", app.Name)
		}
		return fmt.Sprintf("previews of pull requests from forks turned off for app %s", app.Name)
	}
}

func restoredBackup(s *Server, r *http.Request) func(int) string {
	b, err := s.store.GetBackup(r.Context(), pathID(r, "id"))
	if err != nil {
		return nothing
	}
	name := strconv.FormatInt(b.TargetID, 10)
	if b.TargetKind == core.BackupTargetDatabase {
		if d, err := s.store.GetDatabase(r.Context(), b.TargetID); err == nil {
			name = d.Name
		}
	} else if a, err := s.store.GetApp(r.Context(), b.TargetID); err == nil {
		name = a.Name
	}
	return done(fmt.Sprintf("restore of %s %s from a backup started", b.TargetKind, name))
}

func removedDestination(s *Server, r *http.Request) func(int) string {
	d, err := s.store.GetDestination(r.Context(), pathID(r, "id"))
	if err != nil {
		return nothing
	}
	return done(fmt.Sprintf("backup destination %q removed", d.Name))
}

func removedGitSource(s *Server, r *http.Request) func(int) string {
	src, ok, err := s.store.GetGitSource(r.Context(), pathID(r, "id"))
	if err != nil || !ok {
		return nothing
	}
	return done(fmt.Sprintf("git source %q disconnected", src.Display()))
}

// securityView is one choice of events on the Security page.
type securityView struct {
	Key, Label string
	kinds      []string // none means every kind
}

var securityViews = []securityView{
	{"", "Everything", nil},
	{"refused", "Refused", []string{core.SecuritySignInFailed, core.SecurityGitRefused, core.SecurityGitDenied}},
	{"sign-ins", "Sign-ins", []string{core.SecuritySignIn, core.SecuritySignInFailed}},
	{"git", "Git", []string{core.SecurityGit, core.SecurityGitRefused, core.SecurityGitDenied}},
	{"changes", "Changes", []string{core.SecurityChange}},
}

// securityKinds are how the page names each kind, and the colour of its badge.
var securityKinds = map[string]struct{ Label, Class string }{
	core.SecuritySignIn:       {"Signed in", "state-running"},
	core.SecuritySignInFailed: {"Sign-in refused", "state-failed"},
	core.SecurityGit:          {"Git", "state-running"},
	core.SecurityGitRefused:   {"Git refused", "state-failed"},
	core.SecurityGitDenied:    {"Git not allowed", "state-failed"},
	core.SecurityChange:       {"Change", "state-building"},
}

type securityRow struct {
	core.SecurityEvent
	Label, Class string
}

// handleSecurity shows the security log, newest first. The link to older
// events names the last one shown, so new events don't shift the pages.
func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	view := securityViews[0]
	for _, v := range securityViews {
		if v.Key == r.URL.Query().Get("show") {
			view = v
		}
	}
	before, _ := parseID(r.URL.Query().Get("before"))
	s.security.Flush(r.Context())
	events, err := s.store.ListSecurityEvents(r.Context(), view.kinds, before, securityPageSize+1)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := map[string]any{
		"Title": "Security", "Active": "security", "Views": securityViews, "Show": view.Key,
		"Paged": before != 0, "KeepDays": int(seclog.KeepFor.Hours() / 24), "KeepEach": seclog.KeepEach,
	}
	if len(events) > securityPageSize {
		events = events[:securityPageSize]
		data["Older"] = events[securityPageSize-1].ID
	}
	rows := make([]securityRow, 0, len(events))
	for _, e := range events {
		k, ok := securityKinds[e.Kind]
		if !ok {
			k.Label = e.Kind
		}
		rows = append(rows, securityRow{SecurityEvent: e, Label: k.Label, Class: k.Class})
	}
	data["Events"] = rows
	s.render(w, r, http.StatusOK, "security", data)
}
