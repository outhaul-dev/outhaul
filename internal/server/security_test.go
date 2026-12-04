package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/seclog"
)

const securityTestAddr = "203.0.113.50"

// newSecurityEnv is a test server with the security log on, every request
// coming from securityTestAddr.
func newSecurityEnv(t *testing.T, setups ...func(*Server)) *testEnv {
	t.Helper()
	captureLog(t)
	on := func(s *Server) {
		s.SetSecurityLog(seclog.New(s.store, time.Now), func(*http.Request) netip.Addr {
			return netip.MustParseAddr(securityTestAddr)
		})
	}
	return newTestEnvWith(t, append([]func(*Server){on}, setups...)...)
}

func securityEvents(t *testing.T, e *testEnv) []core.SecurityEvent {
	t.Helper()
	list, err := e.store.ListSecurityEvents(context.Background(), nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// wantEvent checks the newest event.
func wantEvent(t *testing.T, e *testEnv, kind, account string, detail ...string) {
	t.Helper()
	list := securityEvents(t, e)
	if len(list) == 0 {
		t.Fatalf("no events, want %s", kind)
	}
	got := list[0]
	if got.Kind != kind || got.Account != account || got.Addr != securityTestAddr {
		t.Errorf("event = %+v, want %s by %q from %s", got, kind, account, securityTestAddr)
	}
	for _, d := range detail {
		if !strings.Contains(got.Detail, d) {
			t.Errorf("detail = %q, want it to have %q", got.Detail, d)
		}
	}
}

func TestSecurityLogRecordsPasswordSignIns(t *testing.T) {
	e := newSecurityEnv(t)
	passwordAdmin(t, e, "admin", "supersecret")

	postLogin(t, e, "admin", "wrong")
	wantEvent(t, e, core.SecuritySignInFailed, "admin", "password")

	// People type their password into the username box: a name that is no
	// account's is never kept.
	postLogin(t, e, "hunter2-my-password", "x")
	wantEvent(t, e, core.SecuritySignInFailed, "", "no account")
	for _, ev := range securityEvents(t, e) {
		if strings.Contains(ev.Account+ev.Detail, "hunter2") {
			t.Errorf("the typed name was kept: %+v", ev)
		}
	}

	postLogin(t, e, "admin", "supersecret")
	wantEvent(t, e, core.SecuritySignIn, "admin", "password")
}

func TestSecurityLogRecordsALockedSignIn(t *testing.T) {
	e := newSecurityEnv(t)
	e.srv.SetSignInBackoff(true)
	passwordAdmin(t, e, "admin", "supersecret")
	for range 6 {
		postLogin(t, e, "admin", "wrong")
	}
	wantEvent(t, e, core.SecuritySignInFailed, "admin", "locked")
}

func TestSecurityLogIsOffByDefault(t *testing.T) {
	e := newTestEnv(t)
	passwordAdmin(t, e, "admin", "supersecret")
	postLogin(t, e, "admin", "wrong")
	postLogin(t, e, "admin", "supersecret")
	if got := securityEvents(t, e); len(got) != 0 {
		t.Errorf("recorded %v", got)
	}
	resp := e.get(t, "/security")
	if resp.Body.Close(); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /security = %d, want 404", resp.StatusCode)
	}
	if page := body(t, e.get(t, "/users")); strings.Contains(page, `href="/security"`) {
		t.Error("the navigation links the page while the log is off")
	}
}

func TestSecurityLogRecordsAccountChanges(t *testing.T) {
	e := newSecurityEnv(t)
	boss := e.signInAs(t, "boss", core.RoleSystemAdmin)
	ctx := context.Background()

	body(t, e.postAs(t, boss, "/users", url.Values{"username": {"ada"}, "role": {string(core.RoleProjectViewer)}})) // to its end: the event is written after the answer
	wantEvent(t, e, core.SecurityChange, "boss", "ada", "created")

	ada, err := e.store.GetUserByName(ctx, "ada")
	if err != nil {
		t.Fatal(err)
	}
	role := "/users/" + itoa(ada.ID) + "/role"
	body(t, e.postAs(t, boss, role, url.Values{"role": {string(core.RoleProjectAdmin)}}))
	wantEvent(t, e, core.SecurityChange, "boss", "ada", core.RoleProjectViewer.Label(), core.RoleProjectAdmin.Label())

	// Saving the role it already has, or one that is refused, changes nothing.
	n := len(securityEvents(t, e))
	body(t, e.postAs(t, boss, role, url.Values{"role": {string(core.RoleProjectAdmin)}}))
	body(t, e.postAs(t, boss, role, url.Values{"role": {"emperor"}}))
	if got := len(securityEvents(t, e)); got != n {
		t.Errorf("%d events, want %d: nothing changed", got, n)
	}

	body(t, e.postAs(t, boss, "/users/"+itoa(ada.ID)+"/reset", nil))
	wantEvent(t, e, core.SecurityChange, "boss", "ada", "reset")
	for _, ev := range securityEvents(t, e) {
		if strings.Contains(ev.Detail, "token=") {
			t.Errorf("a setup link was kept: %+v", ev)
		}
	}
	body(t, e.postAs(t, boss, "/users/"+itoa(ada.ID)+"/delete", nil))
	wantEvent(t, e, core.SecurityChange, "boss", "ada", "removed")
}

func TestSecurityLogRecordsProjectMembers(t *testing.T) {
	e := newSecurityEnv(t)
	s := seedProject(t, e, "alpha")
	boss := e.signInAs(t, "boss", core.RoleSystemAdmin)
	e.signInAs(t, "ada", core.RoleProjectMember)
	ada, err := e.store.GetUserByName(context.Background(), "ada")
	if err != nil {
		t.Fatal(err)
	}
	path := "/projects/" + itoa(s.Project.ID) + "/members"
	body(t, e.postAs(t, boss, path, url.Values{"user_id": {itoa(ada.ID)}}))
	wantEvent(t, e, core.SecurityChange, "boss", "ada", "alpha", "added")
	body(t, e.postAs(t, boss, path+"/"+itoa(ada.ID)+"/delete", nil))
	wantEvent(t, e, core.SecurityChange, "boss", "ada", "alpha", "removed")
}

func TestSecurityLogRecordsProtectionTurnedOff(t *testing.T) {
	e := newSecurityEnv(t)
	s := seedProject(t, e, "alpha")
	ctx := context.Background()
	d := s.Domain
	d.Protected = true
	if err := e.store.UpdateDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	boss := e.signInAs(t, "boss", core.RoleSystemAdmin)
	form := domainForm(d, false)
	form.Set("protected_offered", "1")
	form.Set("protected_was", "1")
	resp := e.postAs(t, boss, "/apps/"+itoa(s.App.ID)+"/domains/"+itoa(d.ID), form)
	if b := body(t, resp); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save = %d %s", resp.StatusCode, b)
	}
	wantEvent(t, e, core.SecurityChange, "boss", "alpha.example.com", "alpha-app", "sign-in no longer required")

	body(t, e.postAs(t, boss, "/apps/"+itoa(s.App.ID)+"/domains/"+itoa(d.ID)+"/delete", url.Values{"warned": {"1"}}))
	wantEvent(t, e, core.SecurityChange, "boss", "alpha.example.com", "removed")
}

