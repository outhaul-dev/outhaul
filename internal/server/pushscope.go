package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// pushScopeRefusal answers every choice the form didn't offer, whatever was
// wrong with it, so it says nothing about apps in other projects.
const pushScopeRefusal = "Choose the apps from the list."

// pushScopeChoices lists the apps a push key or push token of the signed-in
// account can be limited to: the push apps it may push to now. A limit can
// only narrow what the account may do, so nothing else is offered.
func (s *Server) pushScopeChoices(r *http.Request) ([]core.App, error) {
	if !s.canChange(r) {
		return nil, nil
	}
	scope, err := s.scopeFor(r)
	if err != nil {
		return nil, err
	}
	apps, err := s.scopedApps(r.Context(), scope)
	if err != nil {
		return nil, err
	}
	var out []core.App
	for _, a := range apps {
		if a.Source == core.SourcePush && !a.Ephemeral {
			out = append(out, a)
		}
	}
	return out, nil
}

// pushScopeForm reads the apps ticked on a push key or push token form, as
// the scope to store. None ticked is no limit. ok is false when a value isn't
// one of pushScopeChoices.
func (s *Server) pushScopeForm(r *http.Request) (scope core.PushScope, ok bool, err error) {
	picked := pickedApps(r)
	if len(picked) == 0 {
		return core.PushScope{}, true, nil
	}
	choices, err := s.pushScopeChoices(r)
	if err != nil {
		return core.PushScope{}, false, err
	}
	offered := make(map[int64]string, len(choices))
	for _, a := range choices {
		offered[a.ID] = a.Name
	}
	for _, v := range picked {
		id, good := parseID(v)
		name, isOffered := offered[id]
		if !good || !isOffered {
			return core.PushScope{}, false, nil
		}
		scope.Apps = append(scope.Apps, core.ScopedApp{ID: id, Name: name})
	}
	scope.Scoped = true
	return scope, true, nil
}

// scopePick is the "Limit to chosen apps" part of a push key or push token
// form.
type scopePick struct {
	Apps []scopeChoice
	Open bool // shown open, because it comes back with ticks
}

// scopeChoice is one app a form offers.
type scopeChoice struct {
	ID     int64
	Name   string
	Picked bool
}

// newScopePick offers the choices, ticking those whose ids are in picked.
func newScopePick(choices []core.App, picked []string) scopePick {
	ticked := make(map[int64]bool, len(picked))
	for _, v := range picked {
		if id, ok := parseID(v); ok {
			ticked[id] = true
		}
	}
	var p scopePick
	for _, a := range choices {
		p.Apps = append(p.Apps, scopeChoice{ID: a.ID, Name: a.Name, Picked: ticked[a.ID]})
		p.Open = p.Open || ticked[a.ID]
	}
	return p
}

// pickedApps is the form's app values, as sent.
func pickedApps(r *http.Request) []string {
	_ = r.FormValue("app") // parses the form
	return r.PostForm["app"]
}

// scopeIDs is the ids of a scope's apps.
func scopeIDs(scope core.PushScope) []int64 {
	ids := make([]int64, len(scope.Apps))
	for i, a := range scope.Apps {
		ids[i] = a.ID
	}
	return ids
}

// addedPushCredential describes a new push key or push token, and the apps it
// is limited to. It names them only once the handler has accepted them.
func addedPushCredential(format string) describeChange {
	return func(s *Server, r *http.Request) func(int) string {
		detail := fmt.Sprintf(format, logText(r.FormValue("label")))
		picked := pickedApps(r)
		return func(status int) string {
			if status >= http.StatusBadRequest {
				return ""
			}
			if len(picked) == 0 {
				return detail
			}
			// The handler took every value, so each is one app's id.
			var names []string
			seen := map[int64]bool{}
			for _, v := range picked {
				id, _ := parseID(v)
				if seen[id] {
					continue
				}
				seen[id] = true
				if a, err := s.store.GetApp(r.Context(), id); err == nil {
					names = append(names, a.Name)
				}
			}
			if len(names) == 0 { // deleted since
				return detail + ", limited to chosen apps"
			}
			slices.Sort(names)
			return detail + ", limited to " + strings.Join(names, ", ")
		}
	}
}
