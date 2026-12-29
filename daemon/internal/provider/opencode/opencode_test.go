package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

func TestMatch(t *testing.T) {
	cases := []struct {
		args    string
		tui     bool
		session string
	}{
		{"opencode", true, ""},
		{"/usr/bin/opencode --standalone", true, ""},
		{"/usr/bin/opencode --standalone -s " + fxSession, true, fxSession},
		{"opencode --session=" + fxSession + " --auto", true, fxSession},
		{"opencode -c", true, ""},
		{"opencode --standalone --prompt serve the files", true, ""},
		{"opencode -p run the tests", true, ""},
		{"opencode --prompt=stats please", true, ""},
		{"opencode -s ../../etc/passwd", true, ""},
		{"opencode serve --stdio --port 0", false, ""},
		{"/usr/bin/opencode serve --service", false, ""},
		{"opencode --standalone serve --port 0", false, ""},
		{"opencode run -m local/x fix it", false, ""},
		{"opencode --log-level DEBUG models", false, ""},
		{"opencode stats --json", false, ""},
		{"opencode --version", false, ""},
	}
	for _, c := range cases {
		got := match(proc.Process{PID: 9, Name: "opencode", Args: c.args})
		_, session, _, _ := tuiArgs(c.args)
		if got != c.tui || (c.tui && session != c.session) {
			t.Errorf("%q: tui=%v session=%q, want %v %q", c.args, got, session, c.tui, c.session)
		}
	}
	if match(proc.Process{PID: 9, Name: "opencode-pty", Args: "opencode-pty daemon"}) {
		t.Error("the pty daemon is taken for the terminal interface")
	}
}

func TestParseRef(t *testing.T) {
	if db, id, ok := parseRef(ref("/data/opencode/"+dbFile, fxSession)); !ok || db != "/data/opencode/"+dbFile || id != fxSession {
		t.Fatalf("round trip: %q %q %v", db, id, ok)
	}
	for _, bad := range []string{"", "/data/opencode/opencode.db", "/data/opencode/opencode.db#", "/data/opencode/opencode.db#ses_", "/data/opencode/opencode.db#ses_a/../b", "/data/opencode/other.db#" + fxSession, "opencode.db#" + fxSession, "/data/opencode/opencode.db#msg_abc"} {
		if _, _, ok := parseRef(bad); ok {
			t.Errorf("parseRef(%q) accepted", bad)
		}
	}
}

