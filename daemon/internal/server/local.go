package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
	"github.com/ZerkerEOD/porthole/daemon/internal/version"
)

// Local is the control API on a unix socket (0600) used by the porthole CLI
// and by the hook subcommands the agent CLIs run. Any process of the same user may
// call it; that is equivalent to that user's shell access, see threat model.
type Local struct {
	cfg   *config.Config
	reg   *core.Registry
	store *Store
	srv   *Server
	log   *slog.Logger
	start time.Time
	// notifications is the ring of recent "needs attention" events, read by
	// the push path (M7) and the status command.
	noteMu sync.Mutex
	notes  []Note
}

// Note is an attention event derived from hooks.
type Note struct {
	At         time.Time `json:"at"`
	Provider   string    `json:"provider"`
	SessionKey string    `json:"session_key,omitempty"`
	Kind       string    `json:"kind"` // permission|input|done|error
	Text       string    `json:"text,omitempty"`
}

// NewLocal builds the local API.
func NewLocal(cfg *config.Config, reg *core.Registry, store *Store, srv *Server, log *slog.Logger) *Local {
	l := &Local{cfg: cfg, reg: reg, store: store, srv: srv, log: log, start: time.Now()}
	reg.OnAttention(func(kind, key, text string) {
		prov, _, _ := strings.Cut(key, ":")
		l.note(Note{Provider: prov, SessionKey: key, Kind: kind, Text: text})
	})
	return l
}

// PairInfo is what `porthole pair` renders as a QR code.
type PairInfo struct {
	V           int       `json:"v"`
	Name        string    `json:"name"`
	Hosts       []string  `json:"hosts"`
	Port        int       `json:"port"`
	Fingerprint string    `json:"fp"`
	Code        string    `json:"code"`
	ExpiresAt   time.Time `json:"exp"`
}

// ReloadResult is what a config reload applied.
type ReloadResult struct {
	Workspaces []string `json:"workspaces"`
	Repos      []string `json:"repos"`
}

// Status is the daemon's self-report.
type Status struct {
	Version   string     `json:"version"`
	Name      string     `json:"name"`
	PID       int        `json:"pid"`
	Uptime    string     `json:"uptime"`
	Bound     []string   `json:"bound"`
	Listeners []Listener `json:"listeners"`
	Sessions  int        `json:"sessions"`
	Running   int        `json:"running"`
	Devices   int        `json:"devices"`
	Tmux      bool       `json:"tmux"`
	Cswap     bool       `json:"cswap"`
	StartedAt time.Time  `json:"started_at"`
	// RecentConnections holds the latest attempts at the TLS edge, newest first.
	RecentConnections []ConnAttempt `json:"recent_connections"`
	// Agents are the owner's own agents from the configuration.
	Agents []AgentStatus `json:"agents,omitempty"`
}

// AgentStatus is one [[agent]] table as the running daemon has it.
type AgentStatus struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Base  string `json:"base"`
	Home  string `json:"home"`
	// State is "in use", "switched off", or "not used" for an agent the
	// daemon left out (doctor says why).
	State string `json:"state"`
	// Sessions and Running count its sessions as the daemon knows them.
	Sessions int `json:"sessions"`
	Running  int `json:"running"`
}

// agentStatus lists the configured agents and how many sessions each has.
func (l *Local) agentStatus(ss []core.Session) []AgentStatus {
	var out []AgentStatus
	for _, a := range l.cfg.Agents {
		st := AgentStatus{ID: a.ID, Label: a.Name(), Base: a.Base, Home: a.Home, State: "in use"}
		if _, ok := l.reg.Provider(a.ID); !ok {
			st.State = "not used"
		} else if !l.reg.Enabled(a.ID) {
			st.State = "switched off"
		}
		for _, s := range ss {
			if s.Provider == a.ID {
				st.Sessions++
				if s.Running {
					st.Running++
				}
			}
		}
		out = append(out, st)
	}
	return out
}