// Someone else's key id deletes nothing, so nothing is recorded.
func TestSecurityLogRecordsPushKeys(t *testing.T) {
	e := newSecurityEnv(t)
	ada := e.signInAs(t, "ada", core.RoleProjectMember)
	bob := e.signInAs(t, "bob", core.RoleProjectMember)
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAnokn9aO4MtDu/yYqgcCuO3u9hSFq72otkAbioZ5V8r test"
	resp := e.postAs(t, ada, "/account/push-keys", url.Values{"label": {"laptop"}, "public_key": {key}})
	if b := body(t, resp); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add key = %d %s", resp.StatusCode, b)
	}
	wantEvent(t, e, core.SecurityChange, "ada", "push key", "laptop")

	n := len(securityEvents(t, e))
	body(t, e.postAs(t, bob, "/account/push-keys/1/delete", nil))
	if got := len(securityEvents(t, e)); got != n {
		t.Error("deleting someone else's key was recorded")
	}
	body(t, e.postAs(t, ada, "/account/push-keys/1/delete", nil))
	wantEvent(t, e, core.SecurityChange, "ada", "push key", "laptop", "removed")
}

// A new route that changes something is either in the table or here on
// purpose, so one can't be left out of the log by accident.
func TestEveryChangingRouteIsRecordedOrExempt(t *testing.T) {
	exempt := []string{
		// What an app is and runs, which its deployments and pages show.
		"POST /apps", "POST /templates/{id}", "POST /projects", "POST /projects/{id}/settings",
		"POST /projects/{id}/env", "POST /projects/{id}/env/delete", "POST /projects/{id}/databases",
		"POST /databases/{id}/start", "POST /databases/{id}/stop", "POST /databases/{id}/settings",
		"POST /apps/{id}/deploy", "POST /apps/{id}/settings", "POST /apps/{id}/limits", "POST /apps/{id}/kind",
		"POST /apps/{id}/source", "POST /apps/{id}/volumes", "POST /apps/{id}/volumes/{volumeID}",
		"POST /apps/{id}/volumes/{volumeID}/delete", "POST /apps/{id}/env", "POST /apps/{id}/env/delete",
		"POST /apps/{id}/attachments", "POST /apps/{id}/attachments/{attachmentID}/delete",
		"POST /apps/{id}/previews/{previewID}/destroy", "POST /apps/{id}/stop", "POST /apps/{id}/restart",
		"POST /deployments/{id}/cancel", "POST /deployments/{id}/rollback",
		"POST /backups", "POST /backups/{id}/run", "POST /backups/{id}/toggle", "POST /backups/{id}/delete",
		// Nothing about who can do what.
		"POST /settings/destinations/{id}/test", "POST /settings/state-backup/run", "POST /settings/restore/dismiss",
		"POST /settings/branding", "POST /settings/branding/reset", "POST /settings/branding/preview",
		"POST /settings/update/check",
	}
	e := newSecurityEnv(t, func(s *Server) { s.SetGitHTTP(GitHTTPOptions{DefaultDays: 7, MaxDays: 30}) })
	seen := map[string]bool{}
	for _, rt := range e.srv.routes() {
		seen[rt.pattern] = true
		if rt.level == levelPublic || strings.HasPrefix(rt.pattern, "GET ") {
			continue
		}
		_, recorded := recordedChanges[rt.pattern]
		if recorded == slices.Contains(exempt, rt.pattern) {
			t.Errorf("%s: recorded = %v; it must be in recordedChanges or exempt here, and not both", rt.pattern, recorded)
		}
	}
	for p := range recordedChanges {
		// The update routes exist only where updates are installed.
		if !seen[p] {
			t.Errorf("recordedChanges names %s, which is no route", p)
		}
	}
}

