package core

import (
	"errors"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// sessionExtras refreshes a session's subagent list, pending background
// tasks and token usage from its transcript, for providers that record them
// (provider.SessionExtras); for any other provider it does nothing. Both reads are cached by file size and mtime, so an
// unchanged session costs a few stat calls. On a read error the values from
// prev are kept.
//
// A subagent counts as running while it has not reported completion and
// either its transcript changed in the last 20 seconds or the parent session
// is running and its meta.json is of the kind that records completion (so
// a long tool call inside the subagent does not make it look stopped). No
// subagent runs once the parent has exited.
func (r *Registry) sessionExtras(s *Session, prev *Session) {
	x, ok := r.extras(s.Provider)
	if !ok || s.TranscriptPath == "" {
		return
	}
	if agents, err := x.ListAgents(s.TranscriptPath); err == nil {
		for i := range agents {
			a := &agents[i]
			if !s.Running {
				a.Running = false
			} else if !a.Finished && a.ReportsFinish {
				a.Running = true
			}
		}
		s.AgentsTotal = len(agents)
		s.Agents = trimAgents(agents, maxFinishedAgents)
	} else if prev != nil {
		s.Agents, s.AgentsTotal = prev.Agents, prev.AgentsTotal
	}
	s.PendingTasks, s.PendingAgents = 0, 0
	if s.Running {
		if tasks, err := x.PendingTasks(s.TranscriptPath); err == nil {
			cutoff := time.Now().Add(-pendingTaskMaxAge)
			for _, t := range tasks {
				if t.LaunchedAt.IsZero() || t.LaunchedAt.After(cutoff) {
					s.PendingTasks++
					if !t.Shell {
						s.PendingAgents++
					}
				}
			}
		} else if prev != nil {
			s.PendingTasks, s.PendingAgents = prev.PendingTasks, prev.PendingAgents
		}
	}
	if u, err := x.TranscriptUsage(s.TranscriptPath); err == nil {
		if u != (transcript.Usage{}) {
			s.Usage = &u
		} else {
			s.Usage = nil
		}
	} else if prev != nil {
		s.Usage = prev.Usage
	}
}

// extras returns the subagent, task and usage reader of a provider, if its
// transcripts record those.
func (r *Registry) extras(name string) (provider.SessionExtras, bool) {
	p, ok := r.Provider(name)
	if !ok {
		return nil, false
	}
	x, ok := p.(provider.SessionExtras)
	return x, ok
}

// pendingTaskMaxAge bounds how long a background task without a completion
// notice counts. A background Bash call can be a server that never ends;
// past this age it no longer holds a notice back, and a subagent that never
// reported no longer holds the status.
const pendingTaskMaxAge = 30 * time.Minute

// backgroundWork reports whether a session has a running subagent or a
// pending background task of either kind. A turn end is not news while it
// has: the notice waits (see AttentionGate).
func backgroundWork(s Session) bool {
	return s.PendingTasks > 0 || agentWork(s)
}

// agentWork reports whether a subagent of the session is running or was
// launched in the background and has not reported back.
func agentWork(s Session) bool {
	if s.PendingAgents > 0 {
		return true
	}
	for _, a := range s.Agents {
		if a.Running {
			return true
		}
	}
	return false
}

// holdBusy reports a running session that looks idle or waiting for input
// as busy while a subagent works for it: the model resumes when the
// subagent reports back. A permission prompt or an open question still wins.
//
// A background shell command does not hold a session busy. It is as often a
// poll loop, a watcher or a server as it is work, and one left running kept
// a session reading as working for days after its agent had stopped.
func holdBusy(s *Session) {
	if !s.Running || s.Question != nil {
		return
	}
	if (s.Status == transcript.StatusIdle || s.Status == transcript.StatusWaitingInput) && agentWork(*s) {
		s.Status = transcript.StatusBusy
	}
}

// maxFinishedAgents bounds how many finished subagents ride along with a
// session; long sessions accumulate hundreds and every upsert carries them.
const maxFinishedAgents = 40

// trimAgents keeps every running agent and the most recent keep finished
// ones, in the original (oldest first) order. AgentsTotal still counts all.
func trimAgents(agents []transcript.AgentInfo, keep int) []transcript.AgentInfo {
	finished := 0
	for _, a := range agents {
		if !a.Running {
			finished++
		}
	}
	drop := finished - keep
	if drop <= 0 {
		return agents
	}
	out := make([]transcript.AgentInfo, 0, len(agents)-drop)
	for _, a := range agents {
		if !a.Running && drop > 0 {
			drop--
			continue
		}
		out = append(out, a)
	}
	return out
}

// stopAgents returns agents with Running cleared, for a session that exited.
func stopAgents(agents []transcript.AgentInfo) []transcript.AgentInfo {
	if len(agents) == 0 {
		return agents
	}
	out := make([]transcript.AgentInfo, len(agents))
	copy(out, agents)
	for i := range out {
		out[i].Running = false
	}
	return out
}

// AgentKey is the follower and subscription key of one subagent transcript.
func AgentKey(key, agentID string) string { return key + "#" + agentID }

func validAgentID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// agentPath resolves a subagent of a session to its transcript file. Only
// ids listed for the session are accepted.
func (r *Registry) agentPath(key, agentID string) (string, error) {
	s, ok := r.Get(key)
	if !ok {
		return "", errors.New("unknown session")
	}
	x, ok := r.extras(s.Provider)
	if !ok || s.TranscriptPath == "" {
		return "", errors.New("session has no subagents")
	}
	if !validAgentID(agentID) {
		return "", errors.New("unknown agent")
	}
	for _, a := range s.Agents {
		if a.ID == agentID {
			return a.Path, nil
		}
	}
	// The list on the card may predate the agent: look again.
	agents, err := x.ListAgents(s.TranscriptPath)
	if err != nil {
		return "", err
	}
	for _, a := range agents {
		if a.ID == agentID {
			return a.Path, nil
		}
	}
	return "", errors.New("unknown agent " + agentID + " in session " + key)
}

// agentFollower returns (creating if needed) the follower of a subagent.
func (r *Registry) agentFollower(key, agentID string, subscribe bool) (f *follower, created, others bool, err error) {
	path, err := r.agentPath(key, agentID)
	if err != nil {
		return nil, false, false, err
	}
	// A subagent's transcript is in its session's format.
	prov, _, _ := strings.Cut(key, ":")
	p, ok := r.Provider(prov)
	if !ok {
		return nil, false, false, errors.New("unknown provider " + prov)
	}
	k := AgentKey(key, agentID)
	r.mu.Lock()
	f, created = r.followerLocked(k, p, path)
	others = r.subs[k] > 0
	if subscribe {
		r.subs[k]++
	}
	r.mu.Unlock()
	return f, created, others, nil
}

// SubscribeAgent starts streaming one subagent's transcript, read-only. It
// returns the latest page of events; new events reach listeners through
// Events with the key AgentKey(key, agentID).
func (r *Registry) SubscribeAgent(key, agentID string, before int64, limit int) ([]transcript.Event, bool, error) {
	f, created, others, err := r.agentFollower(key, agentID, true)
	if err != nil {
		return nil, false, err
	}
	pg, err := r.readPage(f, PageQuery{Before: before, Limit: limit}, created, others)
	if err != nil {
		r.Unsubscribe(AgentKey(key, agentID))
		return nil, false, err
	}
	return pg.Events, pg.HasMore, nil
}

// UnsubscribeAgent drops one subscription to a subagent transcript.
func (r *Registry) UnsubscribeAgent(key, agentID string) {
	r.Unsubscribe(AgentKey(key, agentID))
}

// HistoryAgent pages older events of a subagent transcript.
func (r *Registry) HistoryAgent(key, agentID string, before int64, limit int) ([]transcript.Event, bool, error) {
	f, created, others, err := r.agentFollower(key, agentID, false)
	if err != nil {
		return nil, false, err
	}
	pg, err := r.readPage(f, PageQuery{Before: before, Limit: limit}, created, others)
	return pg.Events, pg.HasMore, err
}