func (l *Local) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		addrs := l.srv.BoundAddrs()
		var bound []string
		for _, a := range addrs {
			bound = append(bound, a.String())
		}
		ss := l.reg.Sessions()
		running := 0
		for _, s := range ss {
			if s.Running {
				running++
			}
		}
		writeJSON(w, Status{Version: version.Version, Name: l.cfg.Name, PID: os.Getpid(), Uptime: time.Since(l.start).Round(time.Second).String(), Bound: bound, Listeners: DescribeAddrs(addrs, l.cfg.Port), Sessions: len(ss), Running: running, Devices: len(l.store.Devices()), Tmux: l.reg.Terms().Available(r.Context()), Cswap: l.reg.Accounts().Claude != nil, StartedAt: l.start, RecentConnections: l.srv.RecentConnections(), Agents: l.agentStatus(ss)})
	})
	mux.HandleFunc("POST /pair/new", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Label string `json:"label"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
		code, exp, err := l.store.NewPairingCode(req.Label)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, PairInfo{V: 1, Name: l.cfg.Name, Hosts: AdvertiseAddrs(l.srv.BoundAddrs()), Port: l.cfg.Port, Fingerprint: l.srv.Fingerprint(), Code: code, ExpiresAt: exp})
	})
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, l.store.Devices()) })
	mux.HandleFunc("POST /devices/revoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
		if err := l.store.Revoke(req.ID); err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		l.log.Info("device revoked", "device", req.ID)
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /sessions", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, l.reg.Sessions()) })
	mux.HandleFunc("GET /repos", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, l.reg.Repos()) })
	// What the app's Accounts & usage page is given, for checking it on
	// the machine itself.
	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, l.reg.Accounts()) })
	mux.HandleFunc("GET /runs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, l.reg.AllRuns()) })
	mux.HandleFunc("POST /config/reload", func(w http.ResponseWriter, r *http.Request) {
		ws, rs, err := l.reg.Reload()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		writeJSON(w, ReloadResult{Workspaces: ws, Repos: rs})
	})
	mux.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		l.noteMu.Lock()
		notes := append([]Note(nil), l.notes...)
		l.noteMu.Unlock()
		writeJSON(w, notes)
	})
	// Every provider that posts events has POST /hook/<name>. A provider
	// whose hooks were installed before these routes existed also keeps
	// the path its installed hook command posts to.
	for _, p := range l.reg.Providers() {
		dec, ok := p.(provider.HookDecoder)
		if !ok {
			continue
		}
		h := l.handleHook(p, dec)
		mux.HandleFunc("POST /hook/"+p.Name(), h)
		// An agent built on a provider shares its CLI and so its installed
		// hook command, which posts to the provider's route; the handler
		// there finds out whose session it is.
		if lr, ok := p.(provider.LegacyHookRoute); ok && provider.BaseOf(p) == "" {
			mux.HandleFunc("POST "+lr.LegacyHookRoute(), h)
		}
	}
	// A provider whose CLI hands its status line command the account's
	// usage has a route that command posts it to. The agents built on the
	// provider run the same command, so the one route serves them all.
	for _, p := range l.reg.Providers() {
		if sl, ok := p.(provider.StatusLine); ok && provider.BaseOf(p) == "" {
			mux.HandleFunc("POST /statusline/"+p.Name(), l.handleStatusLine(p, sl))
		}
	}
	return mux
}

// handleStatusLine takes what a CLI gave Porthole's status line command.
// Like a hook it is accepted only for a session kept in a home the daemon
// watches.
func (l *Local) handleStatusLine(route provider.Provider, sl provider.StatusLine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "bad status line input", 400)
			return
		}
		feed, err := sl.ParseStatusLine(body)
		if err != nil {
			http.Error(w, "bad status line input", 400)
			return
		}
		owner, known := l.hookOwner(route, provider.HookEvent{SessionID: feed.SessionID, TranscriptPath: feed.TranscriptPath})
		if feed.TranscriptPath == "" || !known {
			l.log.Debug("status line input for a session outside watched profiles", "provider", route.Name(), "path", feed.TranscriptPath)
			writeJSON(w, map[string]any{})
			return
		}
		if real, err := resolveExisting(feed.TranscriptPath); err == nil {
			feed.TranscriptPath = real
		}
		l.reg.StatusFeed(owner, feed)
		writeJSON(w, map[string]any{})
	}
}

// hookOwner picks whose session a hook event is about: the provider the
// route belongs to, or one of the agents built on the same CLI. Their hooks
// run the same command and arrive on the same route, and only where the
// session is kept tells them apart. It reports false when the event names a
// transcript that none of them keeps.
func (l *Local) hookOwner(p provider.Provider, ev provider.HookEvent) (provider.Provider, bool) {
	family := []provider.Provider{p}
	for _, o := range l.reg.Providers() {
		if o.Name() != p.Name() && provider.Family(o) == provider.Family(p) {
			family = append(family, o)
		}
	}
	if ev.TranscriptPath == "" {
		// No transcript: the event can only be about a session that is
		// already known, under whichever of them has it.
		for _, m := range family {
			if _, ok := l.reg.Get(m.Name() + ":" + ev.SessionID); ok {
				return m, true
			}
		}
		return p, true
	}
	for _, m := range family {
		if l.transcriptAllowed(m, ev.TranscriptPath) {
			return m, true
		}
	}
	return p, false
}

func (l *Local) note(n Note) {
	n.At = time.Now()
	l.noteMu.Lock()
	l.notes = append(l.notes, n)
	if len(l.notes) > 100 {
		l.notes = l.notes[len(l.notes)-100:]
	}
	l.noteMu.Unlock()
	title := n.Text
	if s, ok := l.reg.Get(n.SessionKey); ok && s.Title != "" {
		title = s.Title
	}
	if n.Kind == "permission" || n.Kind == "input" || n.Kind == "done" {
		l.log.Info("notice", "kind", n.Kind, "session", n.SessionKey)
		l.srv.Notify(n.Kind, n.SessionKey, title)
	}
}

// handleHook serves one provider's hook endpoint. The provider reduces its
// payload to a provider.HookEvent; what the event does to the session, the
// notices and the permission broker is the same for every provider.
func (l *Local) handleHook(route provider.Provider, dec provider.HookDecoder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := route.Name()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, provider.ErrHookPayload.Error(), 400)
			return
		}
		ev, err := dec.DecodeHook(body)
		if err != nil {
			msg := provider.ErrHookPayload.Error()
			if errors.Is(err, provider.ErrHookSession) {
				msg = provider.ErrHookSession.Error()
			}
			http.Error(w, msg, 400)
			return
		}
		l.log.Debug("hook payload", "provider", name, "body", string(body))
		if ev.SessionID == "" {
			l.log.Debug("hook without a session id", "provider", name, "event", ev.Name)
			writeJSON(w, map[string]any{})
			return
		}
		p, known := l.hookOwner(route, ev)
		name = p.Name()
		key := name + ":" + ev.SessionID
		var sess core.Session
		if ev.TranscriptPath != "" {
			if !known {
				l.log.Warn("hook for transcript outside watched profiles", "provider", name, "path", ev.TranscriptPath)
				writeJSON(w, map[string]any{})
				return
			}
			sess = l.reg.RegisterFromHook(name, ev.SessionID, ev.TranscriptPath, ev.Cwd)
			key = sess.Key
		} else {
			// The payload names no transcript: it can only update a session
			// the scanner already knows.
			sess, _ = l.reg.Get(key)
		}
		l.log.Info("hook", "provider", name, "event", ev.Name, "detail", ev.Detail, "tool_name", ev.Tool, "mode", ev.Mode, "session", ev.SessionID)
		if ev.Mode != "" {
			l.reg.SetPermissionMode(key, ev.Mode)
		}
		via := "hook " + ev.Name
		if ev.Detail != "" {
			via += " " + ev.Detail
		}
		switch ev.Kind {
		case provider.HookSessionStart:
			l.reg.SetStatusVia(key, transcript.StatusIdle, via)
			go l.reg.RefreshAccountsFor(context.Background(), name)
		case provider.HookSessionEnd:
			l.reg.SetStatusVia(key, transcript.StatusExited, via)
		case provider.HookPrompt:
			l.reg.SetStatusVia(key, transcript.StatusBusy, via)
			l.reg.Attention().Reset(key)
		case provider.HookStop:
			// The turn is over now, whatever the last scan read, so the
			// delayed done notice sees an idle session.
			l.reg.SetStatusVia(key, transcript.StatusIdle, via)
			text := ev.Message
			if text == "" {
				text = sess.Title
			}
			l.reg.Attention().Stop(key, text)
		case provider.HookModelSwitch:
			go l.reg.RefreshAccountsFor(context.Background(), name)
		case provider.HookDenied:
			l.reg.SetDenied(key, ev.Tool)
		case provider.HookQuestionClosed:
			l.reg.ClearQuestion(key, "")
		case provider.HookWaitingPermission:
			if cur, ok := l.reg.Get(key); ok && cur.Question != nil {
				// The question dialog counts as a permission prompt to the CLI.
				break
			}
			// The permission request already raised the notice.
			l.reg.SetStatusVia(key, transcript.StatusWaitingPermission, via)
		case provider.HookWaitingInput:
			l.reg.SetStatusVia(key, transcript.StatusWaitingInput, via)
			l.reg.Attention().Input(key, ev.Message)
		case provider.HookIdle:
			// The prompt has been quiet for a while. That asks nothing of the
			// user: the turn ended earlier, and the CLI says the same while
			// background work is still running. It counts as a turn end the
			// stop hook may have missed, so a session the scan cannot read
			// does not stay busy, and it leaves an open dialog alone.
			if cur, ok := l.reg.Get(key); ok && (cur.Question != nil || cur.Status == transcript.StatusWaitingPermission) {
				break
			}
			l.reg.SetStatusVia(key, transcript.StatusIdle, via)
			l.reg.Attention().Stop(key, sess.Title)
		case provider.HookQuestion:
			// No decision: let the dialog open.
			l.reg.SetQuestion(key, questionItems(ev.ToolInput))
		case provider.HookPlanRequest:
			// Let the terminal draw the plan dialog and read it back for the
			// phone.
			l.reg.Attention().Permission(key, ev.Tool)
			l.reg.SetStatusVia(key, transcript.StatusWaitingPermission, via)
			l.reg.RecoverPermissionSoon(key)
		case provider.HookPermissionRequest:
			l.reg.Attention().Permission(key, ev.Tool)
			timeout := time.Duration(l.cfg.Hooks.PermissionTimeoutS) * time.Second
			if timeout <= 0 {
				timeout = 60 * time.Second
			}
			if ans := l.reg.Permissions().Ask(r.Context(), key, ev.Tool, ev.ToolInput, ev.Cwd, timeout); ans != "" {
				writeJSON(w, dec.EncodeDecision(ev, ans))
				return
			}
		}
		writeJSON(w, map[string]any{})
	}
}

// questionItems decodes the AskUserQuestion tool input.
func questionItems(input map[string]any) []core.QuestionItem {
	b, err := json.Marshal(input)
	if err != nil {
		return nil
	}
	var in struct {
		Questions []core.QuestionItem `json:"questions"`
	}
	if json.Unmarshal(b, &in) != nil {
		return nil
	}
	return in.Questions
}

// transcriptAllowed checks the hook's transcript lives in the session store
// of a profile the provider owns: one a known session runs under, a
// configured extra, or the provider's default home. The file may not exist
// yet (a session start in a new project directory), so symlinks are resolved
// on the deepest existing ancestor and the rest of the path is appended.
func (l *Local) transcriptAllowed(p provider.Provider, path string) bool {
	real, err := resolveExisting(path)
	if err != nil {
		return false
	}
	var cands []string
	for _, s := range l.reg.Sessions() {
		if s.Profile != "" {
			cands = append(cands, s.Profile)
		}
	}
	cands = append(cands, l.cfg.Profiles...)
	return p.OwnsTranscript(cands, real)
}

// resolveExisting evaluates symlinks on the longest existing prefix of p and
// appends the missing components, so a path to a file that is about to be
// created resolves like its directory does.
func resolveExisting(p string) (string, error) {
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) {
		return "", errors.New("relative path")
	}
	var rest []string
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real, nil
		}
		parent, base := filepath.Split(p)
		parent = filepath.Clean(parent)
		if base == "" || base == ".." || parent == p {
			return "", err
		}
		rest = append(rest, base)
		p = parent
	}
}

// Run serves the unix socket until ctx ends.
func (l *Local) Run(ctx context.Context) error {
	path := config.SocketPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Refuse to clobber a live daemon.
	if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
		_ = c.Close()
		return fmt.Errorf("another porthole daemon is already listening on %s", path)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}
	srv := &http.Server{Handler: l.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		_ = os.Remove(path)
	}()
	l.log.Info("control socket", "path", path)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// LocalClient talks to a running daemon over the unix socket.
type LocalClient struct{ http *http.Client }

// NewLocalClient dials the control socket.
func NewLocalClient() *LocalClient {
	path := config.SocketPath()
	return &LocalClient{http: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}},
		Timeout: 0,
	}}
}

// Call performs one request; out may be nil.
func (c *LocalClient) Call(ctx context.Context, method, route string, in, out any, timeout time.Duration) error {
	var body *strings.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(b))
	} else {
		body = strings.NewReader("")
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://porthole"+route, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("daemon not reachable (is `porthole serve` running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var msg strings.Builder
		_, _ = fmt.Fprintf(&msg, "daemon returned %s", resp.Status)
		b := make([]byte, 512)
		if n, _ := resp.Body.Read(b); n > 0 {
			msg.WriteString(": " + strings.TrimSpace(string(b[:n])))
		}
		return errors.New(msg.String())
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
