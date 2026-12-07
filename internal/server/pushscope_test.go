package server

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// scopeFixture is two projects: alpha holds the push apps api and web and one
// app that isn't a push app, and beta holds the push app far.
type scopeFixture struct {
	alpha, beta         core.Project
	api, web, site, far core.App
}

func seedPushApps(t *testing.T, e *testEnv) scopeFixture {
	t.Helper()
	ctx := context.Background()
	var f scopeFixture
	project := func(name string) core.Project {
		p, err := e.store.CreateProject(ctx, core.Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	app := func(a core.App) core.App {
		a, err := e.store.CreateApp(ctx, a)
		if err != nil {
			t.Fatalf("CreateApp(%s): %v", a.Name, err)
		}
		return a
	}
	f.alpha, f.beta = project("alpha"), project("beta")
	f.api = app(core.App{Name: "api", Source: core.SourcePush, ProjectID: f.alpha.ID})
	f.web = app(core.App{Name: "web", Source: core.SourcePush, ProjectID: f.alpha.ID})
	f.site = app(core.App{Name: "site", RepoURL: "https://example.com/site.git", ProjectID: f.alpha.ID})
	f.far = app(core.App{Name: "far", Source: core.SourcePush, ProjectID: f.beta.ID})
	return f
}

// scopeBox is the checkbox that limits a key or token to the app.
func scopeBox(a core.App) string {
	return `name="app" value="` + itoa(a.ID) + `"`
}

func limitedScope(apps ...core.App) core.PushScope {
	s := core.PushScope{Scoped: true}
	for _, a := range apps {
		s.Apps = append(s.Apps, core.ScopedApp{ID: a.ID, Name: a.Name})
	}
	return s
}

func TestAccountPageOffersThePushAppsYouCanPushTo(t *testing.T) {
	e := newGitHTTPEnv(t)
	f := seedPushApps(t, e)
	cases := []struct {
		name string
		tok  string
		want []core.App
	}{
		{"a member of alpha", e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID), []core.App{f.api, f.web}},
		{"a system admin", e.signInAs(t, "root", core.RoleSystemAdmin), []core.App{f.api, f.web, f.far}},
		{"a viewer of alpha", e.signInAs(t, "vi", core.RoleProjectViewer, f.alpha.ID), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page := body(t, e.getAs(t, c.tok, "/account"))
			offered := map[int64]bool{}
			for _, a := range c.want {
				offered[a.ID] = true
			}
			for _, a := range []core.App{f.api, f.web, f.site, f.far} {
				// Once on the key form and once on the token form.
				want := 0
				if offered[a.ID] {
					want = 2
				}
				if got := strings.Count(page, scopeBox(a)); got != want {
					t.Errorf("%s is offered %d times, want %d", a.Name, got, want)
				}
			}
		})
	}
}

func TestCreateAPushTokenLimitedToApps(t *testing.T) {
	e := newGitHTTPEnv(t)
	f := seedPushApps(t, e)
	tok := e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID)
	resp := e.postAs(t, tok, "/account/push-tokens", url.Values{
		"label": {"ci"}, "days": {"7"}, "app": {itoa(f.web.ID), itoa(f.api.ID)},
	})
	html := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, html)
	}
	found := pushTokenRE.FindAllString(html, -1)
	if len(found) != 1 {
		t.Fatalf("found %d tokens in the page", len(found))
	}
	pt, ok, err := e.store.FindPushToken(context.Background(), found[0])
	if err != nil || !ok {
		t.Fatalf("FindPushToken: ok=%v err=%v", ok, err)
	}
	if want := limitedScope(f.api, f.web); !reflect.DeepEqual(pt.PushScope, want) {
		t.Errorf("scope = %+v, want %+v", pt.PushScope, want)
	}
	if !strings.Contains(html, "<td>api, web</td>") {
		t.Error("the page doesn't name the apps the new token is limited to")
	}
}

func TestAddAPushKeyLimitedToApps(t *testing.T) {
	e := newTestEnv(t)
	f := seedPushApps(t, e)
	tok := e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID)
	resp := e.postAs(t, tok, "/account/push-keys", url.Values{
		"label": {"ci"}, "public_key": {testKeyA}, "app": {itoa(f.api.ID)},
	})
	if b := body(t, resp); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", resp.StatusCode, b)
	}
	keys, err := e.store.ListPushKeysForUser(context.Background(), userID(t, e, "ada"))
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %v, %v; want one", keys, err)
	}
	if want := limitedScope(f.api); !reflect.DeepEqual(keys[0].PushScope, want) {
		t.Errorf("scope = %+v, want %+v", keys[0].PushScope, want)
	}
	if page := body(t, e.getAs(t, tok, "/account")); !strings.Contains(page, "<td>api</td>") {
		t.Error("the page doesn't name the app the key is limited to")
	}
}

