// Command porthole is the daemon and its CLI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	qrcode "github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/crabitty"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/server"
	"github.com/ZerkerEOD/porthole/daemon/internal/version"
)

var (
	flagConfig   string
	flagLogLevel string
)

func main() {
	root := &cobra.Command{
		Use:           "porthole",
		Short:         "Porthole: a self-hosted remote for Claude Code and Codex sessions",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version.Version,
	}
	root.PersistentFlags().StringVar(&flagConfig, "config", "", "config file (default ~/.config/porthole/config.toml)")
	root.PersistentFlags().StringVar(&flagLogLevel, "log-level", "info", "debug|info|warn|error")
	root.AddCommand(serveCmd(), pairCmd(), devicesCmd(), sessionsCmd(), statusCmd(), installHooksCmd(), uninstallHooksCmd(), hookCmd(), statusLineCmd(), installStatusLineCmd(), uninstallStatusLineCmd(), codexNotifyCmd(), wrapCmd(), doctorCmd(), configCmd(), clientCmd(), addCmd(), removeCmd(), reposCmd(), installCmd())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func logger() *slog.Logger {
	var lvl slog.Level
	switch flagLogLevel {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}

func serveCmd() *cobra.Command {
	var allowPublic bool
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Geteuid() == 0 {
				return errors.New("refusing to run as root; run porthole as the user who owns the sessions")
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if err := config.EnsureDirs(); err != nil {
				return err
			}
			log := logger()
			for _, w := range agentWarnings {
				log.Warn(w)
			}
			if allowPublic {
				log.Warn("PUBLIC BIND ENABLED: the daemon will accept connections from any address. This is not the intended deployment.")
			}
			store, err := server.OpenStore(config.StateDir())
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			reg := core.New(cfg, log)
			reg.SetStateDir(config.StateDir())
			srv := server.New(cfg, reg, store, log, allowPublic)
			local := server.NewLocal(cfg, reg, store, srv, log)
			errc := make(chan error, 3)
			go func() { errc <- local.Run(ctx) }()
			go func() { errc <- srv.Run(ctx) }()
			go func() { reg.Run(ctx); errc <- nil }()
			hup := make(chan os.Signal, 1)
			signal.Notify(hup, syscall.SIGHUP)
			defer signal.Stop(hup)
			go func() {
				for range hup {
					if _, _, err := reg.Reload(); err != nil {
						log.Warn("config reload failed", "err", err)
					}
				}
			}()
			log.Info("porthole", "version", version.Version, "name", cfg.Name, "port", cfg.Port, "workspaces", cfg.Workspaces, "repos", cfg.Repos)
			if len(cfg.Workspaces) == 0 && len(cfg.Repos) == 0 {
				log.Warn("no repositories configured: run `porthole add` inside a repository (directories with past agent sessions still appear in the app)")
			}
			select {
			case <-ctx.Done():
			case err := <-errc:
				if err != nil {
					stop()
					return err
				}
			}
			stop()
			time.Sleep(200 * time.Millisecond)
			store.Flush() // write a pending opened-set save
			reg.Flush()   // and what the usage ledger counted since its last save
			return nil
		},
	}
	c.Flags().BoolVar(&allowPublic, "allow-public-bind-i-understand", false, "bind and accept on public addresses (NOT recommended; use a VPN)")
	return c
}

func pairCmd() *cobra.Command {
	var label string
	var asJSON bool
	c := &cobra.Command{
		Use:   "pair",
		Short: "Show a one-time pairing QR code for the app",
		RunE: func(cmd *cobra.Command, args []string) error {
			var info server.PairInfo
			if err := server.NewLocalClient().Call(cmd.Context(), "POST", "/pair/new", map[string]string{"label": label}, &info, 5*time.Second); err != nil {
				return err
			}
			b, _ := json.Marshal(info)
			if asJSON {
				fmt.Println(string(b))
				return nil
			}
			qr, err := qrcode.New("porthole://pair?d="+encodeB64(b), qrcode.Medium)
			if err != nil {
				return err
			}
			fmt.Println(qr.ToSmallString(false))
			fmt.Printf("Scan with the Porthole app within %s.\n", time.Until(info.ExpiresAt).Round(time.Second))
			fmt.Printf("Manual entry: host %s  port %d  code %s\n", strings.Join(info.Hosts, " or "), info.Port, info.Code)
			fmt.Printf("Certificate fingerprint: %s\n", info.Fingerprint)
			if len(info.Hosts) == 0 {
				fmt.Println("warning: no VPN or private address is bound; is your VPN up?")
			}
			return nil
		},
	}
	c.Flags().StringVar(&label, "label", "", "optional label for this pairing")
	c.Flags().BoolVar(&asJSON, "json", false, "print the pairing payload as JSON")
	return c
}

func encodeB64(b []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		for j := 0; j < 3; j++ {
			n <<= 8
			if j < rem {
				n |= uint32(b[i+j])
			}
		}
		chars := 4
		if rem < 3 {
			chars = rem + 1
		}
		for j := 0; j < chars; j++ {
			out.WriteByte(alphabet[(n>>(18-6*j))&63])
		}
	}
	return out.String()
}

