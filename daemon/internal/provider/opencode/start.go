package opencode

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

var _ provider.Starter = Provider{}

// NeedsStart implements provider.Starter: the terminal interface takes no
// flag for the model, its variant or the agent. A new session starts with
// the build agent anyway.
func (Provider) NeedsStart(req provider.SpawnRequest) bool {
	if req.Model != "" || req.Effort != "" {
		return true
	}
	return req.PermissionMode != "" && (req.Resume != "" || req.PermissionMode != modeBuild)
}

// How long Start waits for the server of a terminal interface that was
// just started, and for the interface to draw what it was asked for.
const (
	startServerWait = 30 * time.Second
	startModelsWait = 12 * time.Second
)

// startScreenWait is how long the interface is given to draw what a key
// asked for.
var startScreenWait = 4 * time.Second

// Start implements provider.Starter. A session that is resumed is set to
// the agent and model asked for and then given the prompt. A new session
// does not exist until its first prompt, which would go to the default
// model: so the session is created at the server with the agent and the
// model, the terminal interface is told to open it, and the prompt follows.
func (Provider) Start(ctx context.Context, env provider.StartEnv, req provider.SpawnRequest) error {
	ep, err := waitServer(ctx, env.PID)
	if err != nil {
		return err
	}
	t := provider.Target{PID: env.PID, SessionID: req.Resume}
	p := Provider{}
	if req.Resume != "" {
		for _, pr := range env.Profiles {
			db := Profile{Dir: pr.Dir, Store: pr.Store}.db()
			if _, err := storeFor(db).session(req.Resume); err == nil {
				t.Ref, t.ProfileDir = ref(db, req.Resume), pr.Dir
				break
			}
		}
		if req.PermissionMode != "" {
			if _, err := p.SetMode(ctx, t, req.PermissionMode); err != nil {
				return err
			}
		}
		if req.Model != "" || req.Effort != "" {
			if _, _, err := p.SetModel(ctx, t, req.Model, req.Effort); err != nil {
				return err
			}
		}
		if req.Prompt != "" {
			return p.Prompt(ctx, t, req.Prompt)
		}
		return nil
	}

	// A new session is made in the folder the interface runs in.
	dir := firstNonEmpty(windowDir(env.PID), env.Dir)
	body := map[string]any{}
	if req.PermissionMode != "" {
		agents, err := ep.agents(ctx, dir)
		if err != nil {
			return err
		}
		if !agents[req.PermissionMode] {
			return errors.New("OpenCode has no agent called " + req.PermissionMode)
		}
		body["agent"] = req.PermissionMode
	}
	if req.Model != "" {
		// A server that has only just come up lists its models a moment
		// later than it answers, a service at a time: a model that is not
		// there yet is asked for again before it is given up.
		m, err := ep.modelRef(ctx, dir, req.Model, req.Effort)
		for wait := time.Now().Add(startModelsWait); err != nil && time.Now().Before(wait) && ctx.Err() == nil; {
			time.Sleep(700 * time.Millisecond)
			ep.forgetLists()
			m, err = ep.modelRef(ctx, dir, req.Model, req.Effort)
		}
		if err != nil {
			return err
		}
		body["model"] = m
	}
	var made struct {
		Data struct {
			ID    string   `json:"id"`
			Model modelRef `json:"model"`
			Time  struct {
				Created int64 `json:"created"`
			} `json:"time"`
		} `json:"data"`
	}
	if err := ep.call(ctx, http.MethodPost, "/api/session", body, &made); err != nil {
		return err
	}
	if !sessionID.MatchString(made.Data.ID) {
		return errors.New("OpenCode created a session without a usable id")
	}
	t.SessionID = made.Data.ID
	// This is the session of the interface the daemon started, whatever
	// else runs in the same directory, and whatever its window shows until
	// it has opened it.
	noteShown(env.PID, made.Data.ID)
	pin(env.PID, made.Data.ID)
	if req.Model == "" && req.Effort != "" {
		// The effort alone: a variant of the model the session was given.
		if m := made.Data.Model.name(); m != "" {
			if _, _, err := p.SetModel(ctx, t, m, req.Effort); err != nil {
				return err
			}
		}
	}
	if err := openInTUI(ctx, env, made.Data.Time.Created); err != nil && env.Warn != nil {
		// The session runs all the same; the terminal shows it once it is
		// picked from the session list there.
		env.Warn("opencode: the new session was not opened in the terminal interface", "session", made.Data.ID, "err", err)
	}
	if req.Prompt != "" {
		return p.Prompt(ctx, t, req.Prompt)
	}
	return nil
}

