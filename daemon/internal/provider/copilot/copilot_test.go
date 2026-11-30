package copilot

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

func parseFile(t *testing.T, name string) []transcript.Event {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := NewParser()
	var out []transcript.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		evs, err := p.ParseLine(sc.Bytes())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out = append(out, evs...)
	}
	return out
}

func types(evs []transcript.Event) string {
	var ts []string
	for _, ev := range evs {
		t := ev.Type
		if ev.Type == transcript.TypeStatus {
			t += ":" + ev.Status
		}
		ts = append(ts, t)
	}
	return strings.Join(ts, " ")
}

func TestParseRun(t *testing.T) {
	evs := parseFile(t, "events.jsonl")
	t.Log(types(evs))
	if evs[0].Type != transcript.TypeMeta || evs[0].Meta["cwd"] != "/home/me/proj" || evs[0].Meta["session_id"] != fixtureID {
		t.Fatalf("first event = %+v", evs[0])
	}
	var use *transcript.ToolUse
	var res *transcript.Event
	for i, ev := range evs {
		switch ev.Type {
		case transcript.TypeToolUse:
			use = ev.Tool
		case transcript.TypeToolResult:
			res = &evs[i]
		}
	}
	if use == nil || res == nil || use.Name != "bash" || res.Result.ToolUseID != use.ID || res.Result.IsError || res.Meta["tool"] != "bash" {
		t.Fatalf("tool call %+v result %+v", use, res)
	}
	var in struct{ Command string }
	if err := json.Unmarshal(use.Input, &in); err != nil || in.Command != "printf 'second\\n' >> notes.txt && ls -la" {
		t.Fatalf("input = %s (%v)", use.Input, err)
	}
	if !strings.Contains(res.Text, "notes.txt") {
		t.Errorf("result text = %q", res.Text)
	}
	last := evs[len(evs)-1]
	if last.Type != transcript.TypeStatus || last.Status != transcript.StatusIdle || last.Model != "mai-code-2-flash" {
		t.Errorf("last event = %+v", last)
	}
	// The system prompt and the hook and accounting records are not shown.
	for _, ev := range evs {
		if strings.Contains(ev.Text, "You are the GitHub Copilot CLI") {
			t.Errorf("the system prompt became an event: %+v", ev)
		}
	}
}

// An interactive session: a command approved at the prompt, mode changes, a
// declined command and an interrupted turn. Declining and interrupting end
// the turn with an "abort" record and no hook.
func TestParseInteractive(t *testing.T) {
	evs := parseFile(t, "interactive.jsonl")
	got := types(evs)
	t.Log(got)
	for _, want := range []string{
		"tool.use status:waiting_permission status:busy tool.result",
		"meta meta meta", // three presses of Shift+Tab
		"tool.use status:waiting_permission status:busy tool.result status:idle",
		"user status:busy status:idle",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("events lack %q", want)
		}
	}
	var modes []string
	denied := false
	for _, ev := range evs {
		if m, ok := ev.Meta["permission_mode"].(string); ok {
			modes = append(modes, m)
		}
		if ev.Type == transcript.TypeToolResult && ev.Result.IsError && strings.Contains(ev.Text, "rejected") {
			denied = true
		}
	}
	if strings.Join(modes, " ") != "plan autopilot interactive" {
		t.Errorf("modes = %v", modes)
	}
	if !denied {
		t.Error("the declined command has no error result")
	}
}

func TestMatch(t *testing.T) {
	yes := []tmux.Process{
		{Name: "copilot", Args: "copilot"},
		// The npm install: a node launcher, then the native binary; both
		// report the thread name as their process name.
		{Name: "MainThread", Args: "node /home/me/.npm-global/bin/copilot --mode plan"},
		{Name: "MainThread", Args: "/home/me/.npm-global/lib/node_modules/@github/copilot/node_modules/@github/copilot-linux-x64/copilot --mode plan"},
	}
	no := []tmux.Process{
		{Name: "MainThread", Args: "node /srv/app/server.js"},
		{Name: "gh", Args: "gh copilot suggest"},
		{Name: "node", Args: "node /usr/lib/copilot-language-server/main.js"},
		{Name: "bash", Args: "bash -c copilot"},
		{Name: "MainThread", Args: ""},
	}
	for _, p := range yes {
		if !match(p) {
			t.Errorf("does not match %q", p.Args)
		}
	}
	for _, p := range no {
		if match(p) {
			t.Errorf("matches %q", p.Args)
		}
	}
}

