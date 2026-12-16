# Porthole

Follow and control Claude Code, Codex, Antigravity CLI, GitHub Copilot CLI
and OpenCode sessions from a phone. A daemon on the machine where the agents
run reads their session files and drives their terminal sessions (tmux, or
Crabitty);
the app connects to it
over your LAN or VPN.

Documentation: <https://zerkersec.io/porthole/docs/>

From the phone you can:

- read the conversation as it happens, including tool calls, thinking and
  the subagents a session has started;
- type prompts and slash commands, or open the live terminal;
- answer permission prompts and plan approvals, and switch the permission
  mode (manual, accept edits, plan, auto);
- run a command Claude suggested, either inside the session with Claude
  Code's `!` prefix or in a separate terminal window, and have the output land in
  the conversation;
- send a photo for Claude to look at, and see the images Claude looked at or
  produced;
- start a new session in a repository, and see which account is working,
  how much quota is left and how many tokens each agent used;
- run Claude Code against a model server of your own as an agent with its
  own name, history and token counts.

<p align="center">
  <img src="docs/assets/screens/home.png" width="200" alt="Home: sessions from two machines, the ones that need you first">
  <img src="docs/assets/screens/chat.png" width="200" alt="A session's conversation with tool calls">
  <img src="docs/assets/screens/permission.png" width="200" alt="A permission prompt answered from the phone">
  <img src="docs/assets/screens/terminals.png" width="200" alt="Terminals: every tmux and Crabitty session on the machine">
</p>

Screens from the app's built-in demo; more are in the
[app guide](https://zerkersec.io/porthole/docs/latest/getting-started/app/).

## Install

On the computer that runs the agents (Linux, macOS, or Windows through
WSL2):

```sh
curl -fsSL https://raw.githubusercontent.com/ZerkerEOD/porthole/main/scripts/install.sh | sh
```

The script fetches the latest release for your platform, verifies the
checksum and runs `porthole install`, which copies the binary to
`~/.local/bin`, sets up a user service (systemd or launchd) and checks the
environment. It leaves your agent CLIs' configuration alone; their hooks are
an optional extra (`porthole install --hooks`, or `porthole install-hooks`
later) that makes notifications faster and lets a permission request be
answered from the phone for any session.
To build from source instead, run `go build -o ~/.local/bin/porthole ./cmd/porthole`
in `daemon/`, then `porthole install`.

Then:

```sh
cd ~/code/my-project && porthole add   # optional; pairing works without it
porthole pair                          # scan the QR with the app
```

## App

`app/` is a Flutter project for Android and iOS, with a Linux desktop target
for development. It is on the
[App Store](https://apps.apple.com/app/id6837403745); Android is in closed
testing. Beta links are in the
[docs](https://zerkersec.io/porthole/docs/latest/getting-started/app/). To build
it with your own Firebase project and relay, see
[Build the app yourself](https://zerkersec.io/porthole/docs/latest/self-host/app/).

Notifications while the app is closed go through a push relay. Paste a relay
URL into Settings → Push relay. Run your own
([docs](https://zerkersec.io/porthole/docs/latest/self-host/relay/)) or use the
hosted one, available to supporters at
[zerkersec.io/supporter](https://zerkersec.io/supporter).

## Security

The daemon binds only loopback, private and VPN addresses. Connections use
TLS 1.3 with the certificate pinned by the app at pairing. Each phone holds a
device token that the daemon stores hashed. Pairing codes are single use.
Input reaches the terminal as literal keystrokes. Details:
[security](https://zerkersec.io/porthole/docs/latest/reference/security/).

## License

AGPL-3.0 (see `LICENSE`) with a store-distribution exception for the
copyright holder's own builds (`LICENSE-EXCEPTION.md`). Contributions are
accepted under `CLA.md`. The Porthole name and icon are governed by
`TRADEMARKS.md`.
