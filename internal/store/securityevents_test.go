package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
)

func addEvent(t *testing.T, s *Store, e core.SecurityEvent) {
	t.Helper()
	if err := s.AddSecurityEvent(context.Background(), e); err != nil {
		t.Fatalf("AddSecurityEvent: %v", err)
	}
}

func TestSecurityEventsListNewestFirstByKindAndPage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 10, 0, 0, 123e6, time.UTC)
	addEvent(t, s, core.SecurityEvent{At: at, Kind: core.SecuritySignIn, Account: "ada", Addr: "203.0.113.5", Detail: "password"})
	addEvent(t, s, core.SecurityEvent{At: at, Kind: core.SecuritySignInFailed, Addr: "203.0.113.6"})
	addEvent(t, s, core.SecurityEvent{At: at, Kind: core.SecurityChange, Account: "ada"})

	all, err := s.ListSecurityEvents(ctx, nil, 0, 10)
	if err != nil || len(all) != 3 {
		t.Fatalf("all = %v, %v", all, err)
	}
	if all[0].Kind != core.SecurityChange || all[2].Kind != core.SecuritySignIn {
		t.Errorf("not newest first: %v", all)
	}
	got := all[2]
	if !got.At.Equal(at) || got.Account != "ada" || got.Addr != "203.0.113.5" || got.Detail != "password" {
		t.Errorf("round trip = %+v", got)
	}
	some, err := s.ListSecurityEvents(ctx, []string{core.SecuritySignIn, core.SecuritySignInFailed}, 0, 10)
	if err != nil || len(some) != 2 {
		t.Errorf("by kind = %v, %v", some, err)
	}
	older, err := s.ListSecurityEvents(ctx, nil, all[0].ID, 1)
	if err != nil || len(older) != 1 || older[0].ID != all[1].ID {
		t.Errorf("before %d = %v, %v", all[0].ID, older, err)
	}
}

// A flood of failures must not push out the record of who changed what.
func TestPruneSecurityEventsKeepsEachKindsNewest(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	addEvent(t, s, core.SecurityEvent{At: now.Add(-91 * 24 * time.Hour), Kind: core.SecurityChange, Detail: "too old"})
	addEvent(t, s, core.SecurityEvent{At: now.Add(-89 * 24 * time.Hour), Kind: core.SecurityChange, Detail: "kept"})
	for i := range 5 {
		addEvent(t, s, core.SecurityEvent{At: now, Kind: core.SecuritySignInFailed, Detail: fmt.Sprint(i)})
	}
	if err := s.PruneSecurityEvents(ctx, now.Add(-90*24*time.Hour), 3); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListSecurityEvents(ctx, nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, e := range got {
		details = append(details, e.Detail)
	}
	if fmt.Sprint(details) != "[4 3 2 kept]" {
		t.Errorf("left = %v, want [4 3 2 kept]", details)
	}
}
