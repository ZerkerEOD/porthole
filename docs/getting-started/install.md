# Install the daemon

The daemon runs on the computer where your agent CLIs run, as your own
user. It needs:

- Linux, macOS, or [Windows through WSL2](windows.md).
- `tmux`, for sessions you want to control from the phone. (Crabitty, a
  terminal by Porthole's author, does the same without tmux, but is not
  publicly available yet.)
- At least one agent CLI on your `PATH`: `claude`, `codex`, `agy` (Antigravity CLI), `copilot` or `opencode` (version 2).
- A private address the phone can reach: the same Wi-Fi, or a VPN such as
  WireGuard, Tailscale or NetBird. The daemon never listens on a public address.

## One-line installer

```sh
curl -fsSL https://raw.githubusercontent.com/ZerkerEOD/porthole/main/scripts/install.sh | sh
```

The script downloads the latest [GitHub release](https://github.com/ZerkerEOD/porthole/releases)
for your OS and architecture, verifies the checksum, and runs `porthole install`.

To build from source instead, with Go 1.27:

```sh
cd daemon
go build -o ~/.local/bin/porthole ./cmd/porthole
porthole install
```

## What `porthole install` does

1. Copies the running binary to `~/.local/bin/porthole` if it is not already there.
2. Sets up a user service so the daemon starts at login and restarts if it crashes.
   Sessions started from the app run in tmux or Crabitty outside the service, so
   restarting or upgrading the daemon leaves them running:
    - Linux: writes `~/.config/systemd/user/porthole.service`, runs
      `systemctl --user daemon-reload` and `systemctl --user enable --now porthole`,
      then tries `loginctl enable-linger` so the service also runs while you are
      logged out. If linger needs root it prints the `sudo` command to run.
    - macOS: writes `~/Library/LaunchAgents/io.zerkersec.porthole.daemon.plist`
      and loads it.
3. Runs the same checks as [`porthole doctor`](../guide/cli.md#doctor): the terminals, the CLIs, the
   profiles it will watch, and whether the daemon answers.
4. Prints the next steps: `porthole add` inside a repository, then `porthole pair`.

`porthole install --no-service` skips step 2 (run `porthole serve` yourself, or use the unit
files under `daemon/packaging/`).

It does not change the configuration of your agent CLIs. Their hooks are
optional; see the next section.

## Hooks (optional)

Porthole reads each session's status, its prompts and the end of each turn
itself, every three seconds, so nothing has to be installed in Claude Code,
Codex, Antigravity CLI or Copilot CLI. Each of them can also be told to
report its events to Porthole as they happen. Those are the hooks. OpenCode
has none: Porthole asks OpenCode's own local server instead, and nothing is
installed in it either.

**With hooks you gain:**

- Notifications and status changes within a second, not about five seconds
  later.
- A permission request from Claude Code or Copilot CLI that is held for the
  phone and answered there, also for a session Porthole cannot type into,
  with the tool's whole input on the card.
- A Claude Code question with several parts shown on one card, and the note
  that auto mode blocked an action.

**With hooks you accept:**

- Porthole's entries in the agents' own configuration files.
- A `porthole` process started on every event of every session of that
  agent.
- Hooks that stop reporting, without an error, if the `porthole` binary is
  moved or deleted. `porthole doctor` reports that.
- A Claude Code or Copilot CLI permission prompt that reaches the terminal
  only after the phone has had its time to answer.

The full comparison is in
[Sessions](../guide/sessions.md#hooks-optional).

Install with hooks:

```sh
porthole install --hooks
```

With the one-line installer, set `PORTHOLE_HOOKS=1`:

```sh
curl -fsSL https://raw.githubusercontent.com/ZerkerEOD/porthole/main/scripts/install.sh | PORTHOLE_HOOKS=1 sh
```

Add them later, to an install that has none:

```sh
porthole install-hooks
```

Remove them again:

```sh
porthole uninstall-hooks
```

Hooks apply to sessions started after they were installed, and stop for
sessions started after they were removed. An agent that is not on the machine
is skipped. [`install-hooks`](../guide/cli.md#install-hooks) has the flags for
one agent or another home directory.

## Upgrading

Run the one-line installer again. It downloads the newest release, replaces
`~/.local/bin/porthole` and restarts the service. If you installed the hooks,
it points them at the new binary; it never adds hooks you did not ask for.
That also repairs the hooks of an install made with release 0.1.0 or 0.2.0,
whose one-line installer left them pointing at a file that no longer exists.
Sessions keep running through the restart, with one exception: the service installed by
version 0.1.0 stopped the sessions it had started when it was restarted, so the
upgrade from 0.1.0 ends sessions you started from the app (not ones you started in
a terminal). Finish or detach those first. Every later upgrade leaves them alone.

The app and the daemon move together. The app needs daemon 0.2.0 or newer,
and daemon 0.3.0 for agents other than Claude Code and Codex, the model and
effort choices, files and attachments, the accounts page, and (from app 1.1)
closing sessions and the Terminals screen. OpenCode, agents of your own,
token counts and Claude Code's login without claude-swap need daemon 0.4.0
and app 1.4. With Claude Code 2.1.358 or newer on the machine, approvals
reach the app as cards only from daemon 0.4.1 on.
`porthole status` prints the version you are running, and the
[changelog](../reference/changelog.md) lists what each release added.

## Check it

```sh
porthole status
```

prints the version, the addresses the daemon is listening on, and how many
sessions and devices it knows about. `porthole doctor` goes through the
environment in more detail.

## Firewall

The app connects to TCP port **7433** (change it with `port` in
[config.toml](../guide/config.md)). If the computer runs a host firewall,
allow that port on the VPN or LAN interface the phone will use.

## Next

- [Tell the daemon about your repositories](../guide/sessions.md#choosing-where-sessions-start) with `porthole add`. Directories you have already run an agent in are offered without it.
- [Pair a phone](pairing.md).
