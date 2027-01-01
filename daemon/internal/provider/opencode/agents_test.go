package opencode

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

func ids(at []subagent) []string {
	var out []string
	for _, a := range at {
		out = append(out, a.row.ID)
	}
	return out
}

// Which subagents are at work is read from the rows and the records of
// background work, and from when the server that runs now started.
func TestWorkingSubagents(t *testing.T) {
	start := time.UnixMilli(1_000_000)
	after, before := start.Add(time.Minute).UnixMilli(), start.Add(-time.Hour).UnixMilli()
	build := func(rootBusy bool) (map[string]*row, map[string][]*row, map[string][]job) {
		root := &row{ID: "root", Busy: before, Idle: after}
		if rootBusy {
			root.Busy, root.Idle = after, 0
		}
		rows := []*row{
			root,
			{ID: "bg", ParentID: "root", Busy: after},                    // in the background, at work
			{ID: "orphan", ParentID: "root", Busy: before},               // its server is gone; the record stayed
			{ID: "fg", ParentID: "root", Busy: after},                    // waited for within the session's turn
			{ID: "done", ParentID: "root", Busy: after, Idle: after + 5}, // reported back
			{ID: "nested", ParentID: "bg", Busy: after},                  // a subagent of a subagent
			{ID: "other", ParentID: "elsewhere", Busy: after},
		}
		all := map[string]*row{}
		children := map[string][]*row{}
		for _, r := range rows {
			all[r.ID] = r
			if r.ParentID != "" {
				children[r.ParentID] = append(children[r.ParentID], r)
			}
		}
		jobs := map[string][]job{
			"root": {
				{Owner: "root", Child: "bg", Kind: jobSubagent, Created: after, Updated: after},
				{Owner: "root", Child: "orphan", Kind: jobSubagent, Created: before, Updated: before},
				{Owner: "root", Child: "done", Kind: jobSubagent, Created: after, Updated: after},
				{Owner: "root", Kind: "shell", Created: after, Updated: after},
			},
		}
		return all, children, jobs
	}
	all, children, jobs := build(false)
	// The session's own turn is over: the subagent in the background and
	// the one it started are at work; nothing waits for "fg" any more.
	if got := ids(working(all, children, jobs, "root", start)); !slices.Equal(got, []string{"bg", "nested"}) {
		t.Errorf("with the session idle: %v", got)
	}
	all, children, jobs = build(true)
	if got := ids(working(all, children, jobs, "root", start)); !slices.Equal(got, []string{"bg", "nested", "fg"}) {
		t.Errorf("with the session in a turn: %v", got)
	}
	// No window shows the session, so no server is known to run anything.
	if got := working(all, children, jobs, "root", time.Time{}); got != nil {
		t.Errorf("with no server: %v", ids(got))
	}
	if got := working(all, children, jobs, "nobody", start); got != nil {
		t.Errorf("for an unknown session: %v", ids(got))
	}
}

const jobTable = "create table job (notification_id text primary key, id text not null, session_id text not null, child_session_id text, kind text not null, title text, status text not null, output text, error text, recovery text not null, time_created integer not null, time_updated integer not null)"

const fxKid = "ses_kid00000000000000000000001"

// addKid gives the fixture session a subagent whose turn began at busy.
func addKid(t *testing.T, w *sql_DB, id, title string, busy int64) {
	t.Helper()
	run(t, w, `insert into session_v2 (id, project_id, parent_id, slug, directory, version, title, agent, time_created, time_updated, time_busy)
		select ?, project_id, id, ?, directory, version, ?, 'explore', ?, ?, ? from session_v2 where id = ?`, id, id, title, busy, busy, busy, fxSession)
}

