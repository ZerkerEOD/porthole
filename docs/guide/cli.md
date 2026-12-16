# CLI reference

`porthole` is one binary: the daemon (`porthole serve`) and the commands that
talk to it over a local socket. Run them as the user who owns the sessions,
never as root.

Global flags, accepted by every command:

| Flag | Meaning |
|---|---|
| `--config <file>` | configuration file (default `~/.config/porthole/config.toml`) |
| `--log-level <level>` | `debug`, `info`, `warn` or `error` (default `info`) |
| `--version` | print the version |

## Setup

### `install`

```
porthole install [--no-service] [--hooks | --no-hooks]
```

Puts the running binary in `~/.local/bin/porthole` if it is not already there,
sets up a user service that starts the daemon at login and runs the `doctor`
checks, then prints what to do next. It does not change the configuration of
the agent CLIs unless you pass `--hooks`; see
[Hooks (optional)](../getting-started/install.md#hooks-optional).

- Linux: writes `~/.config/systemd/user/porthole.service`, runs
  `systemctl --user daemon-reload` and `systemctl --user enable --now
  porthole`, and tries `loginctl enable-linger` so the daemon runs while you
  are logged out (prints the `sudo` command if that fails).
- macOS: writes `~/Library/LaunchAgents/io.zerkersec.porthole.daemon.plist` and loads it.

| Flag | Meaning |
|---|---|
| `--no-service` | do not create or start a service |
| `--hooks` | also run [`install-hooks`](#install-hooks) |
| `--no-hooks` | leave hooks that are already installed exactly as they are |

Without either flag, an agent that already has Porthole's hooks gets them
pointed at the installed binary, so an upgrade keeps them working. An agent
without them is not touched.

### `doctor`

```
porthole doctor
```

Prints the config file in use, the workspaces, where `tmux`, `crabitty` (or
why it is not used), the terminal new sessions start in, each agent CLI
(`claude`, `codex`, `agy`, `copilot`, `opencode`, and for OpenCode the
launcher when one is configured) and `cswap` were found, each
[agent of your own](config.md#agent-your-own-agents) with its home and
whether its launcher was found (or why it was left out), each agent profile the
daemon will watch and whether the optional hooks are installed in it (and, if
they are, whether the binary they run is still there), for an OpenCode data
folder whether its database is one this version reads, and whether the daemon is
running and on which addresses, with the interface and kind (loopback, lan,
vpn) of each. Checks for an active host firewall (ufw, firewalld, nftables,
iptables, or the macOS application firewall) and prints the command that
opens the daemon's port in it.

### `install-hooks`

```
porthole install-hooks [--<agent>-home <dir>] [--no-<agent>] [--agent <id>]
```

Hooks are optional: Porthole works without them, and
[Sessions](sessions.md#hooks-optional) lists what they add and what they
cost.

Adds the Porthole hooks to Claude Code's `settings.json`, sets Codex's
`notify` handler, adds a `porthole` entry to Antigravity's
`config/hooks.json`, and writes `hooks/porthole.json` for Copilot CLI.
`<agent>` is `claude`, `codex`, `antigravity` or `copilot`. The hooks run the
binary the command is run from (after `porthole install`, the copy in
`~/.local/bin`). Running it again changes nothing, unless the hooks name a
binary at another path: they are then pointed at this one. Hooks take effect
for new sessions; running sessions keep their old hook set.

| Flag | Meaning |
|---|---|
| `--claude-home <dir>` | `CLAUDE_CONFIG_DIR` to install into (default `~/.claude`). `--profile` is the older name of this flag. |
| `--codex-home <dir>` | `CODEX_HOME` to install into (default `~/.codex`) |
| `--antigravity-home <dir>` | Antigravity home to install into (default `~/.gemini`) |
| `--copilot-home <dir>` | `COPILOT_HOME` to install into (default `~/.copilot`) |
| `--no-claude` | skip Claude Code |
| `--no-codex` | skip Codex |
| `--no-antigravity` | skip Antigravity CLI |
| `--no-copilot` | skip Copilot CLI |
| `--agent <id>` | install into the home of this [agent of your own](config.md#agent-your-own-agents) and nowhere else; repeat it for several |

A run without `--agent` is about the built-in agents only: an agent of your
own has a home of its own, and gets hooks when you name it.

Each agent is handled on its own: a problem with one is reported and the
others are still installed. An agent that is not on this machine (its command
is not on `PATH` and its home holds no sessions) is skipped, so no
configuration is created for a CLI you do not use; naming its home with
`--<agent>-home` installs anyway. Codex has a single `notify` setting. If yours
already runs another program, Porthole leaves it alone and prints the line
to merge by hand.

### `uninstall-hooks`

```
porthole uninstall-hooks [--<agent>-home <dir>] [--agent <id>]
```

With `--agent`, removes the hooks from that agent's home and from nowhere
else. Without it:

Removes the hooks from Claude Code's settings, the `notify` line Porthole
added to Codex's `config.toml`, the `porthole` entry from Antigravity's
`hooks.json`, and Copilot's `hooks/porthole.json`. Everything else is kept,
including a `notify` line that runs another program and hook files of your
own. An Antigravity `hooks.json` that held nothing else is deleted.

Remove the hooks before you delete the `porthole` binary. Copilot's hook line
falls back to "no answer" when the binary is gone, so its prompts keep
working, but the hooks then run for nothing on every turn.
`porthole doctor` reports hooks whose binary is not there.

### `install-statusline`

```
porthole install-statusline [--claude-home <dir>] [--agent <id>]
```

Optional. Makes `porthole statusline` Claude Code's status line command, so
that the five-hour and weekly allowances Claude Code reports to its status
line reach the daemon and the app's **Accounts & usage** page; see
[Accounts and usage](sessions.md#accounts-and-usage). It changes one key,
`statusLine`, in the home's `settings.json`.

A status line you already have is kept: Porthole's command runs it and shows
what it prints. Without one, the line shows the model, the folder and the two
figures. The figures appear after the first reply of a session started after
the install, and only for a login to a plan. With claude-swap installed this
is not needed.

| Flag | Meaning |
|---|---|
| `--claude-home <dir>` | `CLAUDE_CONFIG_DIR` to install into (default `~/.claude`) |
| `--agent <id>` | install into the home of this [agent of your own](config.md#agent-your-own-agents) and nowhere else; repeat it for several |

Running it again changes nothing, unless the command names a binary at
another path: it is then pointed at this one. `porthole install` does the
same for a home that already has it.

### `uninstall-statusline`

```
porthole uninstall-statusline [--claude-home <dir>] [--agent <id>]
```

Puts back the status line that was there before, or none when there was
none. A status line that is not Porthole's is left as it is.

### `config`

```
porthole config
```

Prints the configuration directory, state directory, socket path and the
effective configuration as JSON.

## Running

### `serve`

```
porthole serve [--allow-public-bind-i-understand]
```

Runs the daemon in the foreground; the service runs this command. It refuses
to start as root and refuses to bind a public address.

| Flag | Meaning |
|---|---|
| `--allow-public-bind-i-understand` | bind and accept connections on public addresses; see [Security](../reference/security.md) |

### `status`

```
porthole status
```

Prints the version, machine name, pid, uptime, session and device counts,
whether a terminal the daemon can drive and cswap were detected, each
[agent of your own](config.md#agent-your-own-agents) with its home, whether
it is in use and how many sessions it has, the bound addresses with the interface
and kind (loopback, lan, vpn) of each, the last ten connection attempts
from phones (time, source address, path, result and device), and the last
ten commands run from a phone with **Run in a window** (id, session, state,
exit code and start time).

### `sessions`

```
porthole sessions [--json]
```

Lists the sessions the daemon knows about: provider, status, the terminal session
when controllable, repository, title, last update and id. `--json` prints the
raw records.

## Phones

### `pair`

```
porthole pair [--label <text>] [--json]
```

Asks the running daemon for a one-time pairing code and prints it as a QR
(`porthole://pair?d=…`) plus the manual values: hosts, port, code and
certificate fingerprint. The code is single use and expires after two minutes.
See [Pair a phone](../getting-started/pairing.md).

| Flag | Meaning |
|---|---|
| `--label <text>` | optional label for this pairing |
| `--json` | print the pairing payload as JSON instead of a QR |

### `devices`

```
porthole devices
porthole devices revoke <id>
```

Lists paired phones (id, name, paired date, last seen). `revoke` deletes one
and closes its connections within a second.

## Repositories

### `add`

```
porthole add [dir] [--workspace] [--folder] [--yes|-y]
```

Records a repository so the app can start sessions in it. With no argument it
uses the current directory. It finds the git top level, shows it, asks to
confirm, and writes it to `~/.config/porthole/repos.toml`. A running daemon is
told to reload at once; otherwise the change applies at the next start.

| Flag | Meaning |
|---|---|
| `--workspace` | record the directory as a workspace (a parent folder scanned two levels deep for git repositories) instead of a single repository |
| `--folder` | record the directory itself, whether or not it is a git repository: for a working folder you start sessions in that is not one |
| `--yes`, `-y` | do not ask for confirmation |


### `remove`

```
porthole remove [dir]
```

Removes a repository or workspace recorded by `add` (current directory when
omitted). Entries written by hand in `config.toml` are edited there.

### `repos`

```
porthole repos
```

Lists what the app will offer: configured repositories, repositories found
under workspaces, and recent directories.

## Sessions

### `wrap`

```
porthole wrap <claude|codex|antigravity|copilot|opencode|agent id> [args...]
```

Starts the CLI inside a tmux session in the current directory, so the app can
control it, and attaches your terminal. Extra arguments are passed to the CLI.
With the id of an [agent of your own](config.md#agent-your-own-agents) it
runs that agent's launcher, and for `opencode` the one under
[`[opencode] launch`](config.md#opencode) when there is one.
Inside tmux already, it opens a new window instead of nesting. In a Crabitty
window, where the CLI is controllable as it is, it starts the CLI in place
and tmux is not needed.

## Internal commands

The hooks call `porthole hook` and `porthole codex-notify`, and Claude Code
calls `porthole statusline` when the status line is installed. All three are
hidden and exit without an error when the daemon is down, so the CLIs keep
working. `porthole client` is a hidden developer tool: a pinned-TLS WebSocket
client for exercising the protocol from the command line.
