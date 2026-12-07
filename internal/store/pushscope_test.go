package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

func scopeApp(t *testing.T, s *Store, name string) core.App {
	t.Helper()
	app, err := s.CreateApp(context.Background(), core.App{Name: name, Source: core.SourcePush})
	if err != nil {
		t.Fatalf("CreateApp(%s): %v", name, err)
	}
	return app
}

// limitedTo is the scope a credential made for these apps reads back with.
func limitedTo(apps ...core.App) core.PushScope {
	scope := core.PushScope{Scoped: true}
	for _, a := range apps {
		scope.Apps = append(scope.Apps, core.ScopedApp{ID: a.ID, Name: a.Name})
	}
	return scope
}

func wantScope(t *testing.T, what string, got, want core.PushScope) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: scope = %+v, want %+v", what, got, want)
	}
}

func TestPushKeyLimitedToApps(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := tokenAccount(t, s, "pat")
	api, web := scopeApp(t, s, "api"), scopeApp(t, s, "web")
	scopeApp(t, s, "other")

	// Chosen in any order, and twice: they read back once each, by name.
	pk, err := s.AddPushKey(ctx, core.PushKey{
		UserID: u.ID, Label: "ci", Fingerprint: "SHA256:ci", PublicKey: "ssh-ed25519 AAAA ci",
		PushScope: core.PushScope{Apps: []core.ScopedApp{{ID: web.ID}, {ID: api.ID}, {ID: web.ID}}},
	})
	if err != nil {
		t.Fatalf("AddPushKey: %v", err)
	}
	want := limitedTo(api, web)
	wantScope(t, "AddPushKey", pk.PushScope, want)

	got, ok, err := s.FindPushKeyByFingerprint(ctx, "SHA256:ci")
	if err != nil || !ok {
		t.Fatalf("FindPushKeyByFingerprint = %v, %v", ok, err)
	}
	wantScope(t, "FindPushKeyByFingerprint", got.PushScope, want)

	plain, err := s.AddPushKey(ctx, core.PushKey{UserID: u.ID, Label: "laptop", Fingerprint: "SHA256:laptop", PublicKey: "ssh-ed25519 AAAA laptop"})
	if err != nil {
		t.Fatalf("AddPushKey: %v", err)
	}
	wantScope(t, "a key made for no app", plain.PushScope, core.PushScope{})

	keys, err := s.ListPushKeysForUser(ctx, u.ID)
	if err != nil || len(keys) != 2 {
		t.Fatalf("ListPushKeysForUser = %v, %v; want 2 keys", keys, err)
	}
	for _, k := range keys {
		if k.ID == pk.ID {
			wantScope(t, "the listed scoped key", k.PushScope, want)
		} else {
			wantScope(t, "the listed plain key", k.PushScope, core.PushScope{})
		}
	}

	// The scope goes with its key.
	if err := s.DeletePushKeyForUser(ctx, u.ID, pk.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_key_apps`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("push_key_apps holds %d rows after its key was removed", n)
	}
}

func TestPushTokenLimitedToApps(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := tokenAccount(t, s, "pat")
	api, web := scopeApp(t, s, "api"), scopeApp(t, s, "web")
	scopeApp(t, s, "other")
	expires := tokenNow.AddDate(0, 0, 7)

	raw, tok, err := s.CreatePushToken(ctx, u.ID, "ci", tokenNow, expires, web.ID, api.ID, web.ID)
	if err != nil {
		t.Fatalf("CreatePushToken: %v", err)
	}
	want := limitedTo(api, web)
	wantScope(t, "CreatePushToken", tok.PushScope, want)

	found, ok, err := s.FindPushToken(ctx, raw)
	if err != nil || !ok {
		t.Fatalf("FindPushToken = %v, %v", ok, err)
	}
	wantScope(t, "FindPushToken", found.PushScope, want)

	got, err := s.GetPushToken(ctx, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantScope(t, "GetPushToken", got.PushScope, want)

	_, plain := mustToken(t, s, u.ID, "laptop", tokenNow, expires)
	wantScope(t, "a token made for no app", plain.PushScope, core.PushScope{})

	mine, err := s.ListPushTokensForUser(ctx, u.ID, tokenNow)
	if err != nil || len(mine) != 2 {
		t.Fatalf("ListPushTokensForUser = %v, %v; want 2 tokens", mine, err)
	}
	for _, m := range mine {
		if m.ID == tok.ID {
			wantScope(t, "my listed scoped token", m.PushScope, want)
		} else {
			wantScope(t, "my listed plain token", m.PushScope, core.PushScope{})
		}
	}

	all, err := s.ListPushTokens(ctx, tokenNow)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListPushTokens = %v, %v; want 2 tokens", all, err)
	}
	for _, r := range all {
		if r.ID == tok.ID {
			wantScope(t, "the scoped token on the Users page", r.PushScope, want)
		} else {
			wantScope(t, "the plain token on the Users page", r.PushScope, core.PushScope{})
		}
	}

	if err := s.DeletePushTokenForUser(ctx, u.ID, tok.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_token_apps`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("push_token_apps holds %d rows after its token was revoked", n)
	}
}