// A session whose subagent works in the background is still at work, and
// what the subagent stops to ask is the session's to answer: it is listed
// with the session's own requests and answered under the subagent's id.
func TestSubagentKeepsItsSessionAtWorkAndAsksThroughIt(t *testing.T) {
	const tui = 7031
	f := newFakeServer(t)
	tg := f.serve(t, tui, fakePass)
	noteShown(tui, fxSession)
	t.Cleanup(func() { forgetShown(tui) })
	w := f.w
	p := Provider{}

	// A database from before the CLI recorded background work, and a
	// session with no subagent: nothing is listed and nothing fails.
	if agents, err := p.ListAgents(tg.Ref); err != nil || len(agents) != 0 {
		t.Fatalf("no subagents: %+v, %v", agents, err)
	}
	if tasks, err := p.PendingTasks(tg.Ref); err != nil || len(tasks) != 0 {
		t.Fatalf("no background work: %+v, %v", tasks, err)
	}

	now := time.Now().UnixMilli()
	run(t, w, jobTable)
	// The session's own turn is over.
	run(t, w, `update session_v2 set time_busy = ?, time_idle = ?, time_updated = ? where id = ?`, now-5000, now-1000, now, fxSession)
	// Its turn began a moment ago: after this process, which stands for
	// the server, started.
	addKid(t, w, fxKid, "Recompute the digest vectors", now)
	run(t, w, `insert into job values ('n1', ?, ?, ?, 'subagent', 'Recompute the digest vectors', 'running', null, null, '{}', ?, ?)`, fxKid, fxSession, fxKid, now, now)
	// One left "running" by a server that is long gone.
	const orphan = "ses_kid00000000000000000000002"
	old := now - 10*24*3600*1000
	addKid(t, w, orphan, "Left behind", old)
	run(t, w, `insert into job values ('n2', ?, ?, ?, 'subagent', 'Left behind', 'running', null, null, '{}', ?, ?)`, orphan, fxSession, orphan, old, old)
	// A watcher in the background.
	run(t, w, `insert into job values ('n3', 'job_sh', ?, null, 'shell', 'tail -f log', 'running', null, null, '{}', ?, ?)`, fxSession, now, now)

	agents, err := p.ListAgents(tg.Ref)
	if err != nil || len(agents) != 2 {
		t.Fatalf("subagents: %+v, %v", agents, err)
	}
	byID := map[string]int{}
	for i, a := range agents {
		byID[a.ID] = i
	}
	kid, left := agents[byID[fxKid]], agents[byID[orphan]]
	if !kid.Running || kid.Finished || !kid.Background || kid.Description != "Recompute the digest vectors" || kid.Type != "explore" || kid.Path != ref(strings.TrimSuffix(tg.Ref, "#"+fxSession), fxKid) {
		t.Errorf("the subagent at work: %+v", kid)
	}
	if left.Running || !left.Finished {
		t.Errorf("a subagent from before the server started counts as at work: %+v", left)
	}
	tasks, err := p.PendingTasks(tg.Ref)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("background work: %+v, %v", tasks, err)
	}
	agentsWaiting, shells := 0, 0
	for _, k := range tasks {
		if k.Shell {
			shells++
			if k.LaunchedAt.IsZero() {
				t.Error("a shell command carries no launch time, so it would never age out")
			}
		} else {
			agentsWaiting++
		}
	}
	if agentsWaiting != 1 || shells != 1 {
		t.Errorf("background work: %d subagents, %d shells", agentsWaiting, shells)
	}

	// The subagent stops at a permission. The session's own list is empty.
	f.mu.Lock()
	f.kids = map[string][]permissionRequest{fxKid: {{ID: "per_kid1", SessionID: fxKid, Action: "external_directory", Resources: []string{"/tmp/opencode/khverify/*"}, Save: []string{"/tmp/opencode/khverify/*"}}}}
	f.mu.Unlock()
	f.took()
	asks, err := p.Asks(t.Context(), tg)
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks: %+v, %v", asks, err)
	}
	a := asks[0]
	if a.ID != "per_kid1" || a.Kind != provider.AskKindPermission || a.Tool != "external_directory" || a.Description != "Subagent: Recompute the digest vectors" || a.Detail != "/tmp/opencode/khverify/*" || len(a.Options) != 3 {
		t.Errorf("the subagent's request: %+v", a)
	}
	calls := strings.Join(f.took(), "\n")
	if !strings.Contains(calls, "GET /api/session/"+fxKid+"/permission") {
		t.Errorf("the subagent was not asked about:\n%s", calls)
	}
	if strings.Contains(calls, orphan) {
		t.Errorf("a subagent no server runs was asked about:\n%s", calls)
	}
	// Answered under the subagent's id, which is where the server has it.
	if err := p.Answer(t.Context(), tg, "per_kid1", provider.AskAnswer{Option: optionOnce}); err != nil {
		t.Fatal(err)
	}
	if got := f.took(); len(got) != 1 || got[0] != `POST /api/session/`+fxKid+`/permission/per_kid1/reply {"decision":"once"}` {
		t.Errorf("answer sent as %q", got)
	}

	// It reports back: the CLI drops the record and ends the turn.
	f.mu.Lock()
	f.kids = nil
	f.mu.Unlock()
	run(t, w, `delete from job where child_session_id = ?`, fxKid)
	run(t, w, `update session_v2 set time_idle = ?, time_updated = ? where id = ?`, now+1000, now+1000, fxKid)
	agents, _ = p.ListAgents(tg.Ref)
	for _, a := range agents {
		if a.Running || !a.Finished {
			t.Errorf("still at work after it reported back: %+v", a)
		}
	}
	tasks, _ = p.PendingTasks(tg.Ref)
	if len(tasks) != 1 || !tasks[0].Shell {
		t.Errorf("background work after the subagent reported back: %+v", tasks)
	}
	f.took()
	if asks, err := p.Asks(t.Context(), tg); err != nil || len(asks) != 0 {
		t.Fatalf("asks afterwards: %+v, %v", asks, err)
	}
	if calls := strings.Join(f.took(), "\n"); strings.Contains(calls, fxKid) {
		t.Errorf("a finished subagent is still asked about:\n%s", calls)
	}
	// A request that was the session's own is answered under its own id.
	if got := ownerOf(fxSession, "per_1"); got != fxSession {
		t.Errorf("owner of the session's own request = %q", got)
	}
}
