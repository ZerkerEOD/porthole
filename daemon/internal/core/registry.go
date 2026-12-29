package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/accounts/cswap"
	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty"
	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Registry discovers sessions and streams their transcripts.
type Registry struct {
	cfg *config.Config
	tm  *term.Mux
	log *slog.Logger

	mu        sync.RWMutex
	sessions  map[string]*Session
	followers map[string]*follower
	subs      map[string]int // transcript subscribers per key
	// resets keeps a collected follower's reset count, so a later follower
	// of the same transcript does not reuse an epoch.
	resets    map[string]int
	paneSubs  map[string]int // pane subscribers per key
	paneHash  map[string]uint64
	spawned   map[string]spawnInfo // pane id -> info
	answering map[string]bool      // keys whose dialog question.answer is driving
	listeners []Listener
	attention []func(kind, key, text string)
	gate      *AttentionGate

	perm   *permissionBroker
	cs     *cswap.Client
	accts  AccountsSnapshot
	acctMu sync.RWMutex
	// live is what each provider's CLI last answered about its account's
	// usage, by provider name (guarded by acctMu).
	live map[string]*liveEntry
	// idents is who each provider's CLI said is signed in under each home
	// (guarded by acctMu). identKick and identForce wake the account loop
	// to ask again: for a home nothing is known about, and after a login
	// may have changed.
	idents     map[string]identEntry
	identKick  chan struct{}
	identForce chan struct{}
	// quota is what the agents' status line commands reported (quota.go).
	quota quotaState
	// stateDir is where what must outlive a restart is kept; empty until
	// SetStateDir, and then nothing is written.
	stateDir string
	// ledger counts the tokens the agents' sessions used (ledger.go); nil
	// without a state directory. usage is what the account view shows of
	// it, replaced whole when it changes (guarded by acctMu).
	ledger *ledger.Store
	usage  *UsageSnapshot

	// provs are the agent CLIs this registry handles, in matching order.
	// profiles holds each one's home directories, by provider name.
	provs     []provider.Provider
	profiles  map[string][]provider.Profile
	summaries map[string]summaryEntry
	// screenStatus is what each session's pane last said the CLI is doing,
	// for providers with a screen reader (guarded by mu).
	screenStatus map[string]string
	// touched is when the daemon itself last changed each session (a hook,
	// a dialog, a status read off the screen), guarded by mu. Session.
	// UpdatedAt is not that: it is when the session last did work, which
	// is what the list is ordered by.
	touched map[string]time.Time
	// watches is what the scan keeps about each running session to raise
	// notices without hooks (notice.go), guarded by watchMu.
	watchMu sync.Mutex
	watches map[string]*watch

	// runsMu guards runs: commands started in their own window, by session
	// key and run id. runDir, runPoll and runKillAfter override the log
	// directory and timings (tests).
	runsMu       sync.Mutex
	runStartMu   sync.Mutex // serialises RunCommand up to the point the run is recorded
	runs         map[string]map[string]*runState
	runDir       string
	runPoll      time.Duration
	runKillAfter time.Duration
	runFeedWait  time.Duration
	// persistMu orders writes of run files so a later snapshot of a run
	// is never overwritten by an earlier one.
	persistMu sync.Mutex

	// modelMu guards models: what each provider last said its CLI offers.
	modelMu sync.RWMutex
	models  map[string][]provider.Model
	// modelsKicked is when kickModels last started a reading.
	modelsKicked time.Time

	// kick asks Run for a scan ahead of its tick. deadSince is when each
	// pane of a session the daemon started was first seen with its program
	// ended (guarded by mu); deadAfter and closeGrace override the timings
	// of closing (tests).
	kick chan struct{}
	// follows are the running screen follows, one per terminal that can
	// report changes; followRetry overrides the wait after one ends (tests).
	follows       follows
	followRetry   time.Duration
	deadSince     map[string]time.Time
	deadAfter     time.Duration
	closeGrace    time.Duration
	spawnNameOnce sync.Once
	spawnNameRe   *regexp.Regexp

	// dirMu guards the reloadable directory lists (workspaces, repos).
	dirMu      sync.RWMutex
	workspaces []string
	repos      []string
}

type spawnInfo struct {
	Provider    string
	TmuxSession string
	Dir         string
	At          time.Time
	// start is what the provider still has to give the CLI once it runs
	// (provider.Starter); nil when there is nothing, or once it was begun.
	start *provider.SpawnRequest
	// window is set when nothing was started: the terminal interface in
	// the pane left the session it had for a new one (see freshWindow).
	// fromApp is then whether the session it left had been started here.
	window  bool
	fromApp bool
}

type summaryEntry struct {
	// stamp is what the transcript looked like when it was summarized.
	stamp string
	sess  Session
}

// New creates a registry over every registered provider. Call Run to start
// scanning.
func New(cfg *config.Config, log *slog.Logger) *Registry {
	return NewWith(cfg, log, provider.All())
}

// NewWith creates a registry over the given providers, in matching order.
func NewWith(cfg *config.Config, log *slog.Logger, provs []provider.Provider) *Registry {
	r := &Registry{
		cfg:          cfg,
		tm:           term.NewMux(terminals(cfg)...),
		log:          log,
		sessions:     map[string]*Session{},
		followers:    map[string]*follower{},
		subs:         map[string]int{},
		resets:       map[string]int{},
		paneSubs:     map[string]int{},
		paneHash:     map[string]uint64{},
		spawned:      map[string]spawnInfo{},
		answering:    map[string]bool{},
		provs:        provs,
		profiles:     map[string][]provider.Profile{},
		summaries:    map[string]summaryEntry{},
		models:       map[string][]provider.Model{},
		live:         map[string]*liveEntry{},
		idents:       map[string]identEntry{},
		identKick:    make(chan struct{}, 1),
		identForce:   make(chan struct{}, 1),
		quota:        quotaState{entries: map[string]*quotaEntry{}, installed: map[string]instEntry{}},
		screenStatus: map[string]string{},
		touched:      map[string]time.Time{},
		watches:      map[string]*watch{},
		runs:         map[string]map[string]*runState{},
		kick:         make(chan struct{}, 1),
		deadSince:    map[string]time.Time{},
		cs:           &cswap.Client{Binary: cfg.Cswap.Binary},
		workspaces:   append([]string(nil), cfg.Workspaces...),
		repos:        append([]string(nil), cfg.Repos...),
	}
	r.perm = newPermissionBroker(r)
	r.gate = newAttentionGate(r.attend, func(key string) bool {
		s, ok := r.Get(key)
		return ok && waiting(s.Status)
	}, func(key string) bool {
		s, ok := r.Get(key)
		return ok && s.Running && backgroundWork(s)
	})
	return r
}

// terminals are the terminals a daemon with this configuration drives, the
// one sessions start in by default first: Crabitty when it is switched on,
// then tmux. PORTHOLE_NO_CRABITTY leaves Crabitty out whatever the
// configuration says; the daemon's own tests set it, so none of them ever
// reaches the Crabitty of the person running them.
func terminals(cfg *config.Config) []term.Backend {
	var ts []term.Backend
	if cfg.Crabitty.On() && os.Getenv("PORTHOLE_NO_CRABITTY") == "" {
		ts = append(ts, &crabitty.Client{Binary: cfg.Crabitty.Binary})
	}
	return append(ts, &tmux.Client{Binary: cfg.Tmux.Binary})
}

// newSessionTerm is the terminal something the daemon starts goes in: the
// one named, else the configured default, else the first available.
func (r *Registry) newSessionTerm(ctx context.Context, want string) (term.Backend, error) {
	return r.tm.Default(ctx, firstNonEmpty(want, r.cfg.Terminal.Default))
}

// DefaultTerminal names the terminal a session starts in when the app
// names none, or "" when there is none to start one in.
func (r *Registry) DefaultTerminal(ctx context.Context) string {
	b, err := r.newSessionTerm(ctx, "")
	if err != nil {
		return ""
	}
	return b.Name()
}

// Providers returns the agent CLIs this registry handles.
func (r *Registry) Providers() []provider.Provider { return r.provs }

// Provider returns the provider called name.
func (r *Registry) Provider(name string) (provider.Provider, bool) {
	for _, p := range r.provs {
		if p.Name() == name {
			return p, true
		}
	}
	return nil, false
}

// caps returns what sessions of a provider support; nothing for a name no
// provider has.
func (r *Registry) caps(name string) provider.Caps {
	if p, ok := r.Provider(name); ok {
		return p.Caps()
	}
	return provider.Caps{}
}

