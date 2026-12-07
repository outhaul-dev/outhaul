package core

import "testing"

func TestPushScopeAllows(t *testing.T) {
	api, web := ScopedApp{ID: 3, Name: "api"}, ScopedApp{ID: 7, Name: "web"}
	cases := []struct {
		name  string
		scope PushScope
		app   int64
		want  bool
	}{
		{"no scope, an app", PushScope{}, 3, true},
		{"no scope, a name no app has", PushScope{}, 0, true},
		{"scoped to the app", PushScope{Scoped: true, Apps: []ScopedApp{api, web}}, 7, true},
		{"scoped to another app", PushScope{Scoped: true, Apps: []ScopedApp{api}}, 7, false},
		{"scoped, a name no app has", PushScope{Scoped: true, Apps: []ScopedApp{api}}, 0, false},
		{"scoped, and its apps are gone", PushScope{Scoped: true}, 3, false},
		{"scoped, its apps gone, a name no app has", PushScope{Scoped: true}, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.scope.Allows(c.app); got != c.want {
				t.Errorf("Allows(%d) = %v, want %v", c.app, got, c.want)
			}
		})
	}
}

func TestPushScopeText(t *testing.T) {
	cases := []struct {
		scope PushScope
		want  string
	}{
		{PushScope{}, "every app"},
		{PushScope{Scoped: true, Apps: []ScopedApp{{ID: 3, Name: "api"}}}, "api"},
		{PushScope{Scoped: true, Apps: []ScopedApp{{ID: 3, Name: "api"}, {ID: 7, Name: "web"}}}, "api, web"},
		{PushScope{Scoped: true}, "no app"},
	}
	for _, c := range cases {
		if got := c.scope.Text(); got != c.want {
			t.Errorf("%+v: Text() = %q, want %q", c.scope, got, c.want)
		}
	}
}
