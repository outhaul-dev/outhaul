package store

import (
	"context"
	"strings"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// AddSecurityEvent appends one line to the security log.
func (s *Store) AddSecurityEvent(ctx context.Context, e core.SecurityEvent) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO security_events (at, kind, account, addr, detail) VALUES (?, ?, ?, ?, ?)`,
		e.At.UnixMilli(), e.Kind, e.Account, e.Addr, e.Detail)
	return err
}

// ListSecurityEvents returns up to limit events, newest first: only those of
// kinds when any are given, and only those older than the event before when it
// isn't 0.
func (s *Store) ListSecurityEvents(ctx context.Context, kinds []string, before int64, limit int) ([]core.SecurityEvent, error) {
	query := `SELECT id, at, kind, account, addr, detail FROM security_events WHERE (? = 0 OR id < ?)`
	args := []any{before, before}
	if len(kinds) > 0 {
		query += ` AND kind IN (?` + strings.Repeat(`, ?`, len(kinds)-1) + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.SecurityEvent
	for rows.Next() {
		var e core.SecurityEvent
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Kind, &e.Account, &e.Addr, &e.Detail); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneSecurityEvents deletes events from before cutoff, and all but the
// newest keep of each kind. The count is per kind so that a flood of failed
// sign-ins can't push out the record of who changed what.
func (s *Store) PruneSecurityEvents(ctx context.Context, cutoff time.Time, keep int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM security_events WHERE at < ?`, cutoff.UnixMilli()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM security_events WHERE id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (PARTITION BY kind ORDER BY id DESC) AS n FROM security_events
			) WHERE n > ?)`, keep)
	return err
}
