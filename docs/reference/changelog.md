# Changelog

Releases of the daemon are on [GitHub](https://github.com/ZerkerEOD/porthole/releases).
The app ships through the App Store and Google Play; its version is shown in
Settings, About.

## App 1.3

Sent to App Review on 2026-12-13. On the App Store it follows 1.1 and has
everything listed under App 1.2 below as well; 1.2 was on TestFlight only.

- **A setup guide on the first screen.** Until a machine is paired, the app
  explains that it is one half of Porthole and walks through the three
  steps: install the daemon on your computer, put the two on one private
  network, pair. The address to open on the computer can be sent there
  through the share sheet or copied. Pairing and the demo stay in reach at
  the bottom of the screen, and the guide is in Settings as **Set up a
  computer**. See [First launch](../getting-started/app.md#first-launch).

## 0.3.1 (2026-12-13)

Works with every app version. App 1.2 went to TestFlight on the same day;
on the App Store its changes arrive with 1.3, above.

Daemon:

- **A busy minute no longer stops push.** When the relay answered a push with
  "too many" (429), the daemon dropped the phone's grant, and no push arrived
  until the app had connected again. It now drops only that push.
- A session title longer than 80 bytes is cut between characters. It could be
  cut inside one, which showed as a broken character at the end.

App 1.2:

- **A push on iOS says which session needs you.** With the app closed, iOS
  showed the relay's fixed text, "A session needs your attention". The app
  now opens the push on the phone and shows the session, the machine and
  what it needs, as Android already did. Tapping it opens that session.
- **Show session names in notifications**, a new switch in Settings, on by
  default. Off, a notification says only that a session needs you. See
  [What a notification says](../guide/push.md#what-a-notification-says).
- **Screens load by themselves after a reconnect.** A session opened from a
  notification while the app was still reconnecting showed "Bad state:
  disconnected" with a Retry button. It now waits and loads the transcript
  once the machine is connected, and so do an agent's transcript and the
  Terminals list.
- Settings shows the app's version.

## 0.3.0 (2026-12-05)

Works with app 1.0 and 1.1; both have been on the App Store, and 1.1 is the
current version. Closing sessions and the Terminals screen need app 1.1;
everything else below is in 1.0 as well.

If you installed 0.1.0 or 0.2.0 with the one-line installer, upgrade: those
releases wrote the agents' hooks with the path of a temporary file, so the
hooks never reported and notifications for finished turns did not arrive.
Running the installer again repairs hooks that are already installed. A new
install no longer adds hooks at all; see "Hooks are optional" below.

More agents:

- **Antigravity CLI and GitHub Copilot CLI**, beside Claude Code and Codex:
  their sessions, chats, permission prompts, modes and usage. See
  [what each agent supports](../guide/sessions.md#what-each-agent-supports).

What you can do from the phone that you could not before:

- **Choose the model and the reasoning effort** when you start a session, and
  change them in a running Claude Code session.
- **Open files an agent names by path**: pictures, video, audio, PDFs and
  text, from the session's folder or from the folders in `[files] roots`.
- **Attach any file**, up to 250 MB, to a message or to a new session.
- **Accounts and usage for every agent**, with current figures asked from
  each agent's own CLI when you open the page, and a note of how old they
  are. `[accounts] live = false` turns the asking off.
- **Close from the phone.** A controllable session's menu has **Close…**: end
  the agent and close its pane, its window or tab, or its whole terminal
  session. The confirmation says what each choice takes.
- **Terminals.** A new screen per machine lists every tmux and Crabitty
  session with its windows or tabs and panes, whether or not an agent runs in
  it, and closes any of them. Stray shells and leftover sessions no longer
  have to be cleaned up at the machine.
- **Run a suggested command** for a session whose agent runs outside a
  terminal the daemon drives.

Hooks are optional:

- The daemon now works out for itself, every three seconds, what the agents'
  hooks used to tell it: a finished turn, a session waiting for you, a
  permission prompt. Notifications arrive about five seconds after the event
  without hooks, and within a second with them.
- `porthole install` no longer changes the configuration of Claude Code,
  Codex, Antigravity CLI or Copilot CLI. `porthole install --hooks`, or
  `porthole install-hooks` later, adds the hooks, and an upgrade keeps hooks
  that are already installed. See
  [what hooks add and what they cost](../guide/sessions.md#hooks-optional).
- A Codex, Antigravity or Copilot session shows whether it is working without
  being opened in the app first.

Terminals:

- **Crabitty as a second terminal.** An agent started in a Crabitty window is
  controllable with nothing started first, and the window stays usable at the
  machine while the phone types. Where Crabitty is installed, **New session**
  starts there unless you pick tmux; `[terminal] default` sets it for the
  machine. Crabitty is a terminal by Porthole's author, in pre-release and
  built from [its source](https://github.com/ZerkerEOD/crabitty); without it
  nothing changes and tmux is used as before. See
  [Controllable or read-only](../guide/sessions.md#controllable-or-read-only).
- **Sessions started from the app clean up after themselves.** The pane is
  kept for ten minutes after the agent exits, so its last screen can be read,
  and is then closed. Earlier it stayed in tmux until you removed it.
- `porthole wrap` in a Crabitty window starts the CLI in place, without tmux.

Fixes:

- A chat no longer shows the same messages again after the app reconnects,
  and a message sent twice by a retry is typed once.
- A message Claude Code takes up in the middle of a turn appears in the chat.
- `porthole install` run from a download or build folder, which is what the
  one-line installer does, wrote that folder's path into the hooks. The hooks
  now name the installed binary, `porthole install-hooks` repairs a Codex
  `notify` line that names another path, and `porthole doctor` reports hooks
  whose binary is not there.
- `porthole install --no-service` did not install the hooks.
- `porthole install-hooks` skips an agent that is not on the machine, so no
  configuration is created for a CLI you do not use.

Smaller changes:

- `porthole doctor` reports both terminals and the one new sessions start in,
  and honours `[tmux] binary`.
- Device names and other text that arrives over the network are kept
  printable in the daemon's output, and pairing attempts are limited per
  source address.

## 0.2.0 (2026-11-27)

Needs app 1.0 or newer. If you upgrade from 0.1.0, read the
[upgrading note](../getting-started/install.md#upgrading) first.

What you can do from the phone that you could not before:

- Answer Claude Code's questions. When Claude asks you to choose between options, the
  choices appear in the chat and your answer is typed into the session. Questions that
  are only visible in the terminal are read from the screen and offered the same way.
- Approve plans, with the full plan shown on the card, and change the permission mode
  (manual, accept edits, plan, auto) from the session header.
- Run a command Claude suggested, either inside the session with Claude's own `!`
  shortcut or in a separate window whose output is sent back into the conversation.
- Send a photo for Claude to look at, and see images Claude refers to inline.
- See the subagents a session has started, and a short summary when one finishes.
- See the messages you sent while Claude was busy, queued in order, before the session
  picks them up. The terminal view has a "Send now" key for them.
- Choose where a chat opens: at the bottom, at the start of Claude's latest reply, or
  where you left off, with a marker above what is new since then.

Smaller changes:

- Session rows and machine chips use one set of states and icons; a legend explains
  them. Busy is blue, attention is amber.
- The app tries the LAN and VPN addresses of a machine at the same time and shows
  which one answered. `porthole status` lists the addresses the daemon is listening on
  and the last connection attempts; `porthole doctor` mentions the firewall port.
- Push notifications go only to phones that opened the session, once per thing that
  needs you.
- Restarting or upgrading the daemon no longer stops the sessions it started.
- `porthole add`, `porthole remove` and `porthole repos` manage the repositories offered
  when you start a session; `porthole install` waits for the daemon to come up before
  running its checks.

## 0.1.0 (2026-11-22)

First release: the daemon with pairing, the session list, the conversation and terminal
views, permission prompts on the phone, new sessions from the app, several machines in
one list, the optional push relay, and account usage through claude-swap.
