package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	// Registers the built-in providers.
	_ "github.com/ZerkerEOD/porthole/daemon/internal/provider/all"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/claude"
	"github.com/ZerkerEOD/porthole/daemon/internal/server"
)

// binaryOf is the command that starts a provider's CLI under cfg.
func binaryOf(cfg *config.Config, p provider.Provider) string {
	return firstNonEmpty(cfg.Provider(p.Name()).Binary, p.DefaultBinary())
}

// agentWarnings is what loadConfig has to say about agents of the owner's
// that it left out: doctor and the daemon's log repeat it.
var agentWarnings []string

// loadConfig reads the configuration and registers the owner's agents, so
// that everything after it sees them as providers like the built-in ones.
func loadConfig() (*config.Config, error) {
	cfg, err := config.Load(flagConfig)
	if err != nil {
		return nil, err
	}
	specs := make([]provider.InstanceSpec, 0, len(cfg.Agents))
	for _, a := range cfg.Agents {
		specs = append(specs, provider.InstanceSpec{ID: a.ID, Label: a.Label, Base: a.Base, Home: a.Home, Launch: a.Launch, Modes: a.Modes})
	}
	warn, err := provider.Configure(specs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Path, err)
	}
	agentWarnings = warn
	return cfg, nil
}

// providerNames lists the registered providers, for usage and error text.
func providerNames() string {
	var names []string
	for _, p := range provider.All() {
		names = append(names, p.Name())
	}
	return strings.Join(names, "|")
}

// hookTargets holds the per-provider flags of install-hooks and
// uninstall-hooks: --no-<name> skips a provider and --<name>-home names the
// CLI home to work on in place of the default.
//
// --agent names agents of the owner's from the configuration, and limits
// the run to them. Without it they are left out: each has a home of its
// own, and writing into every one of them is not what a plain run asks for.
type hookTargets struct {
	skip   map[string]*bool
	home   map[string]*string
	agents *[]string
}

func addHookFlags(c *cobra.Command, withSkip bool) *hookTargets {
	t := &hookTargets{skip: map[string]*bool{}, home: map[string]*string{}}
	t.agents = c.Flags().StringArray("agent", nil, "work on this agent from the configuration and nothing else (repeatable)")
	for _, p := range provider.All() {
		if _, ok := p.(provider.HookInstaller); !ok {
			continue
		}
		name := p.Name()
		t.home[name] = c.Flags().String(name+"-home", "", p.Label()+" home directory (default "+p.DefaultProfileDir()+")")
		if withSkip {
			t.skip[name] = c.Flags().Bool("no-"+name, false, "skip "+p.Label())
		}
	}
	// --profile is the older name of the Claude Code home flag.
	if h := t.home[claude.Name]; h != nil {
		c.Flags().StringVar(h, "profile", "", "same as --"+claude.Name+"-home")
	}
	return t
}

// present reports whether a provider's CLI looks installed for this user:
// its command is on PATH, or its default home already holds sessions.
func present(cfg *config.Config, p provider.Provider) bool {
	if _, err := exec.LookPath(binaryOf(cfg, p)); err == nil {
		return true
	}
	return len(p.Profiles(nil, nil)) > 0
}

// named reports whether --<name>-home was given for a provider.
func (t *hookTargets) named(name string) bool {
	h := t.home[name]
	return h != nil && *h != ""
}

// check refuses an --agent that the configuration does not define or that
// has no hooks.
func (t *hookTargets) check() error {
	for _, id := range *t.agents {
		p, ok := provider.Get(id)
		if !ok || provider.BaseOf(p) == "" {
			return fmt.Errorf("--agent %s: the configuration has no agent with that id", id)
		}
		if _, ok := p.(provider.HookInstaller); !ok {
			return fmt.Errorf("--agent %s: %s has no hooks", id, p.Label())
		}
	}
	return nil
}

// each calls fn for every provider with hooks that is not skipped, with the
// home directory to work on: the built-in agents, or with --agent the named
// ones.
func (t *hookTargets) each(fn func(p provider.Provider, hi provider.HookInstaller, dir string)) {
	if len(*t.agents) > 0 {
		for _, id := range *t.agents {
			if p, ok := provider.Get(id); ok {
				if hi, ok := p.(provider.HookInstaller); ok {
					fn(p, hi, p.DefaultProfileDir())
				}
			}
		}
		return
	}
	for _, p := range provider.All() {
		hi, ok := p.(provider.HookInstaller)
		if !ok || provider.BaseOf(p) != "" {
			continue
		}
		if s := t.skip[p.Name()]; s != nil && *s {
			continue
		}
		dir := p.DefaultProfileDir()
		if h := t.home[p.Name()]; h != nil && *h != "" {
			dir = *h
		}
		fn(p, hi, dir)
	}
}

// installedBinary is set by `porthole install` to the copy it put in place.
var installedBinary string

// hookBinary is the binary the agents' hooks call: the installed copy when
// this run installed one, else the binary that is running. Without this,
// `install` run from a download or build folder wrote that folder's path
// into the hooks, which stopped working once the file there was gone.
func hookBinary() string {
	if installedBinary != "" {
		return installedBinary
	}
	return binaryPath()
}