// Enabled reports whether the provider called name is switched on.
func (r *Registry) Enabled(name string) bool { return r.cfg.Provider(name).On() }

// Binary returns the command that starts a provider's CLI.
func (r *Registry) Binary(p provider.Provider) string {
	return firstNonEmpty(r.cfg.Provider(p.Name()).Binary, p.DefaultBinary())
}

// profilesOf returns the home directories last discovered for a provider.
func (r *Registry) profilesOf(name string) []provider.Profile {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.profiles[name]
}

// Dirs returns the configured workspaces and repositories.
func (r *Registry) Dirs() (workspaces, repos []string) {
	r.dirMu.RLock()
	defer r.dirMu.RUnlock()
	return append([]string(nil), r.workspaces...), append([]string(nil), r.repos...)
}

// Reload re-reads config.toml and repos.toml and applies the directory
// lists. Other settings need a restart. It returns the new lists.
func (r *Registry) Reload() (workspaces, repos []string, err error) {
	fresh, err := config.Load(r.cfg.Path)
	if err != nil {
		return nil, nil, err
	}
	r.dirMu.Lock()
	r.workspaces = append([]string(nil), fresh.Workspaces...)
	r.repos = append([]string(nil), fresh.Repos...)
	r.dirMu.Unlock()
	r.log.Info("config reloaded", "workspaces", fresh.Workspaces, "repos", fresh.Repos)
	return fresh.Workspaces, fresh.Repos, nil
}

// AddListener registers a listener for registry changes.
func (r *Registry) AddListener(l Listener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners = append(r.listeners, l)
}

// OnAttention registers a callback for attention events the registry raises
// itself, such as a pending question (kind input).
func (r *Registry) OnAttention(fn func(kind, key, text string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attention = append(r.attention, fn)
}

func (r *Registry) attend(kind, key, text string) {
	r.mu.RLock()
	fns := make([]func(kind, key, text string), len(r.attention))
	copy(fns, r.attention)
	r.mu.RUnlock()
	for _, fn := range fns {
		fn(kind, key, text)
	}
}

func (r *Registry) each(fn func(l Listener)) {
	r.mu.RLock()
	ls := append([]Listener(nil), r.listeners...)
	r.mu.RUnlock()
	for _, l := range ls {
		fn(l)
	}
}

// Terms exposes the terminals for the server layer.
func (r *Registry) Terms() *term.Mux { return r.tm }

// Config exposes the configuration.
func (r *Registry) Config() *config.Config { return r.cfg }

// Permissions exposes the permission broker.
func (r *Registry) Permissions() *permissionBroker { return r.perm }

// Attention exposes the once-per-wait notice gate the hooks feed.
func (r *Registry) Attention() *AttentionGate { return r.gate }

// Run scans until ctx is done.
func (r *Registry) Run(ctx context.Context) {
	r.scan(ctx)
	r.LoadRuns(ctx)
	r.indexHistory()
	go r.accountsLoop(ctx)
	go r.ledgerLoop(ctx)
	go r.modelsLoop(ctx)
	scanT := time.NewTicker(3 * time.Second)
	tailT := time.NewTicker(300 * time.Millisecond)
	paneT := time.NewTicker(250 * time.Millisecond)
	histT := time.NewTicker(60 * time.Second)
	defer scanT.Stop()
	defer tailT.Stop()
	defer paneT.Stop()
	defer histT.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-scanT.C:
			r.scan(ctx)
			r.gate.Tick()
		case <-r.kick:
			r.scan(ctx)
		case <-tailT.C:
			r.pumpAll()
		case <-paneT.C:
			r.pollPanes(ctx)
		case <-histT.C:
			r.indexHistory()
			r.gcFollowers()
		}
	}
}

// Sessions returns a sorted snapshot: running first, then by UpdatedAt desc.
func (r *Registry) Sessions() []Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if a.Running != b.Running {
			return a.Running
		}
		// Equal times fall back on the start and then the key, so that two
		// calls give the same order.
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		if !a.StartedAt.Equal(b.StartedAt) {
			return a.StartedAt.After(b.StartedAt)
		}
		return a.Key < b.Key
	})
	return out
}

// touch notes that the daemon changed a session just now.
func (r *Registry) touch(key string) {
	r.mu.Lock()
	r.touched[key] = time.Now()
	r.mu.Unlock()
}

// lastChange is when a session last moved, by its own work or by the
// daemon's hand.
func (r *Registry) lastChange(s Session) time.Time {
	r.mu.RLock()
	t := r.touched[s.Key]
	r.mu.RUnlock()
	if s.UpdatedAt.After(t) {
		return s.UpdatedAt
	}
	return t
}

// Get returns one session.
func (r *Registry) Get(key string) (Session, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[key]
	if !ok {
		return Session{}, false
	}
	return *s, true
}

// upsert stores s and notifies listeners when it changed.
func (r *Registry) upsert(s Session) { r.upsertVia(s, "") }

// upsertVia is upsert for a caller that knows why the status may differ:
// via names the source (a hook event, the scan, the screen) in the log line
// every status change leaves. The journal is the only record of why a
// session was shown as waiting.
func (r *Registry) upsertVia(s Session, via string) {
	// Whether a question can be answered follows the session, which may
	// gain or lose its terminal between two scans.
	if q := s.Question; q != nil && q.ReadOnly == r.canAnswer(s) {
		cp := *q
		cp.ReadOnly = !cp.ReadOnly
		s.Question = &cp
	}
	r.mu.Lock()
	old, had := r.sessions[s.Key]
	changed := !had || !sameSession(*old, s)
	cp := s
	r.sessions[s.Key] = &cp
	r.mu.Unlock()
	if had && old.Status != s.Status {
		if via == "" {
			via = "update"
		}
		r.log.Info("status", "session", s.Key, "from", old.Status, "to", s.Status, "via", via)
	}
	if had && old.Status != s.Status && s.Status == transcript.StatusExited {
		r.perm.dropSession(s.Key, "gone")
	}
	if had && old.Status != s.Status && s.Status == transcript.StatusBusy {
		// A CLI without a prompt hook: its transcript turning busy is the
		// only sign of a new prompt. Sessions with one reset on the hook
		// and on answers, since a session in auto mode resumes on its own
		// and each resume must not make the next turn end news.
		if p, ok := r.Provider(s.Provider); ok && !p.Caps().PromptHook {
			r.gate.Reset(s.Key)
		}
	}
	if changed {
		r.each(func(l Listener) { l.SessionUpserted(s) })
	}
}

func (r *Registry) remove(key string) {
	r.mu.Lock()
	_, had := r.sessions[key]
	delete(r.sessions, key)
	delete(r.screenStatus, key)
	delete(r.touched, key)
	// Drop the session's subagent followers with it.
	prefix := key + "#"
	for k := range r.followers {
		if strings.HasPrefix(k, prefix) {
			delete(r.followers, k)
			delete(r.subs, k)
			delete(r.resets, k)
		}
	}
	r.mu.Unlock()
	r.dropWatch(key)
	r.gate.Forget(key)
	r.forgetRuns(key)
	r.perm.dropSession(key, "gone")
	if had {
		r.each(func(l Listener) { l.SessionRemoved(key) })
	}
}

// ---- discovery ----

type liveProc struct {
	pane     term.Pane
	proc     proc.Process
	provider string
}

// runWindowPrefix names the windows of commands started from the app.
const runWindowPrefix = "ph-run-"

// usageWindowPrefix names the windows a provider starts its own CLI in to
// read the account's usage off its screen (provider.UsageWindowPrefix).
// Like a run window, one never hosts a session.
const usageWindowPrefix = provider.UsageWindowPrefix

// mapCLIProcs maps the pid of every process of one of provs to the pane it
// runs under; when two providers match a process the earlier one has it.
// Run windows never host a session, so their panes are skipped even while
// the command runs; a CLI started inside one shows as running outside tmux.
// A CLI in a usage window is the daemon's own and is left out altogether.
// Processes in no pane are listed without one.
func mapCLIProcs(panes []term.Pane, procs map[int]proc.Process, provs []provider.Provider) map[int]liveProc {
	match := func(p proc.Process) string {
		if p.Foreign {
			// Another user's process: its files cannot be read and it is
			// nobody's session here, whatever it is called.
			return ""
		}
		for _, pv := range provs {
			if pv.Match(p) {
				return pv.Name()
			}
		}
		return ""
	}
	byPID := map[int]liveProc{}
	// A CLI the daemon started itself to read usage off its screen is not
	// anybody's session, in a pane or out of one.
	usagePIDs := map[int]bool{}
	for _, pn := range panes {
		if pn.PID > 0 && isUsagePane(pn) {
			usagePIDs[pn.PID] = true
			for _, d := range proc.Descendants(procs, pn.PID) {
				usagePIDs[d.PID] = true
			}
		}
	}
	for _, pn := range panes {
		if pn.Dead || pn.PID <= 0 || isRunPane(pn) || isUsagePane(pn) {
			continue
		}
		own, ok := procs[pn.PID]
		cands := proc.Descendants(procs, pn.PID)
		if ok {
			cands = append(cands, own)
		}
		for _, d := range cands {
			if name := match(d); name != "" {
				byPID[d.PID] = liveProc{pane: pn, proc: d, provider: name}
			}
		}
	}
	for pid, p := range procs {
		if _, ok := byPID[pid]; ok || usagePIDs[pid] {
			continue
		}
		if name := match(p); name != "" {
			byPID[pid] = liveProc{proc: p, provider: name}
		}
	}
	return byPID
}

