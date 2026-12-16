// Package providertest holds what every provider is tested with: Run, a
// conformance suite over the provider.Provider contract, and Fake, a
// provider with no CLI behind it for testing the code that drives providers.
package providertest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Fixture is what Run needs to know about one provider.
type Fixture struct {
	// Env names the environment variables that move the CLI's home. Run
	// clears them and points HOME at an empty directory, so nothing on the
	// machine running the tests is read or written.
	Env []string

	// Transcript is a recorded transcript of one session. StorePath is where
	// the CLI would keep it, relative to its home directory.
	Transcript string
	StorePath  string
	// SessionID and Cwd are what Summarize must read from Transcript.
	SessionID string
	Cwd       string
	// Files are other files the CLI keeps and Summarize reads, as path
	// relative to the home directory to fixture file. A CLI whose transcript
	// does not say where the session ran keeps that in an index of its own.
	Files map[string]string
	// EventTypes, when set, is the exact sequence of event types the parser
	// must produce for Transcript.
	EventTypes []string

	// Seed is for a provider whose sessions are not files (it implements
	// provider.Sourcer): it creates the CLI's store under the home directory
	// with one session in it, SessionID in Cwd, and returns the reference
	// List gives for that session. Transcript, StorePath and Files are not
	// used then.
	Seed func(t *testing.T, home string) string

	// Config is a CLI configuration file a user might already have, and
	// ConfigPath where it lives relative to the home directory. Installing
	// and then uninstalling the hooks must leave it as it was. JSONConfig
	// compares it as JSON, for installers that rewrite the file.
	ConfigPath string
	Config     string
	JSONConfig bool

	// Hooks are recorded hook payloads with the meaning they must decode to.
	Hooks []HookCase
}