// A key or token can be limited only to what the form offered, and a refusal
// says the same whatever was wrong, so it tells nothing about other projects.
func TestPushScopeRefusals(t *testing.T) {
	e := newGitHTTPEnv(t)
	f := seedPushApps(t, e)
	ctx := context.Background()
	preview, err := e.store.CreateApp(ctx, core.App{Name: "api-pr-1", Source: core.SourcePush, ProjectID: f.alpha.ID,
		ParentID: f.api.ID, Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	ada := e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID)
	vi := e.signInAs(t, "vi", core.RoleProjectViewer, f.alpha.ID)

	cases := []struct {
		name string
		tok  string
		apps []string
	}{
		{"an app in a project you aren't on", ada, []string{itoa(f.far.ID)}},
		{"one you can use and one you can't", ada, []string{itoa(f.api.ID), itoa(f.far.ID)}},
		{"an app that isn't a push app", ada, []string{itoa(f.site.ID)}},
		{"a preview", ada, []string{itoa(preview.ID)}},
		{"an id no app has", ada, []string{"99999"}},
		{"not an id", ada, []string{"api"}},
		{"an empty value", ada, []string{""}},
		{"a viewer, who can push to nothing", vi, []string{itoa(f.api.ID)}},
	}
	forms := []struct {
		path string
		form url.Values
	}{
		{"/account/push-tokens", url.Values{"label": {"ci"}, "days": {"7"}}},
		{"/account/push-keys", url.Values{"label": {"ci"}, "public_key": {testKeyA}}},
	}
	for _, c := range cases {
		for _, fm := range forms {
			t.Run(c.name+", "+fm.path, func(t *testing.T) {
				form := url.Values{"app": c.apps}
				for k, v := range fm.form {
					form[k] = v
				}
				resp := e.postAs(t, c.tok, fm.path, form)
				html := body(t, resp)
				if resp.StatusCode != http.StatusBadRequest {
					t.Errorf("status = %d, want 400", resp.StatusCode)
				}
				if !strings.Contains(html, "Choose the apps from the list.") || pushTokenRE.MatchString(html) {
					t.Errorf("want the refusal and no token on the page")
				}
			})
		}
	}
	for _, name := range []string{"ada", "vi"} {
		uid := userID(t, e, name)
		if n := tokenCount(t, e, uid); n != 0 {
			t.Errorf("%s has %d tokens after the refusals", name, n)
		}
		if keys, err := e.store.ListPushKeysForUser(ctx, uid); err != nil || len(keys) != 0 {
			t.Errorf("%s has keys after the refusals: %v, %v", name, keys, err)
		}
	}
}

func TestPagesNameWhatEachCredentialIsLimitedTo(t *testing.T) {
	e := newGitHTTPEnv(t)
	f := seedPushApps(t, e)
	ctx := context.Background()
	root := e.signInAs(t, "root", core.RoleSystemAdmin)
	uid := userID(t, e, "root")
	now := time.Now()
	if _, _, err := e.store.CreatePushToken(ctx, uid, "everywhere", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.CreatePushToken(ctx, uid, "ci", now, now.Add(time.Hour), f.api.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddPushKey(ctx, core.PushKey{UserID: uid, Label: "runner", Fingerprint: "SHA256:runner", PublicKey: testKeyA,
		PushScope: core.PushScope{Apps: []core.ScopedApp{{ID: f.api.ID}}}}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/account", "/users"} {
		page := body(t, e.getAs(t, root, path))
		for _, want := range []string{`<td class="muted">every app</td>`, "<td>api</td>"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
	}

	// Once its app is gone, a limited key or token works on nothing, and the
	// pages say so instead of showing an empty cell.
	if err := e.store.DeleteApp(ctx, f.api.ID); err != nil {
		t.Fatal(err)
	}
	account := body(t, e.getAs(t, root, "/account"))
	if got := strings.Count(account, "no app: the ones it was limited to are deleted"); got != 2 {
		t.Errorf("/account says a credential works on no app %d times, want 2 (the key and the token)", got)
	}
	if users := body(t, e.getAs(t, root, "/users")); !strings.Contains(users, "no app: the ones it was limited to are deleted") {
		t.Error("/users doesn't say the token works on no app")
	}
}

func TestSecurityLogNamesTheAppsOfALimitedCredential(t *testing.T) {
	e := newSecurityEnv(t, func(s *Server) { s.SetGitHTTP(GitHTTPOptions{DefaultDays: 7, MaxDays: 30}) })
	f := seedPushApps(t, e)
	ada := e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID)

	body(t, e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"ci"}, "days": {"7"}, "app": {itoa(f.web.ID), itoa(f.api.ID)}}))
	wantEvent(t, e, core.SecurityChange, "ada", `push token "ci" created, limited to api, web`)

	body(t, e.postAs(t, ada, "/account/push-keys", url.Values{"label": {"runner"}, "public_key": {testKeyA}, "app": {itoa(f.api.ID)}}))
	wantEvent(t, e, core.SecurityChange, "ada", `push key "runner" added, limited to api`)

	// One for every app reads as it always did.
	body(t, e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"laptop"}, "days": {"7"}}))
	wantEvent(t, e, core.SecurityChange, "ada", `push token "laptop" created`)
	if got := securityEvents(t, e)[0].Detail; strings.Contains(got, "limited") {
		t.Errorf("detail = %q for a token for every app", got)
	}

	// A refused scope makes nothing, so nothing is recorded.
	n := len(securityEvents(t, e))
	body(t, e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"sneaky"}, "days": {"7"}, "app": {itoa(f.far.ID)}}))
	if got := len(securityEvents(t, e)); got != n {
		t.Errorf("%d events after a refused token, want %d", got, n)
	}
}