func (r *Registry) scan(ctx context.Context) {
	procs, err := proc.Processes(ctx)
	if err != nil {
		r.log.Warn("process scan failed", "err", err)
		return
	}
	panes, err := r.tm.ListPanes(ctx)
	if err != nil {
		r.log.Debug("terminal panes", "err", err)
	}
	r.scanWith(ctx, procs, panes)
	r.reapDead(ctx, panes)
	r.unpinAttached(ctx, panes)
}

// discoverProfiles refreshes the profile directories of every provider from
// the configuration and the environment of the running CLI processes.
func (r *Registry) discoverProfiles(procs map[int]proc.Process) {
	found := make(map[string][]provider.Profile, len(r.provs))
	for _, p := range r.provs {
		extra := r.cfg.Profiles
		if own := r.cfg.Provider(p.Name()).Profiles; len(own) > 0 {
			// The agent's own folders first: the first is the one its
			// launcher uses.
			extra = append(append([]string(nil), own...), extra...)
		}
		found[p.Name()] = p.Profiles(extra, procs)
	}
	r.mu.Lock()
	r.profiles = found
	r.mu.Unlock()
}

// enabledProviders returns the providers switched on in the configuration.
func (r *Registry) enabledProviders() []provider.Provider {
	var out []provider.Provider
	for _, p := range r.provs {
		if r.Enabled(p.Name()) {
			out = append(out, p)
		}
	}
	return out
}

// scanWith maps one snapshot of the process table and the tmux panes to the
// running sessions, and marks sessions that are gone as exited.
func (r *Registry) scanWith(ctx context.Context, procs map[int]proc.Process, panes []term.Pane) {
	enabled := r.enabledProviders()
	byPID := mapCLIProcs(panes, procs, enabled)

	seen := map[string]bool{}
	r.discoverProfiles(procs)
	r.beginStarts(byPID)
	for _, p := range enabled {
		name := p.Name()
		var own []provider.Proc
		for pid, lp := range byPID {
			if lp.provider == name {
				own = append(own, provider.Proc{PID: pid, PaneCwd: lp.pane.Path})
			}
		}
		sort.Slice(own, func(i, j int) bool { return own[i].PID < own[j].PID })
		env := provider.LiveEnv{Binary: r.cfg.Provider(name).Binary, Profiles: r.profilesOf(name), Procs: own, Table: procs, Debug: r.log.Debug}
		// One reading of a pane serves the whole scan, and only the panes a
		// provider asks about are read.
		shots := map[int][]string{}
		env.Screen = func(pid int) []string {
			if lines, ok := shots[pid]; ok {
				return lines
			}
			var lines []string
			if lp, ok := byPID[pid]; ok && lp.pane.PaneID != "" {
				if scr, err := r.tm.Capture(ctx, lp.pane.PaneID, 0); err == nil {
					lines = scr.Lines
				}
			}
			shots[pid] = lines
			return lines
		}
		for _, l := range p.Live(ctx, env) {
			if l.SessionID == "" {
				if lp, ok := byPID[l.PID]; ok && l.Fresh && lp.pane.PaneID != "" {
					r.freshWindow(name, lp, l)
				}
				continue
			}
			s := Session{Key: name + ":" + l.SessionID, ID: l.SessionID, Provider: name, Cwd: l.Cwd, Repo: filepath.Base(l.Cwd), Profile: l.ProfileDir, TranscriptPath: l.Path, Running: true, PID: l.PID, Kind: l.Kind, Title: l.Title, Status: l.Status, scanned: l.Detail, listPermission: l.Status == transcript.StatusWaitingPermission, StartedAt: l.StartedAt, PermissionMode: l.Mode, Effort: l.Effort}
			if l.Shells {
				// Some; finishLive puts the number in when the terminal
				// has shown one.
				s.Shells = -1
			}
			if lp, ok := byPID[l.PID]; ok && lp.pane.PaneID != "" {
				s.PaneID, s.TmuxSession, s.Controllable = lp.pane.PaneID, lp.pane.SessionName, true
				s.Terminal = lp.pane.Backend
			}
			if _, known := r.Get(s.Key); !known && r.isRemote(name) {
				// The first chance to ask this agent's service what it
				// offers.
				defer r.kickModels()
			}
			r.finishLive(&s, l.Path)
			seen[s.Key] = true
		}
	}
	// Sessions that were running and are gone: mark exited (keep in history).
	// A placeholder stands for a CLI that has started but has no session
	// yet. Some CLIs have none until their first prompt, so it stays for as
	// long as its pane runs the CLI, and goes two minutes after a start that
	// never produced one.
	hosting := map[string]bool{}
	for _, lp := range byPID {
		if lp.pane.PaneID != "" {
			hosting[lp.provider+"\x00"+lp.pane.PaneID] = true
		}
	}
	r.mu.RLock()
	var gone []Session
	var pendings []string
	for k, s := range r.sessions {
		if s.Pending {
			if time.Since(s.StartedAt) > 2*time.Minute && !hosting[s.Provider+"\x00"+s.PaneID] {
				pendings = append(pendings, k)
			}
			continue
		}
		if s.Running && !seen[k] {
			cp := *s
			gone = append(gone, cp)
		}
	}
	r.mu.RUnlock()
	for _, s := range gone {
		r.endRun(s, "scan: process gone")
	}
	for _, k := range pendings {
		r.remove(k)
	}
	r.scanScreens(ctx)
	r.scanRemotes(ctx)
	r.scanNotices()
}

