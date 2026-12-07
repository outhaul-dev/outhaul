package core

import "strings"

// PushScope is the apps a push key or push token is limited to. It can only
// narrow what the credential's owner may do, never add to it.
type PushScope struct {
	// Scoped is set when the credential was made for chosen apps. It stays set
	// when those apps are deleted, so the credential then works on no app
	// instead of on every app.
	Scoped bool
	// Apps are the chosen apps that still exist, by name.
	Apps []ScopedApp
}

// ScopedApp is one app of a PushScope.
type ScopedApp struct {
	ID   int64
	Name string
}

// Allows reports whether the credential may be used on the app with this id.
// 0 stands for a name no app has yet: a scoped credential can't create an app.
func (s PushScope) Allows(appID int64) bool {
	if !s.Scoped {
		return true
	}
	for _, a := range s.Apps {
		if a.ID == appID && appID != 0 {
			return true
		}
	}
	return false
}

// Text names the scope for a page or a log line.
func (s PushScope) Text() string {
	switch {
	case !s.Scoped:
		return "every app"
	case len(s.Apps) == 0:
		return "no app"
	}
	names := make([]string, len(s.Apps))
	for i, a := range s.Apps {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}
