package core

import "time"

// The kinds of SecurityEvent.
const (
	SecuritySignIn       = "sign_in"        // someone signed in
	SecuritySignInFailed = "sign_in_failed" // a sign-in was refused
	SecurityGit          = "git"            // a push key or token was used
	SecurityGitRefused   = "git_refused"    // a push key or token that isn't valid
	SecurityGitDenied    = "git_denied"     // a valid one whose owner may not do that
	SecurityChange       = "change"         // a signed-in person changed who can do what, or removed something
)

// SecurityEvent is one line of the security log.
type SecurityEvent struct {
	ID      int64
	At      time.Time
	Kind    string
	Account string // the account's name then; empty when none is known
	Addr    string // the client's address; empty when it isn't known
	Detail  string
}

// GitUse names what a git service does to the app named after it:
// "git-receive-pack" is a push, anything else a fetch or clone.
func GitUse(service string) string {
	if service == "git-receive-pack" {
		return "push to "
	}
	return "fetch of "
}