// modelRef checks a model and a variant against what the server lists and
// returns the object that names them to it.
func (ep *endpoint) modelRef(ctx context.Context, dir, model, variant string) (map[string]string, error) {
	service, name, ok := strings.Cut(model, "/")
	if !ok || !provider.SafeModelID(model) {
		return nil, errors.New("bad model")
	}
	list, err := ep.models(ctx, dir)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		if m.ProviderID != service || m.ID != name {
			continue
		}
		out := map[string]string{"providerID": service, "id": name}
		if variant != "" {
			has := false
			for _, v := range m.Variants {
				has = has || v.ID == variant
			}
			if !has {
				return nil, errors.New(model + " has no variant called " + variant)
			}
			out["variant"] = variant
		}
		return out, nil
	}
	return nil, errors.New("OpenCode does not list " + model + " here")
}

// waitServer waits for the server a terminal interface starts for itself,
// and for it to answer.
func waitServer(ctx context.Context, tui int) (*endpoint, error) {
	deadline := time.Now().Add(startServerWait)
	var last error
	for {
		if table, err := proc.Processes(ctx); err == nil {
			// The server asked here is the one the daemon's own launch
			// started: a child of the process in the pane it opened.
			if srv := serverOf(tui, table); srv > 0 && table[srv].PPID == tui {
				noteServer(tui, srv)
				ep, err := endpointOfServer(srv)
				if err == nil {
					// It answers once it lists the agents of the folder
					// the interface runs in.
					if dir := windowDir(tui); dir == "" {
						err = unreachable("its folder is not known yet")
					} else if _, err = ep.agents(ctx, dir); err == nil {
						return ep, nil
					}
				}
				last = err
			}
		}
		if time.Now().After(deadline) {
			if last == nil {
				last = unreachable("its server did not start")
			}
			return nil, last
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// The terminal interface's session list, by its default keys: the leader
// key, then "l". A session with no title is listed under when it was made
// (newSessionLabel), and the row the list is on has a bar in front of it:
//
//	    Search sessions in work                              esc
//	    Today
//	┃   New session - 2026-12-28T21:36:42.247Z
//	    Alpha probe session
var (
	keysSessionList = []string{"C-x", "l"}
	sessionListMark = "Search sessions"
	listRowMark     = "┃"
)

// maxListSteps is how far down the list the session is looked for. A
// session that was just made is at its top.
const maxListSteps = 12

// listRow looks for a session's row in the session list on screen: there
// when it is listed, on when the list is on that row.
func listRow(lines []string, label string) (on, there bool) {
	for _, l := range lines {
		i := strings.Index(l, label)
		if i < 0 {
			continue
		}
		there = true
		if strings.Contains(l[:i], listRowMark) {
			return true, true
		}
	}
	return false, there
}

// openInTUI makes the terminal interface show the session created at
// createdMS: it opens the session list, moves to the session's row and
// confirms. The list's own search is no help: from 2.6 it goes by title,
// and this session has none yet. Every step is checked on the screen
// before the next key, so that nothing is typed into the prompt should the
// list not have opened (other key bindings, another version), and Enter is
// only pressed on the row that names the session.
func openInTUI(ctx context.Context, env provider.StartEnv, createdMS int64) error {
	if env.Keys == nil || env.Screen == nil {
		return errors.New("no terminal to type into")
	}
	shows := func(want string) bool {
		deadline := time.Now().Add(startScreenWait)
		for {
			if lines, err := env.Screen(); err == nil && strings.Contains(strings.Join(lines, "\n"), want) {
				return true
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				return false
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	for _, k := range keysSessionList {
		if err := env.Keys(k); err != nil {
			return err
		}
		time.Sleep(120 * time.Millisecond)
	}
	if !shows(sessionListMark) {
		return errors.New("the session list did not open")
	}
	label := newSessionLabel(createdMS)
	if !shows(label) {
		_ = env.Keys("Escape")
		return errors.New("the session list does not show the new session")
	}
	for step := 0; step <= maxListSteps && ctx.Err() == nil; step++ {
		lines, err := env.Screen()
		if err != nil {
			break
		}
		on, there := listRow(lines, label)
		if on {
			return env.Keys("Enter")
		}
		if !there {
			break
		}
		if err := env.Keys("Down"); err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = env.Keys("Escape")
	return errors.New("the new session's row was not reached in the session list")
}
