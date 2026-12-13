package claude

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// agentHomes lays out a user's home with Claude Code's own directory, an
// agent's, and an old one that links its sessions into Claude Code's.
// processes names the home each fake process runs from.
func agentHomes(t *testing.T, processes map[int]string) (home string) {
	t.Helper()
	home = t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	t.Setenv("HOME", home)
	t.Setenv(homeEnv, "")
	for _, d := range []string{".claude/projects", ".claude-q/projects", ".claude1"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, ".claude/projects"), filepath.Join(home, ".claude1/projects")); err != nil {
		t.Fatal(err)
	}
	old := processHome
	processHome = func(pid int) string {
		if h, ok := processes[pid]; ok && h != "" {
			return h
		}
		return userHome()
	}
	homes.Lock()
	homes.m = nil
	homes.Unlock()
	t.Cleanup(func() {
		processHome = old
		homes.Lock()
		homes.m = nil
		homes.Unlock()
	})
	return home
}

func build(t *testing.T, specs ...provider.InstanceSpec) (base Provider, agents map[string]Provider, skipped map[string]string) {
	t.Helper()
	b, insts, skipped := Provider{}.WithInstances(specs)
	agents = map[string]Provider{}
	for _, in := range insts {
		agents[in.Name()] = in.(Provider)
	}
	return b.(Provider), agents, skipped
}

func TestAnAgentOwnsTheSessionsOfItsHome(t *testing.T) {
	const own, q, other, linked = 10, 11, 12, 13
	procs := map[int]string{}
	home := agentHomes(t, procs)
	qHome, otherHome := filepath.Join(home, ".claude-q"), filepath.Join(home, ".claude-other")
	procs[q], procs[other], procs[linked] = qHome, otherHome, filepath.Join(home, ".claude1")

	base, agents, skipped := build(t,
		provider.InstanceSpec{ID: "chamber", Label: "Qwen (Chamber)", Base: Name, Home: qHome, Launch: []string{"fish", "-c", "claudeq $argv", "--"}},
		provider.InstanceSpec{ID: "oldseat", Base: Name, Home: filepath.Join(home, ".claude1")},
	)
	chamber, ok := agents["chamber"]
	if !ok || len(agents) != 1 {
		t.Fatalf("agents = %v", agents)
	}
	// A home that keeps its sessions in Claude Code's own directory cannot
	// be an agent: nothing would tell its sessions from Claude Code's.
	if why := skipped["oldseat"]; !strings.Contains(why, "Claude Code's own") {
		t.Errorf("oldseat skipped with %q", why)
	}

	if chamber.Name() != "chamber" || chamber.Label() != "Qwen (Chamber)" || chamber.Base() != Name || chamber.DefaultProfileDir() != qHome {
		t.Errorf("identity: %s %q base=%q home=%s", chamber.Name(), chamber.Label(), chamber.Base(), chamber.DefaultProfileDir())
	}
	if base.Name() != Name || base.Base() != "" || provider.Family(chamber) != Name || provider.Family(base) != Name {
		t.Errorf("base identity: %s base=%q", base.Name(), base.Base())
	}

	cli := func(pid int) proc.Process { return proc.Process{PID: pid, Name: "claude", Args: "claude"} }
	for pid, want := range map[int]string{own: Name, q: "chamber", other: Name, linked: Name} {
		got := ""
		for _, p := range []Provider{base, chamber} {
			if p.Match(cli(pid)) {
				got += p.Name()
			}
		}
		if got != want {
			t.Errorf("process %d (%s) is matched by %q, want %q", pid, procs[pid], got, want)
		}
	}
	if base.Match(proc.Process{PID: q, Name: "bash", Args: "bash"}) || chamber.Match(proc.Process{PID: q, Name: "bash", Args: "bash"}) {
		t.Error("a process that is not the CLI matched")
	}

	// Profiles: the agent has its home; Claude Code has the rest, even
	// when the agent's home is among the extra directories or a process
	// runs from it.
	procTable := map[int]proc.Process{}
	if got := chamber.Profiles([]string{otherHome}, procTable); len(got) != 1 || got[0].Dir != qHome || got[0].Store != filepath.Join(qHome, "projects") {
		t.Errorf("chamber profiles = %+v", got)
	}
	got := base.Profiles([]string{qHome, filepath.Join(home, ".claude1")}, procTable)
	if len(got) != 1 || got[0].Dir != filepath.Join(home, ".claude") {
		t.Errorf("base profiles = %+v", got)
	}

	// Transcripts.
	qFile := filepath.Join(qHome, "projects", "-w", "s.jsonl")
	ownFile := filepath.Join(home, ".claude", "projects", "-w", "s.jsonl")
	if !chamber.OwnsTranscript(nil, qFile) || chamber.OwnsTranscript([]string{filepath.Join(home, ".claude")}, ownFile) {
		t.Error("chamber owns what is in its home and nothing else")
	}
	if base.OwnsTranscript([]string{qHome}, qFile) || !base.OwnsTranscript(nil, ownFile) {
		t.Error("Claude Code leaves the agent's transcripts alone, whatever profile is named")
	}
}