// events reads everything new from src through a parser.
func events(t *testing.T, src transcript.Source, p transcript.Parser) (out []transcript.Event, resets int) {
	t.Helper()
	if err := src.Read(func() { resets++; out = nil }, func(line []byte) error {
		evs, err := p.ParseLine(line)
		if err != nil {
			t.Errorf("ParseLine(%s): %v", line, err)
		}
		out = append(out, evs...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out, resets
}

func types(evs []transcript.Event) string {
	var s []string
	for _, e := range evs {
		if e.Type == transcript.TypeStatus {
			s = append(s, e.Status)
		} else {
			s = append(s, e.Type)
		}
	}
	return strings.Join(s, " ")
}

func TestSummarizeAndList(t *testing.T) {
	_, path, w := tempStore(t)
	p := Provider{}
	in, err := p.Summarize(ref(path, fxSession))
	if err != nil {
		t.Fatal(err)
	}
	if in.Title != "Unix timestamp command" || in.Model != "local/qwen3.8:27b" || in.Cwd != fxCwd || in.Sidechain {
		t.Errorf("summary %+v", in)
	}
	if !strings.HasPrefix(in.LastPrompt, "Use your question tool") {
		t.Errorf("last prompt %q", in.LastPrompt)
	}
	// The card is dated by the end of the last turn, not by the row's own
	// last change.
	if got, want := in.UpdatedAt.UnixMilli(), int64(1797423368216); got != want {
		t.Errorf("UpdatedAt = %d, want the end of the last turn %d", got, want)
	}
	before, _ := p.Stamp(ref(path, fxSession))

	// A session nobody prompted, a subagent's session and one with no
	// title: only the last is listed, under its first prompt.
	run(t, w, `insert into session_v2 (id, project_id, slug, directory, version, time_created, time_updated) values ('ses_empty', 'p', 's', ?, '2.5.1', 5, 5)`, fxCwd)
	run(t, w, `insert into session_v2 (id, project_id, parent_id, slug, directory, version, time_created, time_updated) values ('ses_child', 'p', ?, 's', ?, '2.5.1', 6, 6)`, fxSession, fxCwd)
	run(t, w, `insert into session_message values ('msg_c1', 'ses_child', 'user', 1, 6, 6, '{"text":"explore"}')`)
	run(t, w, `insert into session_v2 (id, project_id, slug, directory, version, model, time_created, time_updated) values ('ses_untitled', 'p', 's', ?, '2.5.1', '{"id":"glm","providerID":"venice","variant":"high"}', 7, 7)`, fxCwd)
	run(t, w, `insert into session_message values ('msg_u1', 'ses_untitled', 'user', 1, 7, 7, '{"text":"first line\nsecond line"}')`)
	infos, err := p.List(provider.Profile{Dir: filepath.Dir(path), Store: filepath.Dir(path)}, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range infos {
		ids = append(ids, i.SessionID)
	}
	if strings.Join(ids, " ") != fxSession+" ses_untitled" {
		t.Errorf("listed %v", ids)
	}
	un, err := p.Summarize(ref(path, "ses_untitled"))
	if err != nil || un.Title != "first line" || un.Model != "venice/glm" {
		t.Errorf("untitled session: %+v, %v", un, err)
	}
	if ch, err := p.Summarize(ref(path, "ses_child")); err != nil || !ch.Sidechain {
		t.Errorf("a subagent's session is not marked as one: %+v, %v", ch, err)
	}
	if after, _ := p.Stamp(ref(path, fxSession)); after != before {
		t.Error("the stamp of a session changed when other sessions did")
	}
	run(t, w, `update session_v2 set title = 'Renamed', time_updated = time_updated + 1 where id = ?`, fxSession)
	if after, _ := p.Stamp(ref(path, fxSession)); after == before {
		t.Error("the stamp did not change with the title")
	}
}

// A reply is followed while it is written: the call of a tool when it is
// made, its result when it is there, text and the token count once the
// message is complete. Nothing is delivered twice.
func TestSourceFollowsATurn(t *testing.T) {
	_, path, w := tempStore(t)
	src := Provider{}.OpenSource(ref(path, fxSession), false)
	ps := NewParser()
	if evs, _ := events(t, src, ps); len(evs) == 0 {
		t.Fatal("nothing read")
	}
	now := time.Now().UnixMilli()
	run(t, w, `insert into session_message values ('msg_n1', ?, 'user', 100, ?, ?, '{"time":{"created":1},"text":"list the files"}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_n2', ?, 'assistant', 101, ?, ?, '{"time":{"created":1},"agent":"build","model":{"id":"glm","providerID":"venice","variant":"high"},"content":[]}')`, fxSession, now, now)
	run(t, w, `insert into session_part values ('msg_n2', ?, 0, 'tool', 'call_1', ?, ?, '{"type":"tool","id":"call_1","name":"shell","state":{"status":"running","input":{"command":"ls"}}}')`, fxSession, now, now)
	run(t, w, `insert into session_part values ('msg_n2', ?, 1, 'text', null, ?, ?, '{"type":"text","text":""}')`, fxSession, now, now)
	evs, _ := events(t, src, ps)
	if got := types(evs); got != "user busy busy tool.use" {
		t.Fatalf("while the tool runs: %s", got)
	}
	if evs[3].Tool.Name != "shell" || evs[3].Tool.ID != "call_1" || evs[3].Model != "venice/glm" {
		t.Errorf("tool use %+v model %q", evs[3].Tool, evs[3].Model)
	}
	if evs, _ := events(t, src, ps); len(evs) != 0 {
		t.Fatalf("an unchanged turn delivered %s", types(evs))
	}
	// Only the part changes: the message row is as it was.
	run(t, w, `update session_part set time_updated = ?, data = '{"type":"tool","id":"call_1","name":"shell","state":{"status":"completed","input":{"command":"ls"},"content":[{"type":"text","text":"a.go\nb.go"}]}}' where message_id = 'msg_n2' and ordinal = 0`, now+5)
	evs, _ = events(t, src, ps)
	if got := types(evs); got != "tool.result" || evs[0].Text != "a.go\nb.go" || evs[0].Result.ToolUseID != "call_1" || evs[0].Result.IsError {
		t.Fatalf("after the tool: %s %+v", got, evs)
	}
	run(t, w, `update session_part set time_updated = ?, data = '{"type":"text","text":"Two files."}' where message_id = 'msg_n2' and ordinal = 1`, now+9)
	run(t, w, `update session_message set time_updated = ?, data = '{"time":{"created":1,"completed":2},"agent":"build","model":{"id":"glm","providerID":"venice","variant":"high"},"finish":"stop","cost":0.25,"tokens":{"input":10,"output":20,"reasoning":5,"cache":{"read":30,"write":40}}}' where id = 'msg_n2'`, now+10)
	run(t, w, `insert into session_message values ('msg_n3', ?, 'idle', 102, ?, ?, '{"outcome":"succeeded"}')`, fxSession, now+11, now+11)
	evs, _ = events(t, src, ps)
	if got := types(evs); got != "assistant.text usage idle" {
		t.Fatalf("at the end of the turn: %s", got)
	}
	if evs[0].Text != "Two files." || evs[0].MessageID != "msg_n2" {
		t.Errorf("text %+v", evs[0])
	}
	if u := evs[1].Usage; u == nil || u.InputTokens != 10 || u.OutputTokens != 25 || u.CacheReadTokens != 30 || u.CacheCreationTokens != 40 || u.TotalCostUSD != 0.25 {
		t.Errorf("usage %+v", evs[1].Usage)
	}
	if evs, _ := events(t, src, ps); len(evs) != 0 {
		t.Fatalf("after the turn, a read delivered %s", types(evs))
	}
}

// A tool call that failed, a provider error and an interrupted turn.
func TestParserErrors(t *testing.T) {
	_, path, w := tempStore(t)
	src := Provider{}.OpenSource(ref(path, fxSession), false)
	ps := NewParser()
	events(t, src, ps)
	now := time.Now().UnixMilli()
	run(t, w, `insert into session_message values ('msg_e1', ?, 'assistant', 200, ?, ?, '{"time":{"created":1,"completed":2},"model":{"id":"m","providerID":"p"},"finish":"error","error":{"type":"api","message":"503 from the provider"}}')`, fxSession, now, now)
	run(t, w, `insert into session_part values ('msg_e1', ?, 0, 'tool', 'call_e', ?, ?, '{"type":"tool","id":"call_e","name":"shell","state":{"status":"error","input":{"command":"rm x"},"error":{"type":"aborted","message":"The user declined this tool call"}}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_e2', ?, 'assistant', 201, ?, ?, '{"time":{"created":1,"completed":2},"model":{"id":"m","providerID":"p"},"finish":"error","error":{"type":"aborted","message":"Step interrupted"}}')`, fxSession, now, now)
	evs, _ := events(t, src, ps)
	if got := types(evs); got != "busy tool.use tool.result system busy" {
		t.Fatalf("got %s", got)
	}
	if !evs[2].Result.IsError || evs[2].Text != "The user declined this tool call" {
		t.Errorf("declined call: %+v %q", evs[2].Result, evs[2].Text)
	}
	if evs[3].Level != "error" || evs[3].Text != "503 from the provider" {
		t.Errorf("provider error: %+v", evs[3])
	}
}

// What the CLI tells the model by itself (a background command or subagent
// has finished) is a note in the transcript; its notes about the model's
// instructions are not shown.
func TestParserBackgroundResults(t *testing.T) {
	_, path, w := tempStore(t)
	src := Provider{}.OpenSource(ref(path, fxSession), false)
	ps := NewParser()
	events(t, src, ps)
	now := time.Now().UnixMilli()
	run(t, w, `insert into session_message values ('msg_s1', ?, 'synthetic', 300, ?, ?, '{"time":{"created":1},"text":"<background-result kind=\"shell\">ok</background-result>","description":"go test ./...","metadata":{"source":"shell","shellID":"sh_1","state":"completed"}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_s2', ?, 'synthetic', 301, ?, ?, '{"time":{"created":1},"text":"<background-result kind=\"subagent\">found</background-result>","description":"Trace the paths","metadata":{"source":"subagent","agent":"Explore","state":"completed"}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_s3', ?, 'system', 302, ?, ?, '{"time":{"created":1},"text":"Today is another day","description":"Instructions updated: core/date","metadata":{"notice":"instructions"}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_s4', ?, 'synthetic', 303, ?, ?, '{"time":{"created":1},"text":"something a later version adds"}')`, fxSession, now, now)
	evs, _ := events(t, src, ps)
	if got := types(evs); got != "system busy system busy" {
		t.Fatalf("got %s", got)
	}
	if evs[0].Level != "info" || evs[0].Text != "Background command completed: go test ./..." || evs[2].Text != "Subagent completed: Trace the paths" {
		t.Errorf("notes: %q, %q (level %q)", evs[0].Text, evs[2].Text, evs[0].Level)
	}
}

// Messages that were delivered and are gone make the source start over.
func TestSourceResetsWhenMessagesGo(t *testing.T) {
	_, path, w := tempStore(t)
	src := Provider{}.OpenSource(ref(path, fxSession), false)
	ps := NewParser()
	all, _ := events(t, src, ps)
	run(t, w, `delete from session_part where message_id in (select id from session_message where session_id = ? and seq > 40)`, fxSession)
	run(t, w, `delete from session_message where session_id = ? and seq > 40`, fxSession)
	evs, resets := events(t, src, NewParser())
	if resets != 1 || len(evs) == 0 || len(evs) >= len(all) {
		t.Fatalf("after a revert: %d resets, %d events of %d", resets, len(evs), len(all))
	}
}

// A source that only has to say what the session is doing starts near the
// end, and says so even when the messages it starts from do not.
func TestSourceTail(t *testing.T) {
	_, path, w := tempStore(t)
	full, _ := events(t, Provider{}.OpenSource(ref(path, fxSession), false), NewParser())
	// The fixture has fewer messages than the window: pad it.
	for i := 0; i < 2*tailMessages; i++ {
		run(t, w, `insert into session_message values (?, ?, 'model-switched', ?, 1, 1, '{"model":{"id":"a","providerID":"x"},"previous":{"id":"b","providerID":"x"}}')`, "msg_pad"+string(rune('A'+i%26))+string(rune('a'+i/26)), fxSession, 1000+i)
	}
	run(t, w, `update session_v2 set time_busy = time_idle + 1 where id = ?`, fxSession)
	src := Provider{}.OpenSource(ref(path, fxSession), true)
	evs, _ := events(t, src, NewParser())
	if len(evs) != tailMessages+1 || len(evs) >= len(full) {
		t.Fatalf("tail read %d events, the whole session has %d", len(evs), len(full))
	}
	if last := evs[len(evs)-1]; last.Type != transcript.TypeStatus || last.Status != transcript.StatusBusy {
		t.Errorf("the tail does not end with what the session row says: %+v", last)
	}
	now := time.Now().UnixMilli()
	run(t, w, `insert into session_message values ('msg_t1', ?, 'idle', 5000, ?, ?, '{"outcome":"succeeded"}')`, fxSession, now, now)
	if evs, _ := events(t, src, NewParser()); types(evs) != "idle" {
		t.Errorf("after the tail: %s", types(evs))
	}
}

// The database is read while the CLI is gone, too: nothing else has it
// open and its write-ahead log has been folded in.
func TestReadsADatabaseNobodyHasOpen(t *testing.T) {
	_, path, w := tempStore(t)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Log("the write-ahead log is still there after the writer closed")
	}
	if _, err := (Provider{}).Summarize(ref(path, fxSession)); err != nil {
		t.Fatalf("summary of a database nobody has open: %v", err)
	}
	evs, _ := events(t, Provider{}.OpenSource(ref(path, fxSession), false), NewParser())
	if len(evs) == 0 {
		t.Fatal("nothing read")
	}
}

// Reading never writes: the database file is the same before and after.
func TestReadingDoesNotChangeTheDatabase(t *testing.T) {
	_, path, w := tempStore(t)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{}
	if _, err := p.Summarize(ref(path, fxSession)); err != nil {
		t.Fatal(err)
	}
	events(t, p.OpenSource(ref(path, fxSession), false), NewParser())
	err = storeFor(path).query(func(ctx context.Context, db *sql_DB) error {
		_, err := db.ExecContext(ctx, `update session_v2 set title = 'written'`)
		return err
	})
	if err == nil {
		t.Error("a write through the reading connection was accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the database file changed while it was read")
	}
}

// A database whose tables are not the ones read is left alone, with an
// error that says so.
func TestUnknownSchema(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	path := filepath.Join(dir, dbFile)
	w, err := sql_Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Exec(`create table session_v2 (id text primary key, title text)`); err != nil {
		t.Fatal(err)
	}
	if _, err := (Provider{}).Summarize(ref(path, fxSession)); err == nil || !strings.Contains(err.Error(), "not one this version reads") {
		t.Fatalf("err = %v", err)
	}
	if got := Profiles([]string{dir}); len(got) != 1 {
		t.Fatalf("profiles %v", got)
	}
	if _, err := (Provider{}).List(provider.Profile{Dir: dir, Store: dir}, 0); err == nil {
		t.Error("List of an unknown schema returned no error")
	}
}

// A terminal interface is mapped to its session through the process that
// serves it and the database that process has open, wherever that database
// is as the process sees it.
func TestLive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	// The sandbox's data folder, named in the configuration; the default
	// folder holds another database.
	dir := filepath.Join(home, "sandbox", "share")
	path, w := seed(t, dir)
	// It is not open in this process, which stands for the server below.
	_, ow := seed(t, DefaultProfileDir())
	ow.Close()
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	run(t, w, `update session_v2 set directory = ?, time_busy = ?, time_idle = ? where id = ?`, cwd, now+1000, now+2000, fxSession)

	// A process whose directory is the repository stands for the terminal
	// interface; this test process, which has the database open through w,
	// for the server it started.
	tui := osexec.Command("sleep", "30")
	tui.Dir = cwd
	if err := tui.Start(); err != nil {
		t.Skip("cannot start a process:", err)
	}
	defer func() { _ = tui.Process.Kill(); _, _ = tui.Process.Wait() }()
	table := map[int]proc.Process{
		tui.Process.Pid: {PID: tui.Process.Pid, PPID: 1, Name: "opencode", Args: "/usr/bin/opencode --standalone"},
		os.Getpid():     {PID: os.Getpid(), PPID: tui.Process.Pid, Name: "opencode", Args: "opencode serve --stdio --port 0"},
	}
	p := Provider{}
	profs := p.Profiles([]string{dir}, nil)
	if len(profs) != 2 {
		t.Fatalf("profiles %+v", profs)
	}
	env := provider.LiveEnv{Profiles: profs, Procs: []provider.Proc{{PID: tui.Process.Pid}}, Table: table}
	live := p.Live(context.Background(), env)
	if len(live) != 1 {
		t.Fatalf("live %+v", live)
	}
	l := live[0]
	if l.SessionID != fxSession || l.Path != ref(path, fxSession) || l.ProfileDir != dir || l.PID != tui.Process.Pid || l.Cwd != cwd || l.Status != transcript.StatusIdle {
		t.Errorf("live %+v", l)
	}
	// A turn in progress, on a variant of the model: that is its effort.
	// A model left on its default has none to name.
	run(t, w, `update session_v2 set time_busy = ?, model = '{"id":"glm","providerID":"venice","variant":"high"}', time_updated = time_updated + 1 where id = ?`, now+3000, fxSession)
	if live := p.Live(context.Background(), env); len(live) != 1 || live[0].Status != transcript.StatusBusy || live[0].Effort != "high" {
		t.Errorf("busy session: %+v", live)
	}
	run(t, w, `update session_v2 set model = '{"id":"glm","providerID":"venice","variant":"default"}', time_updated = time_updated + 1 where id = ?`, fxSession)
	if live := p.Live(context.Background(), env); len(live) != 1 || live[0].Effort != "" {
		t.Errorf("a model on its default variant: %+v", live)
	}
	// What an interface showed it goes on showing, however long ago the
	// session was active.
	run(t, w, `update session_v2 set time_busy = 1000, time_idle = 2000, time_updated = time_updated + 1 where id = ?`, fxSession)
	if live := p.Live(context.Background(), env); len(live) != 1 {
		t.Errorf("the session an interface showed is dropped when it goes quiet: %+v", live)
	}
	// To an interface that is new to the daemon, a session that was last
	// active before it started is not the one it shows: it has not been
	// given a prompt yet.
	forgetShown(tui.Process.Pid)
	if live := p.Live(context.Background(), env); len(live) != 0 {
		t.Errorf("an old session is taken for the one on screen: %+v", live)
	}
	// Unless the command line names it.
	table[tui.Process.Pid] = proc.Process{PID: tui.Process.Pid, PPID: 1, Name: "opencode", Args: "/usr/bin/opencode --standalone -s " + fxSession}
	if live := p.Live(context.Background(), env); len(live) != 1 || live[0].SessionID != fxSession {
		t.Errorf("a session named on the command line: %+v", live)
	}
	// A session that left the interface's directory (for a worktree) is
	// still that interface's, also to a daemon that has just started: its
	// record says where it came from. It is asked about in its new folder.
	table[tui.Process.Pid] = proc.Process{PID: tui.Process.Pid, PPID: 1, Name: "opencode", Args: "/usr/bin/opencode --standalone"}
	forgetShown(tui.Process.Pid)
	moved := filepath.Join(home, "worktrees", "job-1")
	later := time.Now().Add(time.Minute).UnixMilli()
	run(t, w, `update session_v2 set directory = ?, time_busy = ?, time_idle = ?, time_updated = time_updated + 1 where id = ?`, moved, later, later+1, fxSession)
	if live := p.Live(context.Background(), env); len(live) != 0 {
		t.Errorf("a session of another directory is taken for the one on screen: %+v", live)
	}
	run(t, w, `insert into session_message values ('msg_mv', ?, 'location-switched', 900, ?, ?, ?)`, fxSession, later, later,
		`{"location":{"directory":"`+moved+`"},"previous":{"location":{"directory":"`+cwd+`"}}}`)
	if live := p.Live(context.Background(), env); len(live) != 1 || live[0].SessionID != fxSession || live[0].Cwd != moved {
		t.Errorf("a session that moved to a worktree: %+v", live)
	}
	if got := knownPlaces(); len(got) != 1 || got[0] != (place{os.Getpid(), moved}) {
		t.Errorf("known places %v, want the folder the session moved to", got)
	}
	run(t, w, `update session_v2 set directory = ?, time_updated = time_updated + 1 where id = ?`, cwd, fxSession)
	if live := p.Live(context.Background(), env); len(live) != 1 {
		t.Fatalf("live %+v", live)
	}
	// The server of a session that is shown is known, to be asked later.
	if got := knownPlaces(); len(got) != 1 || got[0] != (place{os.Getpid(), cwd}) {
		t.Errorf("known servers %v, want the one of the session shown, in its folder", got)
	}
	// With the data folder not listed, the session is not shown, and its
	// server is forgotten: nothing is ever asked of a server whose sessions
	// the daemon was not told to watch.
	env.Profiles = p.Profiles(nil, nil)
	if live := p.Live(context.Background(), env); len(live) != 0 {
		t.Errorf("a session of a folder that is not watched: %+v", live)
	}
	if got := knownPlaces(); len(got) != 0 {
		t.Errorf("the server of a session that is not watched is kept: %v", got)
	}
	if _, err := endpointOf(tui.Process.Pid); !errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("an endpoint is given for a session that is not watched: %v", err)
	}
}

func TestModels(t *testing.T) {
	forgetServiceNames(t)
	p := Provider{}
	got := p.Models(context.Background(), provider.ModelEnv{Seen: []string{"venice/glm-5", "local/qwen3.8:27b", "venice/glm-5", "bare-model", "openrouter/anthropic/claude", "../x", "a b/c"}})
	b, _ := json.Marshal(got)
	want := `[{"id":"venice/glm-5","label":"glm-5","group":"venice"},{"id":"local/qwen3.8:27b","label":"qwen3.8:27b","group":"local"},{"id":"openrouter/anthropic/claude","label":"anthropic/claude","group":"openrouter"}]`
	if string(b) != want {
		t.Errorf("models:\n got %s\nwant %s", b, want)
	}
}

// The ledger reads each finished reply once, with what the CLI recorded it
// used and cost, and stops at a reply that is still being written.
func TestScanUsage(t *testing.T) {
	forgetServiceNames(t)
	dir, path, w := tempStore(t)
	p := Provider{}
	files := p.UsageFiles(dir, time.Now().Add(-time.Hour))
	if len(files) != 1 || files[0].Path != path || files[0].Size <= 0 {
		t.Fatalf("usage files %+v", files)
	}
	if old := p.UsageFiles(dir, time.Now().Add(time.Hour)); len(old) != 0 {
		t.Errorf("a database that has not changed since is listed: %+v", old)
	}
	replies, next, err := p.ScanUsage(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Six replies were recorded; the interrupted one has no token count.
	if len(replies) != 5 || next != files[0].Size {
		t.Fatalf("%d replies, next %d of %d", len(replies), next, files[0].Size)
	}
	var in, out int64
	for _, r := range replies {
		if r.Model != "local/qwen3.8:27b" || r.SessionID != fxSession || r.ID == "" || r.At.IsZero() {
			t.Errorf("reply %+v", r)
		}
		in, out = in+r.Input, out+r.Output
	}
	// The session row says 5758 and 697: it also counts the call that named
	// the session, which is no reply and has no message of its own.
	if in != 5236 || out != 492 {
		t.Errorf("tokens in %d out %d, the replies add up to 5236 and 492", in, out)
	}
	if more, again, _ := p.ScanUsage(path, next); len(more) != 0 || again != next {
		t.Errorf("a second reading: %d replies, next %d", len(more), again)
	}

	now := time.Now().UnixMilli()
	run(t, w, `insert into session_message values ('msg_u1', ?, 'assistant', 300, ?, ?, '{"time":{"created":1,"completed":2},"model":{"id":"glm","providerID":"venice"},"finish":"stop","cost":0.5,"tokens":{"input":1,"output":2,"reasoning":3,"cache":{"read":4,"write":5}}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_u2', ?, 'assistant', 301, ?, ?, '{"time":{"created":1},"model":{"id":"glm","providerID":"venice"}}')`, fxSession, now, now)
	run(t, w, `insert into session_message values ('msg_u3', ?, 'assistant', 302, ?, ?, '{"time":{"created":1,"completed":2},"model":{"id":"glm","providerID":"venice"},"finish":"stop","cost":0.25,"tokens":{"input":7,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}')`, fxSession, now, now)
	more, at, err := p.ScanUsage(path, next)
	if err != nil || len(more) != 1 || at != next+1 {
		t.Fatalf("with a reply being written: %d replies, next %d (was %d), %v", len(more), at, next, err)
	}
	if r := more[0]; r.Model != "venice/glm" || r.Input != 1 || r.Output != 5 || r.CacheRead != 4 || r.CacheWrite != 5 || r.Cost != 0.5 {
		t.Errorf("reply %+v", r)
	}
	// It ends, and the reading goes on from it.
	run(t, w, `update session_message set data = '{"time":{"created":1,"completed":2},"model":{"id":"glm","providerID":"venice"},"finish":"stop","cost":1,"tokens":{"input":9,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}' where id = 'msg_u2'`)
	more, at, _ = p.ScanUsage(path, at)
	if len(more) != 2 || more[0].Input != 9 || more[1].Input != 7 || at != next+3 {
		t.Errorf("after it ended: %+v, next %d", more, at)
	}
	// A reply that was cut off long ago is passed over.
	run(t, w, `insert into session_message values ('msg_u4', ?, 'assistant', 303, 1000, 1000, '{"time":{"created":1},"model":{"id":"glm","providerID":"venice"}}')`, fxSession)
	if more, at2, _ := p.ScanUsage(path, at); len(more) != 0 || at2 != at+1 {
		t.Errorf("past a reply that never ended: %d replies, next %d (was %d)", len(more), at2, at)
	}
	if g, l := p.ModelGroup("openrouter/anthropic/claude"); g != "openrouter" || l != "anthropic/claude" {
		t.Errorf("ModelGroup = %q, %q", g, l)
	}
}

// Two terminal interfaces in one directory: each keeps the session it
// shows, a session is never given to both, and a session the daemon set up
// for the interface it started is that interface's own.
func TestLiveTwoInOneDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	path, w := seed(t, DefaultProfileDir())
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	run(t, w, `update session_v2 set directory = ?, time_busy = ?, time_idle = ? where id = ?`, cwd, now+1000, now+2000, fxSession)
	table := map[int]proc.Process{}
	// An interface is a process in the directory; its server a child of it
	// that holds the database open.
	start := func() int {
		c := osexec.Command("sleep", "30")
		c.Dir = cwd
		if err := c.Start(); err != nil {
			t.Skip("cannot start a process:", err)
		}
		db, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		srv := osexec.Command("sleep", "30")
		srv.ExtraFiles = []*os.File{db}
		if err := srv.Start(); err != nil {
			t.Skip("cannot start a process:", err)
		}
		db.Close()
		t.Cleanup(func() {
			for _, x := range []*osexec.Cmd{c, srv} {
				_ = x.Process.Kill()
				_, _ = x.Process.Wait()
			}
			forgetShown(c.Process.Pid)
		})
		table[c.Process.Pid] = proc.Process{PID: c.Process.Pid, PPID: 1, Name: "opencode", Args: "opencode --standalone"}
		table[srv.Process.Pid] = proc.Process{PID: srv.Process.Pid, PPID: c.Process.Pid, Name: "opencode", Args: "opencode serve --stdio --port 0"}
		return c.Process.Pid
	}
	p := Provider{}
	shows := func(pids ...int) map[int]string {
		env := provider.LiveEnv{Profiles: p.Profiles(nil, nil), Table: table}
		for _, pid := range pids {
			env.Procs = append(env.Procs, provider.Proc{PID: pid})
		}
		got := map[int]string{}
		for _, l := range p.Live(context.Background(), env) {
			if got[l.PID] != "" {
				t.Errorf("interface %d is listed twice", l.PID)
			}
			got[l.PID] = l.SessionID
		}
		return got
	}
	a := start()
	if got := shows(a); got[a] != fxSession {
		t.Fatalf("the first interface shows %v", got)
	}

	// The daemon starts a second interface and sets a session up for it,
	// which has no prompt yet.
	b := start()
	run(t, w, `insert into session_v2 (id, project_id, slug, directory, version, agent, time_created, time_updated) values ('ses_second', 'p', 's', ?, '2.5.1', 'plan', ?, ?)`, cwd, now+5000, now+5000)
	noteShown(b, "ses_second")
	if got := shows(a, b); got[a] != fxSession || got[b] != "ses_second" {
		t.Fatalf("with the second interface started: %v", got)
	}
	// It is prompted and becomes the most recently active session of the
	// directory. The first interface does not move to it: the second has it.
	run(t, w, `insert into session_message values ('msg_s1', 'ses_second', 'user', 1, ?, ?, '{"text":"hello"}')`, now+6000, now+6000)
	run(t, w, `update session_v2 set time_busy = ?, time_updated = ? where id = 'ses_second'`, now+6000, now+6000)
	if got := shows(a, b); got[a] != fxSession || got[b] != "ses_second" {
		t.Fatalf("after the second session was prompted: %v", got)
	}
	// Forgotten by the daemon (it was restarted): still one session each.
	forgetShown(a)
	forgetShown(b)
	got := shows(a, b)
	if len(got) != 2 || got[a] == got[b] {
		t.Fatalf("after the daemon forgot: %v", got)
	}

	// A new session is opened in the first interface and prompted: the
	// interface moves on to it, and the second keeps its own.
	was := got[a]
	run(t, w, `insert into session_v2 (id, project_id, slug, directory, version, time_created, time_updated, time_busy) values ('ses_third', 'p', 's', ?, '2.5.1', ?, ?, ?)`, cwd, now+8000, now+9000, now+9000)
	run(t, w, `insert into session_message values ('msg_t1', 'ses_third', 'user', 1, ?, ?, '{"text":"next"}')`, now+9000, now+9000)
	got = shows(a, b)
	if len(got) != 2 || got[a] == got[b] {
		t.Fatalf("after a third session: %v", got)
	}
	moved := 0
	for _, id := range got {
		if id == "ses_third" {
			moved++
		}
	}
	if moved != 1 {
		t.Fatalf("the new session is shown by %d interfaces: %v (the first showed %s)", moved, got, was)
	}
}

// A read that fails delivers nothing and marks nothing as delivered: the
// next one delivers what the session holds, with no gaps.
func TestSourceReadThatFailsLosesNothing(t *testing.T) {
	_, path, w := tempStore(t)
	whole, _ := events(t, Provider{}.OpenSource(ref(path, fxSession), false), NewParser())
	if len(whole) == 0 {
		t.Fatal("nothing read")
	}

	src := Provider{}.OpenSource(ref(path, fxSession), false)
	// The messages are read and the parts are not: the read fails half way.
	run(t, w, `alter table session_part rename to session_part_away`)
	delivered := 0
	if err := src.Read(func() {}, func([]byte) error { delivered++; return nil }); err == nil {
		t.Fatal("a read without the parts succeeded")
	}
	if delivered != 0 {
		t.Fatalf("a failed read delivered %d lines", delivered)
	}
	run(t, w, `alter table session_part_away rename to session_part`)
	got, resets := events(t, src, NewParser())
	if resets != 0 || types(got) != types(whole) {
		t.Fatalf("after a failed read: %d resets, %d events of %d\n got %s\nwant %s", resets, len(got), len(whole), types(got), types(whole))
	}
	if evs, _ := events(t, src, NewParser()); len(evs) != 0 {
		t.Fatalf("an unchanged session delivered %s", types(evs))
	}
}

// An answer is sent whole well past the size a tool's output is cut at: it
// is asked for to be read and copied. Thinking and a tool's output keep the
// smaller limit, and an answer has a limit of its own.
func TestParserAnswersAreNotCutLikeToolOutput(t *testing.T) {
	_, path, w := tempStore(t)
	src := Provider{}.OpenSource(ref(path, fxSession), false)
	ps := NewParser()
	events(t, src, ps)
	now := time.Now().UnixMilli()
	answer := "```\n" + strings.Repeat("a line of the file the answer hands over\n", 800) + "```"
	if len(answer) <= transcript.MaxInlineText || len(answer) >= transcript.MaxMessageText {
		t.Fatalf("answer of %d bytes does not test the limits", len(answer))
	}
	huge := strings.Repeat("é", transcript.MaxMessageText)
	js := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	run(t, w, `insert into session_message values ('msg_big', ?, 'assistant', 300, ?, ?, '{"time":{"created":1,"completed":2},"model":{"id":"m","providerID":"p"},"finish":"stop"}')`, fxSession, now, now)
	run(t, w, `insert into session_part values ('msg_big', ?, 0, 'reasoning', '', ?, ?, ?)`, fxSession, now, now, `{"type":"reasoning","text":`+js(answer)+`}`)
	run(t, w, `insert into session_part values ('msg_big', ?, 1, 'text', '', ?, ?, ?)`, fxSession, now, now, `{"type":"text","text":`+js(answer)+`}`)
	run(t, w, `insert into session_part values ('msg_big', ?, 2, 'text', '', ?, ?, ?)`, fxSession, now, now, `{"type":"text","text":`+js(huge)+`}`)
	run(t, w, `insert into session_part values ('msg_big', ?, 3, 'tool', 'call_big', ?, ?, ?)`, fxSession, now, now, `{"type":"tool","id":"call_big","name":"shell","state":{"status":"completed","input":{"command":"cat f"},"content":[{"type":"text","text":`+js(answer)+`}]}}`)
	evs, _ := events(t, src, ps)
	var thinking, text, big, result *transcript.Event
	for i := range evs {
		e := &evs[i]
		switch {
		case e.Type == transcript.TypeThinking:
			thinking = e
		case e.Type == transcript.TypeText && text == nil:
			text = e
		case e.Type == transcript.TypeText:
			big = e
		case e.Type == transcript.TypeToolResult:
			result = e
		}
	}
	if thinking == nil || text == nil || big == nil || result == nil {
		t.Fatalf("events %s", types(evs))
	}
	if text.Truncated || text.Text != answer {
		t.Errorf("the answer: truncated %v, %d of %d bytes", text.Truncated, len(text.Text), len(answer))
	}
	if !thinking.Truncated || len(thinking.Text) != transcript.MaxInlineText {
		t.Errorf("thinking: truncated %v, %d bytes", thinking.Truncated, len(thinking.Text))
	}
	if !result.Truncated || len(result.Text) != transcript.MaxInlineText {
		t.Errorf("a tool's output: truncated %v, %d bytes", result.Truncated, len(result.Text))
	}
	if !big.Truncated || len(big.Text) > transcript.MaxMessageText || len(big.Text) < transcript.MaxMessageText-4 || !utf8.ValidString(big.Text) {
		t.Errorf("an answer past its own limit: truncated %v, %d bytes", big.Truncated, len(big.Text))
	}
}