// finishLive merges summary data and spawn bookkeeping into a live session
// and stores it.
func (r *Registry) finishLive(s *Session, path string) {
	r.mu.RLock()
	prev := r.sessions[s.Key]
	sp, spawnedHere := r.spawned[s.PaneID]
	fl := r.followers[s.Key]
	r.mu.RUnlock()
	acct := r.Accounts()
	if prev != nil {
		s.Account, s.Title = prev.Account, firstNonEmpty(s.Title, prev.Title)
		s.Model, s.LastPrompt, s.Branch = prev.Model, prev.LastPrompt, prev.Branch
		// A session waiting on an approval stays so while the request is
		// held or its dialog is on screen, and while the list says busy
		// without having seen the dialog: the hook raised it and the CLI
		// has yet to draw it. Once the list itself has reported the dialog,
		// its busy means the dialog was answered at the keyboard.
		if prev.Status == transcript.StatusWaitingPermission && s.Status != transcript.StatusWaitingPermission {
			pending := r.perm.HasPending(s.Key)
			if pending || (s.Status == transcript.StatusBusy && !prev.listPermission) {
				s.Status = prev.Status
				s.listPermission = prev.listPermission && pending
			}
		}
		// The scan could not tell what the session is doing. Where hooks
		// report both the prompt and the end of the turn, what they last
		// said still holds; without a prompt hook it may be stale.
		if s.Status == transcript.StatusUnknown && prev.Running && r.caps(s.Provider).PromptHook {
			switch prev.Status {
			case transcript.StatusBusy, transcript.StatusIdle, transcript.StatusWaitingInput, transcript.StatusWaitingPermission:
				s.Status = prev.Status
			}
		}
		s.Spawned, s.LastDenied = prev.Spawned, prev.LastDenied
		// The mode the provider itself reads wins over the one remembered.
		if s.PermissionMode == "" || !r.modeKnown(s.Provider, s.PermissionMode) {
			s.PermissionMode = prev.PermissionMode
		}
		// The queue is read off the screen between scans; keep it while the
		// session can still hold one.
		if r.caps(s.Provider).Queue && s.Running && s.Controllable {
			s.Queued = prev.Queued
		}
		// So is the number of background shell commands.
		if s.Running && s.Controllable {
			s.footerShells = prev.footerShells
		}
		// The dialog stays until a hook or the transcript says it closed;
		// the CLI touches the file while one is open.
		if q := prev.Question; q != nil {
			s.Question, s.Status = q, transcript.StatusWaitingInput
		}
	}
	placeholder := ""
	if spawnedHere && r.family(sp.Provider) == r.family(s.Provider) {
		// The session in the pane is the one that was started there. It
		// usually is the provider asked for; when a launcher of the owner's
		// starts the CLI from another home, it is the agent of that home,
		// and the placeholder must not wait for one that never comes.
		if sp.Provider != s.Provider {
			r.log.Warn("a session started as one agent runs as another", "asked", sp.Provider, "runs", s.Provider, "pane", s.PaneID)
		}
		s.Spawned = !sp.window || sp.fromApp
		placeholder = sp.Provider + ":pending:" + s.PaneID
		r.mu.Lock()
		delete(r.spawned, s.PaneID)
		r.mu.Unlock()
	}
	// A session of an agent of the owner's that is seen for the first time
	// may have been known as its base's until the agent was defined: what a
	// phone kept under that key (whether it opened the session, which
	// decides its notifications) moves to the new one.
	formerKey := ""
	if prev == nil && placeholder == "" {
		if base := r.family(s.Provider); base != s.Provider {
			formerKey = base + ":" + s.ID
		}
	}
	if s.Account == "" {
		s.Account = r.accountFor(s.Provider, s.Profile, acct)
	}
	if path != "" {
		if sum, ok := r.summarize(s.Provider, path); ok {
			if s.Title == "" || s.Title == s.ID {
				s.Title = sum.Title
			}
			s.LastPrompt, s.Branch, s.Size = sum.LastPrompt, sum.Branch, sum.Size
			if s.Model == "" {
				s.Model = sum.Model
			}
			if s.StartedAt.IsZero() {
				s.StartedAt = sum.StartedAt
			}
			s.UpdatedAt = sum.UpdatedAt
			if s.Cwd == "" {
				s.Cwd, s.Repo = sum.Cwd, filepath.Base(sum.Cwd)
			}
		}
	}
	r.sessionExtras(s, prev)
	news, seen := r.readWatch(s.Key, s.Provider, path)
	if r.caps(s.Provider).TranscriptStatus {
		switch {
		case fl != nil:
			// A phone has the session open: its follower reads the same file
			// more often and has already applied what it found.
			if s.Status == transcript.StatusUnknown {
				s.Status = fl.status
			}
		case news.status != "" && !news.first && s.Question == nil && !r.perm.HasPending(s.Key):
			// The transcript moved on since the last scan.
			s.Status = news.status
		}
		if s.Status == transcript.StatusUnknown {
			s.Status = seen
		}
	}
	if fl != nil && fl.model != "" {
		s.Model = fl.model
	}
	holdBusy(s)
	// Parked on background shell commands only while the session is idle:
	// a subagent, a dialog or a hook that knows better has the last word.
	if s.Status != transcript.StatusIdle {
		s.Shells = 0
	} else if s.Shells != 0 && s.footerShells > 0 {
		s.Shells = s.footerShells
	}
	via := "scan"
	if s.scanned != "" {
		via += ": " + s.scanned
	}
	s.scanned = ""
	if s.UpdatedAt.IsZero() {
		if prev != nil && !prev.UpdatedAt.IsZero() {
			s.UpdatedAt = prev.UpdatedAt
		} else {
			s.UpdatedAt = s.StartedAt
		}
		if s.UpdatedAt.IsZero() {
			s.UpdatedAt = time.Now()
		}
	}
	r.upsertVia(*s, via)
	if placeholder != "" {
		// The real session is in place; tell clients, then drop the placeholder.
		r.each(func(l Listener) { l.SessionReplaced(placeholder, s.Key) })
		r.remove(placeholder)
	}
	if formerKey != "" {
		r.each(func(l Listener) { l.SessionReplaced(formerKey, s.Key) })
	}
}

// endRun records that a session no longer runs: its process is gone, or
// the terminal interface that showed it has left it. It stays in the
// history.
func (r *Registry) endRun(s Session, via string) {
	s.Running, s.Controllable, s.PaneID, s.PID, s.Status = false, false, "", 0, transcript.StatusExited
	s.Terminal = ""
	s.Question, s.Queued = nil, nil
	s.Agents = stopAgents(s.Agents)
	r.upsertVia(s, via)
	r.dropWatch(s.Key)
}

// freshWindow stands a placeholder in for the session a terminal interface
// is about to make. The interface has left the session it showed (its
// "/new", say) and the next prompt typed into it makes another; until then
// there is nothing to name. Whoever has the old session open is moved to
// the placeholder, as when a session is started from the app, so that the
// next message goes to the window and not to the session it left.
//
// The session it left is marked as no longer running first, and the
// placeholder does not name its terminal session. The app looks for the
// real session behind a placeholder by pane and by terminal session: it
// would take the session that was just left for it, or, in a terminal
// session of the owner's with several panes, another agent's session
// altogether. The name is kept with the pane's start record, and the
// session the first prompt makes has it again.
func (r *Registry) freshWindow(name string, lp liveProc, l provider.Live) {
	pane := lp.pane.PaneID
	key := name + ":pending:" + pane
	if _, ok := r.Get(key); ok {
		return
	}
	p, ok := r.Provider(name)
	if !ok {
		return
	}
	var left *Session
	r.mu.Lock()
	if si, ok := r.spawned[pane]; ok && !si.window {
		// A session is being started in this pane: its placeholder is on
		// its way, or the real session about to take its place.
		r.mu.Unlock()
		return
	}
	for _, s := range r.sessions {
		if s.PaneID == pane && s.Running && !s.Pending && r.family(s.Provider) == r.family(name) {
			cp := *s
			left = &cp
			break
		}
	}
	now := time.Now()
	si := spawnInfo{Provider: name, TmuxSession: lp.pane.SessionName, Dir: l.Cwd, At: now, window: true}
	ph := Session{Key: key, ID: "pending", Provider: name, Cwd: l.Cwd, Repo: filepath.Base(l.Cwd), Profile: l.ProfileDir, Status: transcript.StatusIdle, Running: true, Controllable: true, PID: l.PID, Kind: l.Kind, PaneID: pane, Terminal: lp.pane.Backend, StartedAt: now, UpdatedAt: now, Pending: true, Title: "New " + p.Label() + " session"}
	if left != nil {
		si.fromApp = left.Spawned
		ph.Spawned, ph.Account, ph.PermissionMode = left.Spawned, left.Account, left.PermissionMode
	}
	if ph.PermissionMode == "" {
		if modes := p.Caps().Modes; len(modes) > 0 {
			ph.PermissionMode = modes[0]
		}
	}
	r.spawned[pane] = si
	r.mu.Unlock()
	leftKey := ""
	if left != nil {
		leftKey = left.Key
	}
	r.log.Info("window on a new session", "provider", name, "pane", pane, "left", leftKey)
	if left != nil {
		r.endRun(*left, "window left for a new session")
	}
	r.upsert(ph)
	if left != nil {
		r.each(func(l Listener) { l.SessionReplaced(left.Key, key) })
	}
}

// movedKey returns the key a session is known under now. A session of a
// home the owner has since defined an agent for was "<base>:<id>" and is
// "<agent>:<id>"; what was saved under the old key belongs to the new one.
func (r *Registry) movedKey(key string) string {
	if _, ok := r.Get(key); ok {
		return key
	}
	prov, id, ok := strings.Cut(key, ":")
	if !ok {
		return key
	}
	for _, p := range r.provs {
		if provider.BaseOf(p) != prov {
			continue
		}
		if _, ok := r.Get(p.Name() + ":" + id); ok {
			return p.Name() + ":" + id
		}
	}
	return key
}

// sameDir reports whether two paths name the same directory.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// startTimeout bounds what a provider does to a CLI it was started for.
const startTimeout = 45 * time.Second