// A credential made for one app must not become good for every app when that
// app is deleted.
func TestDeletingAnAppLeavesItsCredentialsScoped(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := tokenAccount(t, s, "pat")
	api, web := scopeApp(t, s, "api"), scopeApp(t, s, "web")

	if _, err := s.AddPushKey(ctx, core.PushKey{
		UserID: u.ID, Label: "ci", Fingerprint: "SHA256:ci", PublicKey: "ssh-ed25519 AAAA ci",
		PushScope: core.PushScope{Apps: []core.ScopedApp{{ID: api.ID}}},
	}); err != nil {
		t.Fatal(err)
	}
	raw, _, err := s.CreatePushToken(ctx, u.ID, "ci", tokenNow, tokenNow.AddDate(0, 0, 7), api.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteApp(ctx, api.ID); err != nil {
		t.Fatalf("DeleteApp: %v", err)
	}

	pk, ok, err := s.FindPushKeyByFingerprint(ctx, "SHA256:ci")
	if err != nil || !ok {
		t.Fatalf("FindPushKeyByFingerprint = %v, %v", ok, err)
	}
	wantScope(t, "the key", pk.PushScope, core.PushScope{Scoped: true})
	tok, ok, err := s.FindPushToken(ctx, raw)
	if err != nil || !ok {
		t.Fatalf("FindPushToken = %v, %v", ok, err)
	}
	wantScope(t, "the token", tok.PushScope, core.PushScope{Scoped: true})
	for _, id := range []int64{api.ID, web.ID, 0} {
		if pk.Allows(id) || tok.Allows(id) {
			t.Errorf("app %d: key allows = %v, token allows = %v; want neither", id, pk.Allows(id), tok.Allows(id))
		}
	}
}

func TestScopeRefusesAnAppThatDoesNotExist(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := tokenAccount(t, s, "pat")
	api := scopeApp(t, s, "api")
	const missing = 9999

	_, err := s.AddPushKey(ctx, core.PushKey{
		UserID: u.ID, Label: "ci", Fingerprint: "SHA256:ci", PublicKey: "ssh-ed25519 AAAA ci",
		PushScope: core.PushScope{Apps: []core.ScopedApp{{ID: api.ID}, {ID: missing}}},
	})
	if !errors.Is(err, ErrPushScopeApp) {
		t.Errorf("AddPushKey = %v, want ErrPushScopeApp", err)
	}
	if _, ok, err := s.FindPushKeyByFingerprint(ctx, "SHA256:ci"); ok || err != nil {
		t.Errorf("the refused key was stored: %v, %v", ok, err)
	}

	_, _, err = s.CreatePushToken(ctx, u.ID, "ci", tokenNow, tokenNow.AddDate(0, 0, 7), api.ID, missing)
	if !errors.Is(err, ErrPushScopeApp) {
		t.Errorf("CreatePushToken = %v, want ErrPushScopeApp", err)
	}
	if list, err := s.ListPushTokensForUser(ctx, u.ID, tokenNow); err != nil || len(list) != 0 {
		t.Errorf("the refused token was stored: %v, %v", list, err)
	}
}

// Keys and tokens made before scopes existed keep working on every app.
func TestMigration0035(t *testing.T) {
	db := openMigratedBefore(t, "0035")
	for _, q := range []string{
		`INSERT INTO users (id, username, password_hash, created_at) VALUES (3, 'pat', 'h', '2026-07-04T00:00:00Z')`,
		`INSERT INTO push_keys (label, fingerprint, public_key, created_at, user_id) VALUES ('k', 'SHA256:x', 'ssh-ed25519 AAAA', '2026-07-04T00:00:00Z', 3)`,
		`INSERT INTO push_tokens (user_id, label, token_hash, created_at, expires_at) VALUES (3, 't', 'hash', '2026-07-04T00:00:00Z', '2026-08-04T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, table := range []string{"push_keys", "push_tokens"} {
		var scoped bool
		if err := db.QueryRow(`SELECT scoped FROM ` + table).Scan(&scoped); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if scoped {
			t.Errorf("%s: an existing row became scoped", table)
		}
	}
	for _, table := range []string{"push_key_apps", "push_token_apps"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s has %d rows, want none", table, n)
		}
	}
}

func TestStripSessionsRemovesTokenScopes(t *testing.T) {
	s := openWithBox(t)
	ctx := context.Background()
	u := tokenAccount(t, s, "pat")
	api := scopeApp(t, s, "api")
	if _, _, err := s.CreatePushToken(ctx, u.ID, "ci", tokenNow, tokenNow.AddDate(0, 0, 7), api.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPushKey(ctx, core.PushKey{
		UserID: u.ID, Label: "ci", Fingerprint: "SHA256:ci", PublicKey: "ssh-ed25519 AAAA ci",
		PushScope: core.PushScope{Apps: []core.ScopedApp{{ID: api.ID}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.StripSessions(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_token_apps`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("push_token_apps holds %d rows after the tokens were stripped", n)
	}
	// Push keys travel with a state backup, and so do their scopes.
	pk, ok, err := s.FindPushKeyByFingerprint(ctx, "SHA256:ci")
	if err != nil || !ok {
		t.Fatalf("FindPushKeyByFingerprint = %v, %v", ok, err)
	}
	wantScope(t, "the key after StripSessions", pk.PushScope, limitedTo(api))
}