func TestAnAgentWithoutAHomeYetIsWatched(t *testing.T) {
	home := agentHomes(t, nil)
	fresh := filepath.Join(home, ".claude-pod")
	_, agents, skipped := build(t, provider.InstanceSpec{ID: "pod", Base: Name, Home: fresh})
	pod, ok := agents["pod"]
	if !ok {
		t.Fatalf("skipped: %v", skipped)
	}
	if got := pod.Profiles(nil, nil); len(got) != 1 || got[0].Store != filepath.Join(fresh, "projects") {
		t.Errorf("profiles = %+v", got)
	}
	// With nothing running the CLI is not started, so the home is not
	// created behind the owner's back.
	if l := pod.Live(context.Background(), provider.LiveEnv{Binary: "/nonexistent/claude", Profiles: pod.Profiles(nil, nil)}); l != nil {
		t.Errorf("Live = %+v", l)
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Errorf("%s exists: %v", fresh, err)
	}
	if pod.Label() != "pod" {
		t.Errorf("an agent without a label is called by its id, got %q", pod.Label())
	}
}

func TestWithoutAgentsNothingIsAskedOfAProcess(t *testing.T) {
	agentHomes(t, nil)
	processHome = func(int) string { t.Error("a process was asked for its home"); return "" }
	base, agents, _ := build(t)
	if len(agents) != 0 || base.fam != nil {
		t.Fatalf("base = %+v agents = %v", base, agents)
	}
	if !base.Match(proc.Process{PID: 1, Name: "claude"}) {
		t.Error("Claude Code matches its CLI")
	}
}

func TestAgentSpawnArgv(t *testing.T) {
	home := agentHomes(t, nil)
	req := provider.SpawnRequest{Resume: "abc", Model: "qwen3.8-flash-next", Prompt: "fix $(id)"}
	launcher := Provider{agent: &provider.InstanceSpec{ID: "chamber", Home: home, Launch: []string{"fish", "-c", "claudeq $argv", "--"}}}
	got, err := launcher.SpawnArgv("/opt/claude", req)
	want := []string{"fish", "-c", "claudeq $argv", "--", "--resume", "abc", "--model", "qwen3.8-flash-next", "--", "fix $(id)"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("with a launcher:\n got %q\nwant %q (%v)", got, want, err)
	}
	// The launcher is the owner's and is not changed by a call.
	if launcher.agent.Launch[3] != "--" || len(launcher.agent.Launch) != 4 {
		t.Errorf("launch was altered: %q", launcher.agent.Launch)
	}
	plain := Provider{agent: &provider.InstanceSpec{ID: "pod", Home: "/srv/pod"}}
	got, err = plain.SpawnArgv("/opt/claude", provider.SpawnRequest{})
	if want := []string{"env", "CLAUDE_CONFIG_DIR=/srv/pod", "/opt/claude"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("without a launcher: got %q want %q (%v)", got, want, err)
	}
	if _, err := launcher.SpawnArgv("claude", provider.SpawnRequest{Model: "--dangerously-skip-permissions"}); err == nil {
		t.Error("a model that reads as a flag was accepted")
	}
}

func TestAgentModelsAndSkills(t *testing.T) {
	home := agentHomes(t, nil)
	chamber := Provider{agent: &provider.InstanceSpec{ID: "chamber", Home: filepath.Join(home, ".claude-q")}}
	seen := []string{"qwen3.8-flash-next", "claude-opus-5-5"}
	var ids []string
	for _, m := range chamber.Models(context.Background(), provider.ModelEnv{Seen: seen}) {
		ids = append(ids, m.ID)
	}
	if !reflect.DeepEqual(ids, seen) {
		t.Errorf("models = %v, want what its sessions ran on and no aliases", ids)
	}
	for _, s := range chamber.Skills(chamber.DefaultProfileDir(), "") {
		if s.Provider != "chamber" {
			t.Fatalf("skill %s is listed for %q", s.Name, s.Provider)
		}
	}
}
