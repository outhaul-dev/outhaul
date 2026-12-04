package githttp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/seclog"
)

func TestSecurityLogRecordsTokens(t *testing.T) {
	h := newHarness(t)
	h.h.o.Security = seclog.New(h.st, h.clock.now)
	h.pushApp("api")
	const refs = "/git/api.git/info/refs?service=git-receive-pack"
	newest := func() core.SecurityEvent {
		t.Helper()
		list, err := h.st.ListSecurityEvents(context.Background(), nil, 0, 100)
		if err != nil || len(list) == 0 {
			t.Fatalf("events = %v, %v", list, err)
		}
		return list[0]
	}

	// Git always asks once with no credentials; that is no failed attempt.
	h.request(http.MethodGet, refs, nil)
	if list, _ := h.st.ListSecurityEvents(context.Background(), nil, 0, 100); len(list) != 0 {
		t.Fatalf("a request with no credentials was recorded: %+v", list)
	}

	bad := core.PushTokenPrefix + strings.Repeat("0", 64)
	h.request(http.MethodGet, refs, nil, basicAs("ada", bad))
	if e := newest(); e.Kind != core.SecurityGitRefused || e.Addr != testAddr || e.Account != "" || strings.Contains(e.Detail, "0000") {
		t.Errorf("bad token = %+v", e)
	}

	ada := h.account("ada", core.RoleSystemAdmin)
	h.request(http.MethodGet, refs, nil, basic(h.liveToken(ada)))
	if e := newest(); e.Kind != core.SecurityGit || e.Account != "ada" || !strings.Contains(e.Detail, "push to api") {
		t.Errorf("good token = %+v", e)
	}

	eve := h.account("eve", core.RoleProjectViewer)
	h.request(http.MethodGet, refs, nil, basic(h.liveToken(eve)))
	if e := newest(); e.Kind != core.SecurityGitDenied || e.Account != "eve" {
		t.Errorf("a viewer's token = %+v", e)
	}

	raw, _ := h.token(ada, "old", h.clock.now().Add(-48*time.Hour), h.clock.now().Add(-time.Hour))
	h.request(http.MethodGet, refs, nil, basic(raw))
	if e := newest(); e.Kind != core.SecurityGitRefused || e.Account != "ada" || !strings.Contains(e.Detail, "expired") {
		t.Errorf("expired token = %+v", e)
	}
}
