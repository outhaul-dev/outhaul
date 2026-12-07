package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// ErrPushScopeApp means a push key or push token was to be limited to an app
// that doesn't exist.
var ErrPushScopeApp = errors.New("push scope: no such app")

// pushScopeTable is where one kind of credential keeps the apps it is limited
// to: the table, and its column for the credential's id.
type pushScopeTable struct{ table, owner string }

var (
	pushKeyScopes   = pushScopeTable{"push_key_apps", "key_id"}
	pushTokenScopes = pushScopeTable{"push_token_apps", "token_id"}
)

// save limits the credential to the apps, each once, and returns them by name.
// It runs in the transaction that inserts the credential, so a refused app
// leaves nothing behind.
func (p pushScopeTable) save(ctx context.Context, tx *sql.Tx, id int64, appIDs []int64) ([]core.ScopedApp, error) {
	var apps []core.ScopedApp
	seen := map[int64]bool{}
	for _, appID := range appIDs {
		if seen[appID] {
			continue
		}
		seen[appID] = true
		var name string
		err := tx.QueryRowContext(ctx, `SELECT name FROM apps WHERE id = ?`, appID).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPushScopeApp
		}
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO `+p.table+` (`+p.owner+`, app_id) VALUES (?, ?)`, id, appID); err != nil {
			return nil, err
		}
		apps = append(apps, core.ScopedApp{ID: appID, Name: name})
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	return apps, nil
}

// load returns the apps of the credentials that where selects, by name, keyed
// by the credential's id. where is "" for every credential, or a clause over
// s, the scope table. The caller's own rows must be closed first: the store
// has one connection.
func (p pushScopeTable) load(ctx context.Context, db *sql.DB, where string, args ...any) (map[int64][]core.ScopedApp, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT s.`+p.owner+`, a.id, a.name FROM `+p.table+` s JOIN apps a ON a.id = s.app_id `+where+` ORDER BY a.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]core.ScopedApp{}
	for rows.Next() {
		var id int64
		var app core.ScopedApp
		if err := rows.Scan(&id, &app.ID, &app.Name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], app)
	}
	return out, rows.Err()
}

// one returns the apps of a single credential.
func (p pushScopeTable) one(ctx context.Context, db *sql.DB, id int64) ([]core.ScopedApp, error) {
	apps, err := p.load(ctx, db, `WHERE s.`+p.owner+` = ?`, id)
	return apps[id], err
}

// scopedAppIDs is the ids of a scope's apps, as a caller gave them.
func scopedAppIDs(apps []core.ScopedApp) []int64 {
	ids := make([]int64, len(apps))
	for i, a := range apps {
		ids[i] = a.ID
	}
	return ids
}