// A form that is refused comes back with its apps still ticked. Otherwise a
// second try, with the label or key corrected and the ticks forgotten, would
// make a key or token for every app.
func TestARefusedFormKeepsItsTicks(t *testing.T) {
	e := newGitHTTPEnv(t)
	f := seedPushApps(t, e)
	ctx := context.Background()
	ada := e.signInAs(t, "ada", core.RoleProjectMember, f.alpha.ID)
	uid := userID(t, e, "ada")
	now := time.Now()
	if _, _, err := e.store.CreatePushToken(ctx, uid, "taken", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	const (
		tokensPanel = `<h2 class="panel-title">Push tokens</h2>`
		open        = `<details class="field-wide scope-pick" open>`
	)
	ticked := func(a core.App) string { return scopeBox(a) + " checked" }
	// halves splits the page into the push key panel and the push token panel.
	halves := func(page string) (keys, tokens string) {
		i := strings.Index(page, tokensPanel)
		if i < 0 {
			t.Fatal("the page has no push tokens panel")
		}
		return page[:i], page[i:]
	}

	// A label already used: the token form keeps its tick, the key form has none.
	resp := e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"taken"}, "days": {"7"}, "app": {itoa(f.api.ID)}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	keys, tokens := halves(page)
	if !strings.Contains(tokens, ticked(f.api)) || strings.Contains(tokens, ticked(f.web)) || !strings.Contains(tokens, open) {
		t.Error("the refused token form should come back open, with api ticked and web not")
	}
	if strings.Contains(keys, " checked") || strings.Contains(keys, open) {
		t.Error("the key form was ticked by a refused token form")
	}

	// A key that can't be added: the key form keeps its ticks.
	resp = e.postAs(t, ada, "/account/push-keys", url.Values{"label": {"ci"}, "public_key": {"not a key"},
		"app": {itoa(f.api.ID), itoa(f.web.ID)}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	keys, tokens = halves(page)
	if !strings.Contains(keys, ticked(f.api)) || !strings.Contains(keys, ticked(f.web)) || !strings.Contains(keys, open) {
		t.Error("the refused key form should come back open, with api and web ticked")
	}
	if strings.Contains(tokens, " checked") || strings.Contains(tokens, open) {
		t.Error("the token form was ticked by a refused key form")
	}

	// A choice the form didn't offer is not ticked; the ones it did offer are.
	page = body(t, e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"ci"}, "days": {"7"},
		"app": {itoa(f.api.ID), itoa(f.far.ID)}}))
	if _, tokens = halves(page); !strings.Contains(tokens, ticked(f.api)) || strings.Contains(page, scopeBox(f.far)) {
		t.Error("after a refused choice, api should stay ticked and far should not be offered")
	}

	// A form that was accepted comes back blank, for the next one.
	resp = e.postAs(t, ada, "/account/push-tokens", url.Values{"label": {"ci"}, "days": {"7"}, "app": {itoa(f.api.ID)}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(page, " checked") || strings.Contains(page, open) {
		t.Error("an accepted form came back with ticks")
	}
}
