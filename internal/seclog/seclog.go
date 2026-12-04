// Package seclog writes the security log: who signed in, who was refused, and
// who changed what. Each event is a row in the database, for the Security
// page, and one line in Outhaul's own log, for tools such as fail2ban.
package seclog

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"sync"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
)

const (
	// KeepFor is how long an event is kept.
	KeepFor = 90 * 24 * time.Hour
	// KeepEach is how many events of one kind are kept.
	KeepEach = 10_000

	// Refusals cost a stranger nothing to cause, so only this many are
	// recorded one by one each minute, per address and in all. The rest are
	// counted, and the count is recorded when the minute is over.
	perAddress = 10
	perMinute  = 100

	pruneEvery   = time.Hour
	writeTimeout = 5 * time.Second
)

// Store keeps the events (*store.Store satisfies it).
type Store interface {
	AddSecurityEvent(ctx context.Context, e core.SecurityEvent) error
	PruneSecurityEvents(ctx context.Context, cutoff time.Time, keep int) error
}

// Recorder records security events. A nil Recorder records nothing, which is
// how the log is turned off.
type Recorder struct {
	st  Store
	now func() time.Time

	mu      sync.Mutex
	started time.Time          // when the current minute of refusals began
	byAddr  map[netip.Addr]int // refusals recorded this minute, per address
	written int                // and in all
	skipped int                // refusals this minute that weren't
	pruned  time.Time
}

// New returns a Recorder that writes to st and reads the time from now.
func New(st Store, now func() time.Time) *Recorder {
	return &Recorder{st: st, now: now, byAddr: map[netip.Addr]int{}}
}

// refusal reports whether someone who hasn't signed in can cause kind.
func refusal(kind string) bool {
	return kind == core.SecuritySignInFailed || kind == core.SecurityGitRefused
}

// Record writes one event. It never fails the request it is about: an event
// that can't be stored is still logged. detail and account must hold no
// secret, and account only the name of an account that exists: people type
// passwords into the username box.
func (r *Recorder) Record(ctx context.Context, kind, account string, addr netip.Addr, detail string) {
	if r == nil {
		return
	}
	r.Flush(ctx)
	addr = addr.WithZone("").Unmap()
	now := r.now()
	if refusal(kind) && !r.allow(now, addr) {
		return
	}
	e := core.SecurityEvent{At: now, Kind: kind, Account: account, Detail: detail}
	if addr.IsValid() {
		e.Addr = addr.String()
	}
	r.write(ctx, e)
}

// Flush records how many refusals the last minute left out, once it is over.
func (r *Recorder) Flush(ctx context.Context) {
	if r == nil {
		return
	}
	now := r.now()
	r.mu.Lock()
	var skipped int
	var started time.Time
	if now.Sub(r.started) >= time.Minute {
		skipped, started = r.skipped, r.started
		r.started, r.written, r.skipped = now, 0, 0
		clear(r.byAddr)
	}
	r.mu.Unlock()
	if skipped > 0 {
		r.write(ctx, core.SecurityEvent{At: now, Kind: core.SecuritySignInFailed,
			Detail: fmt.Sprintf("%d more refused attempts in the minute from %s were not recorded one by one", skipped, started.UTC().Format("15:04:05 UTC"))})
	}
}

// allow counts a refusal from addr, and reports whether to record it.
func (r *Recorder) allow(now time.Time, addr netip.Addr) bool {
	// One network hands out a whole IPv6 /64, so it counts as one address.
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			addr = p.Addr()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The total is checked first, so byAddr never holds more than perMinute.
	if r.written >= perMinute || r.byAddr[addr] >= perAddress {
		r.skipped++
		return false
	}
	r.written++
	r.byAddr[addr]++
	return true
}

// write logs e and stores it. The address comes before everything a visitor
// has a say in, and the rest is quoted, so a line can't be forged.
func (r *Recorder) write(ctx context.Context, e core.SecurityEvent) {
	addr := e.Addr
	if addr == "" {
		addr = "-"
	}
	log.Printf("security: %s addr=%s account=%q detail=%q", e.Kind, addr, e.Account, e.Detail)

	// The event happened even if the browser has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if err := r.st.AddSecurityEvent(ctx, e); err != nil {
		log.Printf("seclog: store an event: %v", err)
		return
	}
	r.mu.Lock()
	due := r.pruned.IsZero() || e.At.Sub(r.pruned) >= pruneEvery
	if due {
		r.pruned = e.At
	}
	r.mu.Unlock()
	if due {
		if err := r.st.PruneSecurityEvents(ctx, e.At.Add(-KeepFor), KeepEach); err != nil {
			log.Printf("seclog: prune: %v", err)
		}
	}
}