func devicesCmd() *cobra.Command {
	c := &cobra.Command{Use: "devices", Short: "List paired devices"}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		var devs []server.Device
		if err := server.NewLocalClient().Call(cmd.Context(), "GET", "/devices", nil, &devs, 5*time.Second); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tPAIRED\tLAST SEEN")
		for _, d := range devs {
			ls := "never"
			if !d.LastSeen.IsZero() {
				ls = d.LastSeen.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.ID, trunc(d.Name, 64), d.CreatedAt.Local().Format("2006-01-02"), ls)
		}
		return tw.Flush()
	}
	c.AddCommand(&cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke a device; its connections close immediately",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := server.NewLocalClient().Call(cmd.Context(), "POST", "/devices/revoke", map[string]string{"id": args[0]}, nil, 5*time.Second); err != nil {
				return err
			}
			fmt.Println("revoked", args[0])
			return nil
		},
	})
	return c
}

func sessionsCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "sessions",
		Short: "List sessions the daemon knows about",
		RunE: func(cmd *cobra.Command, args []string) error {
			var ss []core.Session
			if err := server.NewLocalClient().Call(cmd.Context(), "GET", "/sessions", nil, &ss, 10*time.Second); err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(os.Stdout).Encode(ss)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "PROVIDER\tSTATUS\tCTRL\tREPO\tTITLE\tUPDATED\tID")
			for _, s := range ss {
				ctrl := ""
				if s.Controllable {
					ctrl = s.TmuxSession
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Provider, s.Status, ctrl, trunc(s.Repo, 60), trunc(s.Title, 40), s.UpdatedAt.Local().Format("01-02 15:04"), s.ID)
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

// trunc clips s to n runes and drops control sequences, since titles and
// device names come from transcripts and phones, not from the owner.
func trunc(s string, n int) string {
	r := make([]rune, 0, len(s))
	for _, c := range s {
		if unicode.IsPrint(c) {
			r = append(r, c)
		}
	}
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show daemon status",
		RunE: func(cmd *cobra.Command, args []string) error {
			var st server.Status
			if err := server.NewLocalClient().Call(cmd.Context(), "GET", "/status", nil, &st, 5*time.Second); err != nil {
				return err
			}
			fmt.Printf("porthole %s (%s) pid %d up %s\n", st.Version, st.Name, st.PID, st.Uptime)
			fmt.Printf("sessions: %d (%d running)  devices: %d  terminal: %v  cswap: %v\n", st.Sessions, st.Running, st.Devices, st.Tmux, st.Cswap)
			if len(st.Agents) > 0 {
				fmt.Println("your agents:")
				tw := tabwriter.NewWriter(os.Stdout, 2, 8, 2, ' ', 0)
				fmt.Fprintln(tw, "  ID\tNAME\tBASE\tHOME\tSTATE\tSESSIONS")
				for _, a := range st.Agents {
					fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%d (%d running)\n", a.ID, a.Label, a.Base, a.Home, a.State, a.Sessions, a.Running)
				}
				tw.Flush()
			}
			fmt.Println("listening on:")
			printListeners(st.Listeners)
			fmt.Println("recent connections (newest first):")
			printConnections(st.RecentConnections, 10)
			var runs []core.Run
			if err := server.NewLocalClient().Call(cmd.Context(), "GET", "/runs", nil, &runs, 5*time.Second); err == nil {
				fmt.Println("commands run from the app (newest first):")
				printRuns(runs, 10)
			}
			return nil
		},
	}
}