// HookCase is one recorded hook payload.
type HookCase struct {
	Name string
	Body string
	// Kind and SessionID are what DecodeHook must return; Err, when set, is
	// the error it must return instead.
	Kind      string
	SessionID string
	Err       error
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

var knownTypes = map[string]bool{
	transcript.TypeMeta: true, transcript.TypeUser: true, transcript.TypeText: true, transcript.TypeThinking: true,
	transcript.TypeToolUse: true, transcript.TypeToolResult: true, transcript.TypeStatus: true, transcript.TypeUsage: true,
	transcript.TypeModelSwitch: true, transcript.TypeCompact: true, transcript.TypeSystem: true, transcript.TypeCommand: true,
}

var knownStatus = map[string]bool{
	transcript.StatusUnknown: true, transcript.StatusIdle: true, transcript.StatusBusy: true,
	transcript.StatusWaitingPermission: true, transcript.StatusWaitingInput: true, transcript.StatusExited: true,
}

// Run checks p against the provider contract.
func Run(t *testing.T, p provider.Provider, fx Fixture) {
	t.Run("identity", func(t *testing.T) { identity(t, p) })
	t.Run("parser", func(t *testing.T) { parser(t, p, fx) })
	t.Run("store", func(t *testing.T) { store(t, p, fx) })
	t.Run("spawn", func(t *testing.T) { spawn(t, p) })
	t.Run("hook install", func(t *testing.T) { hookInstall(t, p, fx) })
	t.Run("hook decode", func(t *testing.T) { hookDecode(t, p, fx) })
}

// home points HOME at an empty directory, clears the provider's own
// variables and returns the CLI home directory under it.
func home(t *testing.T, p provider.Provider, fx Fixture) string {
	t.Helper()
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", h)
	for _, k := range fx.Env {
		t.Setenv(k, "")
	}
	dir := p.DefaultProfileDir()
	if !strings.HasPrefix(dir, h+string(filepath.Separator)) {
		t.Fatalf("DefaultProfileDir() = %q is not under HOME %q", dir, h)
	}
	return dir
}

func identity(t *testing.T, p provider.Provider) {
	if !nameRe.MatchString(p.Name()) {
		t.Errorf("Name() = %q: want lower-case letters and digits, since it prefixes session keys and names flags", p.Name())
	}
	if p.Label() == "" || p.DefaultBinary() == "" {
		t.Errorf("Label() = %q, DefaultBinary() = %q: both are required", p.Label(), p.DefaultBinary())
	}
	bin := filepath.Base(p.DefaultBinary())
	if !p.Match(proc.Process{PID: 1, Name: bin, Args: bin}) {
		t.Errorf("Match rejects a process named %q", bin)
	}
	for _, other := range []proc.Process{{PID: 2, Name: "bash", Args: "bash"}, {PID: 3, Name: "node", Args: "node /srv/app/server.js"}, {PID: 4, Name: "sleep", Args: "sleep 60"}} {
		if p.Match(other) {
			t.Errorf("Match accepts %q", other.Args)
		}
	}
	c := p.Caps()
	_, installs := p.(provider.HookInstaller)
	_, decodes := p.(provider.HookDecoder)
	_, extras := p.(provider.SessionExtras)
	if installs != decodes {
		t.Errorf("HookInstaller = %v but HookDecoder = %v: hooks need both", installs, decodes)
	}
	if c.Hooks != installs {
		t.Errorf("Caps.Hooks = %v but HookInstaller = %v", c.Hooks, installs)
	}
	if c.Subagents != extras {
		t.Errorf("Caps.Subagents = %v but SessionExtras = %v", c.Subagents, extras)
	}
	_, remote := p.(provider.Remote)
	if c.Approvals && !c.Hooks && !c.Screen && !remote {
		t.Error("Caps.Approvals without hooks, screen reading or a service of the CLI's: nothing could report a request")
	}
	if c.ModeSwitch && !c.HasModes() {
		t.Error("Caps.ModeSwitch without any mode")
	}
	if c.PromptHook && !c.Hooks {
		t.Error("Caps.PromptHook without hooks")
	}
	if !c.PromptHook && !c.TranscriptStatus {
		t.Error("neither a prompt hook nor transcript status: nothing marks a session busy")
	}
	for _, m := range c.Modes {
		if !provider.SafeArg(m) {
			t.Errorf("mode %q cannot be passed on a command line", m)
		}
	}
	for _, e := range c.Efforts {
		if !provider.SafeArg(e) {
			t.Errorf("effort %q cannot be passed on a command line", e)
		}
	}
	sw, switches := p.(provider.SettingSwitcher)
	if (c.ModelSwitch || c.EffortSwitch) != switches && !remote {
		t.Errorf("Caps.ModelSwitch = %v, Caps.EffortSwitch = %v but SettingSwitcher = %v", c.ModelSwitch, c.EffortSwitch, switches)
	}
	if c.SwitchPersists && !switches && !remote {
		t.Error("Caps.SwitchPersists without a switch")
	}
	if switches {
		// What is typed at the prompt is one line and nothing a value
		// could turn into a second command.
		for _, setting := range []string{provider.SettingModel, provider.SettingEffort} {
			for _, bad := range []string{"", "a b", "a\nb", "a\rb", "a;b", "$(id)", "`id`", "--flag", "-f", "!id", "/clear", strings.Repeat("a", 65)} {
				if line, err := sw.SwitchInput(setting, bad); err == nil {
					t.Errorf("SwitchInput(%s, %q) = %q: accepted", setting, bad, line)
				}
			}
		}
		for _, e := range c.Efforts {
			if !c.EffortSwitch {
				break
			}
			if line, err := sw.SwitchInput(provider.SettingEffort, e); err != nil || strings.ContainsAny(line, "\n\r") || !strings.Contains(line, e) {
				t.Errorf("SwitchInput(effort, %q) = %q, %v", e, line, err)
			}
		}
		if _, done, err := sw.SwitchResult(provider.SettingModel, "m", nil); done || err != nil {
			t.Errorf("SwitchResult with nothing written: done=%v err=%v", done, err)
		}
	}
}

// lines returns the records of the fixture session, as the parser gets
// them: the lines of the transcript file, or what the provider's own source
// delivers.
func lines(t *testing.T, p provider.Provider, fx Fixture) [][]byte {
	t.Helper()
	var out [][]byte
	if fx.Seed != nil {
		sr, ok := p.(provider.Sourcer)
		if !ok {
			t.Fatal("the fixture seeds a store, but the provider is no provider.Sourcer")
		}
		ref := fx.Seed(t, home(t, p, fx))
		if err := sr.OpenSource(ref, false).Read(nil, func(line []byte) error {
			out = append(out, append([]byte(nil), line...))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	f, err := os.Open(fx.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		out = append(out, append([]byte(nil), sc.Bytes()...))
	}
	return out
}

func parser(t *testing.T, p provider.Provider, fx Fixture) {
	ps := p.NewParser()
	var types []string
	for _, line := range lines(t, p, fx) {
		evs, _ := ps.ParseLine(line)
		for _, ev := range evs {
			if !knownTypes[ev.Type] {
				t.Errorf("event type %q is not one the app renders", ev.Type)
			}
			if ev.Type == transcript.TypeStatus && !knownStatus[ev.Status] {
				t.Errorf("status event with status %q", ev.Status)
			}
			if ev.Type == transcript.TypeToolUse && ev.Tool == nil {
				t.Error("tool.use event without a tool")
			}
			if ev.Type == transcript.TypeToolResult && ev.Result == nil {
				t.Error("tool.result event without a result")
			}
			types = append(types, ev.Type)
		}
	}
	if len(types) == 0 {
		t.Fatal("the parser produced no events")
	}
	if fx.EventTypes != nil && strings.Join(types, " ") != strings.Join(fx.EventTypes, " ") {
		t.Errorf("event types:\n got %v\nwant %v", types, fx.EventTypes)
	}
	// Input that is not a transcript line must not panic or invent events.
	for _, junk := range []string{"", "{", "null", "[]", `"text"`, `{"type":12}`, strings.Repeat("x", 4096)} {
		if evs, _ := p.NewParser().ParseLine([]byte(junk)); len(evs) != 0 {
			t.Errorf("ParseLine(%q) produced %d events", junk, len(evs))
		}
	}
}

// seededStore is store for a provider whose sessions are not files.
func seededStore(t *testing.T, p provider.Provider, fx Fixture) {
	dir := home(t, p, fx)
	sr := p.(provider.Sourcer)
	ref := fx.Seed(t, dir)

	profs := p.Profiles(nil, nil)
	if len(profs) != 1 || profs[0].Dir != dir {
		t.Fatalf("Profiles() = %+v, want the default home %s", profs, dir)
	}
	link := filepath.Join(filepath.Dir(dir), "linked-home")
	if err := os.Symlink(dir, link); err == nil {
		if again := p.Profiles([]string{dir, link}, nil); len(again) != 1 {
			t.Errorf("Profiles lists one home %d times", len(again))
		}
	}
	if none := p.Profiles([]string{filepath.Join(filepath.Dir(dir), "no-such-home")}, nil); len(none) != 1 {
		t.Errorf("Profiles lists a home that does not exist: %+v", none)
	}

	infos, err := p.List(profs[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Path != ref || infos[0].SessionID != fx.SessionID || infos[0].Size <= 0 || infos[0].UpdatedAt.IsZero() {
		t.Fatalf("List() = %+v, want one entry for %s", infos, ref)
	}
	in, err := p.Summarize(ref)
	if err != nil {
		t.Fatal(err)
	}
	if in.SessionID != fx.SessionID || in.Cwd != fx.Cwd || in.Path != ref || in.Size != infos[0].Size {
		t.Errorf("Summarize() = %+v, want session %s in %s", in, fx.SessionID, fx.Cwd)
	}
	if in.Title == "" || in.UpdatedAt.IsZero() {
		t.Errorf("Summarize() left the card without a title or a time: %+v", in)
	}
	stamp, ok := sr.Stamp(ref)
	if !ok || stamp == "" {
		t.Errorf("Stamp(%s) = %q, %v", ref, stamp, ok)
	}
	// What names no session is refused everywhere: by the summary, the
	// stamp and the source.
	for _, bad := range []string{"", ref + "x-no-such", filepath.Join(dir, "no-such-file"), strings.Replace(ref, dir, filepath.Join(filepath.Dir(dir), "elsewhere"), 1)} {
		if bad == ref {
			continue
		}
		if _, err := p.Summarize(bad); err == nil {
			t.Errorf("Summarize(%q) returned no error", bad)
		}
		if _, ok := sr.Stamp(bad); ok {
			t.Errorf("Stamp(%q) is ok", bad)
		}
		if err := sr.OpenSource(bad, false).Read(nil, func([]byte) error { return nil }); err == nil {
			t.Errorf("reading the source of %q returned no error", bad)
		}
	}
	// A source delivers each record once.
	src := sr.OpenSource(ref, false)
	n := 0
	count := func([]byte) error { n++; return nil }
	if err := src.Read(nil, count); err != nil || n == 0 {
		t.Fatalf("first read: %d records, %v", n, err)
	}
	n = 0
	if err := src.Read(func() { t.Error("a second read of an unchanged session reset") }, count); err != nil || n != 0 {
		t.Errorf("second read of an unchanged session: %d records, %v", n, err)
	}
}

func store(t *testing.T, p provider.Provider, fx Fixture) {
	if fx.Seed != nil {
		seededStore(t, p, fx)
		return
	}
	dir := home(t, p, fx)
	path := filepath.Join(dir, fx.StorePath)
	b, err := os.ReadFile(fx.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, src := range fx.Files {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	profs := p.Profiles(nil, nil)
	if len(profs) != 1 || profs[0].Dir != dir {
		t.Fatalf("Profiles() = %+v, want the default home %s", profs, dir)
	}
	// Naming the same home again, directly or through a link, adds nothing.
	link := filepath.Join(filepath.Dir(dir), "linked-home")
	if err := os.Symlink(dir, link); err == nil {
		if again := p.Profiles([]string{dir, link}, nil); len(again) != 1 {
			t.Errorf("Profiles lists one home %d times", len(again))
		}
	}
	if none := p.Profiles([]string{filepath.Join(filepath.Dir(dir), "no-such-home")}, nil); len(none) != 1 {
		t.Errorf("Profiles lists a home that does not exist: %+v", none)
	}

	infos, err := p.List(profs[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Path != path || infos[0].SessionID != fx.SessionID || infos[0].Size != int64(len(b)) || infos[0].UpdatedAt.IsZero() {
		t.Fatalf("List() = %+v, want one entry for %s", infos, path)
	}
	if big, _ := p.List(profs[0], int64(len(b))+1); len(big) != 0 {
		t.Errorf("List ignores minSize: %+v", big)
	}

	in, err := p.Summarize(path)
	if err != nil {
		t.Fatal(err)
	}
	if in.SessionID != fx.SessionID || in.Cwd != fx.Cwd || in.Path != path || in.Size != int64(len(b)) {
		t.Errorf("Summarize() = %+v, want session %s in %s", in, fx.SessionID, fx.Cwd)
	}
	if in.Title == "" || in.UpdatedAt.IsZero() {
		t.Errorf("Summarize() left the card without a title or a time: %+v", in)
	}
	if _, err := p.Summarize(filepath.Join(dir, "no-such-file")); err == nil {
		t.Error("Summarize of a missing file returned no error")
	}

	if !p.OwnsTranscript(nil, path) {
		t.Error("OwnsTranscript rejects a transcript in the default home")
	}
	outside := filepath.Join(filepath.Dir(dir), "elsewhere", fx.StorePath)
	if p.OwnsTranscript(nil, outside) {
		t.Errorf("OwnsTranscript accepts %s", outside)
	}
	if p.OwnsTranscript(nil, profs[0].Store) {
		t.Error("OwnsTranscript accepts the store directory itself")
	}
	if p.OwnsTranscript(nil, profs[0].Store+"-evil/x.jsonl") {
		t.Error("OwnsTranscript accepts a sibling whose name starts like the store")
	}
	// A second home, named explicitly, owns what is inside it.
	other := filepath.Join(filepath.Dir(dir), "elsewhere")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if !p.OwnsTranscript([]string{other}, outside) {
		t.Errorf("OwnsTranscript rejects a transcript in a home it was given (%s)", other)
	}
}

func spawn(t *testing.T, p provider.Provider) {
	const bin = "/opt/bin/agent"
	argv, err := p.SpawnArgv(bin, provider.SpawnRequest{})
	if err != nil || len(argv) == 0 || argv[0] != bin {
		t.Fatalf("SpawnArgv({}) = %q, %v: want the binary first", argv, err)
	}
	for _, bad := range []string{"a b", "a;b", "$(id)", "`id`", "a'b", `a"b`, "a\nb", "../x", "--flag", "-f", strings.Repeat("a", 65)} {
		for field, req := range map[string]provider.SpawnRequest{
			"resume": {Resume: bad}, "model": {Model: bad}, "permission mode": {PermissionMode: bad}, "effort": {Effort: bad},
		} {
			argv, err := p.SpawnArgv(bin, req)
			if err != nil {
				continue
			}
			for _, a := range argv[1:] {
				if a == bad || strings.HasSuffix(a, "="+bad) {
					t.Errorf("%s %q reached the command line: %q", field, bad, argv)
				}
			}
		}
	}
	// Every effort the provider lists starts a session, and reaches the
	// command line.
	for _, e := range p.Caps().Efforts {
		argv, err := p.SpawnArgv(bin, provider.SpawnRequest{Effort: e})
		if err != nil {
			t.Errorf("effort %q refused: %v", e, err)
			continue
		}
		found := false
		for _, a := range argv[1:] {
			found = found || a == e || strings.HasSuffix(a, "="+e)
		}
		if !found {
			t.Errorf("effort %q is not on the command line: %q", e, argv)
		}
	}
	if ml, ok := p.(provider.ModelLister); ok {
		// With nothing to read and no CLI to run, the list is whatever the
		// provider knows by itself; every entry must be usable as a flag
		// value, and each model once.
		seen := map[string]bool{}
		for _, m := range ml.Models(t.Context(), provider.ModelEnv{Binary: filepath.Join(t.TempDir(), "no-such-cli"), ProfileDir: t.TempDir(), Seen: []string{"model-a", "model-a", "--flag", "a b"}}) {
			if !provider.ValidModel(p, m.ID) {
				t.Errorf("model %q is not a name the provider itself accepts", m.ID)
			}
			if seen[m.ID] {
				t.Errorf("model %q listed twice", m.ID)
			}
			seen[m.ID] = true
			if _, err := p.SpawnArgv(bin, provider.SpawnRequest{Model: m.ID}); err != nil {
				t.Errorf("listed model %q refused: %v", m.ID, err)
			}
		}
	}
	// A prompt is free text. It must arrive whole in one argument, and one
	// that looks like a flag must not be where the CLI reads flags: it
	// follows "--", is the value of the flag before it, or is attached to
	// its flag as --name=prompt (where a CLI may need a space in front of a
	// dash to take it as text).
	for _, prompt := range []string{"fix the bug", "--help", "-p x", "two\nlines", "it's \"quoted\" $HOME"} {
		argv, err := p.SpawnArgv(bin, provider.SpawnRequest{Prompt: prompt})
		if err != nil {
			t.Errorf("prompt %q refused: %v", prompt, err)
			continue
		}
		at, attached := -1, false
		for i, a := range argv {
			if a == prompt {
				at = i
			} else if flag, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(flag, "--") && strings.TrimLeft(v, " ") == prompt {
				at, attached = i, true
			}
		}
		if at < 1 {
			t.Errorf("prompt %q is not one argument of %q", prompt, argv)
			continue
		}
		if attached {
			continue
		}
		if prev := argv[at-1]; prev != "--" && !strings.HasPrefix(prev, "-") {
			t.Errorf("prompt %q follows %q: put it after \"--\", make it a flag's value or attach it to its flag", prompt, prev)
		}
	}
}

func hookInstall(t *testing.T, p provider.Provider, fx Fixture) {
	hi, ok := p.(provider.HookInstaller)
	if !ok {
		t.Skip("no hooks")
	}
	dir := home(t, p, fx)
	const bin = "/opt/my tools/porthole"
	same := func(a, b []byte) bool {
		if !fx.JSONConfig {
			return bytes.Equal(a, b)
		}
		var x, y any
		return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && jsonEqual(x, y)
	}

	// A home with nothing in it.
	if hi.HooksInstalled(dir) {
		t.Fatal("HooksInstalled before anything was installed")
	}
	if ch, err := hi.UninstallHooks(dir); err != nil || ch {
		t.Fatalf("UninstallHooks on an empty home: changed=%v err=%v", ch, err)
	}
	ch, file, err := hi.InstallHooks(dir, bin, provider.HookOptions{PermissionTimeoutS: 60})
	if err != nil || !ch {
		t.Fatalf("InstallHooks: changed=%v err=%v", ch, err)
	}
	if !strings.HasPrefix(file, dir+string(filepath.Separator)) {
		t.Errorf("InstallHooks wrote %s, outside the home %s", file, dir)
	}
	first, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(first, []byte("porthole")) {
		t.Errorf("%s does not name the porthole binary:\n%s", file, first)
	}
	if !hi.HooksInstalled(dir) {
		t.Error("HooksInstalled is false after InstallHooks")
	}
	br, reports := hi.(provider.HookBinaryReporter)
	if reports {
		if got := br.HookBinary(dir); got != bin {
			t.Errorf("HookBinary = %q after installing %q", got, bin)
		}
		// Installed again from another place, the hooks follow.
		moved := bin + "-moved"
		if ch, _, err := hi.InstallHooks(dir, moved, provider.HookOptions{PermissionTimeoutS: 60}); err != nil || !ch {
			t.Errorf("InstallHooks with another binary: changed=%v err=%v", ch, err)
		}
		if got := br.HookBinary(dir); got != moved {
			t.Errorf("HookBinary = %q after installing %q", got, moved)
		}
		if _, _, err := hi.InstallHooks(dir, bin, provider.HookOptions{PermissionTimeoutS: 60}); err != nil {
			t.Fatal(err)
		}
		first, err = os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
	}
	if ch, _, err := hi.InstallHooks(dir, bin, provider.HookOptions{PermissionTimeoutS: 60}); err != nil || ch {
		t.Errorf("second InstallHooks: changed=%v err=%v, want no change", ch, err)
	}
	if again, _ := os.ReadFile(file); !bytes.Equal(first, again) {
		t.Errorf("second InstallHooks rewrote %s", file)
	}
	if ch, err := hi.UninstallHooks(dir); err != nil || !ch {
		t.Errorf("UninstallHooks: changed=%v err=%v", ch, err)
	}
	if hi.HooksInstalled(dir) {
		t.Error("HooksInstalled is true after UninstallHooks")
	}
	if reports {
		if got := br.HookBinary(dir); got != "" {
			t.Errorf("HookBinary = %q after UninstallHooks", got)
		}
	}
	if ch, err := hi.UninstallHooks(dir); err != nil || ch {
		t.Errorf("second UninstallHooks: changed=%v err=%v, want no change", ch, err)
	}

	// A home that already has the user's own configuration.
	if fx.ConfigPath == "" {
		return
	}
	cfg := filepath.Join(dir, fx.ConfigPath)
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(fx.Config), 0o600); err != nil {
		t.Fatal(err)
	}
	if hi.HooksInstalled(dir) {
		t.Error("the user's own configuration counts as our hooks")
	}
	if ch, _, err := hi.InstallHooks(dir, bin, provider.HookOptions{PermissionTimeoutS: 60}); err != nil || !ch {
		t.Fatalf("InstallHooks next to existing configuration: changed=%v err=%v", ch, err)
	}
	if !hi.HooksInstalled(dir) {
		t.Error("HooksInstalled is false after InstallHooks next to existing configuration")
	}
	if ch, err := hi.UninstallHooks(dir); err != nil || !ch {
		t.Fatalf("UninstallHooks next to existing configuration: changed=%v err=%v", ch, err)
	}
	after, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("the user's configuration is gone: %v", err)
	}
	if !same([]byte(fx.Config), after) {
		t.Errorf("install then uninstall changed the user's configuration:\n--- before\n%s\n--- after\n%s", fx.Config, after)
	}
}

func hookDecode(t *testing.T, p provider.Provider, fx Fixture) {
	dec, ok := p.(provider.HookDecoder)
	if !ok {
		t.Skip("no hooks")
	}
	for _, junk := range []string{"", "{", "[1,2"} {
		if _, err := dec.DecodeHook([]byte(junk)); !errors.Is(err, provider.ErrHookPayload) {
			t.Errorf("DecodeHook(%q) = %v, want ErrHookPayload", junk, err)
		}
	}
	if len(fx.Hooks) == 0 {
		t.Error("no recorded hook payloads in the fixture")
	}
	for _, c := range fx.Hooks {
		ev, err := dec.DecodeHook([]byte(c.Body))
		if c.Err != nil {
			if !errors.Is(err, c.Err) {
				t.Errorf("%s: err = %v, want %v", c.Name, err, c.Err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		if ev.Kind != c.Kind || ev.SessionID != c.SessionID {
			t.Errorf("%s: kind %q session %q, want kind %q session %q", c.Name, ev.Kind, ev.SessionID, c.Kind, c.SessionID)
		}
		if ev.Kind == provider.HookPermissionRequest {
			for _, behavior := range []string{"allow", "deny"} {
				b, err := json.Marshal(dec.EncodeDecision(ev, behavior))
				if err != nil || !bytes.Contains(b, []byte(behavior)) {
					t.Errorf("%s: decision %q encodes as %s (%v)", c.Name, behavior, b, err)
				}
			}
		}
	}
}

func jsonEqual(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
