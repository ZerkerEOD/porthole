package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/install"
	"github.com/ZerkerEOD/porthole/daemon/internal/server"
)

func installCmd() *cobra.Command {
	var noService, withHooks, noHooks bool
	c := &cobra.Command{
		Use:   "install",
		Short: "Put porthole in ~/.local/bin and start it as a user service",
		Long: `Put porthole in ~/.local/bin and start it as a user service.

Porthole works without changing the agent CLIs' own configuration. Their
hooks are an optional extra: --hooks installs them now, and
"porthole install-hooks" installs them later. Hooks that are already
installed are refreshed so they keep pointing at the installed binary;
--no-hooks leaves them as they are.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Geteuid() == 0 {
				return fmt.Errorf("run porthole install as the user who runs claude/codex, not root")
			}
			if err := config.EnsureDirs(); err != nil {
				return err
			}
			bin, err := install.Binary(binaryPath())
			if err != nil {
				return err
			}
			fmt.Println("binary:", bin)
			installedBinary = bin
			if !noService {
				notes, err := install.Service(cmd.Context(), bin)
				if err != nil {
					fmt.Fprintln(os.Stderr, "service:", err)
					fmt.Fprintln(os.Stderr, "You can still run `porthole serve` by hand.")
				}
				for _, n := range notes {
					fmt.Println("service:", n)
				}
				waitForDaemon(cmd.Context(), 5*time.Second)
			}
			fmt.Println()
			if err := doctor(cmd.Context()); err != nil {
				return err
			}
			fmt.Println()
			switch {
			case withHooks:
				if err := runInstallHooks(cmd.Context()); err != nil {
					fmt.Fprintln(os.Stderr, "hooks:", err)
				}
				refreshStatusLines(bin)
			case noHooks:
				// The agents' configuration is left exactly as it is.
			default:
				if !refreshHooks(bin) {
					fmt.Println("hooks: not installed. Porthole works without them; `porthole install-hooks` adds them later.")
				}
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			fmt.Println()
			fmt.Println("Next:")
			if len(cfg.Workspaces) == 0 && len(cfg.Repos) == 0 {
				fmt.Println("  cd <your repository> && porthole add     # offer it in the app (repeat per repo, or --workspace for a parent folder)")
			}
			fmt.Println("  porthole pair                             # scan the QR code with the app")
			fmt.Println("  porthole status                           # check the daemon")
			return nil
		},
	}
	c.Flags().BoolVar(&noService, "no-service", false, "do not register a user service")
	c.Flags().BoolVar(&withHooks, "hooks", false, "also install the agent CLI hooks (optional; see `porthole install-hooks`)")
	c.Flags().BoolVar(&noHooks, "no-hooks", false, "do not refresh hooks that are already installed")
	c.MarkFlagsMutuallyExclusive("hooks", "no-hooks")
	return c
}

// runInstallHooks runs install-hooks with its defaults. The empty argument
// list is deliberate: given none, the command would read this process's own
// arguments, and fail on install's flags.
func runInstallHooks(ctx context.Context) error {
	hooks := installHooksCmd()
	hooks.SetArgs([]string{})
	return hooks.ExecuteContext(ctx)
}

// waitForDaemon gives a freshly started service time to bind its addresses so
// the checks that follow describe the running state, not the start-up gap.
func waitForDaemon(ctx context.Context, max time.Duration) {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		var st server.Status
		if err := server.NewLocalClient().Call(ctx, "GET", "/status", nil, &st, time.Second); err == nil && len(st.Bound) > 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}