// beginStarts hands each CLI the daemon started, and that now runs, what
// its provider could not put on the command line.
func (r *Registry) beginStarts(byPID map[int]liveProc) {
	for pid, lp := range byPID {
		pane := lp.pane.PaneID
		if pane == "" {
			continue
		}
		r.mu.Lock()
		si, ok := r.spawned[pane]
		if !ok || si.start == nil || r.family(si.Provider) != r.family(lp.provider) {
			r.mu.Unlock()
			continue
		}
		req := *si.start
		si.start = nil
		r.spawned[pane] = si
		r.mu.Unlock()
		p, ok := r.Provider(si.Provider)
		if !ok {
			continue
		}
		st, ok := p.(provider.Starter)
		if !ok {
			continue
		}
		env := provider.StartEnv{PID: pid, Dir: si.Dir, Profiles: r.profilesOf(si.Provider), Debug: r.log.Debug, Warn: r.log.Warn}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
			defer cancel()
			env.Keys = func(keys ...string) error { return r.tm.SendKeys(ctx, pane, keys) }
			env.Type = func(text string) error { return r.tm.SendText(ctx, pane, text, false) }
			env.Screen = func() ([]string, error) {
				scr, err := r.tm.Capture(ctx, pane, 0)
				if err != nil {
					return nil, err
				}
				return plainLines(scr.Lines), nil
			}
			if err := st.Start(ctx, env, req); err != nil {
				r.log.Warn("a started session was not set up as asked", "provider", si.Provider, "pane", pane, "err", err)
				return
			}
			r.log.Info("started session set up", "provider", si.Provider, "pane", pane, "model", req.Model, "mode", req.PermissionMode)
			r.Kick()
		}()
	}
}

// family is the built-in provider a provider belongs to: itself, or for an
// agent of the owner's the one whose CLI it runs.
func (r *Registry) family(name string) string {
	if p, ok := r.Provider(name); ok {
		return provider.Family(p)
	}
	return name
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// summarize caches transcript summaries by what says the transcript has
// changed: the size and time of a file, or the provider's own stamp for a
// session that is not one.
func (r *Registry) summarize(prov, path string) (Session, bool) {
	p, ok := r.Provider(prov)
	if !ok {
		return Session{}, false
	}
	var stamp string
	if sr, ok := p.(provider.Sourcer); ok {
		if stamp, ok = sr.Stamp(path); !ok {
			return Session{}, false
		}
	} else {
		st, err := os.Stat(path)
		if err != nil {
			return Session{}, false
		}
		stamp = strconv.FormatInt(st.Size(), 10) + "|" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	}
	r.mu.RLock()
	e, ok := r.summaries[path]
	r.mu.RUnlock()
	if ok && e.stamp == stamp {
		return e.sess, true
	}
	in, err := p.Summarize(path)
	if err != nil {
		return Session{}, false
	}
	s := Session{ID: in.SessionID, Provider: prov, Title: in.Title, Cwd: in.Cwd, Branch: in.GitBranch, LastPrompt: in.LastPrompt, Model: in.Model, StartedAt: in.StartedAt, UpdatedAt: in.UpdatedAt, Size: in.Size, Sidechain: in.Sidechain}
	s.Key = s.Provider + ":" + s.ID
	s.Repo = filepath.Base(s.Cwd)
	s.TranscriptPath = path
	r.mu.Lock()
	r.summaries[path] = summaryEntry{stamp: stamp, sess: s}
	r.mu.Unlock()
	return s, true
}

// indexHistory lists past transcripts (bounded) so the app can browse them.
func (r *Registry) indexHistory() {
	const maxPerProfile = 300
	for _, p := range r.provs {
		name := p.Name()
		for _, prof := range r.profilesOf(name) {
			infos, err := p.List(prof, 2048)
			if err != nil {
				continue
			}
			if len(infos) > maxPerProfile {
				infos = infos[:maxPerProfile]
			}
			for _, in := range infos {
				key := name + ":" + in.SessionID
				if cur, ok := r.Get(key); ok && cur.Running {
					continue
				}
				s, ok := r.summarize(name, in.Path)
				if !ok || s.Sidechain {
					continue
				}
				s.Profile = prof.Dir
				s.Status = transcript.StatusExited
				if prev, ok := r.Get(key); ok {
					s.Account, s.Spawned = prev.Account, prev.Spawned
					s.Agents, s.Usage = stopAgents(prev.Agents), prev.Usage
				}
				r.upsert(s)
			}
		}
	}
}

// ---- following ----

// Page is a slice of a followed transcript.
type Page struct {
	Events  []transcript.Event
	HasMore bool
	// Epoch names the numbering of Events. Numbers from different epochs
	// cannot be compared.
	Epoch string
	// Reset reports that the client's cursor could not be continued (another
	// epoch, or too far behind): Events is the latest page and replaces
	// whatever the client holds.
	Reset bool
}

// PageQuery says which part of a transcript a client wants. With After set,
// it wants the events past the last one it holds, numbered in Epoch;
// otherwise the page before Before (0 means the latest).
type PageQuery struct {
	Before int64
	After  int64
	Epoch  string
	Limit  int
}

// Subscribe starts streaming a session's transcript. It returns the current
// tail of events so the client can render immediately.
func (r *Registry) Subscribe(key string, before int64, limit int) ([]transcript.Event, bool, error) {
	p, err := r.SubscribePage(key, PageQuery{Before: before, Limit: limit})
	return p.Events, p.HasMore, err
}

// SubscribePage is Subscribe for a client that may already hold part of the
// transcript: see PageQuery.
func (r *Registry) SubscribePage(key string, q PageQuery) (Page, error) {
	s, ok := r.Get(key)
	if !ok {
		return Page{}, errors.New("unknown session")
	}
	if s.TranscriptPath == "" {
		return Page{}, errors.New("session has no transcript yet")
	}
	p, ok := r.Provider(s.Provider)
	if !ok {
		return Page{}, errors.New("unknown provider " + s.Provider)
	}
	if _, ok := p.(provider.SessionExtras); ok {
		// Sessions outside the live scan (history) get their subagents and
		// usage when opened.
		cp := s
		r.sessionExtras(&cp, &s)
		r.upsert(cp)
	}
	r.mu.Lock()
	f, created := r.followerLocked(key, p, s.TranscriptPath)
	others := r.subs[key] > 0
	r.subs[key]++
	r.mu.Unlock()
	return r.readPage(f, q, created, others)
}

// followerLocked returns the follower of key, creating it when there is
// none. The caller holds r.mu.
func (r *Registry) followerLocked(key string, p provider.Provider, path string) (f *follower, created bool) {
	if f = r.followers[key]; f != nil {
		return f, false
	}
	f = newFollower(key, p.NewParser, path, r.openSource(p, path, false), r.resets[key])
	r.followers[key] = f
	return f, true
}

// openSource returns what reads the transcript path names: the provider's
// own reader when its sessions are not files, a file otherwise. With tail,
// only the end of a long transcript is read, enough for its last status.
func (r *Registry) openSource(p provider.Provider, path string, tail bool) transcript.Source {
	if sr, ok := p.(provider.Sourcer); ok {
		return sr.OpenSource(path, tail)
	}
	if tail {
		return transcript.NewFileSource(path, watchWindow)
	}
	return transcript.NewFileSource(path, 0)
}

// readPage brings f up to date and answers q from it. created says the
// follower is new, so what it just read is the whole history and not news;
// others says somebody was already subscribed and must be told what this
// read found.
func (r *Registry) readPage(f *follower, q PageQuery, created, others bool) (Page, error) {
	f.pumpMu.Lock()
	defer f.pumpMu.Unlock()
	if err := r.pumpLocked(f, others, !created); err != nil {
		return Page{}, err
	}
	pg := Page{Epoch: f.epoch()}
	if q.After > 0 {
		if q.Epoch == pg.Epoch {
			if evs, ok := f.since(q.After, maxDelta); ok {
				pg.Events = evs
				return pg, nil
			}
		}
		pg.Reset = true
		pg.Events, pg.HasMore = f.page(0, q.Limit)
		return pg, nil
	}
	pg.Events, pg.HasMore = f.page(q.Before, q.Limit)
	return pg, nil
}

// Unsubscribe decrements the subscriber count; followers are GC'd later.
func (r *Registry) Unsubscribe(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subs[key] > 0 {
		r.subs[key]--
	}
}

// Epoch is the numbering epoch of a followed transcript (a session key or
// an AgentKey), or "" when it is not followed.
func (r *Registry) Epoch(key string) string {
	r.mu.RLock()
	f := r.followers[key]
	r.mu.RUnlock()
	if f == nil {
		return ""
	}
	return f.epoch()
}

// History pages older events for a session (subscribed or not).
func (r *Registry) History(key string, before int64, limit int) ([]transcript.Event, bool, error) {
	s, ok := r.Get(key)
	if !ok || s.TranscriptPath == "" {
		return nil, false, errors.New("unknown session")
	}
	p, ok := r.Provider(s.Provider)
	if !ok {
		return nil, false, errors.New("unknown provider " + s.Provider)
	}
	r.mu.Lock()
	f, created := r.followerLocked(key, p, s.TranscriptPath)
	others := r.subs[key] > 0
	r.mu.Unlock()
	pg, err := r.readPage(f, PageQuery{Before: before, Limit: limit}, created, others)
	return pg.Events, pg.HasMore, err
}

func (r *Registry) pumpAll() {
	r.mu.RLock()
	fs := make([]*follower, 0, len(r.followers))
	for k, f := range r.followers {
		if r.subs[k] > 0 || (r.sessions[k] != nil && r.sessions[k].Running) {
			fs = append(fs, f)
		}
	}
	r.mu.RUnlock()
	for _, f := range fs {
		r.mu.RLock()
		subscribed := r.subs[f.key] > 0
		r.mu.RUnlock()
		f.pumpMu.Lock()
		_ = r.pumpLocked(f, subscribed, true)
		f.pumpMu.Unlock()
	}
}

// pumpLocked reads what is new in f's transcript. With notify the new
// events go to the listeners; with reflect they update the session card.
// Whoever reads them must pass them on: the follower returns each event
// once. The caller holds f.pumpMu.
func (r *Registry) pumpLocked(f *follower, notify, reflect bool) error {
	fresh, reset, err := f.pump()
	if reset {
		// The file started over. Subscribers hold events from the old
		// numbering: an empty batch under the new epoch tells them to load
		// again, which is cheaper than pushing the whole file.
		if notify {
			epoch := f.epoch()
			r.each(func(l Listener) { l.Events(f.key, epoch, nil) })
		}
		return err
	}
	if err != nil || len(fresh) == 0 {
		return err
	}
	if notify {
		epoch := f.epoch()
		r.each(func(l Listener) { l.Events(f.key, epoch, fresh) })
	}
	if !reflect {
		return nil
	}
	// Reflect transcript-derived state on the session card.
	if s, ok := r.Get(f.key); ok {
		caps := r.caps(s.Provider)
		changed := false
		for _, ev := range fresh {
			switch ev.Type {
			case transcript.TypeStatus:
				if caps.TranscriptStatus && s.Running && ev.Status != "" {
					s.Status, changed = ev.Status, true
				}
			case transcript.TypeMeta:
				if t, ok := ev.Meta["title"].(string); ok && t != "" {
					s.Title, changed = t, true
				}
				if lp, ok := ev.Meta["last_prompt"].(string); ok && lp != "" {
					s.LastPrompt, changed = firstLine(lp, 120), true
				}
				if m, ok := ev.Meta["permission_mode"].(string); ok && m != s.PermissionMode && r.modeKnown(s.Provider, m) {
					s.PermissionMode, changed = m, true
				}
			case transcript.TypeUser:
				s.LastPrompt, changed = firstLine(ev.Text, 120), true
			case transcript.TypeModelSwitch:
				s.Model, changed = ev.Model, true
			case transcript.TypeUsage:
				if ev.Usage != nil && ev.Usage.RateLimits != nil && caps.RateLimits {
					r.setRateLimits(s.Provider, ev.Usage.RateLimits, ev.TS)
				}
			}
			if ev.Model != "" && ev.Model != s.Model {
				s.Model, changed = ev.Model, true
			}
		}
		closed := false
		if q := s.Question; q != nil && questionClosedBy(fresh, q.SetAt) {
			s.Question, changed, closed = nil, true, true
			if s.Status == transcript.StatusWaitingInput {
				s.Status = transcript.StatusBusy
			}
		}
		if changed {
			r.touch(s.Key)
			r.upsertVia(s, "transcript")
		}
		if closed {
			// Answered in the terminal: the next notice starts a new wait.
			r.gate.Reset(s.Key)
		}
	}
	return nil
}

// questionClosedBy reports whether evs show the transcript moving on after
// a dialog opened at setAt: the CLI writes nothing while it is open, so a
// result or a new turn stamped later means it closed.
func questionClosedBy(evs []transcript.Event, setAt time.Time) bool {
	for _, ev := range evs {
		if ev.Sidechain || !ev.TS.After(setAt) {
			continue
		}
		switch ev.Type {
		case transcript.TypeToolResult, transcript.TypeUser, transcript.TypeText, transcript.TypeThinking, transcript.TypeCompact:
			return true
		}
	}
	return false
}

// canAnswer reports whether an answer to a question of s can be delivered:
// the dialog is answered by keys, so the agent has to run in a terminal the
// daemon types into.
func (r *Registry) canAnswer(s Session) bool {
	// A question the agent's own service reported is answered there.
	return s.Controllable || (s.Question != nil && s.Question.Remote != "")
}

// SetQuestion records a pending AskUserQuestion dialog for a session and
// raises an input notice. A repeat of the same dialog keeps its id. A
// session the daemon cannot type into still gets its question, marked
// read-only: the person sees what is asked and answers at the machine.
func (r *Registry) SetQuestion(key string, items []QuestionItem) *Question {
	return r.setQuestion(key, items, "")
}

// setQuestion is SetQuestion; remote names the question at the agent's own
// service when that is where it came from and where it is answered.
func (r *Registry) setQuestion(key string, items []QuestionItem, remote string) *Question {
	s, ok := r.Get(key)
	if !ok || len(items) == 0 {
		return nil
	}
	if s.Question != nil && s.Question.Remote == remote && sameQuestions(s.Question.Questions, items) {
		return s.Question
	}
	q := &Question{ID: newQuestionID(), Questions: items, SetAt: time.Now(), Remote: remote}
	s.Question, s.Status = q, transcript.StatusWaitingInput
	q.ReadOnly = !r.canAnswer(s)
	r.touch(key)
	r.upsertVia(s, "question")
	r.log.Info("question pending", "session", key, "id", q.ID, "questions", len(items), "read_only", q.ReadOnly)
	r.gate.Question(key, questionText(q))
	return q
}

// ClearQuestion drops the pending question; id "" matches any.
func (r *Registry) ClearQuestion(key, id string) {
	s, ok := r.Get(key)
	if !ok || s.Question == nil || (id != "" && s.Question.ID != id) {
		return
	}
	s.Question = nil
	if s.Status == transcript.StatusWaitingInput {
		s.Status = transcript.StatusBusy
	}
	r.touch(key)
	r.upsertVia(s, "question closed")
	// Answered or gone: the next notice starts a new wait.
	r.gate.Reset(key)
}

func sameQuestions(a, b []QuestionItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Question != b[i].Question || a[i].Header != b[i].Header || a[i].MultiSelect != b[i].MultiSelect || len(a[i].Options) != len(b[i].Options) {
			return false
		}
		for j := range a[i].Options {
			if a[i].Options[j] != b[i].Options[j] {
				return false
			}
		}
	}
	return true
}

