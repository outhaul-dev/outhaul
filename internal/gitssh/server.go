// Package gitssh is the embedded SSH server for git-push-to-deploy. It
// authenticates connections by matching the client key's SHA256 fingerprint
// against the push_keys table, accepts only git-receive-pack / git-upload-pack
// against a per-app bare repo, and runs the git subprocess wired to the SSH
// channel. The post-receive hook (installed by gitrepo) streams the deploy back
// to the client; this package is only the transport.
package gitssh

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/outhaul-dev/outhaul/internal/core"
	"github.com/outhaul-dev/outhaul/internal/gitrepo"
	"github.com/outhaul-dev/outhaul/internal/pushauth"
	"github.com/outhaul-dev/outhaul/internal/seclog"
	"golang.org/x/crypto/ssh"
)

// Keyring authorizes push keys by fingerprint and resolves apps (the store
// satisfies it).
type Keyring interface {
	FindPushKeyByFingerprint(ctx context.Context, fingerprint string) (core.PushKey, bool, error)
	TouchPushKey(ctx context.Context, id int64) error
	GetAppByName(ctx context.Context, name string) (core.App, error)
	GetUser(ctx context.Context, id int64) (core.User, error)
	IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error)
}

// errPushDenied means the key's owner may not change the project.
var errPushDenied = errors.New("push denied")

// errKeyLimited means the key is limited to other apps.
var errKeyLimited = errors.New("push key limited to other apps")

// authorize decides whether the key with fingerprint fp may be used on a repo:
// appID is its app's, or 0 for a name no app has yet, and projectID the project
// it is or would be in. It agrees with the web guard: a system admin may use
// every project; anyone else needs project member or above and a place on the
// project. The role is read now, so a demotion applies to the next push.
// A store failure is returned as is, and the push is refused.
func (s *Server) authorize(ctx context.Context, fp string, projectID, appID int64) error {
	pk, ok, err := s.keyring.FindPushKeyByFingerprint(ctx, fp)
	if err != nil {
		return err
	}
	if !ok || pk.UserID == 0 {
		return errPushDenied
	}
	// The key's own limit comes first, and answers every name outside it
	// alike, so a limited key learns nothing about which names exist.
	if !pk.Allows(appID) {
		return errKeyLimited
	}
	ok, err = pushauth.Allowed(ctx, s.keyring, pk.UserID, projectID)
	if err != nil {
		return err
	}
	if !ok {
		return errPushDenied
	}
	return nil
}

// Server is the git-push SSH server. It owns its listener so the port can be
// rebound live from the admin UI.
type Server struct {
	cfg     *ssh.ServerConfig
	keyring Keyring
	repos   *gitrepo.Manager

	security *seclog.Recorder // nil unless the security log is on

	mu sync.Mutex
	ln net.Listener
}

// New builds the server with a persistent host key and public-key auth.
func New(hostKey ssh.Signer, keyring Keyring, repos *gitrepo.Manager) *Server {
	s := &Server{keyring: keyring, repos: repos}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			fp := ssh.FingerprintSHA256(key)
			pk, ok, err := s.keyring.FindPushKeyByFingerprint(ctx, fp)
			if err != nil || !ok {
				return nil, fmt.Errorf("unknown key")
			}
			_ = s.keyring.TouchPushKey(ctx, pk.ID)
			return &ssh.Permissions{Extensions: map[string]string{"pushkey_fp": fp}}, nil
		},
	}
	cfg.AddHostKey(hostKey)
	s.cfg = cfg
	return s
}

// SetSecurityLog records refused connections and each use of a push key. Call
// it before Listen.
func (s *Server) SetSecurityLog(rec *seclog.Recorder) { s.security = rec }

