# Configuration

The daemon reads `~/.config/porthole/config.toml`, or the file given with
`--config`. The file is optional. With no file the daemon listens on every
private address on port 7433, watches the default profiles of Claude Code,
Codex, Antigravity CLI and Copilot CLI, and offers the repositories it has seen sessions in.
`porthole config` prints the effective values and the paths in use.

Two files sit next to each other:

| File | Who writes it | Holds |
|---|---|---|
| `config.toml` | you | everything below; the CLI does not edit it |
| `repos.toml` | `porthole add` and `porthole remove` | `repos` and `workspaces` lists, merged with the ones in `config.toml` |

## Example

The full example ships as `daemon/packaging/config.example.toml`:

```toml
# ~/.config/porthole/config.toml
name = "desktop"            # shown in the app
listen = ["auto"]           # every loopback/private/VPN address; or explicit IPs
port = 7433
workspaces = ["~/Programming"]   # parent dirs scanned two levels deep for git repos
repos = []                  # single repos to offer; `porthole add` writes them to repos.toml instead
                            # (directories you have already run an agent in appear automatically)
profiles = []               # extra agent home dirs to watch (CLAUDE_CONFIG_DIR, CODEX_HOME, COPILOT_HOME)

[claude]
enabled = true
binary = "claude"
# models = ["fable", "opus[1m]"]   # replaces the models the app offers for a new session

[codex]
enabled = true
binary = "codex"

[antigravity]
enabled = true
binary = "agy"

[copilot]
enabled = true
binary = "copilot"

[tmux]
binary = "tmux"
session_prefix = "ph"       # spawned sessions are named ph-<provider>-<id>

[crabitty]
enabled = true              # used when Crabitty is installed
binary = "crabitty"

[terminal]
default = ""                # "" = Crabitty when installed, else tmux; or "tmux" / "crabitty"

[hooks]
permission_timeout_s = 60   # how long a permission prompt waits for a phone that is watching
permission_timeout_detached_s = 300  # ... when no terminal is attached and the phone must answer

[files]
roots = ["~", "/tmp"]       # folders whose files the phone can open by path (hidden folders are never served)
max_upload_mb = 250         # largest file the phone can send

[accounts]
live = true                 # ask each agent's own CLI for current usage when the account page is opened
live_ttl_s = 300            # how long an answer is kept, in seconds

[cswap]
enabled = true              # auto-off when cswap is not on PATH
poll_interval_s = 150       # cache reads; cswap owns the real network cadence

[push]
relay_url = ""              # empty = push off. The relay the app uses, without its credential
                            # (e.g. https://relay.zerkersec.io or your own Worker).
```

## Keys

### Top level

