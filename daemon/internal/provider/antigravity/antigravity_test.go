package antigravity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// parseFile runs one parser over a recorded transcript.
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

func TestParseEditRun(t *testing.T) {
	evs := parseFile(t, "transcript_full.jsonl")
	if evs[0].Type != transcript.TypeUser || evs[0].Text != "Append a new line containing exactly the word second to notes.txt, then read main.go and tell me in one sentence what it does." {
		t.Fatalf("user turn = %+v", evs[0])
	}
	if evs[0].TS.IsZero() {
		t.Error("user turn has no time")
	}
	// Two files are read in one model step; results follow in call order.
	var uses []*transcript.ToolUse
	results := map[string]transcript.Event{}
	for _, ev := range evs {
		switch ev.Type {
		case transcript.TypeToolUse:
			uses = append(uses, ev.Tool)
		case transcript.TypeToolResult:
			results[ev.Result.ToolUseID] = ev
		}
	}
	if len(uses) != 4 || len(results) != 4 {
		t.Fatalf("%d tool calls, %d results", len(uses), len(results))
	}
	var names []string
	for _, u := range uses {
		names = append(names, u.Name)
		if _, ok := results[u.ID]; !ok {
			t.Errorf("call %s (%s) has no result", u.ID, u.Name)
		}
	}
	if got := strings.Join(names, " "); got != "read_file read_file edit_file read_file" {
		t.Fatalf("tools = %s", got)
	}
	var in struct{ Path, Target, Replacement string }
	if err := json.Unmarshal(uses[2].Input, &in); err != nil || in.Path != "/home/me/proj/notes.txt" || in.Target != "hello" || in.Replacement != "hello\nsecond" {
		t.Fatalf("edit input = %s (%v)", uses[2].Input, err)
	}
	if r := results[uses[0].ID]; r.Text != "Showing lines 1-1 of 1\n1: hello" || r.Meta["tool"] != "read_file" {
		t.Errorf("first result = %q %v", r.Text, r.Meta)
	}
	if r := results[uses[1].ID]; !strings.Contains(r.Text, "package main") {
		t.Errorf("second result = %q", r.Text)
	}
	last := evs[len(evs)-1]
	if last.Type != transcript.TypeStatus || last.Status != transcript.StatusIdle || last.Model != "gemini-4-neon-high" {
		t.Errorf("last event = %+v", last)
	}
	for _, ev := range evs {
		if ev.Type == transcript.TypeUsage && (ev.Usage.InputTokens == 0 || ev.Usage.OutputTokens == 0) {
			t.Errorf("usage = %+v", ev.Usage)
		}
	}
}

// A command that outlives its wait goes to the background: its result says
// so, the model answers, and the outcome arrives later as a system message
// that starts another model step.
func TestParseBackgroundTask(t *testing.T) {
	evs := parseFile(t, "background_task.jsonl")
	want := "user status:busy assistant.thinking tool.use usage tool.result assistant.text usage status:idle system status:busy assistant.text usage status:idle"
	if got := types(evs); got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	for _, ev := range evs {
		switch ev.Type {
		case transcript.TypeToolResult:
			if ev.Meta["background"] != true || !strings.HasPrefix(ev.Text, "Tool is running as a background task") {
				t.Errorf("background result = %q %v", ev.Text, ev.Meta)
			}
		case transcript.TypeSystem:
			if ev.Level != "info" || !strings.HasPrefix(ev.Text, "[Message] ") || strings.Contains(ev.Text, "SYSTEM_MESSAGE") {
				t.Errorf("system message = %q", ev.Text)
			}
		}
	}
}

func TestParseResumedConversation(t *testing.T) {
	evs := parseFile(t, "resumed.jsonl")
	want := "user status:busy assistant.text usage status:idle user status:busy system status:busy assistant.text usage status:idle"
	if got := types(evs); got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	if evs[5].Text != "Now reply with the single word: ping" {
		t.Errorf("second prompt = %q", evs[5].Text)
	}
}

// A turn that ends on a refused command leaves a call without a result; the
// next step's result must not be given to it.
func TestParseUnansweredCall(t *testing.T) {
	evs := parseFile(t, "denied_command.jsonl")
	if got, want := types(evs), "user status:busy assistant.thinking tool.use usage tool.result tool.use usage"; got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	p := NewParser()
	feed := func(line string) []transcript.Event {
		evs, err := p.ParseLine([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}
	feed(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"ls"}}]}`)
	feed(`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nnever mind\n</USER_REQUEST>"}`)
	if evs := feed(`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","content":"stray"}`); len(evs) != 0 {
		t.Fatalf("a result with no call waiting produced %+v", evs)
	}
}