// refreshHooks rewrites the hooks of every agent CLI that already has
// Porthole's, in its default home, so they run binary and carry the current
// set of events. An agent without them is left alone: hooks are something
// the user asks for. It reports whether any agent had hooks.
func refreshHooks(binary string) (found bool) {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hooks:", err)
		return true
	}
	for _, p := range provider.All() {
		hi, ok := p.(provider.HookInstaller)
		if !ok {
			continue
		}
		dir := p.DefaultProfileDir()
		if !hi.HooksInstalled(dir) {
			continue
		}
		found = true
		changed, file, err := hi.InstallHooks(dir, binary, provider.HookOptions{PermissionTimeoutS: cfg.Hooks.PermissionTimeoutS})
		switch {
		case err != nil:
			fmt.Fprintln(os.Stderr, p.Name()+":", err)
		case changed:
			fmt.Printf("%s: hooks refreshed in %s\n", p.Name(), file)
		default:
			fmt.Printf("%s: hooks installed\n", p.Name())
		}
	}
	refreshStatusLines(binary)
	return found
}

// staleHook returns the program an agent's installed hooks run when that
// program is not there, "" otherwise.
func staleHook(hi provider.HookInstaller, dir string) string {
	br, ok := hi.(provider.HookBinaryReporter)
	if !ok {
		return ""
	}
	bin := br.HookBinary(dir)
	if bin == "" {
		return ""
	}
	if _, err := os.Stat(bin); err == nil {
		return ""
	}
	if !strings.ContainsRune(bin, os.PathSeparator) {
		// A bare command name is looked up on PATH when the hook runs.
		if _, err := exec.LookPath(bin); err == nil {
			return ""
		}
	}
	return bin
}

