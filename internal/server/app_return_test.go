package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// A save on the app page comes back to the panel its form is in, not to the
// top of the Overview tab.
func TestAppSavesReturnToTheirPanel(t *testing.T) {
	e := newTestEnv(t)
	e.completeSetup(t)
	app, err := e.store.CreateApp(context.Background(), core.App{
		Name: "web", RepoURL: "https://x/y.git", Domain: "web.test", Source: core.SourcePublic,
		WebhookToken: "tok123", WebhookSecret: "sec123",
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "/apps/" + itoa(app.ID)
	for _, c := range []struct {
		path  string
		form  url.Values
		panel string
	}{
		{"/env", url.Values{"key": {"FOO"}, "value": {"bar"}}, "env"},
		{"/env/delete", url.Values{"key": {"FOO"}, "scope": {core.ScopeShared}}, "env"},
		{"/settings", url.Values{"branch": {"main"}}, "deploy-settings"},
		{"/volumes", url.Values{"mount_path": {"/data"}}, "volumes"},
		{"/webhook/secret", url.Values{}, "webhook"},
		{"/domains", url.Values{"host_kind": {"custom"}, "host": {"web.example.com"}}, "domains"},
	} {
		resp := e.postForm(t, base+c.path, c.form)
		resp.Body.Close()
		if want := base + "#" + c.panel; resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
			t.Errorf("POST %s = %d to %q, want 303 to %q", c.path, resp.StatusCode, resp.Header.Get("Location"), want)
		}
	}

	// The previews panel shows only for a GitHub app; TestDestroyPreviewButton
	// checks its redirect.
	page := body(t, e.get(t, base))
	for _, id := range []string{"domains", "volumes", "databases", "deploy-settings", "source", "webhook", "env"} {
		if !strings.Contains(page, `<section class="panel" id="`+id+`">`) {
			t.Errorf("app page has no panel with id %q", id)
		}
	}
}