func printListeners(ls []server.Listener) {
	if len(ls) == 0 {
		fmt.Println("  (none)")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "  ADDRESS\tINTERFACE\tKIND")
	for _, l := range ls {
		iface := l.Iface
		if iface == "" {
			iface = "-"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", l.Addr, iface, l.Kind)
	}
	tw.Flush()
}

func printRuns(rs []core.Run, max int) {
	if len(rs) == 0 {
		fmt.Println("  (none)")
		return
	}
	// The daemon lists oldest first.
	if len(rs) > max {
		rs = rs[len(rs)-max:]
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "  ID\tSESSION\tSTATE\tEXIT\tSTARTED")
	for i := len(rs) - 1; i >= 0; i-- {
		r := rs[i]
		exit := "-"
		if r.Exit != nil {
			exit = strconv.Itoa(*r.Exit)
		}
		state := r.State
		if r.Recovered {
			// Read back from disk after a daemon restart.
			state += " (recovered)"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", r.ID, r.Key, state, exit, r.StartedAt.Local().Format("15:04:05"))
	}
	tw.Flush()
}

func printConnections(cs []server.ConnAttempt, max int) {
	if len(cs) == 0 {
		fmt.Println("  (none since start)")
		return
	}
	if len(cs) > max {
		cs = cs[:max]
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "  TIME\tFROM\tPATH\tRESULT\tDEVICE")
	for _, c := range cs {
		dev := firstNonEmpty(c.Name, c.Device, "-")
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", c.At.Local().Format("15:04:05"), c.From, c.Path, c.Result, trunc(dev, 64))
	}
	tw.Flush()
}

func binaryPath() string {
	p, err := os.Executable()
	if err != nil {
		return "porthole"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// codexNotifyCmd is what Codex runs: `porthole codex-notify '<json>'`.
func codexNotifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "codex-notify [json]",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			var raw json.RawMessage = []byte(args[0])
			if !json.Valid(raw) {
				return nil
			}
			_ = server.NewLocalClient().Call(cmd.Context(), "POST", "/codex-notify", raw, nil, 5*time.Second)
			return nil
		},
	}
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the environment (terminals, CLIs, profiles, hooks, daemon)",
		RunE:  func(cmd *cobra.Command, args []string) error { return doctor(cmd.Context()) },
	}
}

// doctorAgents prints the owner's agents: which are in use, where each
// keeps its sessions and whether its launcher is there.
func doctorAgents(cfg *config.Config, check func(string) string) {
	for _, a := range cfg.Agents {
		p, ok := provider.Get(a.ID)
		switch {
		case !ok:
			fmt.Printf("agent %s (%s): NOT USED\n", a.ID, a.Name())
		case !cfg.Provider(a.ID).On():
			fmt.Printf("agent %s (%s): switched off in the configuration\n", a.ID, a.Name())
		default:
			fmt.Printf("agent %s (%s): %s run from %s\n", a.ID, a.Name(), a.Base, p.DefaultProfileDir())
		}
		if _, err := os.Stat(a.Home); err != nil && ok {
			fmt.Println("  home: not there yet; it is created the first time the agent is started")
		}
		switch {
		case len(a.Launch) == 0:
			fmt.Println("  launch: none; the app starts it as", cfg.Provider(a.ID).Binary, "with the home set")
		default:
			fmt.Println("  launch:", strings.Join(a.Launch, " "), "->", check(a.Launch[0]))
			if filepath.Base(a.Launch[0]) == "fish" && a.Launch[len(a.Launch)-1] != "--" {
				fmt.Println(`          fish needs "--" as the last element, or it reads the session's flags as its own`)
			}
		}
	}
	for _, w := range agentWarnings {
		fmt.Println("  " + w)
	}
}

