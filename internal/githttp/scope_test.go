package githttp

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/seclog"
)

// limitedToken is a live token of u's, labelled "ci" and limited to the apps.
func (h *harness) limitedToken(u core.User, apps ...core.App) string {
	h.t.Helper()
	ids := make([]int64, len(apps))
	for i, a := range apps {
		ids[i] = a.ID
	}
	now := time.Now()
	raw, _, err := h.st.CreatePushToken(context.Background(), u.ID, "ci", now, now.Add(7*24*time.Hour), ids...)
	if err != nil {
		h.t.Fatalf("CreatePushToken: %v", err)
	}
	return raw
}

func limitedRefusal(name string) string {
	return "outhaul: this push token is limited to other apps, so it can't use '" + name + "'\n"
}

func TestATokenLimitedToApps(t *testing.T) {
	h := newHarness(t)
	h.h.o.Security = seclog.New(h.st, h.clock.now)
	ctx := context.Background()
	api := h.pushApp("api")
	h.pushApp("web")
	elsewhere, err := h.st.CreateProject(ctx, core.Project{Name: "Elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.CreateApp(ctx, core.App{Name: "far", Source: core.SourcePush, Branch: "main",
		Kind: core.KindNixpacks, ProjectID: elsewhere.ID}); err != nil {
		t.Fatal(err)
	}
	mo := h.account("mo", core.RoleProjectMember, core.DefaultProjectID)
	tok := h.limitedToken(mo, api)

	// The app it was made for: push, then fetch.
	work := workTree(t)
	mustGit(t, work, tok, "push", h.remote("api"), "main")
	mustGit(t, work, tok, "ls-remote", h.remote("api"))

	// Everything else gets one answer, whether the name is another app of the
	// owner's, an app in a project the owner isn't on, or no app at all: the
	// token learns nothing about which names exist.
	for _, name := range []string{"web", "far", "ghost"} {
		for _, c := range []refusal{
			{name: "a push", path: "/git/" + name + ".git/info/refs?service=git-receive-pack"},
			{name: "a fetch", path: "/git/" + name + ".git/info/refs?service=git-upload-pack"},
			{name: "a push that skips the first request", method: http.MethodPost, path: "/git/" + name + ".git/git-receive-pack",
				opts: []reqOpt{withHeader("Content-Type", "application/x-git-receive-pack-request")}},
		} {
			c.name += " to " + name
			c.opts = append(c.opts, basic(tok))
			c.status, c.exact = http.StatusForbidden, limitedRefusal(name)
			t.Run(c.name, func(t *testing.T) { h.check(t, c) })
		}
	}
	if h.repos.Exists("ghost") {
		t.Error("a refused push created a repository")
	}
	if _, err := h.st.GetAppByName(ctx, "ghost"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetAppByName(ghost) = %v, want no rows", err)
	}

	// What git prints, and what the security log keeps.
	out, err := git(t, work, tok, "push", h.remote("web"), "main")
	if err == nil {
		t.Fatalf("a token limited to api pushed to web:\n%s", out)
	}
	if !strings.Contains(out, strings.TrimSpace(limitedRefusal("web"))) {
		t.Errorf("git didn't print the refusal:\n%s", out)
	}
	events, err := h.st.ListSecurityEvents(ctx, []string{core.SecurityGitDenied}, 0, 100)
	if err != nil || len(events) == 0 {
		t.Fatalf("denied events = %v, %v; want some", events, err)
	}
	if e := events[0]; e.Account != "mo" || e.Detail != `HTTPS, push token "ci": may not use web: the token is limited to api` {
		t.Errorf("denied event = %+v", e)
	}

	// A scope never adds to what its owner may do.
	if err := h.st.SetUserRole(ctx, mo.ID, core.RoleProjectViewer); err != nil {
		t.Fatal(err)
	}
	h.check(t, refusal{path: receiveRefs, opts: []reqOpt{basic(tok)}, status: http.StatusForbidden,
		exact: "outhaul: you don't have permission to use 'api'\n"})
}

// A token made for one app must not start working on every app when that app
// is deleted.
func TestATokenWhoseAppWasDeleted(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	api := h.pushApp("api")
	h.pushApp("web")
	tok := h.limitedToken(h.account("root", core.RoleSystemAdmin), api)
	if err := h.st.DeleteApp(ctx, api.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "web", "ghost"} {
		h.check(t, refusal{path: "/git/" + name + ".git/info/refs?service=git-receive-pack", opts: []reqOpt{basic(tok)},
			status: http.StatusForbidden, exact: limitedRefusal(name)})
	}
	if h.repos.Exists("ghost") {
		t.Error("a refused push created a repository")
	}
}