// questionText is the one-line summary of a pending question for notices.
func questionText(q *Question) string {
	if q == nil || len(q.Questions) == 0 {
		return ""
	}
	return firstLine(firstNonEmpty(q.Questions[0].Question, q.Questions[0].Header), 120)
}

func (r *Registry) gcFollowers() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, f := range r.followers {
		s := r.sessions[k]
		if r.subs[k] == 0 && (s == nil || !s.Running) && time.Since(f.lastUse) > 5*time.Minute {
			if n := f.resetCount(); n > 0 {
				r.resets[k] = n
			}
			delete(r.followers, k)
		}
	}
}

func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	rs := []rune(s)
	if len(rs) > max {
		return string(rs[:max]) + "…"
	}
	return s
}

// ---- panes ----

// SubscribePane starts screen polling for a session's pane.
func (r *Registry) SubscribePane(ctx context.Context, key string) (*term.Screen, error) {
	s, ok := r.Get(key)
	if !ok || s.PaneID == "" {
		return nil, errors.New("session has no controllable pane")
	}
	r.mu.Lock()
	r.paneSubs[key]++
	r.mu.Unlock()
	return r.tm.Capture(ctx, s.PaneID, 200)
}

// SubscribeRunPane starts screen polling for the window of one of the
// session's runs. Snapshots reach listeners through Pane with the key
// RunPaneKey(key, id); UnsubscribePane takes the same key.
func (r *Registry) SubscribeRunPane(ctx context.Context, key, id string) (*term.Screen, error) {
	pane, ok := r.runPane(key, id)
	if !ok {
		return nil, errors.New("run has no open window")
	}
	k := RunPaneKey(key, id)
	r.mu.Lock()
	r.paneSubs[k]++
	r.mu.Unlock()
	return r.tm.Capture(ctx, pane, 200)
}

