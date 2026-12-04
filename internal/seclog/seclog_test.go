package seclog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
)

type fakeStore struct {
	events []core.SecurityEvent
	pruned int
	err    error
}

func (f *fakeStore) AddSecurityEvent(ctx context.Context, e core.SecurityEvent) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, e)
	return nil
}

func (f *fakeStore) PruneSecurityEvents(context.Context, time.Time, int) error {
	f.pruned++
	return nil
}

func capture(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &b
}

func newRecorder() (*Recorder, *fakeStore, *time.Time) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	st := &fakeStore{}
	return New(st, func() time.Time { return now }), st, &now
}

var addr = netip.MustParseAddr("203.0.113.5")

func TestNilRecorderRecordsNothing(t *testing.T) {
	logged := capture(t)
	var r *Recorder
	r.Record(context.Background(), core.SecuritySignIn, "ada", addr, "password")
	r.Flush(context.Background())
	if logged.Len() != 0 {
		t.Errorf("logged %q", logged)
	}
}

func TestRecordStoresAndLogsOneLine(t *testing.T) {
	logged := capture(t)
	r, st, now := newRecorder()
	// The browser has gone: the event is still kept.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Record(ctx, core.SecuritySignInFailed, "a\nsecurity: sign_in addr=1.2.3.4", netip.MustParseAddr("::ffff:203.0.113.5"), "wrong password")
	if len(st.events) != 1 || !st.events[0].At.Equal(*now) || st.events[0].Addr != "203.0.113.5" {
		t.Fatalf("stored %+v", st.events)
	}
	if n := strings.Count(logged.String(), "\n"); n != 1 {
		t.Errorf("logged %d lines: %q", n, logged)
	}
	// The address comes before anything a visitor can choose, so a fail2ban
	// pattern anchored on it can't be fooled.
	if !strings.Contains(logged.String(), `security: sign_in_failed addr=203.0.113.5 account="a\nsecurity`) {
		t.Errorf("line = %q", logged)
	}
}

func TestUnknownAddressIsADash(t *testing.T) {
	logged := capture(t)
	r, st, _ := newRecorder()
	r.Record(context.Background(), core.SecurityChange, "", netip.Addr{}, "x")
	if st.events[0].Addr != "" || !strings.Contains(logged.String(), "addr=- ") {
		t.Errorf("event %+v, line %q", st.events[0], logged)
	}
}

func TestFailuresAreCappedPerAddressAndCounted(t *testing.T) {
	capture(t)
	r, st, now := newRecorder()
	ctx := context.Background()
	for range perAddress + 7 {
		r.Record(ctx, core.SecuritySignInFailed, "", addr, "wrong password")
	}
	if len(st.events) != perAddress {
		t.Fatalf("stored %d, want %d", len(st.events), perAddress)
	}
	// Another address, and things only a signed-in person can do, still count.
	r.Record(ctx, core.SecuritySignInFailed, "", netip.MustParseAddr("203.0.113.9"), "wrong password")
	r.Record(ctx, core.SecurityChange, "ada", addr, "changed")
	if len(st.events) != perAddress+2 {
		t.Fatalf("stored %d, want %d", len(st.events), perAddress+2)
	}
	r.Flush(ctx) // the minute isn't over: nothing to say yet
	if len(st.events) != perAddress+2 {
		t.Fatal("flushed inside the minute")
	}
	*now = now.Add(time.Minute)
	r.Flush(ctx)
	last := st.events[len(st.events)-1]
	if last.Kind != core.SecuritySignInFailed || !strings.Contains(last.Detail, "7 more") {
		t.Errorf("summary = %+v", last)
	}
	r.Flush(ctx)
	if len(st.events) != perAddress+3 {
		t.Error("the summary was written twice")
	}
	r.Record(ctx, core.SecuritySignInFailed, "", addr, "wrong password")
	if got := st.events[len(st.events)-1].Detail; got != "wrong password" {
		t.Errorf("a new minute didn't start afresh: %q", got)
	}
}

func TestFailuresFromManyAddressesAreCapped(t *testing.T) {
	capture(t)
	r, st, _ := newRecorder()
	for i := range perMinute + 50 {
		a := netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)})
		r.Record(context.Background(), core.SecurityGitRefused, "", a, "unknown key")
	}
	if len(st.events) != perMinute || len(r.byAddr) > perMinute {
		t.Errorf("stored %d, %d addresses held, want at most %d", len(st.events), len(r.byAddr), perMinute)
	}
}

func TestIPv6IsCountedByIts64(t *testing.T) {
	capture(t)
	r, st, _ := newRecorder()
	for i := range perAddress + 5 {
		r.Record(context.Background(), core.SecuritySignInFailed, "", netip.MustParseAddr(fmt.Sprintf("2001:db8::%x", i+1)), "x")
	}
	if len(st.events) != perAddress {
		t.Errorf("stored %d, want %d", len(st.events), perAddress)
	}
}

func TestPrunesOnceAnHour(t *testing.T) {
	capture(t)
	r, st, now := newRecorder()
	ctx := context.Background()
	r.Record(ctx, core.SecurityChange, "", addr, "")
	r.Record(ctx, core.SecurityChange, "", addr, "")
	if st.pruned != 1 {
		t.Errorf("pruned %d times, want 1", st.pruned)
	}
	*now = now.Add(time.Hour)
	r.Record(ctx, core.SecurityChange, "", addr, "")
	if st.pruned != 2 {
		t.Errorf("pruned %d times, want 2", st.pruned)
	}
}

func TestAStoreFailureStillLogsTheEvent(t *testing.T) {
	logged := capture(t)
	r, st, _ := newRecorder()
	st.err = errors.New("disk full")
	r.Record(context.Background(), core.SecuritySignIn, "ada", addr, "password")
	if !strings.Contains(logged.String(), "security: sign_in addr=") || !strings.Contains(logged.String(), "disk full") {
		t.Errorf("logged %q", logged)
	}
}