func TestSecurityPage(t *testing.T) {
	e := newSecurityEnv(t)
	boss := e.signInAs(t, "boss", core.RoleSystemAdmin)
	member := e.signInAs(t, "ada", core.RoleProjectAdmin)
	ctx := context.Background()
	add := func(kind, detail string) {
		t.Helper()
		if err := e.store.AddSecurityEvent(ctx, core.SecurityEvent{At: time.Now(), Kind: kind, Account: "zed", Addr: "198.51.100.7", Detail: detail}); err != nil {
			t.Fatal(err)
		}
	}
	add(core.SecurityChange, "oldest <b>one</b>")
	for range securityPageSize {
		add(core.SecuritySignInFailed, "wrong password")
	}

	resp := e.getAs(t, member, "/security")
	if resp.Body.Close(); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a project admin gets %d, want 403", resp.StatusCode)
	}
	page := body(t, e.getAs(t, boss, "/security"))
	if !strings.Contains(page, "198.51.100.7") || !strings.Contains(page, "wrong password") || strings.Contains(page, "oldest") {
		t.Errorf("first page = %s", page)
	}
	if !strings.Contains(page, "before=2") {
		t.Error("no link to older events")
	}
	if page := body(t, e.getAs(t, boss, "/security?before=2")); !strings.Contains(page, "oldest &lt;b&gt;one") {
		t.Errorf("older page = %s", page)
	}
	if page := body(t, e.getAs(t, boss, "/security?show=changes")); !strings.Contains(page, "oldest") || strings.Contains(page, "wrong password") {
		t.Errorf("changes = %s", page)
	}
}

