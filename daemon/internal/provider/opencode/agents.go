package opencode

import (
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// A session's subagents are sessions of their own, each with the session
// that started it as its parent. One started in the background outlives
// the turn that started it: the session's own turn ends, its row says idle,
// and it is woken when the subagent reports back. Until then the session is
// still at work, and what a subagent stops to ask (a permission, a
// question) is asked in the session's window, under the subagent's id and
// not the session's.

// maxSubagents bounds how many subagents of one session are asked about at
// the server in one pass, and how deep subagents of subagents are followed.
const (
	maxSubagents  = 12
	maxAgentDepth = 3
)

// serverSlack allows for the clock a process's start is read with, which
// counts whole seconds.
const serverSlack = 3 * time.Second

// subagent is a session working for another, and what it was started as.
type subagent struct {
	row *row
	// job is the record of it as background work; nil for one the session
	// waits for within its own turn.
	job *job
}

type startedAt struct {
	ident string
	at    time.Time
}

var (
	startsMu sync.Mutex
	starts   = map[int]startedAt{}
)

// serverStart is when the server of the window that shows a session
// started, or the zero time when no window shows it. Nothing from before
// that moment is still running: the work of a server ends with it, while
// the records of that work stay in the database as they were.
func serverStart(sessionID string) time.Time {
	epMu.Lock()
	srv := 0
	for tui, id := range shown {
		if id == sessionID && servers[tui] > 0 {
			srv = servers[tui]
			break
		}
	}
	epMu.Unlock()
	if srv <= 0 {
		return time.Time{}
	}
	ident := proc.Identity(srv)
	if ident == "" {
		return time.Time{}
	}
	startsMu.Lock()
	defer startsMu.Unlock()
	if s, ok := starts[srv]; ok && s.ident == ident {
		return s.at
	}
	at := proc.StartTime(srv)
	if len(starts) > 64 {
		clear(starts)
	}
	starts[srv] = startedAt{ident: ident, at: at}
	return at
}

// working returns the subagents at work for the session root, those of its
// subagents included, oldest first. A subagent is at work while its own
// turn is in progress, that turn began under the server that runs now, and
// either it is recorded as background work or the session that started it
// is itself in a turn, waiting for it.
func working(all map[string]*row, children map[string][]*row, jobs map[string][]job, root string, since time.Time) []subagent {
	if since.IsZero() || all[root] == nil {
		return nil
	}
	var out []subagent
	var walk func(parent *row, depth int)
	walk = func(parent *row, depth int) {
		if depth > maxAgentDepth {
			return
		}
		byChild := map[string]*job{}
		for i := range jobs[parent.ID] {
			j := &jobs[parent.ID][i]
			if j.Kind == jobSubagent && j.Child != "" {
				byChild[j.Child] = j
			}
		}
		for _, c := range children[parent.ID] {
			if !c.busy() || ms(c.Busy).Before(since.Add(-serverSlack)) {
				continue
			}
			j := byChild[c.ID]
			if j == nil && !parent.busy() {
				continue
			}
			out = append(out, subagent{row: c, job: j})
			walk(c, depth+1)
		}
	}
	walk(all[root], 1)
	return out
}

// workingFor reads the subagents at work for the session a reference names.
func workingFor(path string) (dbPath, id string, all map[string]*row, children map[string][]*row, jobs map[string][]job, at []subagent, err error) {
	dbPath, id, ok := parseRef(path)
	if !ok {
		return "", "", nil, nil, nil, nil, nil
	}
	all, children, jobs, err = storeFor(dbPath).family()
	if err != nil {
		return dbPath, id, nil, nil, nil, nil, err
	}
	return dbPath, id, all, children, jobs, working(all, children, jobs, id, serverStart(id)), nil
}

// ListAgents implements provider.SessionExtras: the sessions a session
// started, oldest first. Each has a transcript of its own, read like any
// session's.
func (Provider) ListAgents(path string) ([]transcript.AgentInfo, error) {
	dbPath, id, _, children, _, at, err := workingFor(path)
	if err != nil || id == "" {
		return nil, err
	}
	busy := map[string]*job{}
	running := map[string]bool{}
	for _, a := range at {
		running[a.row.ID] = true
		busy[a.row.ID] = a.job
	}
	var out []transcript.AgentInfo
	for _, c := range children[id] {
		out = append(out, transcript.AgentInfo{
			ID:          c.ID,
			Type:        firstNonEmpty(c.Agent, "agent"),
			Description: c.Title,
			Background:  busy[c.ID] != nil,
			Finished:    !running[c.ID],
			Running:     running[c.ID],
			StartedAt:   ms(c.Created),
			UpdatedAt:   ms(c.Updated),
			Model:       c.model(),
			Path:        ref(dbPath, c.ID),
		})
	}
	return out, nil
}

// PendingTasks implements provider.SessionExtras: the background work a
// session has not had the result of. A subagent carries no launch time:
// the CLI drops its record when it reports back, so one that is still
// there and at work is expected however long it takes. A shell command may
// be a watcher that never ends, and is aged as everywhere else.
func (Provider) PendingTasks(path string) ([]provider.PendingTask, error) {
	_, id, _, _, jobs, at, err := workingFor(path)
	if err != nil || id == "" {
		return nil, err
	}
	var out []provider.PendingTask
	for _, a := range at {
		if a.job != nil {
			out = append(out, provider.PendingTask{})
		}
	}
	since := serverStart(id)
	for _, j := range jobs[id] {
		if j.Kind != jobSubagent && !since.IsZero() && !ms(j.Updated).Before(since.Add(-serverSlack)) {
			out = append(out, provider.PendingTask{LaunchedAt: ms(j.Created), Shell: true})
		}
	}
	return out, nil
}

// TranscriptUsage implements provider.SessionExtras. What a session used
// is not read from its messages here.
func (Provider) TranscriptUsage(string) (transcript.Usage, error) { return transcript.Usage{}, nil }

// owners remembers, for each session, which of its subagents a request it
// was shown belongs to: the server answers a request under the session
// that made it.
var (
	ownersMu sync.Mutex
	owners   = map[string]map[string]string{}
)

func noteOwners(session string, m map[string]string) {
	ownersMu.Lock()
	defer ownersMu.Unlock()
	if len(m) == 0 {
		delete(owners, session)
		return
	}
	if len(owners) > 256 {
		clear(owners)
	}
	owners[session] = m
}

// ownerOf returns the session a request shown for session belongs to:
// a subagent of it, or the session itself.
func ownerOf(session, askID string) string {
	ownersMu.Lock()
	defer ownersMu.Unlock()
	if o := owners[session][askID]; o != "" {
		return o
	}
	return session
}