// UnsubscribePane stops polling when the last subscriber leaves.
func (r *Registry) UnsubscribePane(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paneSubs[key] > 0 {
		r.paneSubs[key]--
	}
	if r.paneSubs[key] == 0 {
		delete(r.paneHash, key)
	}
}

func (r *Registry) pollPanes(ctx context.Context) {
	ts := r.paneTargets()
	followed := r.syncFollow(ctx, ts)
	for _, t := range ts {
		if followed[t.pane] {
			continue
		}
		scr, err := r.tm.Capture(ctx, t.pane, 200)
		if err != nil {
			continue
		}
		r.deliverPane(t.key, scr, t.run)
	}
}

// paneTarget is one pane subscription: the key its snapshots go out under
// and the pane they are read from.
type paneTarget struct {
	key, pane string
	run       bool
}

// paneTargets lists what is subscribed to now.
func (r *Registry) paneTargets() []paneTarget {
	r.mu.RLock()
	var ts []paneTarget
	var runKeys []string
	for k, n := range r.paneSubs {
		if n <= 0 {
			continue
		}
		if _, _, ok := SplitRunPaneKey(k); ok {
			runKeys = append(runKeys, k)
		} else if r.sessions[k] != nil && r.sessions[k].PaneID != "" {
			ts = append(ts, paneTarget{key: k, pane: r.sessions[k].PaneID})
		}
	}
	r.mu.RUnlock()
	for _, k := range runKeys {
		key, id, _ := SplitRunPaneKey(k)
		if pane, ok := r.runPane(key, id); ok {
			ts = append(ts, paneTarget{key: k, pane: pane, run: true})
		}
	}
	return ts
}

// deliverPane sends a pane's screen to the listeners when it differs from
// the last one sent under key, and reads the permission mode off it.
func (r *Registry) deliverPane(key string, scr *term.Screen, run bool) {
	h := fnv.New64a()
	for _, l := range scr.Lines {
		h.Write([]byte(l))
		h.Write([]byte{0})
	}
	fmt.Fprintf(h, "%d,%d", scr.CursorX, scr.CursorY)
	sum := h.Sum64()
	r.mu.Lock()
	if r.paneSubs[key] <= 0 {
		r.mu.Unlock()
		return
	}
	changed := r.paneHash[key] != sum
	r.paneHash[key] = sum
	r.mu.Unlock()
	if !changed {
		return
	}
	r.each(func(l Listener) { l.Pane(key, scr) })
	if run {
		return
	}
	s, ok := r.Get(key)
	if !ok || !r.caps(s.Provider).Screen {
		return
	}
	if m, ok := r.modeOn(s.Provider, scr.Lines); ok {
		r.SetPermissionMode(key, m)
	}
}

// ---- control ----

// windowSettle is how long a terminal interface is given to redraw after a
// command was typed into it.
const windowSettle = 900 * time.Millisecond

// SendText types text into a session's pane.
func (r *Registry) SendText(ctx context.Context, key, text string, enter bool) error {
	s, ok := r.Get(key)
	if !ok || !s.Controllable {
		return errors.New("session is not controllable")
	}
	r.log.Info("input", "session", key, "bytes", len(text), "enter", enter)
	// A prompt goes to the agent's own service when it has one: it arrives
	// whole whatever the terminal is showing. A command for the terminal
	// interface itself ("/models") is typed, as is everything when the
	// service is not there.
	if enter && text != "" && !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!") {
		if sent, err := r.promptRemote(ctx, s, text); err != nil {
			return err
		} else if sent {
			return nil
		}
	}
	if enter && r.caps(s.Provider).Bang && strings.HasPrefix(text, "!") && len(text) > 1 && !strings.ContainsAny(text, "\n\r") {
		return r.sendBang(ctx, key, s.PaneID, text[1:])
	}
	if enter && strings.HasPrefix(text, "/") && r.isRemote(s.Provider) {
		// A command of the terminal interface may take its window to
		// another session ("/new"): look again soon, not at the next scan.
		defer time.AfterFunc(windowSettle, r.Kick)
	}
	return r.tm.SendText(ctx, s.PaneID, text, enter)
}

// SendKeys presses keys in a session's pane.
func (r *Registry) SendKeys(ctx context.Context, key string, keys []string) error {
	s, ok := r.Get(key)
	if !ok || !s.Controllable {
		return errors.New("session is not controllable")
	}
	r.log.Info("keys", "session", key, "keys", keys)
	return r.tm.SendKeys(ctx, s.PaneID, keys)
}