// The same when the model simply moves on: the result that follows belongs
// to the newest call.
func TestParseResultGoesToTheNewestStep(t *testing.T) {
	p := NewParser()
	feed := func(line string) []transcript.Event {
		evs, err := p.ParseLine([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}
	feed(`{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"rm -rf build"}}]}`)
	second := feed(`{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":"/w/a.go"}}]}`)
	res := feed(`{"step_index":3,"type":"GENERIC","status":"DONE","content":"Showing lines 1-1 of 1\n1: package a"}`)
	if len(second) != 1 || len(res) != 1 || res[0].Result.ToolUseID != second[0].Tool.ID || res[0].Meta["tool"] != "read_file" {
		t.Fatalf("result %+v does not answer %+v", res, second)
	}
}

// A tool call declined at its prompt: the result is an error and the turn is
// over, which no hook reports. Other errors leave the turn running.
func TestParseDeclinedCall(t *testing.T) {
	evs := parseFile(t, "declined.jsonl")
	if got, want := types(evs), "user status:busy tool.use usage tool.result status:idle"; got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	res := evs[4]
	if !res.Result.IsError || !strings.Contains(res.Text, "user denied permission") {
		t.Fatalf("result = %+v %q", res.Result, res.Text)
	}
	p := NewParser()
	_, _ = p.ParseLine([]byte(`{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":"/w/none"}}]}`))
	other, _ := p.ParseLine([]byte(`{"step_index":2,"type":"GENERIC","status":"ERROR","error":"file not found","content":""}`))
	if types(other) != "tool.result" || !other[0].Result.IsError || other[0].Text != "file not found" {
		t.Fatalf("another error = %s %+v", types(other), other)
	}
}

func TestParseModelSwitch(t *testing.T) {
	p := NewParser()
	one, _ := p.ParseLine([]byte(`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","content":"a"}`))
	two, _ := p.ParseLine([]byte(`{"step_index":3,"type":"PLANNER_RESPONSE","model":"gemini-3.8-flash-low","content":"b"}`))
	if types(one) != "assistant.text status:idle" {
		t.Fatalf("first model step = %s", types(one))
	}
	if types(two) != "model_switch assistant.text status:idle" || two[0].Model != "gemini-3.8-flash-low" || two[0].Meta["from"] != "gemini-4-neon-high" {
		t.Fatalf("second model step = %s %+v", types(two), two[0])
	}
}

func TestUserRequestEnvelope(t *testing.T) {
	cases := map[string]string{
		"<USER_REQUEST>\nfix it\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nx\n</ADDITIONAL_METADATA>": "fix it",
		"<USER_REQUEST>\nline one\nline two\n</USER_REQUEST>":                                       "line one\nline two",
		// What the user typed may itself hold the closing tag.
		"<USER_REQUEST>\nwhat does </USER_REQUEST> mean\n</USER_REQUEST>\n<ADDITIONAL_METADATA>": "what does </USER_REQUEST> mean",
		"<USER_REQUEST>\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nx\n</ADDITIONAL_METADATA>":      "",
		"see the <USER_REQUEST> tag": "see the <USER_REQUEST> tag",
		"plain text":                 "plain text",
	}
	for in, want := range cases {
		if got := userRequest(in); got != want {
			t.Errorf("userRequest(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSummarize(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "antigravity-cli", "brain", fixtureID, ".system_generated", "logs", "transcript_full.jsonl")
	copyFile(t, filepath.Join("testdata", "transcript_full.jsonl"), path)

	// Without the CLI's index there is no directory, but still a card.
	in, err := Summarize(path)
	if err != nil {
		t.Fatal(err)
	}
	if in.SessionID != fixtureID || in.Cwd != "" || !strings.HasPrefix(in.Title, "Append a new line") || in.Model != "gemini-4-neon-high" || in.StartedAt.IsZero() {
		t.Fatalf("without an index: %+v", in)
	}

	// The newest conversation of a directory.
	copyFile(t, filepath.Join("testdata", "last_conversations.json"), filepath.Join(home, "antigravity-cli", "cache", "last_conversations.json"))
	other := filepath.Join(home, "antigravity-cli", "brain", "ef74113f-a5e8-4765-b13c-ed57d2732394", ".system_generated", "logs", "transcript_full.jsonl")
	copyFile(t, filepath.Join("testdata", "denied_command.jsonl"), other)
	if in, _ := Summarize(other); in == nil || in.Cwd != "/home/me/proj" {
		t.Fatalf("from last_conversations.json: %+v", in)
	}

	// The JSON cache.
	resumed := filepath.Join(home, "antigravity-cli", "brain", "092a41db-0aca-46e5-91ee-8ad0390c5026", ".system_generated", "logs", "transcript_full.jsonl")
	copyFile(t, filepath.Join("testdata", "resumed.jsonl"), resumed)
	copyFile(t, filepath.Join("testdata", "conversation_metadata.json"), filepath.Join(home, "antigravity-cli", "cache", "conversation_metadata.json"))
	if in, _ := Summarize(resumed); in == nil || in.Cwd != "/home/me/proj" || in.LastPrompt != "Now reply with the single word: ping" || in.Title != "Reply with the single word: pong" {
		t.Fatalf("from conversation_metadata.json: %+v", in)
	}

	// The summaries file knows every conversation, and the branch.
	copyFile(t, filepath.Join("testdata", "jetbox_summaries_proto.pb"), filepath.Join(home, "antigravity-cli", "jetbox_summaries_proto.pb"))
	in, err = Summarize(path)
	if err != nil {
		t.Fatal(err)
	}
	if in.Cwd != "/home/me/proj" || in.GitBranch != "main" || !strings.HasPrefix(in.Title, "Append a new line") {
		t.Fatalf("from the summaries file: %+v", in)
	}
}

func TestReadSummariesTolerant(t *testing.T) {
	good, err := os.ReadFile(filepath.Join("testdata", "jetbox_summaries_proto.pb"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Every truncation and a few corruptions: no panic, and never a
	// conversation that is not in the file.
	known := map[string]workspace{}
	readSummaries(filepath.Join("testdata", "jetbox_summaries_proto.pb"), known)
	if len(known) != 3 {
		t.Fatalf("%d conversations in the fixture, want 3", len(known))
	}
	for n := 0; n <= len(good); n += 7 {
		p := filepath.Join(dir, "cut.pb")
		if err := os.WriteFile(p, good[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		got := map[string]workspace{}
		readSummaries(p, got)
		for id := range got {
			if _, ok := known[id]; !ok {
				t.Fatalf("truncated at %d: invented conversation %q", n, id)
			}
		}
	}
	for _, junk := range [][]byte{nil, {0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, {0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f}, []byte("not protobuf at all")} {
		p := filepath.Join(dir, "junk.pb")
		if err := os.WriteFile(p, junk, 0o600); err != nil {
			t.Fatal(err)
		}
		got := map[string]workspace{}
		readSummaries(p, got)
		if len(got) != 0 {
			t.Errorf("junk %x produced %v", junk, got)
		}
	}
}

func TestURIPath(t *testing.T) {
	cases := map[string]string{
		"file:///home/me/proj":          "/home/me/proj",
		"file:///home/me/my%20project/": "/home/me/my project",
		"https://example.com/x":         "",
		"vscode-remote://host/home/me":  "",
		"file://relative":               "",
		"":                              "",
	}
	for in, want := range cases {
		if got := uriPath(in); got != want {
			t.Errorf("uriPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConversationOf(t *testing.T) {
	p := Profile{Dir: "/home/me/.gemini", Brain: "/home/me/.gemini/antigravity-cli/brain"}
	files := []string{
		"/home/me/.gemini/antigravity-cli/conversation_summaries.db",
		"/home/me/.gemini/antigravity-cli/log/cli-20261128_083656.log",
		"/home/me/.gemini/antigravity-cli/presence/51de7531-7dad-437b-82be-486b6ea79450.lock",
		"/home/me/.gemini/antigravity-cli/conversations/51de7531-7dad-437b-82be-486b6ea79450.db",
	}
	if got := conversationOf(p, files); got != "51de7531-7dad-437b-82be-486b6ea79450" {
		t.Fatalf("conversation = %q", got)
	}
	for _, none := range [][]string{
		nil,
		{"/home/me/.gemini/antigravity-cli/updater/update.lock"},
		{"/home/other/.gemini/antigravity-cli/presence/51de7531-7dad-437b-82be-486b6ea79450.lock"},
		{"/home/me/.gemini/antigravity-cli/presence/sub/x.lock"},
		{"/home/me/.gemini/antigravity-cli/presence/.lock"},
	} {
		if got := conversationOf(p, none); got != "" {
			t.Errorf("conversationOf(%v) = %q", none, got)
		}
	}
}

func TestSpawnArgv(t *testing.T) {
	cases := []struct {
		req  provider.SpawnRequest
		want []string
	}{
		// No mode asked for: the manual one, whatever the CLI would default to.
		{provider.SpawnRequest{}, []string{"agy", manualMode}},
		{provider.SpawnRequest{Prompt: "fix the bug"}, []string{"agy", manualMode, "--prompt-interactive=fix the bug"}},
		// A prompt that is one of the CLI's flags is refused even attached;
		// a leading space makes it text.
		{provider.SpawnRequest{Prompt: "--version"}, []string{"agy", manualMode, "--prompt-interactive= --version"}},
		{provider.SpawnRequest{Resume: fixtureID}, []string{"agy", "--conversation", fixtureID, manualMode}},
		{provider.SpawnRequest{PermissionMode: "default"}, []string{"agy", manualMode}},
		{provider.SpawnRequest{PermissionMode: "accept-edits"}, []string{"agy", "--mode", "accept-edits"}},
		{provider.SpawnRequest{PermissionMode: "plan", Model: "gemini-3.8-flash-high", Prompt: "go"}, []string{"agy", "--mode", "plan", "--model", "gemini-3.8-flash-high", "--prompt-interactive=go"}},
		{provider.SpawnRequest{PermissionMode: "auto", Model: "gemini-4-neon-high", Effort: "max"}, []string{"agy", "--mode", "auto", "--model", "gemini-4-neon-high", "--effort", "max"}},
		{provider.SpawnRequest{Resume: fixtureID, PermissionMode: "auto", Prompt: "carry on"}, []string{"agy", "--conversation", fixtureID, "--mode", "auto", "--prompt-interactive=carry on"}},
	}
	for _, c := range cases {
		got, err := Provider{}.SpawnArgv("agy", c.req)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("SpawnArgv(%+v) = %q, %v; want %q", c.req, got, err, c.want)
		}
	}
	// The CLI only warns about a mode it does not know and carries on in
	// its default, so a wrong name is refused here.
	for _, mode := range []string{"request-review", "acceptEdits", "bypassPermissions", "yolo"} {
		if argv, err := (Provider{}).SpawnArgv("agy", provider.SpawnRequest{PermissionMode: mode}); err == nil {
			t.Errorf("mode %q accepted: %q", mode, argv)
		}
	}
}

func TestDecodeHook(t *testing.T) {
	ev, err := DecodeHook([]byte(hookBody("SessionStart", ``)))
	if err != nil {
		t.Fatal(err)
	}
	wantPath := "/home/me/.gemini/antigravity-cli/brain/" + fixtureID + "/.system_generated/logs/transcript_full.jsonl"
	if ev.TranscriptPath != wantPath || ev.Cwd != "/home/me/proj" || ev.Name != "SessionStart" {
		t.Fatalf("event = %+v", ev)
	}
	// A path that is not the named conversation's transcript is dropped, so
	// the payload can only update a session the daemon already knows.
	for _, path := range []string{
		"/etc/passwd",
		"/home/me/.gemini/antigravity-cli/brain/" + fixtureID + "/.system_generated/logs/transcript.jsonl",
		"/home/me/.gemini/antigravity-cli/brain/other-id/.system_generated/logs/transcript_full.jsonl",
		"/home/me/.gemini/antigravity-cli/brain/" + fixtureID + "/.system_generated/tasks/../logs/../../../../../../../etc/shadow",
		"antigravity-cli/brain/" + fixtureID + "/.system_generated/logs/transcript_full.jsonl",
		"",
	} {
		b, _ := json.Marshal(map[string]any{"hookEventName": "Stop", "conversationId": fixtureID, "transcriptPath": path, "fullyIdle": true})
		ev, err := DecodeHook(b)
		if err != nil || ev.TranscriptPath != "" {
			t.Errorf("path %q: event %+v err %v", path, ev, err)
		}
	}
	// The app and the IDE read the same hooks.json; their conversations are
	// not the CLI's and are ignored whole.
	for _, product := range []string{"antigravity", "antigravity-ide"} {
		ev, err := DecodeHook([]byte(`{"hookEventName":"Stop","conversationId":"` + fixtureID + `","fullyIdle":true,"cwd":"/w","transcriptPath":"/home/me/.gemini/` + product + `/brain/` + fixtureID + `/.system_generated/logs/transcript_full.jsonl"}`))
		if err != nil || ev.SessionID != "" || ev.TranscriptPath != "" || ev.Kind != "" {
			t.Errorf("%s: event %+v err %v", product, ev, err)
		}
	}
	// The directory falls back to the first workspace path.
	ev, _ = DecodeHook([]byte(`{"hookEventName":"PreInvocation","conversationId":"c","workspacePaths":["/w/one","/w/two"]}`))
	if ev.Cwd != "/w/one" || ev.Kind != provider.HookPrompt {
		t.Errorf("event = %+v", ev)
	}
	stop, _ := DecodeHook([]byte(hookBody("Stop", `,"fullyIdle":true,"terminationReason":"ERROR","error":"quota exceeded\nretry later"`)))
	if stop.Kind != provider.HookStop || stop.Detail != "ERROR" || stop.Message != "quota exceeded" {
		t.Errorf("stop on error = %+v", stop)
	}
}

func TestInstallHooksWritesOneNamedEntry(t *testing.T) {
	dir := t.TempDir()
	changed, file, err := InstallHooks(dir, "/opt/my tools/porthole")
	if err != nil || !changed || file != filepath.Join(dir, "config", "hooks.json") {
		t.Fatalf("install: changed=%v file=%s err=%v", changed, file, err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string][]struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	entry := doc["porthole"]
	if len(doc) != 1 || len(entry) != 3 {
		t.Fatalf("hooks.json = %s", b)
	}
	for _, ev := range []string{"SessionStart", "PreInvocation", "Stop"} {
		hs := entry[ev]
		if len(hs) != 1 || hs[0].Type != "command" || hs[0].Command != `'/opt/my tools/porthole' hook --provider antigravity` || hs[0].Timeout != 5 {
			t.Errorf("%s = %+v", ev, hs)
		}
	}
	// A new binary path replaces the entry; nothing is duplicated.
	if changed, _, err := InstallHooks(dir, "/usr/bin/porthole"); err != nil || !changed {
		t.Fatalf("reinstall: changed=%v err=%v", changed, err)
	}
	b, _ = os.ReadFile(file)
	if strings.Count(string(b), "hook --provider antigravity") != 3 || strings.Contains(string(b), "my tools") {
		t.Fatalf("after reinstall: %s", b)
	}
	// Removing the only entry removes the file we created.
	if changed, err := UninstallHooks(dir); err != nil || !changed {
		t.Fatalf("uninstall: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("hooks.json still exists: %v", err)
	}
}

func TestInstallHooksRefusesBrokenFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config", "hooks.json")
	copyBytes(t, []byte("{ not json"), file)
	if changed, _, err := InstallHooks(dir, "/usr/bin/porthole"); err == nil || changed {
		t.Fatalf("installed into a broken file: changed=%v err=%v", changed, err)
	}
	if b, _ := os.ReadFile(file); string(b) != "{ not json" {
		t.Fatalf("broken file was rewritten: %s", b)
	}
	// An empty file, which the CLI treats as no hooks, is fine.
	copyBytes(t, nil, file)
	if changed, _, err := InstallHooks(dir, "/usr/bin/porthole"); err != nil || !changed {
		t.Fatalf("empty file: changed=%v err=%v", changed, err)
	}
}

func TestSkills(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	skill := func(dir, name, desc string) {
		copyBytes(t, []byte("---\nname: "+name+"\ndescription: "+desc+"\n---\nbody\n"), filepath.Join(dir, name, "SKILL.md"))
	}
	skill(filepath.Join(home, "config", "skills"), "deploy", "ship it")
	skill(filepath.Join(home, "skills"), "wrangler", "cloudflare")
	skill(filepath.Join(home, "antigravity-cli", "builtin", "skills"), "antigravity_guide", "how to")
	skill(filepath.Join(repo, ".agents", "skills"), "release", "cut a release")
	skill(filepath.Join(repo, ".agents", "skills"), "deploy", "project copy")
	got := map[string]provider.Skill{}
	for _, s := range Skills(home, repo) {
		if s.Provider != Name {
			t.Errorf("skill %s has provider %q", s.Name, s.Provider)
		}
		got[s.Name] = s
	}
	for name, source := range map[string]string{"deploy": "user", "wrangler": "user", "antigravity_guide": "builtin", "release": "project", "help": "builtin", "model": "builtin"} {
		if got[name].Source != source {
			t.Errorf("skill %s: source %q, want %q", name, got[name].Source, source)
		}
	}
	if got["deploy"].Description != "ship it" {
		t.Errorf("the user's skill should win over the project's: %+v", got["deploy"])
	}
	for _, s := range Skills(home, "") {
		if s.Source == "project" {
			t.Errorf("project skill %s listed without a repository", s.Name)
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
