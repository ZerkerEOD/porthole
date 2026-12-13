package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/server"
)

// statusLineWait is how long the status line command gives the daemon. The
// agent's CLI holds its status line until the command is done, so a daemon
// that is busy or down must not be waited for.
const statusLineWait = 150 * time.Millisecond

// statusLineCmd is what an agent CLI runs to draw its status line. The CLI
// gives it, on stdin, figures no other program gets, among them how much of
// the account's allowance is used; those go to the daemon. What it prints
// is the status line: the output of the person's own command when Porthole
// was installed around one, else a short line of its own.
//
// It never spoils the status line: whatever goes wrong on Porthole's side,
// it still prints and exits as the person's own command did.
func statusLineCmd() *cobra.Command {
	var prov, wrap string
	c := &cobra.Command{
		Use:           "statusline",
		Hidden:        true,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			sent := make(chan struct{})
			go func() {
				defer close(sent)
				// Only what says something about the allowance is worth a
				// round trip; the CLI runs this on every reply.
				if prov == "" || !bytes.Contains(in, []byte(`"rate_limits"`)) || !json.Valid(in) {
					return
				}
				var raw json.RawMessage = in
				_ = server.NewLocalClient().Call(cmd.Context(), "POST", "/statusline/"+prov, raw, nil, statusLineWait)
			}()
			code := 0
			if wrap != "" {
				own := exec.Command("sh", "-c", wrap)
				own.Stdin, own.Stdout, own.Stderr = bytes.NewReader(in), os.Stdout, os.Stderr
				if err := own.Run(); err != nil {
					code = 1
					var ee *exec.ExitError
					if errors.As(err, &ee) {
						code = ee.ExitCode()
					}
				}
			} else {
				fmt.Println(defaultStatusLine(in))
			}
			<-sent
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	c.Flags().StringVar(&prov, "provider", "", "agent whose status line this is")
	c.Flags().StringVar(&wrap, "wrap", "", "the status line command that was there before, run to draw the line")
	return c
}

// defaultStatusLine is the line shown in a home that had no status line of
// its own: the model, the folder, and how much of the allowance is used.
func defaultStatusLine(in []byte) string {
	var doc struct {
		Model struct {
			DisplayName string `json:"display_name"`
			ID          string `json:"id"`
		} `json:"model"`
		Cwd       string `json:"cwd"`
		Workspace struct {
			CurrentDir string `json:"current_dir"`
		} `json:"workspace"`
		RateLimits struct {
			FiveHour *struct {
				Used *float64 `json:"used_percentage"`
			} `json:"five_hour"`
			SevenDay *struct {
				Used *float64 `json:"used_percentage"`
			} `json:"seven_day"`
		} `json:"rate_limits"`
	}
	_ = json.Unmarshal(in, &doc)
	var parts []string
	if m := firstNonEmpty(doc.Model.DisplayName, doc.Model.ID); m != "" {
		parts = append(parts, m)
	}
	if d := firstNonEmpty(doc.Workspace.CurrentDir, doc.Cwd); d != "" {
		parts = append(parts, filepath.Base(d))
	}
	if w := doc.RateLimits.FiveHour; w != nil && w.Used != nil {
		parts = append(parts, fmt.Sprintf("5h %.0f%%", *w.Used))
	}
	if w := doc.RateLimits.SevenDay; w != nil && w.Used != nil {
		parts = append(parts, fmt.Sprintf("week %.0f%%", *w.Used))
	}
	if len(parts) == 0 {
		// An empty line would blank the status line.
		return "porthole"
	}
	return strings.Join(parts, " · ")
}

// statusTargets holds the flags of install-statusline and
// uninstall-statusline: --<name>-home names the CLI home of a built-in
// agent to work on in place of the default, and --agent names agents of
// the owner's from the configuration and limits the run to them.
type statusTargets struct {
	home   map[string]*string
	agents *[]string
}

func addStatusFlags(c *cobra.Command) *statusTargets {
	t := &statusTargets{home: map[string]*string{}}
	t.agents = c.Flags().StringArray("agent", nil, "work on this agent from the configuration and nothing else (repeatable)")
	for _, p := range provider.All() {
		if _, ok := p.(provider.StatusLine); ok && provider.BaseOf(p) == "" {
			t.home[p.Name()] = c.Flags().String(p.Name()+"-home", "", p.Label()+" home directory (default "+p.DefaultProfileDir()+")")
		}
	}
	return t
}

// each calls fn for every agent the run is about, with its home.
func (t *statusTargets) each(fn func(p provider.Provider, sl provider.StatusLine, dir string)) error {
	if len(*t.agents) > 0 {
		for _, id := range *t.agents {
			p, ok := provider.Get(id)
			if !ok || provider.BaseOf(p) == "" {
				return fmt.Errorf("--agent %s: the configuration has no agent with that id", id)
			}
			sl, ok := p.(provider.StatusLine)
			if !ok {
				return fmt.Errorf("--agent %s: %s has no status line", id, p.Label())
			}
			fn(p, sl, p.DefaultProfileDir())
		}
		return nil
	}
	for _, p := range provider.All() {
		sl, ok := p.(provider.StatusLine)
		if !ok || provider.BaseOf(p) != "" {
			continue
		}
		dir := p.DefaultProfileDir()
		if h := t.home[p.Name()]; h != nil && *h != "" {
			dir = *h
		}
		fn(p, sl, dir)
	}
	return nil
}

func installStatusLineCmd() *cobra.Command {
	var t *statusTargets
	c := &cobra.Command{
		Use:   "install-statusline",
		Short: "Have Claude Code report how much of the plan's allowance is used (optional)",
		Long: `Have Claude Code report how much of the plan's allowance is used.

Claude Code tells its status line command, and nothing else, how much of the
five-hour and weekly allowance of a Pro, Max or Ultra login is used. This
makes Porthole's command the status line, so the figures reach the daemon
and the app's Accounts & usage page. Porthole reads no login and asks no
service for them.

A status line you already have keeps working: Porthole's command runs it and
shows what it prints. Without one, a short line with the model, the folder
and the figures is shown. "porthole uninstall-statusline" puts back what was
there. With claude-swap installed this is not needed: its figures are used.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := loadConfig(); err != nil {
				return err
			}
			bin := hookBinary()
			var failed []string
			err := t.each(func(p provider.Provider, sl provider.StatusLine, dir string) {
				// Do not create a home for a CLI that was never run here,
				// unless the home was named.
				named := provider.BaseOf(p) != "" || (t.home[p.Name()] != nil && *t.home[p.Name()] != "")
				if _, err := os.Stat(dir); err != nil && !named {
					fmt.Printf("%s: %s has no home here (%s), skipped (--%s-home installs anyway)\n", p.Name(), p.Label(), dir, p.Name())
					return
				}
				changed, file, err := sl.InstallStatusLine(dir, bin, config.StateDir())
				switch {
				case err != nil:
					fmt.Fprintln(os.Stderr, p.Name()+":", err)
					failed = append(failed, p.Name())
				case changed:
					fmt.Printf("%s: status line installed in %s\n", p.Name(), file)
				default:
					fmt.Printf("%s: status line already installed\n", p.Name())
				}
			})
			if err != nil {
				return err
			}
			fmt.Println("Figures appear after the next reply in a session started from now on.")
			if len(failed) > 0 {
				return fmt.Errorf("status line not installed for %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	t = addStatusFlags(c)
	return c
}

func uninstallStatusLineCmd() *cobra.Command {
	var t *statusTargets
	c := &cobra.Command{
		Use:   "uninstall-statusline",
		Short: "Put back the status line that install-statusline replaced",
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := loadConfig(); err != nil {
				if len(*t.agents) > 0 {
					return err
				}
				fmt.Fprintln(os.Stderr, "config:", err)
			}
			var failed []string
			err := t.each(func(p provider.Provider, sl provider.StatusLine, dir string) {
				changed, err := sl.UninstallStatusLine(dir, config.StateDir())
				switch {
				case err != nil:
					fmt.Fprintln(os.Stderr, p.Name()+":", err)
					failed = append(failed, p.Name())
				case changed:
					fmt.Printf("%s: status line removed\n", p.Name())
				default:
					fmt.Printf("%s: nothing to remove\n", p.Name())
				}
			})
			if err != nil {
				return err
			}
			if len(failed) > 0 {
				return fmt.Errorf("status line not removed for %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	t = addStatusFlags(c)
	return c
}

// refreshStatusLines points the status line command of every agent that
// already has Porthole's at binary, in its default home. One that does not
// have it is left alone: it is something the person asks for.
func refreshStatusLines(binary string) {
	for _, p := range provider.All() {
		sl, ok := p.(provider.StatusLine)
		if !ok {
			continue
		}
		dir := p.DefaultProfileDir()
		if !sl.StatusLineInstalled(dir) {
			continue
		}
		if changed, file, err := sl.InstallStatusLine(dir, binary, config.StateDir()); err != nil {
			fmt.Fprintln(os.Stderr, p.Name()+":", err)
		} else if changed {
			fmt.Printf("%s: status line refreshed in %s\n", p.Name(), file)
		}
	}
}
