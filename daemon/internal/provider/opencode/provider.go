package opencode

import (
	"context"
	"errors"
	"os"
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
)

func (Provider) Name() string              { return Name }
func (Provider) Label() string             { return "OpenCode" }
func (Provider) DefaultBinary() string     { return "opencode" }
func (Provider) DefaultProfileDir() string { return DefaultProfileDir() }

// Caps: what a session is doing is read from its messages and its row in
// the database. The CLI has no hooks the daemon installs.
func (Provider) Caps() provider.Caps {
	return provider.Caps{TranscriptStatus: true}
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

// Live maps each terminal interface to the session it shows. The interface
// is a client of a server process, and the server holds the database open:
// that names the data folder, sandbox or not. The session is the one the
// command line names, or the one of the interface's directory that was
// active most recently since it started. An interface that has not been
// given a prompt yet has no session.
func (Provider) Live(_ context.Context, env provider.LiveEnv) []provider.Live {
	var profiles []Profile
	for _, p := range env.Profiles {
		profiles = append(profiles, Profile{Dir: p.Dir, Store: p.Store})
	}
	var out []provider.Live
	taken := map[string]bool{}
	for _, pr := range env.Procs {
		srv := serverOf(pr.PID, env.Table)
		prof, ok := profileOf(srv, profiles)
		if !ok {
			if env.Debug != nil {
				env.Debug("opencode: no data folder found for a running session; if it runs from a wrapper, list its data folder under [opencode] profiles", "pid", pr.PID, "server", srv)
			}
			continue
		}
		all, order, err := storeFor(prof.db()).snapshot()
		if err != nil {
			if env.Debug != nil {
				env.Debug("opencode: database not read", "path", prof.db(), "err", err)
			}
			continue
		}
		var hint string
		if p, ok := env.Table[pr.PID]; ok {
			_, hint, _, _ = tuiArgs(p.Args)
		}
		cwd := proc.Cwd(pr.PID)
		if cwd == "" {
			cwd = pr.PaneCwd
		}
		started := proc.StartTime(pr.PID)
		best := all[hint]
		if best != nil && best.ParentID != "" {
			best = nil
		}
		for _, r := range order {
			if r.ParentID != "" || r.Dir != cwd || r.Prompts == 0 || taken[r.ID] {
				continue
			}
			if started.IsZero() || r.lastActive().Before(started.Add(-startSlack)) {
				// Newest first: nothing further down was active since.
				break
			}
			if best == nil || r.lastActive().After(best.lastActive()) {
				best = r
			}
			break
		}
		if best == nil || taken[best.ID] {
			continue
		}
		taken[best.ID] = true
		status := transcript.StatusIdle
		if best.busy() {
			status = transcript.StatusBusy
		}
		out = append(out, provider.Live{SessionID: best.ID, Cwd: best.Dir, ProfileDir: prof.Dir, Path: ref(prof.db(), best.ID), PID: pr.PID, Kind: "interactive", Title: best.Title, Status: status, Detail: "session row", StartedAt: ms(best.Created)})
	}
	return out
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
// session another way.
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
	if req.Prompt != "" {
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

// Models lists the models of recent sessions, each under the service that
// runs it.
func (Provider) Models(_ context.Context, env provider.ModelEnv) []provider.Model {
	var out []provider.Model
	have := map[string]bool{}
	for _, m := range env.Seen {
		if len(out) >= 40 {
			break
		}
		if have[m] || !(Provider{}).ValidModel(m) {
			continue
		}
		have[m] = true
		out = append(out, modelEntry(m, "", ""))
	}
	return out
}

// modelEntry is the list entry of a model named "service/model".
func modelEntry(id, label, group string) provider.Model {
	service, model, _ := strings.Cut(id, "/")
	return provider.Model{ID: id, Label: firstNonEmpty(label, model), Group: firstNonEmpty(group, service)}
}
