package gitssh

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/seclog"
	"github.com/outhaul-dev/outhaul/internal/store"
)

func waitEvents(t *testing.T, st *store.Store, n int) []core.SecurityEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		list, err := st.ListSecurityEvents(context.Background(), nil, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) >= n {
			return list
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d events, want %d: %+v", len(list), n, list)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSecurityLogRecordsKeys(t *testing.T) {
	srv, st, _ := testServer(t, func(s *Server, st *store.Store) { s.SetSecurityLog(seclog.New(st, time.Now)) })
	addr := srv.Addr()

	// One refused connection is one event, however many keys it offered.
	if _, err := runGit(gitEnv(unregisteredKey(t), addr), "", "ls-remote", remoteURL(addr, "api")); err == nil {
		t.Fatal("an unknown key was let in")
	}
	got := waitEvents(t, st, 1)[0]
	if got.Kind != core.SecurityGitRefused || got.Account != "" || got.Addr != "127.0.0.1" || !strings.Contains(got.Detail, "SHA256:") {
		t.Errorf("refused = %+v", got)
	}

	ada := newUser(t, st, core.RoleSystemAdmin)
	if out, err := runGit(gitEnv(registerKeyFor(t, st, ada.ID), addr), "", "ls-remote", remoteURL(addr, "api")); err != nil {
		t.Fatalf("ls-remote: %v\n%s", err, out)
	}
	got = waitEvents(t, st, 2)[0]
	if got.Kind != core.SecurityGit || got.Account != ada.Display() || got.Addr != "127.0.0.1" || !strings.Contains(got.Detail, "api") {
		t.Errorf("accepted = %+v", got)
	}

	eve := newUser(t, st, core.RoleProjectViewer)
	if _, err := runGit(gitEnv(registerKeyFor(t, st, eve.ID), addr), "", "ls-remote", remoteURL(addr, "api")); err == nil {
		t.Fatal("a viewer was let in")
	}
	list := waitEvents(t, st, 3)
	if got = list[0]; got.Kind != core.SecurityGitDenied || got.Account != eve.Display() {
		t.Errorf("denied = %+v", got)
	}
	if len(list) != 3 {
		t.Errorf("%d events, want 3: %+v", len(list), list)
	}
}