| Key | Default | Meaning |
|---|---|---|
| `name` | the hostname | The machine name the app shows. |
| `listen` | `["auto"]` | `auto` binds every loopback, link-local IPv4, RFC1918, CGNAT (`100.64.0.0/10`), IPv6 ULA and VPN-interface address (`tailscale*`, `wg*`, `utun*`, `tun*`, `nebula*`, `zt*`), and skips container and bridge interfaces (`docker*`, `br-*`, `veth*`, `virbr*`, `lxc*`, `cni*`, `flannel*`, `podman*`). Give explicit IP addresses to bind only those. A public address is refused unless `serve` runs with `--allow-public-bind-i-understand`; see [Security](../reference/security.md). |
| `port` | `7433` | TCP port for the app. Open it in the host firewall on the interface the phone uses. |
| `workspaces` | none | Parent directories scanned two levels deep for git repositories, offered in **New session**. `~` and environment variables are expanded. `porthole add --workspace` records the same thing in `repos.toml`. |
| `repos` | none | Individual repositories offered in **New session** without scanning. `porthole add` records them in `repos.toml`; this key is for listing them by hand. A folder listed here is offered whether or not it is a git repository, so this is also where a working folder that is not one goes (`porthole add --folder` records one the same way). |
| `profiles` | none | Extra agent home directories to watch for transcripts (a `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, Antigravity home or `COPILOT_HOME`), on top of `~/.claude`, `~/.codex`, `~/.gemini`, `~/.copilot` and anything a running process is using. OpenCode's data folders go under [`[opencode] profiles`](#opencode). |

### `[claude]`, `[codex]`, `[antigravity]` and `[copilot]`

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Turn the integration off. |
| `binary` | `claude` / `codex` / `agy` / `copilot` | Name or path of the CLI used to start new sessions. |
| `models` | not set | The models the app offers under **New session** for this agent, each as the CLI's own model flag takes it (`["fable", "opus[1m]"]`). When set it replaces the list Porthole works out for itself; see [Model and effort](sessions.md#model-and-effort). |

### `[opencode]`

`enabled`, `binary` (default `opencode`) and `models` as above; a model is
named `service/model`. Two more keys are for OpenCode run from a wrapper of
your own, a sandbox for instance:

| Key | Default | Meaning |
|---|---|---|
| `launch` | not set | The command that starts a session from the app, as a list, in place of `binary`. The daemon adds OpenCode's own arguments after it (`-s <session>`, `--prompt=…`), so the wrapper has to pass its arguments on. It has to be a program: a shell function needs a small script around it. Nothing the app sends is placed before it. |
| `profiles` | not set | More data folders to read sessions from, beside `~/.local/share/opencode`: where a wrapper keeps OpenCode's `opencode.db`. The first one is the folder `launch` uses, and a session can only be resumed from the app when it is kept there (or, without `launch`, in the default folder). |

```toml
[opencode]
launch = ["/home/me/bin/opencode-sandboxed"]
profiles = ["~/.local/share/opencode-sandbox/share"]
```

A running session whose data folder is not listed is not shown, and nothing
is asked of its server. See [OpenCode](sessions.md#opencode).

### `[[agent]]`: your own agents

An agent of your own is one of the built-in agents' CLIs run from another
home directory, shown and counted under its own name. The usual case is
Claude Code pointed at a model server of yours: a launcher sets
`CLAUDE_CONFIG_DIR` to a second home and the server's address and key, then
starts `claude`. Without an `[[agent]]` table such a session shows as plain
Claude; with one it has its own label and colour in the app, its own history,
its own entry under **New session** and its own token counts under
**Accounts & usage**.

```toml
[[agent]]
id     = "local"                   # in session keys and on the command line
label  = "Local model"             # what the app shows
base   = "claude"                  # the built-in agent whose CLI this is
home   = "~/.claude-local"         # that CLI's home directory for this agent
launch = ["fish", "-c", "claude-local $argv", "--"]   # how to start one
models = ["qwen3-coder"]           # offered under New session
color  = "#7AA2F7"
price_in  = 0.20                   # per million tokens, for an estimated cost
price_out = 0.60
```

Repeat the table for each agent.

| Key | Default | Meaning |
|---|---|---|
| `id` | required | 2 to 24 lower-case letters and digits, starting with a letter. Not the name of a built-in agent. |
| `label` | the id | The name the app shows. |
| `base` | required | The built-in agent whose CLI this is. Only `claude` can be a base for now. |
| `home` | required | The CLI's home directory for this agent: what the launcher sets `CLAUDE_CONFIG_DIR` to. A session belongs to the agent when its files are kept under this home. |
| `launch` | not set | The command that starts a session, as a list. The daemon adds the CLI's own flags after it (`--resume`, `--permission-mode`, `--model`, `--effort`, the prompt), so the launcher has to pass its arguments on to the CLI. Without `launch` the daemon runs the base's `binary` with the home set and nothing else, which is enough when the home's own `settings.json` does the rest. |
| `models` | not set | The models offered under **New session**. Without it the app offers the models this agent's sessions have run on. |
| `modes` | from the home's settings | The permission modes offered for this agent, in the CLI's own names (`manual`, `plan`, `acceptEdits`, `auto`), the one a session starts in first. Without it the daemon reads the home's `settings.json`; see [Permission mode](sessions.md#permission-mode). |
| `color` | the base's colour | The agent's colour in the app, as `#RRGGBB`. |
| `enabled` | `true` | `false` stops the daemon from watching the home at all. |
| `price_in`, `price_out` | not set | Price per million input and output tokens. With either set, **Accounts & usage** shows an estimated cost beside the token counts. |
| `price_cache_read`, `price_cache_write` | `price_in` | Price per million cached tokens read and written. |

The launcher is yours and is trusted like `binary`: the daemon runs it as
written. Nothing sent from a phone is put before it or changes it; a phone
only supplies the values of the flags after it, and those are checked as
they are for the built-in agents. Keys stay in the launcher: the daemon
never reads them.

How a launcher receives the flags depends on what it is:

```toml
launch = ["fish", "-c", "claude-local $argv", "--"]   # a fish function; the "--" is required
launch = ["bash", "-c", 'my-launcher "$@"', "launch"]  # through bash; "launch" fills $0
launch = ["/home/me/bin/claude-local"]                 # a script that ends in: exec claude "$@"
```

Two things to check in the launcher itself. If it passes its own `--model`
before the arguments it is given, a model picked in the app arrives as a
second `--model`; let the launcher's be a default that an argument replaces.
And it runs in the environment of the terminal the daemon starts, which is
not always that of your login shell.

A home whose `projects` directory is a link into another agent's home
cannot be an agent of its own: the sessions are kept in one place and
nothing tells them apart. `porthole doctor` lists each agent, where it keeps
its sessions, whether its launcher was found, and any agent that was left
out with the reason. [Hooks](sessions.md#hooks-optional) and the
[status line](sessions.md#accounts-and-usage) are installed into an agent's
home with `--agent <id>`.

### `[tmux]`

| Key | Default | Meaning |
|---|---|---|
| `binary` | `tmux` | Name or path of tmux. |
| `session_prefix` | `ph` | Sessions started from the app are named `<prefix>-<provider>-<id>`, in tmux and in Crabitty. A session with such a name is one the daemon may close ten minutes after its agent exits. |

### `[crabitty]`

Crabitty is in pre-release and built from [its source](https://github.com/ZerkerEOD/crabitty); without it these keys do nothing.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Drive Crabitty when it is installed. `false` leaves it alone: agents in Crabitty windows are then read-only. |
| `binary` | `crabitty` | Name or path of the `crabitty` command. The daemon runs only this command; it never talks to Crabitty's service directly. |

### `[terminal]`

| Key | Default | Meaning |
|---|---|---|
| `default` | not set | The terminal a session started from the app runs in when the app names none: `"tmux"` or `"crabitty"`. Not set, it is Crabitty when installed and new enough, else tmux. `porthole doctor` prints which. |

### `[hooks]`

These apply only where the optional [hooks](sessions.md#hooks-optional) are
installed. Without them no prompt is held: the terminal draws it at once and
the daemon reads it from there.

| Key | Default | Meaning |
|---|---|---|
| `permission_timeout_s` | `60` | How long a Claude Code or Copilot CLI permission prompt waits for a phone that has the session open before the terminal prompt takes over. |
| `permission_timeout_detached_s` | `300` | The wait when no phone is watching, the session was opened from a phone, and no terminal is attached to its terminal session (no tmux client, no Crabitty window), so a push notification can be answered. With a terminal attached the prompt goes straight to the terminal; the phone can still answer it from the screen. |

### `[files]`

| Key | Default | Meaning |
|---|---|---|
| `roots` | `["~", "/tmp"]` | Folders whose files a paired phone can open by path from any session, when an agent names a file it wrote. Only pictures, video, audio, PDF and text files are served, never anything in a hidden folder, and under a folder outside your home directory only files you own. A session's own folder, its scratch space and the uploads are served whatever this says. Set `roots = []` to serve nothing else. See [what a phone can read](../reference/security.md#what-a-phone-can-read). |
| `max_upload_mb` | `250` | The largest file the phone can send as an attachment, in megabytes. |

### `[accounts]`

| Key | Default | Meaning |
|---|---|---|
| `live` | `true` | When someone opens **Accounts & usage**, ask each agent's own CLI for the account's current usage: `codex app-server` for Codex, `gh api /copilot_internal/user` for Copilot, and Antigravity's `/usage` view in a terminal session of the daemon's own. `false` shows only what the tools left in their files. See [Accounts and usage](sessions.md#accounts-and-usage). |
| `live_ttl_s` | `300` | How long an answer is kept before the tool is asked again, in seconds (at least 30). Antigravity's is kept for at least fifteen minutes whatever this says. |

### `[cswap]`

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Read account and quota information from [claude-swap](https://github.com/ZerkerEOD/claude-swap). Off when `cswap` is not on `PATH`; the app then shows the one login Claude Code has, see [Accounts and usage](sessions.md#accounts-and-usage). |
| `binary` | `cswap` | Name or path of the cswap binary. |
| `poll_interval_s` | `150` | How often the daemon re-reads cswap's cached account list. cswap itself decides when to contact the network. |

### `[push]`

| Key | Default | Meaning |
|---|---|---|
| `relay_url` | empty | Base URL of the push relay, without the credential that sits in the app's relay URL: `https://relay.zerkersec.io` for the hosted relay, or your own Worker's URL. Empty means push is off and the daemon refuses push registrations from the app. See [Push notifications](push.md). |

## Reloading

The daemon reloads `repos.toml` and the `workspaces` list when `porthole add`
or `porthole remove` asks it to, or on `SIGHUP`:

```sh
systemctl --user kill -s HUP porthole      # Linux
kill -HUP "$(pgrep -u "$USER" -f 'porthole serve')"
```

Every other key (`port`, `listen`, `profiles`, the provider, `[[agent]]`,
hook, cswap and push sections) needs a restart:

```sh
systemctl --user restart porthole                                              # Linux
launchctl kickstart -k "gui/$(id -u)/io.zerkersec.porthole.daemon"            # macOS
```

## Paths

| What | Where | Override |
|---|---|---|
| Configuration | `~/.config/porthole/` (`config.toml`, `repos.toml`) | `XDG_CONFIG_HOME`, `--config` |
| State: TLS key and certificate, paired devices (`devices.json`), transcript cursors | `~/.local/state/porthole/` (mode 0700) | `XDG_STATE_HOME` |
| Control socket for the CLI and hooks | `$XDG_RUNTIME_DIR/porthole/porthole.sock`, or `<state>/run/` where there is no runtime dir (macOS) | `XDG_RUNTIME_DIR` |
| Service unit | `~/.config/systemd/user/porthole.service` (Linux), `~/Library/LaunchAgents/io.zerkersec.porthole.daemon.plist` (macOS) | |

Deleting the state directory makes the daemon generate a new certificate and
forget every paired phone. You then pair again.
