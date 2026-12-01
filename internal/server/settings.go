package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/github"
)

// handleSettings renders the settings hub: GitHub App connection status,
// and backup destinations.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	s.renderSettings(w, r, http.StatusOK, "")
}

// renderSettings renders the settings page (also used to redisplay it with an
// error after a rejected destination or SSH-address change).
func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	s.renderSettingsWith(w, r, status, errMsg, nil)
}

// renderSettingsWith is renderSettings with extra template data, which
// overrides the page's own entries of the same name.
func (s *Server) renderSettingsWith(w http.ResponseWriter, r *http.Request, status int, errMsg string, extra map[string]any) {
	data := map[string]any{"Title": "Settings", "Active": "settings"}
	if !s.publicURLSet() {
		data["NeedsPublicURL"] = true
	}
	s.backfillAccounts(r.Context())
	if sources, err := s.store.ListGitSources(r.Context()); err == nil {
		data["GitSources"] = sources
	}
	dests, err := s.store.ListDestinations(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data["Destinations"] = dests
	data["AzureDestinationSet"] = s.azureDestinationSet
	if m, ok, err := s.store.RestoreMarker(r.Context()); err != nil {
		log.Printf("settings: read restore marker: %v", err)
	} else if ok {
		data["RestoreNotice"] = m
	}
	if s.stateBackup != nil && s.stateBackup.Schedule != "" {
		data["StateBackup"] = *s.stateBackup
		if run, ok, err := s.store.StateBackupRun(r.Context()); err != nil {
			log.Printf("settings: read state backup outcome: %v", err)
		} else if ok {
			data["StateBackupLast"] = run
		}
	}
	data["SSHAddr"] = s.sshAddr()
	if name := r.URL.Query().Get("tested"); name != "" {
		data["Notice"] = "Destination " + name + " is reachable and writable."
	}
	if errMsg != "" {
		data["Error"] = errMsg
	}
	data["TunnelAvailable"] = s.tunnel != nil
	if on, err := s.store.TunnelEnabled(r.Context()); err == nil {
		data["TunnelEnabled"] = on
	}
	data["LocalCA"] = s.caFile != ""
	if s.updatesPanelShown() {
		data["Updates"] = s.updatesPanel(r.Context())
	}
	if _, ok := extra["SSO"]; !ok {
		data["SSO"] = s.ssoPanel(r)
	}
	if _, ok := extra["Branding"]; !ok {
		data["Branding"] = s.brandingPanel(r.Context(), nil)
	}
	if s.gitHTTPOn() {
		data["GitHTTP"] = true
	}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, r, status, "settings", data)
}

// handleCARoot serves the local CA root certificate for device trust setup.
// Unauthenticated: the root cert is public material, and LAN devices need to
// fetch it before HTTPS to anything (including the login page) is trusted.
func (s *Server) handleCARoot(w http.ResponseWriter, r *http.Request) {
	if s.caFile == "" {
		http.NotFound(w, r)
		return
	}
	pemBytes, err := os.ReadFile(s.caFile)
	if err != nil {
		http.Error(w, "local CA not initialised", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="outhaul-ca.pem"`)
	w.Write(pemBytes)
}

// handleSetSSHAddr persists and live-rebinds the git-push SSH listen address.
func (s *Server) handleSetSSHAddr(w http.ResponseWriter, r *http.Request) {
	addr := strings.TrimSpace(r.FormValue("ssh_addr"))
	if addr == "" || !strings.Contains(addr, ":") {
		s.renderSettings(w, r, http.StatusBadRequest, "Enter an address like :2222 or 0.0.0.0:2222.")
		return
	}
	if s.sshControl == nil {
		s.renderSettings(w, r, http.StatusServiceUnavailable, "The git-push SSH server is not running.")
		return
	}
	if err := s.sshControl.Rebind(addr); err != nil {
		s.renderSettings(w, r, http.StatusBadRequest, "Could not bind "+addr+": "+err.Error()+" (the previous port is still active).")
		return
	}
	if err := s.store.SetSetting(r.Context(), "ssh_addr", addr); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// backfillAccounts names sources that have none. A source carried over from the
// pre-0022 single-App record was never told which account it belongs to,
// because the old flow never asked. Failures are logged and ignored — Display()
// falls back to the App slug, so the page always renders.
//
// renderSettings (this method's only caller) also backs the destination
// and SSH error redisplays, not just GET /settings — so a source
// whose credentials are permanently broken (revoked key, App uninstalled on
// GitHub's side) must not be re-probed on every one of those renders forever.
// Each source is attempted at most once per process lifetime, tracked in
// s.backfillAttempted; a success writes the login to the DB, so a successfully
// backfilled source no longer matches the empty-AccountLogin filter below and
// would not be re-probed anyway. Only failures actually rely on this guard.
func (s *Server) backfillAccounts(ctx context.Context) {
	sources, err := s.store.ListGitSources(ctx)
	if err != nil {
		return
	}
	for _, src := range sources {
		if src.AccountLogin != "" || !src.Installed() || src.Kind != core.GitSourceGithubApp {
			continue
		}
		if s.markBackfillAttempted(src.ID) {
			continue
		}
		jwt, err := github.AppJWT(src.GithubApp.PrivateKey, src.GithubApp.AppID, time.Now())
		if err != nil {
			log.Printf("git source %s: app jwt: %v", src.Display(), err)
			continue
		}
		inst, err := s.gh.Installation(ctx, jwt, src.GithubApp.InstallationID)
		if err != nil {
			log.Printf("git source %s: read installation: %v", src.Display(), err)
			continue
		}
		if err := s.store.SetGitSourceAccount(ctx, src.ID, inst.AccountLogin, inst.AccountType); err != nil {
			log.Printf("git source %s: record account: %v", src.Display(), err)
		}
	}
}

// markBackfillAttempted records that source id has been probed for a missing
// account name and reports whether it already had been. It marks before doing
// any work so a failure — the case this exists for — is only ever attempted
// once, not just successes.
func (s *Server) markBackfillAttempted(id int64) (already bool) {
	s.backfillMu.Lock()
	defer s.backfillMu.Unlock()
	if s.backfillAttempted[id] {
		return true
	}
	s.backfillAttempted[id] = true
	return false
}

// handleDeleteGitSource removes a connected account, refusing while apps still
// depend on it. Deleting anyway would leave running apps un-deployable, and a
// Settings action must not have that blast radius — so the operator is shown
// exactly which apps to move first.
func (s *Server) handleDeleteGitSource(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	src, found, err := s.store.GetGitSource(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	users, err := s.store.AppsUsingGitSource(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(users) > 0 {
		names := make([]string, 0, len(users))
		for _, app := range users {
			names = append(names, app.Name)
		}
		s.renderSettings(w, r, http.StatusBadRequest, fmt.Sprintf(
			"Cannot remove %s — %d app(s) still use it: %s. Change their source or delete them first.",
			src.Display(), len(users), strings.Join(names, ", ")))
		return
	}
	if err := s.store.DeleteGitSource(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