func installHooksCmd() *cobra.Command {
	var t *hookTargets
	c := &cobra.Command{
		Use:   "install-hooks",
		Short: "Make the agent CLIs report their events to Porthole (optional)",
		Long: `Make the agent CLIs report their events to Porthole.

Hooks are optional: without them Porthole reads the same things from the
agents' session files and terminals every few seconds. With them, notices
arrive within a second, a permission request can be answered from the phone
for a session Porthole cannot type into, and the request shows its full
input. They are written into each agent's own configuration and run the
porthole binary on every agent event, so remove them with
"porthole uninstall-hooks" before deleting that binary.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if err := t.check(); err != nil {
				return err
			}
			bin := hookBinary()
			var failed []string
			t.each(func(p provider.Provider, hi provider.HookInstaller, dir string) {
				// Do not create configuration for a CLI that is not here,
				// unless its home was named or it already has our hooks. An
				// agent named with --agent was asked for.
				if provider.BaseOf(p) == "" && !t.named(p.Name()) && !present(cfg, p) && !hi.HooksInstalled(dir) {
					fmt.Printf("%s: %s is not installed here, skipped (--%s-home installs anyway)\n", p.Name(), p.Label(), p.Name())
					return
				}
				changed, file, err := hi.InstallHooks(dir, bin, provider.HookOptions{PermissionTimeoutS: cfg.Hooks.PermissionTimeoutS})
				switch {
				case errors.Is(err, provider.ErrHookConflict):
					// The CLI's one slot runs something else: say how to
					// merge and carry on with the other providers.
					fmt.Fprintln(os.Stderr, p.Name()+":", err)
				case err != nil:
					fmt.Fprintln(os.Stderr, p.Name()+":", err)
					failed = append(failed, p.Name())
				case changed:
					fmt.Printf("%s: hooks installed in %s\n", p.Name(), file)
				default:
					fmt.Printf("%s: hooks already installed\n", p.Name())
				}
			})
			fmt.Println("Hooks take effect for new sessions. Running sessions keep their old hook set.")
			if len(failed) > 0 {
				return fmt.Errorf("hooks not installed for %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	t = addHookFlags(c, true)
	return c
}

func uninstallHooksCmd() *cobra.Command {
	var t *hookTargets
	c := &cobra.Command{
		Use:   "uninstall-hooks",
		Short: "Remove what install-hooks added to the agent CLIs' configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			// The configuration is only needed to know the owner's agents:
			// a file that does not load must not keep hooks from being
			// removed from the built-in ones.
			if _, err := loadConfig(); err != nil {
				if len(*t.agents) > 0 {
					return err
				}
				fmt.Fprintln(os.Stderr, "config:", err)
			}
			if err := t.check(); err != nil {
				return err
			}
			var failed []string
			t.each(func(p provider.Provider, hi provider.HookInstaller, dir string) {
				changed, err := hi.UninstallHooks(dir)
				switch {
				case err != nil:
					fmt.Fprintln(os.Stderr, p.Name()+":", err)
					failed = append(failed, p.Name())
				case changed:
					fmt.Printf("%s: hooks removed\n", p.Name())
				default:
					fmt.Printf("%s: nothing to remove\n", p.Name())
				}
			})
			if len(failed) > 0 {
				return fmt.Errorf("hooks not removed for %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	t = addHookFlags(c, false)
	return c
}

// hookCmd is what an agent CLI runs on a hook event. It forwards stdin to
// the daemon and prints the daemon's JSON (possibly a permission decision).
// It never fails loudly: if the daemon is down it prints {} and exits 0 so
// the CLI proceeds.
//
// Without --provider it posts to /hook, the route of the hooks Claude Code
// had installed before providers had their own.
//
// --event is for a CLI whose payloads do not say which event they are: the
// name is added to the payload as "porthole_event".
func hookCmd() *cobra.Command {
	var prov, event string
	c := &cobra.Command{
		Use:    "hook",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil || len(in) == 0 {
				fmt.Println("{}")
				return nil
			}
			path := "/hook"
			if prov != "" {
				if _, ok := provider.Get(prov); !ok {
					fmt.Println("{}")
					return nil
				}
				path = "/hook/" + prov
			}
			if event != "" {
				var ok bool
				if in, ok = withEvent(in, event); !ok {
					fmt.Println("{}")
					return nil
				}
			}
			var raw json.RawMessage = in
			var out json.RawMessage
			cfg, _ := config.Load(flagConfig)
			if err := server.NewLocalClient().Call(cmd.Context(), "POST", path, raw, &out, hookTimeout(cfg, in)); err != nil {
				fmt.Println("{}")
				return nil
			}
			fmt.Println(string(out))
			return nil
		},
	}
	c.Flags().StringVar(&prov, "provider", "", "provider whose hook this is")
	c.Flags().StringVar(&event, "event", "", "name of the event, for a CLI whose payload does not carry it")
	return c
}

// withEvent adds the event name to a hook payload as "porthole_event". It
// reports false for a payload that is not a JSON object.
func withEvent(body []byte, event string) ([]byte, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return nil, false
	}
	obj["porthole_event"], _ = json.Marshal(event)
	out, err := json.Marshal(obj)
	return out, err == nil
}

// hookTimeout is how long the hook command waits for the daemon. A
// permission request, whatever case the CLI spells its event in, may be held
// for an answer from the phone; everything else is answered at once.
func hookTimeout(cfg *config.Config, body []byte) time.Duration {
	if cfg != nil && strings.Contains(strings.ToLower(string(body)), `"permissionrequest"`) {
		return time.Duration(cfg.Hooks.PermissionTimeoutS+5) * time.Second
	}
	return 30 * time.Second
}

// wrapCmd runs a CLI inside tmux in the current directory so the daemon can
// control it, attaching the terminal to it. In a pane of a Crabitty session
// the CLI is controllable where it is, so it is started there.
func wrapCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "wrap <" + providerNames() + "> [args...]",
		Short: "Start an agent CLI here so the app can control it (inside tmux, or in place in a Crabitty session)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			p, ok := provider.Get(args[0])
			if !ok {
				return errors.New("first argument must be one of " + providerNames())
			}
			// The command that starts the CLI: its binary, or for an agent
			// of the owner's its launcher.
			start := []string{binaryOf(cfg, p)}
			if l := cfg.Provider(p.Name()).Launch; len(l) > 0 {
				// The owner's launcher for this agent, as the app would
				// start it.
				start = append([]string(nil), l...)
			}
			if provider.BaseOf(p) != "" {
				if start, err = p.SpawnArgv(start[0], provider.SpawnRequest{}); err != nil {
					return err
				}
			}
			bin := start[0]
			args = append(append([]string{args[0]}, start[1:]...), args[1:]...)
			cwd, _ := os.Getwd()
			if inCrabittySession(os.Getenv) {
				path, err := exec.LookPath(bin)
				if err != nil {
					return fmt.Errorf("%s is not installed", bin)
				}
				return syscall.Exec(path, append([]string{bin}, args[1:]...), os.Environ())
			}
			name := fmt.Sprintf("%s-%s-%d", firstNonEmpty(cfg.Tmux.SessionPrefix, "ph"), p.Name(), os.Getpid())
			tmuxBin, err := exec.LookPath(firstNonEmpty(cfg.Tmux.Binary, "tmux"))
			if err != nil {
				return errors.New("tmux is not installed. Install it, or start the agent in a Crabitty window, where it is controllable without it")
			}
			targv := []string{"tmux", "new-session", "-s", name, "-c", cwd, "--", bin}
			targv = append(targv, args[1:]...)
			if os.Getenv("TMUX") != "" {
				// Already inside tmux: open a new window instead of nesting.
				targv = []string{"tmux", "new-window", "-c", cwd, "--", bin}
				targv = append(targv, args[1:]...)
			}
			return syscall.Exec(tmuxBin, targv, os.Environ())
		},
	}
}

// inCrabittySession reports whether the process runs in a pane of a
// Crabitty session and not inside a tmux started there: such a pane is
// one the daemon can already read and type into.
func inCrabittySession(getenv func(string) string) bool {
	return getenv("CRABITTY_SESSION") != "" && getenv("CRABITTY_PANE") != "" && getenv("TMUX") == ""
}