// SpawnRequest describes a new or resumed session.
type SpawnRequest struct {
	Provider string `json:"provider"` // a provider name
	Dir      string `json:"dir"`
	Resume   string `json:"resume,omitempty"` // session id to resume
	// Terminal names the terminal to start in ("tmux", "crabitty"); empty
	// is the daemon's default.
	Terminal string `json:"terminal,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	// Extra CLI flags from a small allowlist (e.g. "--permission-mode plan").
	PermissionMode string `json:"permission_mode,omitempty"`
	Model          string `json:"model,omitempty"`
	// Effort is the reasoning effort: one the provider lists, or one the
	// chosen model lists for itself.
	Effort string `json:"effort,omitempty"`
}

// Spawn starts a CLI inside a new tmux session in a workspace directory and
// returns the placeholder session the app can subscribe to.
func (r *Registry) Spawn(ctx context.Context, req SpawnRequest) (Session, error) {
	p, ok := r.Provider(req.Provider)
	if !ok {
		return Session{}, errors.New("unknown provider")
	}
	if !r.Enabled(req.Provider) {
		return Session{}, errors.New("provider disabled")
	}
	dir, err := r.insideWorkspace(req.Dir)
	if err != nil {
		return Session{}, err
	}
	if req.Effort != "" && !r.effortKnown(p, req.Model, req.Effort) {
		return Session{}, errors.New("bad effort")
	}
	if req.Model != "" && !provider.ValidModel(p, req.Model) {
		return Session{}, errors.New("bad model")
	}
	// The modes an agent offers are the ones its home or its owner allows.
	// The app shows only those; a request is held to them as well.
	if modes := p.Caps().Modes; req.PermissionMode != "" && len(modes) > 0 && !slices.Contains(modes, req.PermissionMode) {
		return Session{}, errors.New("this agent is not started in mode " + strconv.Quote(req.PermissionMode))
	}
	preq := provider.SpawnRequest{Resume: req.Resume, Prompt: req.Prompt, PermissionMode: req.PermissionMode, Model: req.Model, Effort: req.Effort}
	argv, err := p.SpawnArgv(r.Binary(p), preq)
	if err != nil {
		return Session{}, err
	}
	pc := r.cfg.Provider(req.Provider)
	if len(pc.Launch) > 0 {
		// The owner's launcher stands where the binary would: it comes
		// from the configuration, and what the app sent follows it as the
		// CLI's own arguments.
		argv = append(append([]string(nil), pc.Launch...), argv[1:]...)
	}
	if req.Resume != "" && len(pc.Profiles) > 0 {
		// What is started opens the data folder its launcher gives it, or
		// the default one: a session kept in another cannot be resumed.
		want := p.DefaultProfileDir()
		if len(pc.Launch) > 0 {
			want = pc.Profiles[0]
		}
		if s, ok := r.Get(req.Provider + ":" + req.Resume); ok && s.Profile != "" && !sameDir(s.Profile, want) {
			return Session{}, fmt.Errorf("that session is kept in %s, which is not where %s is started from here", s.Profile, p.Label())
		}
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%s-%s", r.sessionPrefix(), req.Provider, hex.EncodeToString(rnd[:]))
	tb, err := r.newSessionTerm(ctx, req.Terminal)
	if err != nil {
		return Session{}, err
	}
	pane, err := tb.NewSession(ctx, name, "", dir, argv)
	if err != nil {
		return Session{}, err
	}
	r.log.Info("spawned", "provider", req.Provider, "dir", dir, "terminal", tb.Name(), "terminal_session", name, "pane", pane)
	ph := Session{Key: req.Provider + ":pending:" + pane, ID: "pending", Provider: req.Provider, Cwd: dir, Repo: filepath.Base(dir), Status: transcript.StatusBusy, Running: true, Controllable: true, PaneID: pane, TmuxSession: name, Terminal: tb.Name(), StartedAt: time.Now(), UpdatedAt: time.Now(), Spawned: true, Pending: true, Title: "Starting " + startName(p) + "…", Model: req.Model}
	if modes := p.Caps().Modes; len(modes) > 0 {
		// The first mode is the one the CLI starts in when asked for none.
		ph.PermissionMode = firstNonEmpty(req.PermissionMode, modes[0])
	}
	r.mu.Lock()
	si := spawnInfo{Provider: req.Provider, TmuxSession: name, Dir: dir, At: time.Now()}
	if st, ok := p.(provider.Starter); ok && st.NeedsStart(preq) {
		si.start = &preq
	}
	r.spawned[pane] = si
	r.mu.Unlock()
	r.upsert(ph)
	return ph, nil
}

// startName is what a session that is starting is called until it has a
// title: the provider's id, as it always was, or for an agent of the
// owner's the name the owner gave it.
func startName(p provider.Provider) string {
	if provider.BaseOf(p) != "" {
		return p.Label()
	}
	return p.Name()
}

// insideWorkspace resolves dir and checks the app may start sessions there:
// under a configured workspace, inside an added repository, or exactly a
// directory an agent session has already run in (a "recent" repository).
func (r *Registry) insideWorkspace(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(config.Expand(dir))
	if err != nil {
		return "", fmt.Errorf("directory: %w", err)
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		return "", errors.New("not a directory")
	}
	workspaces, repos := r.Dirs()
	for _, w := range append(workspaces, repos...) {
		wr, err := filepath.EvalSymlinks(w)
		if err != nil {
			continue
		}
		if real == wr || strings.HasPrefix(real, wr+string(filepath.Separator)) {
			return real, nil
		}
	}
	for _, s := range r.Sessions() {
		if s.Cwd == "" {
			continue
		}
		if cr, err := filepath.EvalSymlinks(s.Cwd); err == nil && cr == real {
			return real, nil
		}
	}
	if len(workspaces) == 0 && len(repos) == 0 {
		return "", errors.New("no repositories configured: run `porthole add` inside the repository")
	}
	return "", errors.New("directory is outside configured repositories (run `porthole add` there)")
}

// Repo is a git repository the app can start sessions in.
type Repo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Workspace string `json:"workspace,omitempty"`
	// Source is "workspace" (found by scanning), "repo" (added explicitly)
	// or "recent" (an agent session has run there).
	Source   string    `json:"source"`
	Branch   string    `json:"branch,omitempty"`
	LastUsed time.Time `json:"last_used,omitempty"`
	LastProv string    `json:"last_provider,omitempty"`
}

// Repos lists explicit repositories, git repositories under each workspace
// (two levels deep), and the directories of known sessions, most recently
// used first.
//
// What is found by looking (under a workspace, or where a session ran) is
// listed only when it is a git repository: that keeps scratch folders out.
// A directory the owner listed by name is listed as it is, repository or
// not, since naming it is the owner's say that sessions are started there.
func (r *Registry) Repos() []Repo {
	var out []Repo
	last := map[string]Session{}
	for _, s := range r.Sessions() {
		if s.Cwd == "" {
			continue
		}
		if p, ok := last[s.Cwd]; !ok || s.UpdatedAt.After(p.UpdatedAt) {
			last[s.Cwd] = s
		}
	}
	seen := map[string]bool{}
	add := func(dir, workspace, source string) {
		if seen[dir] {
			return
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			if st, serr := os.Stat(dir); source != "repo" || serr != nil || !st.IsDir() {
				return
			}
		}
		seen[dir] = true
		rp := Repo{Name: filepath.Base(dir), Path: dir, Workspace: workspace, Source: source, Branch: gitBranch(dir)}
		if s, ok := last[dir]; ok {
			rp.LastUsed, rp.LastProv = s.UpdatedAt, s.Provider
		}
		out = append(out, rp)
	}
	workspaces, repos := r.Dirs()
	for _, p := range repos {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			add(real, "", "repo")
		}
	}
	for _, w := range workspaces {
		root, err := filepath.EvalSymlinks(w)
		if err != nil {
			continue
		}
		add(root, w, "workspace")
		l1, _ := os.ReadDir(root)
		for _, d := range l1 {
			if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				continue
			}
			p1 := filepath.Join(root, d.Name())
			add(p1, w, "workspace")
			if seen[p1] {
				continue
			}
			l2, _ := os.ReadDir(p1)
			for _, d2 := range l2 {
				if d2.IsDir() && !strings.HasPrefix(d2.Name(), ".") {
					add(filepath.Join(p1, d2.Name()), w, "workspace")
				}
			}
		}
	}
	for cwd := range last {
		if real, err := filepath.EvalSymlinks(cwd); err == nil {
			add(real, "", "recent")
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastUsed.Equal(out[j].LastUsed) {
			return out[i].LastUsed.After(out[j].LastUsed)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func gitBranch(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
	if err != nil {
		// Worktrees: .git is a file pointing at the gitdir.
		if gd, err2 := os.ReadFile(filepath.Join(dir, ".git")); err2 == nil {
			line := strings.TrimSpace(string(gd))
			if strings.HasPrefix(line, "gitdir: ") {
				b, err = os.ReadFile(filepath.Join(strings.TrimPrefix(line, "gitdir: "), "HEAD"))
			}
		}
		if err != nil {
			return ""
		}
	}
	s := strings.TrimSpace(string(b))
	if strings.HasPrefix(s, "ref: refs/heads/") {
		return strings.TrimPrefix(s, "ref: refs/heads/")
	}
	if len(s) >= 7 {
		return s[:7]
	}
	return s
}

// Skills lists slash commands for a provider, merged across profiles.
func (r *Registry) Skills(prov, repo string) []provider.Skill {
	if repo != "" {
		if real, err := r.insideWorkspace(repo); err == nil {
			repo = real
		} else {
			repo = ""
		}
	}
	var out []provider.Skill
	for _, p := range r.provs {
		if prov != "" && prov != p.Name() {
			continue
		}
		for _, prof := range r.profilesOf(p.Name()) {
			out = append(out, p.Skills(prof.Dir, repo)...)
		}
	}
	return provider.Dedupe(out)
}

// SetStatus overrides a session's status (used by hooks). A status other
// than waiting_input means the dialog, if any, is gone.
func (r *Registry) SetStatus(key, status string) { r.SetStatusVia(key, status, "") }

// SetStatusVia is SetStatus with the source of the change, for the status
// log (see upsertVia).
func (r *Registry) SetStatusVia(key, status, via string) {
	s, ok := r.Get(key)
	if !ok {
		return
	}
	s.Status = status
	if status != transcript.StatusWaitingInput {
		s.Question = nil
	}
	holdBusy(&s)
	if s.Status != transcript.StatusIdle {
		s.Shells = 0
	}
	r.touch(key)
	r.upsertVia(s, via)
}

// setFooterShells records the number of background shell commands the
// terminal's status bar shows. The bar is hidden while a dialog is open, so
// only a number that was read is recorded; none read does not mean none.
func (r *Registry) setFooterShells(key string, n int) {
	if n <= 0 {
		return
	}
	s, ok := r.Get(key)
	if !ok || !s.Running || !s.Controllable {
		return
	}
	if s.footerShells == n && (s.Shells == 0 || s.Shells == n) {
		return
	}
	s.footerShells = n
	if s.Shells != 0 {
		s.Shells = n
	}
	r.upsert(s)
}

// SetDenied records an action auto mode refused.
func (r *Registry) SetDenied(key, tool string) {
	s, ok := r.Get(key)
	if !ok {
		return
	}
	s.LastDenied = &DeniedTool{Tool: tool, At: time.Now()}
	r.touch(key)
	r.upsert(s)
}

// FindByTranscript maps a hook's transcript_path to a session key, resolving
// symlinks so profile aliases match.
func (r *Registry) FindByTranscript(path string) (Session, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.sessions {
		if s.TranscriptPath == "" {
			continue
		}
		sr, err := filepath.EvalSymlinks(s.TranscriptPath)
		if err != nil {
			sr = s.TranscriptPath
		}
		if sr == real {
			return *s, true
		}
	}
	return Session{}, false
}

// RegisterFromHook creates a session entry when a hook arrives for a
// transcript the scanner has not seen yet (e.g. first seconds of a session).
func (r *Registry) RegisterFromHook(prov, sessionID, transcriptPath, cwd string) Session {
	if s, ok := r.FindByTranscript(transcriptPath); ok {
		return s
	}
	s := Session{Key: prov + ":" + sessionID, ID: sessionID, Provider: prov, Cwd: cwd, Repo: filepath.Base(cwd), TranscriptPath: transcriptPath, Running: true, Status: transcript.StatusBusy, StartedAt: time.Now(), UpdatedAt: time.Now(), Kind: "interactive"}
	if sum, ok := r.summarize(prov, transcriptPath); ok {
		s.Title, s.Branch, s.Model = sum.Title, sum.Branch, sum.Model
	}
	r.upsert(s)
	return s
}
