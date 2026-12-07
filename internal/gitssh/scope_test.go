package gitssh

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/seclog"
	"github.com/outhaul-dev/outhaul/internal/sshkey"
	"github.com/outhaul-dev/outhaul/internal/store"
	"golang.org/x/crypto/ssh"
)

// limitedKeyFor registers a key owned by userID and limited to the apps. It
// returns the key's fingerprint and the file holding its private half.
func limitedKeyFor(t *testing.T, st *store.Store, userID int64, apps ...core.App) (fp, keyFile string) {
	t.Helper()
	priv, pub, err := sshkey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pub))
	if err != nil {
		t.Fatal(err)
	}
	fp = ssh.FingerprintSHA256(pk)
	var scope core.PushScope
	for _, a := range apps {
		scope.Apps = append(scope.Apps, core.ScopedApp{ID: a.ID})
	}
	if _, err := st.AddPushKey(context.Background(), core.PushKey{
		Label: "ci", PublicKey: pub, Fingerprint: fp, UserID: userID, PushScope: scope,
	}); err != nil {
		t.Fatal(err)
	}
	return fp, writeKeyFile(t, priv)
}

// pushAppIn makes a push-source app in the project.
func pushAppIn(t *testing.T, st *store.Store, name string, projectID int64) core.App {
	t.Helper()
	app, err := st.CreateApp(context.Background(), core.App{Name: name, Source: core.SourcePush, ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func TestAuthorizeAKeyLimitedToApps(t *testing.T) {
	ctx := context.Background()
	srv, st, _ := testServer(t)
	p, err := st.CreateProject(ctx, core.Project{Name: "p"})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := st.CreateProject(ctx, core.Project{Name: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	api, web := pushAppIn(t, st, "api", p.ID), pushAppIn(t, st, "web", p.ID)
	far := pushAppIn(t, st, "far", elsewhere.ID)

	member := newUser(t, st, core.RoleProjectMember)
	for _, id := range []int64{p.ID, core.DefaultProjectID} {
		if err := st.AddProjectMember(ctx, id, member.ID); err != nil {
			t.Fatal(err)
		}
	}
	fp, _ := limitedKeyFor(t, st, member.ID, api)
	// A scope never adds to what its owner may do.
	farFP, _ := limitedKeyFor(t, st, member.ID, far)

	cases := []struct {
		name           string
		fp             string
		project, appID int64
		want           error
	}{
		{"the app it is limited to", fp, p.ID, api.ID, nil},
		{"another app in the same project", fp, p.ID, web.ID, errKeyLimited},
		{"a name no app has", fp, core.DefaultProjectID, 0, errKeyLimited},
		// The same answer as for any other name, so the key learns nothing
		// about what exists in projects its owner isn't on.
		{"an app in a project its owner isn't on", fp, elsewhere.ID, far.ID, errKeyLimited},
		{"its own app, in a project its owner isn't on", farFP, elsewhere.ID, far.ID, errPushDenied},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := srv.authorize(ctx, c.fp, c.project, c.appID); !errors.Is(err, c.want) {
				t.Fatalf("authorize = %v; want %v", err, c.want)
			}
		})
	}

	t.Run("after its app is deleted", func(t *testing.T) {
		if err := st.DeleteApp(ctx, api.ID); err != nil {
			t.Fatal(err)
		}
		if err := srv.authorize(ctx, fp, p.ID, web.ID); !errors.Is(err, errKeyLimited) {
			t.Fatalf("authorize = %v; want errKeyLimited", err)
		}
	})
}

func TestALimitedKeyOverSSH(t *testing.T) {
	srv, st, gitRoot := testServer(t, func(s *Server, st *store.Store) { s.SetSecurityLog(seclog.New(st, time.Now)) })
	addr := srv.Addr()
	api := pushAppIn(t, st, "api", core.DefaultProjectID)
	pushAppIn(t, st, "web", core.DefaultProjectID)
	admin := newUser(t, st, core.RoleSystemAdmin)
	_, keyFile := limitedKeyFor(t, st, admin.ID, api)
	env := gitEnv(keyFile, addr)
	local := commitIn(t, env)

	if out, err := runGit(env, local, "push", remoteURL(addr, "api"), "main"); err != nil {
		t.Fatalf("push to the app the key is limited to: %v\n%s", err, out)
	}

	for _, name := range []string{"web", "fresh"} {
		for _, args := range [][]string{{"push", remoteURL(addr, name), "main"}, {"ls-remote", remoteURL(addr, name)}} {
			out, err := runGit(env, local, args...)
			if err == nil {
				t.Fatalf("git %s %s by a key limited to api was let through:\n%s", args[0], name, out)
			}
			if want := "outhaul: this push key is limited to other apps, so it can't use '" + name + "'"; !strings.Contains(out, want) {
				t.Errorf("git %s %s printed %q; want %q", args[0], name, out, want)
			}
		}
		if _, err := os.Stat(filepath.Join(gitRoot, name+".git")); !os.IsNotExist(err) {
			t.Errorf("a refused request made %s.git; stat err = %v", name, err)
		}
	}

	// One accepted push and four refusals, each recorded as not allowed.
	var denied int
	for _, e := range waitEvents(t, st, 5) {
		if e.Kind != core.SecurityGitDenied {
			continue
		}
		denied++
		if e.Account != admin.Display() || !strings.Contains(e.Detail, `push key "ci"`) || !strings.Contains(e.Detail, "limited to api") {
			t.Errorf("denied event = %+v; want the account, the key and what it is limited to", e)
		}
	}
	if denied != 4 {
		t.Errorf("%d refusals recorded, want 4", denied)
	}
}

// A key removed between the refusal and the log line must not be recorded as
// limited to every app.
func TestALimitedRefusalOfAKeyRemovedSince(t *testing.T) {
	srv, st, _ := testServer(t, func(s *Server, st *store.Store) { s.SetSecurityLog(seclog.New(st, time.Now)) })
	srv.recordLimited(context.Background(), "SHA256:removed", netip.MustParseAddr("203.0.113.9"), "web")
	e := waitEvents(t, st, 1)[0]
	if e.Kind != core.SecurityGitDenied || strings.Contains(e.Detail, "every app") ||
		!strings.Contains(e.Detail, "may not use web: the key is limited to other apps") {
		t.Errorf("event = %+v; want a refusal that names no scope", e)
	}
}