func TestSecurityLogRecordsSSOSignIns(t *testing.T) {
	fake := fakeIdentity("sub-1", "dana@example.com")
	fake.Identity.Groups = []string{"outhaul-admins"}
	e := ssoLoginEnv(t, fake)
	captureLog(t)
	e.srv.SetSecurityLog(seclog.New(e.store, time.Now), func(*http.Request) netip.Addr { return netip.MustParseAddr(securityTestAddr) })
	e.srv.ssoEnv.RoleGroups = []core.GroupRole{{Group: "outhaul-admins", Role: core.RoleSystemAdmin}}

	newBrowser(e).signIn(t)
	wantEvent(t, e, core.SecuritySignIn, "dana@example.com", "SSO")
	list := securityEvents(t, e)
	if len(list) != 2 || list[1].Kind != core.SecurityChange || !strings.Contains(list[1].Detail, "System admin") || strings.Contains(list[1].Detail, "outhaul-admins") {
		t.Errorf("role change = %+v", list)
	}

	b := newBrowser(e)
	state := b.start(t)
	body(t, b.callback(t, url.Values{"state": {state}, "error": {"access_denied"}}))
	wantEvent(t, e, core.SecuritySignInFailed, "", "provider refused")
}

func TestSecurityLogRecordsRouteSignIns(t *testing.T) {
	e := gateSignInEnv(t)
	captureLog(t)
	e.srv.SetSecurityLog(seclog.New(e.store, time.Now), func(*http.Request) netip.Addr { return netip.MustParseAddr(securityTestAddr) })
	passwordAccount(t, e, "nora", core.RoleNone, "supersecret")
	rd := "https://" + gateWikiHost + "/"
	body(t, newBrowser(e).post(t, "/gate/sign-in", signInForm("nora", "wrong password", rd, testNonce)))
	wantEvent(t, e, core.SecuritySignInFailed, "nora", gateWikiHost)
	body(t, newBrowser(e).post(t, "/gate/sign-in", signInForm("nora", "supersecret", rd, testNonce)))
	wantEvent(t, e, core.SecuritySignIn, "nora", gateWikiHost)
}

// The save answers 500 when the deploy that applies it can't be queued, but
// the row is open all the same.
func TestSecurityLogRecordsADomainSavedWithAnError(t *testing.T) {
	e := newSecurityEnv(t)
	s := seedProject(t, e, "alpha")
	ctx := context.Background()
	d := s.Domain
	d.Protected = true
	if err := e.store.UpdateDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	h := e.srv.recordChange(changedDomain, func(w http.ResponseWriter, r *http.Request) {
		d.Protected = false
		if err := e.store.UpdateDomain(ctx, d); err != nil {
			t.Error(err)
		}
		http.Error(w, "The domain change was saved, but", http.StatusInternalServerError)
	})
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.SetPathValue("id", itoa(s.App.ID))
	req.SetPathValue("domainID", itoa(d.ID))
	h(httptest.NewRecorder(), withUser(req, core.User{Username: "boss", SignIn: core.SignInPassword}))
	wantEvent(t, e, core.SecurityChange, "boss", "sign-in no longer required")
}