// connConfig is the server's configuration for one connection, and a function
// that says what was refused on it. A client offers its keys one after
// another, so a refused key alone means nothing; only a connection that never
// got in does.
func (s *Server) connConfig() (cfg *ssh.ServerConfig, refused func() string) {
	if s.security == nil {
		return s.cfg, func() string { return "" }
	}
	c := *s.cfg
	var tried int
	var last string
	c.PublicKeyCallback = func(m ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		last = ssh.FingerprintSHA256(key)
		return s.cfg.PublicKeyCallback(m, key)
	}
	c.AuthLogCallback = func(_ ssh.ConnMetadata, method string, err error) {
		// Every client starts with "none", to ask what it may try.
		if err != nil && method != "none" {
			tried++
		}
	}
	return &c, func() string {
		switch {
		case tried == 0:
			return "" // a port scan, or a client that went away
		case last == "":
			return "SSH, with no key; only push keys are accepted"
		}
		return "SSH; unknown key, last " + last
	}
}

// recordUse records what the owner of the key with fingerprint fp did, or
// wasn't allowed to do.
func (s *Server) recordUse(ctx context.Context, kind, fp string, addr netip.Addr, what string) {
	s.record(ctx, kind, fp, addr, func(core.PushKey) string { return what })
}

// recordLimited records a use the key's own limit refused, and that limit.
func (s *Server) recordLimited(ctx context.Context, fp string, addr netip.Addr, repo string) {
	s.record(ctx, core.SecurityGitDenied, fp, addr, func(pk core.PushKey) string {
		// The key is read again for the log. One removed since has no scope
		// to name, and must not read as "every app".
		limit := "other apps"
		if pk.Scoped {
			limit = pk.Text()
		}
		return "may not use " + repo + ": the key is limited to " + limit
	})
}

func (s *Server) record(ctx context.Context, kind, fp string, addr netip.Addr, what func(core.PushKey) string) {
	if s.security == nil {
		return
	}
	var account string
	pk, ok, err := s.keyring.FindPushKeyByFingerprint(ctx, fp)
	if err == nil && ok {
		if u, err := s.keyring.GetUser(ctx, pk.UserID); err == nil {
			account = u.Display()
		}
	}
	s.security.Record(ctx, kind, account, addr, fmt.Sprintf("SSH, push key %q: %s", pk.Label, what(pk)))
}

// peerAddr is the address at the other end of a connection.
func peerAddr(a net.Addr) netip.Addr {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// Listen binds addr and stores the listener. Call before Serve so a bind
// failure (e.g. the port is in use) surfaces synchronously to the caller.
func (s *Server) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	return nil
}

// Serve accepts connections until ctx is cancelled. Listen must have been
// called first.
func (s *Server) Serve(ctx context.Context) error {
	if s.currentListener() == nil {
		return fmt.Errorf("gitssh: Serve called before Listen")
	}
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		if s.ln != nil {
			s.ln.Close()
		}
		s.mu.Unlock()
	}()

	var tempDelay time.Duration
	for {
		conn, err := s.currentListener().Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				tempDelay = 0
				continue // listener swapped by Rebind; pick up the new one
			}
			if tempDelay == 0 {
				tempDelay = 5 * time.Millisecond
			} else {
				tempDelay *= 2
			}
			if tempDelay > time.Second {
				tempDelay = time.Second
			}
			log.Printf("gitssh: accept error: %v; retrying in %v", err, tempDelay)
			time.Sleep(tempDelay)
			continue
		}
		tempDelay = 0
		go s.handleConn(ctx, conn)
	}
}

func (s *Server) currentListener() net.Listener {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ln
}

// Addr returns the current listen address (empty if not listening).
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Rebind switches the listener to addr. It binds the new address first, so a
// failure leaves the old listener serving and returns an error. The old
// listener is closed after the swap.
func (s *Server) Rebind(addr string) error {
	newLn, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.ln
	s.ln = newLn
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

func (s *Server) handleConn(ctx context.Context, nConn net.Conn) {
	defer nConn.Close()
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Bound the unauthenticated handshake; clear the deadline after, since a
	// legitimate push/fetch transfer can take arbitrarily long.
	_ = nConn.SetDeadline(time.Now().Add(30 * time.Second))
	addr := peerAddr(nConn.RemoteAddr())
	cfg, refused := s.connConfig()
	sconn, chans, reqs, err := ssh.NewServerConn(nConn, cfg)
	if err != nil {
		if why := refused(); why != "" {
			s.security.Record(ctx, core.SecurityGitRefused, "", addr, why)
		}
		return
	}
	_ = nConn.SetDeadline(time.Time{})
	defer sconn.Close()
	go ssh.DiscardRequests(reqs)

	fp := ""
	if sconn.Permissions != nil {
		fp = sconn.Permissions.Extensions["pushkey_fp"]
	}
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			newCh.Reject(ssh.UnknownChannelType, "only session channels are supported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(connCtx, ch, chReqs, fp, addr)
	}
}

func (s *Server) handleSession(ctx context.Context, ch ssh.Channel, reqs <-chan *ssh.Request, fp string, addr netip.Addr) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
			req.Reply(false, nil)
			return
		}
		req.Reply(true, nil)
		code := s.runGit(ctx, ch, payload.Command, fp, addr)
		sendExit(ch, code)
		return
	}
}

