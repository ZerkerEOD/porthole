package opencode

import (
	"context"
	"errors"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Provider is the OpenCode integration.
type Provider struct{}

var (
	_ provider.Provider       = Provider{}
	_ provider.Sourcer        = Provider{}
	_ provider.ModelLister    = Provider{}
	_ provider.ModelValidator = Provider{}
	_ provider.ProfileChecker = Provider{}
	_ provider.SessionExtras  = Provider{}
)

func (Provider) Name() string              { return Name }
func (Provider) Label() string             { return "OpenCode" }
func (Provider) DefaultBinary() string     { return "opencode" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

// Caps: what a session is doing is read from its messages and its row in
// the database. What it waits on, and every change to it, goes through the
// server its terminal interface talks to (provider.Remote). The CLI has no
// hooks the daemon installs.
func (Provider) Caps() provider.Caps {
	return provider.Caps{
		Approvals:        true,
		Questions:        true,
		Modes:            []string{modeBuild, modePlan},
		ModeSwitch:       true,
		ModelSwitch:      true,
		EffortSwitch:     true,
		TranscriptStatus: true,
		Subagents:        true,
	}
}

func (Provider) Match(p proc.Process) bool { return match(p) }

func (Provider) Profiles(extra []string, _ map[int]proc.Process) []provider.Profile {
	var out []provider.Profile
	for _, p := range Profiles(extra) {
		out = append(out, provider.Profile{Dir: p.Dir, Store: p.Store})
	}
	return out
}

// startSlack is how long before a terminal interface started a session may
// last have been active and still be the one it shows: the clocks compared
// are the CLI's and ps's, which counts whole seconds.
const startSlack = 3 * time.Second

// tui is one terminal interface whose data folder is watched.
type tui struct {
	pr      provider.Proc
	prof    Profile
	all     map[string]*row
	order   []*row
	hint    string
	cwd     string
	started time.Time
	// win is what the interface's window shows, when it could be read;
	// settled is set once that has decided the session.
	win     window
	settled bool
}

// candidate reports whether r could be a session t shows that it was not
// told to open: a session somebody prompted, of its directory or one that
// was there and has moved (to a worktree, say) since.
func (t *tui) candidate(r *row) bool {
	return r.ParentID == "" && r.Prompts > 0 && (r.Dir == t.cwd || slices.Contains(r.From, t.cwd))
}

// Live maps each terminal interface to the session it shows. The interface
// is a client of a server process, and the server holds the database open:
// that names the data folder, sandbox or not. Which session an interface
// shows is not recorded anywhere. Where the window can be read it says so
// itself: the tab in bold is the session, and a window on "New session"
// shows none (see window.go). Such an interface is reported as fresh, so
// that what is typed next goes to the session it is about to make and not
// to the one it has left. Where the window cannot be read it is worked out:
//
//   - the one it showed at the last scan, the one the daemon set up for it
//     when it started it, or the one its command line names, while that
//     session is there;
//   - for an interface with none of those, the session of its directory
//     that was active most recently since it started (an interface that has
//     not been given a prompt yet has no session);
//   - and an interface moves on to a session of its directory that was made
//     after it started and is more recently active than the one it had.
//
// No session is given to two interfaces. With two of them in one directory
// the younger chooses first, which gets a session made in it right more
// often than not.
func (Provider) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	var profiles []Profile
	for _, p := range env.Profiles {
		profiles = append(profiles, Profile{Dir: p.Dir, Store: p.Store})
	}
	alive := map[int]bool{}
	defer func() { forgetServers(alive) }()
	var tuis []*tui
	for _, pr := range env.Procs {
		srv := serverOf(pr.PID, env.Table)
		prof, ok := profileOf(srv, profiles)
		if !ok {
			// Not a session of a folder that is watched: it is not shown,
			// and its server is never asked anything.
			if env.Debug != nil {
				env.Debug("opencode: no data folder found for a running session; if it runs from a wrapper, list its data folder under [opencode] profiles", "pid", pr.PID, "server", srv)
			}
			continue
		}
		alive[pr.PID] = true
		noteServer(pr.PID, srv)
		all, order, err := storeFor(prof.db()).snapshot()
		if err != nil {
			if env.Debug != nil {
				env.Debug("opencode: database not read", "path", prof.db(), "err", err)
			}
			continue
		}
		t := &tui{pr: pr, prof: prof, all: all, order: order, started: proc.StartTime(pr.PID)}
		if p, ok := env.Table[pr.PID]; ok {
			_, t.hint, _, _ = tuiArgs(p.Args)
		}
		if t.cwd = proc.Cwd(pr.PID); t.cwd == "" {
			t.cwd = pr.PaneCwd
		}
		if env.Screen != nil {
			t.win = readWindow(env.Screen(pr.PID))
		}
		tuis = append(tuis, t)
	}

	chosen := map[int]*row{}
	taken := map[string]bool{}
	take := func(t *tui, r *row) {
		if old := chosen[t.pr.PID]; old != nil {
			delete(taken, old.ID)
		}
		chosen[t.pr.PID], taken[r.ID] = r, true
	}
	// What a window says comes first.
	for _, t := range tuis {
		if !t.win.known {
			if !wasFresh(t.pr.PID) {
				continue
			}
			// Not readable now, and on a new session when it last was.
			t.win = window{known: true, fresh: true, active: -1}
		}
		noteFresh(t.pr.PID, t.win.fresh)
		if t.win.fresh {
			t.settled = true
			// A session the daemon has just made for this interface is
			// its session while the window is still on its way to it.
			if r := t.all[pinnedTo(t.pr.PID)]; r != nil && r.ParentID == "" && !taken[r.ID] {
				take(t, r)
			}
			continue
		}
		dropPin(t.pr.PID)
		if r := t.all[t.shownSession()]; r != nil && r.ParentID == "" && !taken[r.ID] {
			take(t, r)
			t.settled = true
		}
	}
	for _, t := range tuis {
		if t.settled {
			continue
		}
		for _, id := range []string{shownBy(t.pr.PID), t.hint} {
			if r := t.all[id]; r != nil && r.ParentID == "" && !taken[r.ID] {
				take(t, r)
				break
			}
		}
	}
	// The younger interface first.
	var rest []*tui
	for _, t := range tuis {
		if !t.settled {
			rest = append(rest, t)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool { return rest[i].started.After(rest[j].started) })
	for _, t := range rest {
		if chosen[t.pr.PID] != nil || t.started.IsZero() {
			continue
		}
		for _, r := range t.order {
			if !t.candidate(r) || taken[r.ID] {
				continue
			}
			if !r.lastActive().Before(t.started.Add(-startSlack)) {
				take(t, r)
			}
			// Newest first: nothing further down was active since.
			break
		}
	}
	for _, t := range rest {
		cur := chosen[t.pr.PID]
		if cur == nil || t.started.IsZero() {
			continue
		}
		for _, r := range t.order {
			if !r.lastActive().After(cur.lastActive()) {
				break
			}
			if t.candidate(r) && !taken[r.ID] && !ms(r.Created).Before(t.started.Add(-startSlack)) {
				take(t, r)
				break
			}
		}
	}

	var out []provider.Live
	for _, t := range tuis {
		r := chosen[t.pr.PID]
		if r == nil {
			forgetShown(t.pr.PID)
			noteWhere(t.pr.PID, t.cwd)
			if t.settled && t.win.fresh {
				out = append(out, provider.Live{Fresh: true, Cwd: t.cwd, ProfileDir: t.prof.Dir, PID: t.pr.PID, Kind: "interactive", Status: transcript.StatusIdle, Detail: "window on a new session"})
			}
			continue
		}
		noteShown(t.pr.PID, r.ID)
		noteWhere(t.pr.PID, firstNonEmpty(r.Dir, t.cwd))
		status := transcript.StatusIdle
		if r.busy() {
			status = transcript.StatusBusy
		}
		out = append(out, provider.Live{SessionID: r.ID, Cwd: r.Dir, ProfileDir: t.prof.Dir, Path: ref(t.prof.db(), r.ID), PID: t.pr.PID, Kind: "interactive", Title: r.Title, Status: status, Detail: "session row", StartedAt: ms(r.Created), Mode: r.Agent, Effort: r.effort()})
	}
	return out
}

// CheckProfile implements provider.ProfileChecker: the database of a data
// folder opens and has the tables this version reads.
func (Provider) CheckProfile(p provider.Profile) error {
	_, _, err := storeFor(Profile{Dir: p.Dir, Store: p.Store}.db()).snapshot()
	return err
}

// List returns the sessions of a data folder, newest first. minSize is for
// files; here a session nobody prompted is what is left out.
func (Provider) List(p provider.Profile, minSize int64) ([]provider.Info, error) {
	db := Profile{Dir: p.Dir, Store: p.Store}.db()
	_, order, err := storeFor(db).snapshot()
	if err != nil {
		return nil, err
	}
	var out []provider.Info
	for _, r := range order {
		if r.ParentID != "" || r.Bytes == 0 || (minSize > 0 && r.Prompts == 0) {
			continue
		}
		out = append(out, provider.Info{SessionID: r.ID, Path: ref(db, r.ID), Size: r.Bytes, UpdatedAt: r.lastActive()})
	}
	return out, nil
}

// Summarize reads a session card from the session's row and its prompts.
func (Provider) Summarize(path string) (*provider.Info, error) {
	db, id, ok := parseRef(path)
	if !ok {
		return nil, errors.New("not a session reference")
	}
	st := storeFor(db)
	r, err := st.session(id)
	if err != nil {
		return nil, err
	}
	first, last := st.prompts(id)
	in := &provider.Info{SessionID: r.ID, Path: path, Cwd: r.Dir, Title: firstNonEmpty(r.Title, firstLine(first, 120), r.ID), LastPrompt: firstLine(last, 120), Model: r.model(), StartedAt: ms(r.Created), UpdatedAt: r.lastActive(), Size: r.Bytes, Sidechain: r.ParentID != ""}
	return in, nil
}

func (Provider) NewParser() transcript.Parser { return NewParser() }

// OpenSource implements provider.Sourcer.
func (Provider) OpenSource(path string, tail bool) transcript.Source {
	db, id, ok := parseRef(path)
	if !ok {
		return badSource{}
	}
	return newSource(storeFor(db), id, tail)
}

// Stamp implements provider.Sourcer.
func (Provider) Stamp(path string) (string, bool) {
	db, id, ok := parseRef(path)
	if !ok {
		return "", false
	}
	r, err := storeFor(db).session(id)
	if err != nil {
		return "", false
	}
	return r.stamp(), true
}

// badSource is the source of a reference that names nothing.
type badSource struct{}

func (badSource) Read(func(), func([]byte) error) error { return os.ErrNotExist }

// Modes a session can be in: the CLI's primary agents, which is what its
// own Shift+Tab goes through. The first is the one a session starts in.
const (
	modeBuild = "build"
	modePlan  = "plan"
)

// SpawnArgv builds `opencode [-s <id>] [--prompt=<prompt>]`. The terminal
// interface takes no flag for the model, the variant or the agent: those
// are checked here so that nothing unusable is asked for, and reach the
// session through its server once it runs (Start).
func (Provider) SpawnArgv(binary string, req provider.SpawnRequest) ([]string, error) {
	argv := []string{binary}
	if req.Resume != "" {
		if !sessionID.MatchString(req.Resume) {
			return nil, errors.New("bad resume id")
		}
		argv = append(argv, "-s", req.Resume)
	}
	switch req.PermissionMode {
	case "", modeBuild, modePlan:
	default:
		return nil, errors.New("bad permission mode")
	}
	if req.Model != "" && !provider.SafeModelID(req.Model) {
		return nil, errors.New("bad model")
	}
	if req.Effort != "" && !provider.SafeArg(req.Effort) {
		return nil, errors.New("bad effort")
	}
	if req.Prompt != "" && !(Provider{}).NeedsStart(req) {
		// With a model or an agent to set first, the prompt is given once
		// they are (Start).
		argv = append(argv, "--prompt="+req.Prompt)
	}
	return argv, nil
}

func (Provider) Skills(_, repo string) []provider.Skill { return Skills(repo) }

// OwnsTranscript is for the path a hook names; the CLI has no hook.
func (Provider) OwnsTranscript([]string, string) bool { return false }

// ValidModel implements provider.ModelValidator: models are named
// "service/model".
func (Provider) ValidModel(id string) bool {
	return provider.SafeModelID(id) && strings.Contains(id, "/")
}

// Models lists what the servers running now offer, with the variants of
// each as its efforts, and after those the models of recent sessions. Each
// is listed under the service that runs it. With no session running only
// the latter are known: the CLI is not started to ask, since outside its
// wrapper it would list other services than inside.
func (Provider) Models(ctx context.Context, env provider.ModelEnv) []provider.Model {
	live := liveModels(ctx)
	byID := map[string]provider.Model{}
	for _, m := range live {
		byID[m.ID] = m
	}
	// A service may offer hundreds of models and the list sent to the app
	// is cut: the models that were used come first, most recent first.
	var out []provider.Model
	have := map[string]bool{}
	for _, m := range env.Seen {
		if have[m] || !(Provider{}).ValidModel(m) {
			continue
		}
		have[m] = true
		if l, ok := byID[m]; ok {
			out = append(out, l)
		} else {
			out = append(out, modelEntry(m, "", ""))
		}
	}
	for _, m := range live {
		if !have[m.ID] {
			have[m.ID] = true
			out = append(out, m)
		}
	}
	return out
}

// modelEntry is the list entry of a model named "service/model".
func modelEntry(id, label, group string) provider.Model {
	service, model, _ := strings.Cut(id, "/")
	return provider.Model{ID: id, Label: firstNonEmpty(label, model), Group: firstNonEmpty(group, serviceName(service))}
}