// doctor prints the environment checks; shared by `doctor` and `install`.
func doctor(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Println("config: ERROR", err)
		return fmt.Errorf("fix the configuration file, then run doctor again")
	}
	fmt.Println("config:", cfg.Path)
	fmt.Println("workspaces:", cfg.Workspaces)
	fmt.Println("repos:", cfg.Repos, "(repos.toml:", config.ManagedPath(cfg.Path)+")")
	check := func(bin string) string {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
		return "NOT FOUND"
	}
	fmt.Println("tmux:", check(firstNonEmpty(cfg.Tmux.Binary, "tmux")))
	switch cb := (&crabitty.Client{Binary: cfg.Crabitty.Binary}); {
	case !cfg.Crabitty.On():
		fmt.Println("crabitty: switched off in the configuration")
	case cb.Available(ctx):
		fmt.Println("crabitty:", check(firstNonEmpty(cfg.Crabitty.Binary, "crabitty")))
	default:
		fmt.Println("crabitty: NOT USED:", cb.Why(ctx), "(optional)")
	}
	if d := cfg.Terminal.Default; d != "" {
		fmt.Println("terminal for new sessions:", d)
	} else {
		fmt.Println("terminal for new sessions: Crabitty when it is installed, else tmux")
	}
	for _, p := range provider.All() {
		// An agent of the owner's runs its base's binary and is listed
		// further down, with its launcher.
		if provider.BaseOf(p) == "" {
			fmt.Println(p.Name()+":", check(binaryOf(cfg, p)))
			if l := cfg.Provider(p.Name()).Launch; len(l) > 0 {
				// Sessions started from the app run this, not the binary.
				fmt.Println("  started by:", check(l[0]), strings.Join(l[1:], " "))
			}
		}
	}
	fmt.Println("cswap:", check("cswap"), "(optional)")
	doctorAgents(cfg, check)
	for _, p := range provider.All() {
		hi, hasHooks := p.(provider.HookInstaller)
		own := cfg.Provider(p.Name()).Profiles
		profs := p.Profiles(append(append([]string(nil), own...), cfg.Profiles...), nil)
		for _, d := range own {
			found := false
			for _, prof := range profs {
				found = found || prof.Dir == d
			}
			if !found {
				fmt.Println(p.Name()+" profile:", d, "NOT USED: nothing of", p.Label(), "is kept there")
			}
		}
		for _, prof := range profs {
			fmt.Println(p.Name()+" profile:", prof.Dir, "->", prof.Store)
			if pc, ok := p.(provider.ProfileChecker); ok {
				if err := pc.CheckProfile(prof); err != nil {
					fmt.Println("  NOT READ:", err)
				} else {
					fmt.Println("  sessions: read")
				}
			}
			if !hasHooks {
				continue
			}
			switch bin := staleHook(hi, prof.Dir); {
			case !hi.HooksInstalled(prof.Dir):
				if provider.BaseOf(p) != "" {
					fmt.Println("  hooks: not installed (optional; `porthole install-hooks --agent " + p.Name() + "` adds them)")
				} else {
					fmt.Println("  hooks: not installed (optional; `porthole install-hooks` adds them)")
				}
			case bin != "":
				fmt.Println("  hooks: NOT WORKING: they run", bin+", which is not there.")
				fmt.Println("         `porthole install-hooks` points them at this binary; `porthole uninstall-hooks` removes them.")
			default:
				fmt.Println("  hooks: installed")
			}
		}
	}
	var st server.Status
	if err := server.NewLocalClient().Call(ctx, "GET", "/status", nil, &st, 3*time.Second); err != nil {
		fmt.Println("daemon: not running")
	} else {
		fmt.Printf("daemon: running (%s) on %s\n", st.Version, strings.Join(st.Bound, ", "))
		printListeners(st.Listeners)
	}
	port := cfg.Port
	if port == 0 {
		port = config.Default().Port
	}
	for _, line := range firewallHint(ctx, port) {
		fmt.Println(line)
	}
	fmt.Println("note: VPN traffic often bypasses the host firewall; LAN traffic does not.")
	if len(cfg.Workspaces) == 0 && len(cfg.Repos) == 0 {
		fmt.Println("hint: run `porthole add` inside a repository (or `porthole add --workspace ~/Programming`) so the app can start sessions there")
	}
	return nil
}

func configCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Print the effective configuration and paths",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			fmt.Println("config dir: ", config.ConfigDir())
			fmt.Println("state dir:  ", config.StateDir())
			fmt.Println("socket:     ", config.SocketPath())
			b, _ := json.MarshalIndent(cfg, "", "  ")
			fmt.Println(string(b))
			return nil
		},
	}
}