func TestSummarizeAndLive(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-state", fixtureID)
	copyFile(t, filepath.Join("testdata", "events.jsonl"), filepath.Join(dir, "events.jsonl"))
	// Without the metadata file the event log still gives a card.
	in, err := Summarize(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if in.SessionID != fixtureID || in.Cwd != "/home/me/proj" || !strings.HasPrefix(in.Title, "Append a new line") || in.Model != "mai-code-2-flash" || in.StartedAt.IsZero() || in.GitBranch != "" {
		t.Fatalf("without workspace.yaml: %+v", in)
	}
	copyBytes(t, []byte("id: "+fixtureID+"\ncwd: /home/me/other dir\nbranch: feature/x\nname: 'It''s a \"named\" session'\nuser_named: true\ncreated_at: 2026-11-28T19:46:28.584Z\n"), filepath.Join(dir, "workspace.yaml"))
	in, _ = Summarize(filepath.Join(dir, "events.jsonl"))
	if in.Cwd != "/home/me/other dir" || in.GitBranch != "feature/x" || in.Title != `It's a "named" session` {
		t.Fatalf("with workspace.yaml: %+v", in)
	}

	// The process that has a session open left a lock named after it.
	prof := Profile{Dir: home, State: filepath.Join(home, "session-state")}
	if got := SessionForPID(prof, 4242); got != "" {
		t.Fatalf("session for a process with no lock = %q", got)
	}
	copyBytes(t, []byte("4242"), filepath.Join(dir, "inuse.4242.lock"))
	// A session started but not yet prompted: a folder with no event log.
	fresh := filepath.Join(home, "session-state", "0a0a0a0a-1111-2222-3333-444444444444")
	copyBytes(t, []byte("7"), filepath.Join(fresh, "inuse.7.lock"))
	copyBytes(t, []byte("cwd: /home/me/new\nname: ''\n"), filepath.Join(fresh, "workspace.yaml"))
	if got := SessionForPID(prof, 4242); got != fixtureID {
		t.Fatalf("session for pid 4242 = %q", got)
	}
	if got := SessionForPID(prof, 42); got != "" {
		t.Fatalf("pid 42 matched the lock of pid 4242: %q", got)
	}
	live := Provider{}.Live(t.Context(), provider.LiveEnv{Profiles: []provider.Profile{{Dir: home, Store: prof.State}}, Procs: []provider.Proc{{PID: 7}, {PID: 4242}, {PID: 99}}})
	if len(live) != 2 {
		t.Fatalf("live = %+v", live)
	}
	if l := live[0]; l.SessionID != "0a0a0a0a-1111-2222-3333-444444444444" || l.Cwd != "/home/me/new" || l.Path != filepath.Join(fresh, "events.jsonl") || l.PID != 7 {
		t.Errorf("fresh session = %+v", l)
	}
	if l := live[1]; l.SessionID != fixtureID || l.Cwd != "/home/me/other dir" || l.Title != `It's a "named" session` || l.PID != 4242 {
		t.Errorf("running session = %+v", l)
	}
	// Only sessions with an event log are history.
	infos, err := ListSessions(prof, 1)
	if err != nil || len(infos) != 1 || infos[0].SessionID != fixtureID {
		t.Fatalf("list = %+v, %v", infos, err)
	}
}

func TestYAMLScalar(t *testing.T) {
	cases := map[string]string{
		`plain text`:        "plain text",
		`'single ''quoted'`: "single 'quoted",
		`"double \"q\" \n"`: "double \"q\" \n",
		`''`:                "",
		`'`:                 "'",
		``:                  "",
	}
	for in, want := range cases {
		if got := yamlScalar(in); got != want {
			t.Errorf("yamlScalar(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpawnArgv(t *testing.T) {
	cases := []struct {
		req  provider.SpawnRequest
		want []string
	}{
		// No mode asked for: the asking one, whatever the user's default is.
		{provider.SpawnRequest{}, []string{"copilot", "--mode", "interactive"}},
		{provider.SpawnRequest{Prompt: "fix the bug"}, []string{"copilot", "--mode", "interactive", "--interactive=fix the bug"}},
		{provider.SpawnRequest{Prompt: "--version"}, []string{"copilot", "--mode", "interactive", "--interactive=--version"}},
		{provider.SpawnRequest{PermissionMode: "plan", Model: "gpt-5", Prompt: "go"}, []string{"copilot", "--mode", "plan", "--model", "gpt-5", "--interactive=go"}},
		{provider.SpawnRequest{Model: "auto", Effort: "minimal"}, []string{"copilot", "--mode", "interactive", "--model", "auto", "--reasoning-effort", "minimal"}},
		// A resumed session keeps the mode it had.
		{provider.SpawnRequest{Resume: fixtureID}, []string{"copilot", "--resume=" + fixtureID}},
		{provider.SpawnRequest{Resume: fixtureID, PermissionMode: "autopilot"}, []string{"copilot", "--resume=" + fixtureID, "--mode", "autopilot"}},
	}
	for _, c := range cases {
		got, err := Provider{}.SpawnArgv("copilot", c.req)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("SpawnArgv(%+v) = %q, %v; want %q", c.req, got, err, c.want)
		}
	}
	for _, mode := range []string{"default", "acceptEdits", "yolo", "allow-all"} {
		if argv, err := (Provider{}).SpawnArgv("copilot", provider.SpawnRequest{PermissionMode: mode}); err == nil {
			t.Errorf("mode %q accepted: %q", mode, argv)
		}
	}
}

func TestInstallHooks(t *testing.T) {
	dir := t.TempDir()
	changed, file, err := InstallHooks(dir, "/opt/my tools/porthole", 60)
	if err != nil || !changed || file != filepath.Join(dir, "hooks", "porthole.json") {
		t.Fatalf("install: changed=%v file=%s err=%v", changed, file, err)
	}
	b, _ := os.ReadFile(file)
	var doc struct {
		Version int `json:"version"`
		Hooks   map[string][]struct {
			Type       string `json:"type"`
			Bash       string `json:"bash"`
			TimeoutSec int    `json:"timeoutSec"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.Version != 1 || len(doc.Hooks) != 6 {
		t.Fatalf("hooks file = %s (%v)", b, err)
	}
	for ev, hs := range doc.Hooks {
		want := `'/opt/my tools/porthole' hook --provider copilot --event ` + ev + ` 2>/dev/null || printf '{}'`
		if len(hs) != 1 || hs[0].Type != "command" || hs[0].Bash != want {
			t.Errorf("%s = %+v", ev, hs)
		}
		// The permission request outlives the daemon's hold; the others are
		// short.
		if wantT := map[bool]int{true: 70, false: 10}[ev == "permissionRequest"]; hs[0].TimeoutSec != wantT {
			t.Errorf("%s timeout = %d, want %d", ev, hs[0].TimeoutSec, wantT)
		}
	}
	// No preToolUse: a hook of that kind that fails denies the tool call.
	if _, ok := doc.Hooks["preToolUse"]; ok {
		t.Error("a preToolUse hook is installed")
	}
	// A longer hold rewrites the file; uninstall removes it and the folder
	// it alone was in.
	if changed, _, err := InstallHooks(dir, "/opt/my tools/porthole", 120); err != nil || !changed {
		t.Fatalf("reinstall with another timeout: changed=%v err=%v", changed, err)
	}
	if changed, err := UninstallHooks(dir); err != nil || !changed {
		t.Fatalf("uninstall: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks")); !os.IsNotExist(err) {
		t.Fatalf("the hooks folder was left behind: %v", err)
	}
}

// The command line must leave the decision to the CLI when porthole itself
// cannot run: a permission hook that fails is a refusal.
func TestHookCommandFallsBack(t *testing.T) {
	cmd := hookCommand(filepath.Join(t.TempDir(), "no-such-porthole"), "permissionRequest")
	out, err := runShell(cmd)
	if err != nil || out != "{}" {
		t.Fatalf("with the binary gone: output %q, err %v", out, err)
	}
}

func hook(event, extra string) string {
	return `{"sessionId":"` + fixtureID + `","timestamp":1795895190435,"cwd":"/home/me/proj","porthole_event":"` + event + `"` + extra + `}`
}

func TestDecodeHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("COPILOT_HOME", "")
	// A session the daemon's home does not have: the payload can only
	// update one the scanner already knows.
	ev, err := DecodeHook([]byte(hook("userPromptSubmitted", `,"prompt":"go"`)))
	if err != nil || ev.Kind != provider.HookPrompt || ev.TranscriptPath != "" || ev.Cwd != "/home/me/proj" {
		t.Fatalf("event = %+v, %v", ev, err)
	}
	// One it has: the event log is named, though it may not exist yet.
	dir := filepath.Join(home, ".copilot", "session-state", fixtureID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ev, _ = DecodeHook([]byte(hook("sessionStart", `,"source":"new","initialPrompt":"go"`)))
	if ev.Kind != provider.HookSessionStart || ev.TranscriptPath != filepath.Join(dir, "events.jsonl") || ev.Detail != "new" {
		t.Fatalf("event = %+v", ev)
	}
	// The turn end names it itself, but only the named session's own log
	// is taken.
	other := "/srv/copilot/session-state/" + fixtureID + "/events.jsonl"
	ev, _ = DecodeHook([]byte(hook("agentStop", `,"transcriptPath":"`+other+`","stopReason":"end_turn"`)))
	if ev.Kind != provider.HookStop || ev.TranscriptPath != other || ev.Detail != "end_turn" {
		t.Fatalf("event = %+v", ev)
	}
	for _, bad := range []string{"/etc/passwd", "/srv/copilot/session-state/another-id/events.jsonl", "/srv/copilot/session-state/" + fixtureID + "/session.db"} {
		ev, _ = DecodeHook([]byte(hook("agentStop", `,"transcriptPath":"`+bad+`"`)))
		if ev.TranscriptPath == bad {
			t.Errorf("took the path %s", bad)
		}
	}
	// An id that could leave the session folder names nothing.
	for _, id := range []string{"../../etc", "a/b", ".hidden", ""} {
		b, _ := json.Marshal(map[string]any{"sessionId": id, "porthole_event": "agentStop"})
		ev, err := DecodeHook(b)
		if err != nil || ev.SessionID != "" || ev.TranscriptPath != "" {
			t.Errorf("id %q: event %+v err %v", id, ev, err)
		}
	}
	req, _ := DecodeHook([]byte(hook("permissionRequest", `,"hookName":"permissionRequest","toolName":"bash","toolInput":{"command":"touch a.txt"},"permissionSuggestions":[]`)))
	if req.Kind != provider.HookPermissionRequest || req.Tool != "bash" || req.ToolInput["command"] != "touch a.txt" {
		t.Fatalf("permission request = %+v", req)
	}
	for behavior, want := range map[string]string{"allow": `{"behavior":"allow"}`, "deny": `{"behavior":"deny","message":"Denied from the Porthole app."}`} {
		b, _ := json.Marshal(EncodeDecision(req, behavior))
		if string(b) != want {
			t.Errorf("decision %s = %s, want %s", behavior, b, want)
		}
	}
}

func TestSkills(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	skill := func(dir, name string) {
		copyBytes(t, []byte("---\nname: "+name+"\ndescription: d\n---\n"), filepath.Join(dir, name, "SKILL.md"))
	}
	skill(filepath.Join(home, "skills"), "release-notes")
	skill(filepath.Join(repo, ".github", "skills"), "deploy")
	skill(filepath.Join(repo, ".claude", "skills"), "from-claude")
	copyBytes(t, []byte("---\ndescription: a command\n---\n"), filepath.Join(repo, ".claude", "commands", "ship.md"))
	got := map[string]string{}
	for _, s := range Skills(home, repo) {
		if s.Provider != Name {
			t.Errorf("skill %s has provider %q", s.Name, s.Provider)
		}
		got[s.Name] = s.Source
	}
	for name, source := range map[string]string{"release-notes": "user", "deploy": "project", "from-claude": "project", "ship": "project", "help": "builtin", "model": "builtin"} {
		if got[name] != source {
			t.Errorf("skill %s: source %q, want %q", name, got[name], source)
		}
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	copyBytes(t, b, dst)
}

func copyBytes(t *testing.T, b []byte, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