// runGit validates the command, resolves + lazily inits the bare repo, and runs
// the git subprocess wired to the channel. Returns the process exit code.
func (s *Server) runGit(ctx context.Context, ch ssh.Channel, command, fp string, addr netip.Addr) uint32 {
	verb, repo, err := parseGitCommand(command)
	if err != nil {
		fmt.Fprintf(ch.Stderr(), "outhaul: %v\n", err)
		return 1
	}
	if !core.ValidAppName(repo) {
		fmt.Fprintf(ch.Stderr(), "outhaul: invalid app name %q (lowercase letters, digits, hyphens; 2-40 chars)\n", repo)
		return 1
	}
	log.Printf("gitssh: %s -> %s %s", fp, verb, repo)
	app, aerr := s.keyring.GetAppByName(ctx, repo)
	if aerr != nil && !errors.Is(aerr, sql.ErrNoRows) {
		log.Printf("gitssh: look up app %s: %v", repo, aerr)
		fmt.Fprintf(ch.Stderr(), "outhaul: could not look up '%s'\n", repo)
		return 1
	}
	// A cold push lands in the default project, where githook creates the app.
	// It has no app id, so a key limited to chosen apps can't make one.
	projectID, appID := core.DefaultProjectID, int64(0)
	if aerr == nil {
		projectID, appID = app.ProjectID, app.ID
	}
	// Permission comes first, so nobody learns which app names exist.
	switch err := s.authorize(ctx, fp, projectID, appID); {
	case errors.Is(err, errKeyLimited):
		s.recordLimited(ctx, fp, addr, repo)
		fmt.Fprintf(ch.Stderr(), "outhaul: this push key is limited to other apps, so it can't use '%s'\n", repo)
		return 1
	case errors.Is(err, errPushDenied):
		s.recordUse(ctx, core.SecurityGitDenied, fp, addr, "may not use "+repo)
		fmt.Fprintf(ch.Stderr(), "outhaul: you don't have permission to use '%s'\n", repo)
		return 1
	case err != nil:
		log.Printf("gitssh: authorize %s for %s: %v", fp, repo, err)
		fmt.Fprintf(ch.Stderr(), "outhaul: could not check permission for '%s'\n", repo)
		return 1
	}
	if aerr == nil && app.Source != core.SourcePush {
		fmt.Fprintf(ch.Stderr(), "outhaul: app '%s' is not push-deployable\n", repo)
		return 1
	}
	// aerr == nil (push app) or ErrNoRows (cold push): proceed to lazy Init.
	dir, err := s.repos.Path(repo)
	if err != nil {
		fmt.Fprintf(ch.Stderr(), "outhaul: %v\n", err)
		return 1
	}
	if err := s.repos.Init(repo); err != nil {
		fmt.Fprintf(ch.Stderr(), "outhaul: prepare repo: %v\n", err)
		return 1
	}
	sub := verb[len("git-"):] // "receive-pack" / "upload-pack"
	s.recordUse(ctx, core.SecurityGit, fp, addr, core.GitUse(verb)+repo)
	cmd := exec.CommandContext(ctx, "git", sub, dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.Stdin = ch
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code := ee.ExitCode()
			if code < 0 {
				code = 1
			}
			return uint32(code)
		}
		log.Printf("gitssh: run %s: %v", sub, err)
		return 1
	}
	return 0
}

func sendExit(ch ssh.Channel, code uint32) {
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
}
