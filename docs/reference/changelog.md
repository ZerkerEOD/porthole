# Changelog

Releases of the daemon are on [GitHub](https://github.com/ZerkerEOD/porthole/releases).
The app ships through the App Store and Google Play; its version is shown in
Settings, About.

## Unreleased

## 0.4.2 (2027-01-01)

Works with every app version. Update to it if you run OpenCode with
subagents, or start Claude Code sessions from the app in your home folder or
in folders Claude Code has not seen: with an older daemon a subagent's
permission prompt does not reach the app, and such a start stays
"starting". The app changes below arrive with app 1.4.2.

Daemon:

- **Claude Code's "Trust this folder?" is a card, not a session stuck at
  "starting".** Claude Code asks it before it starts in a folder it has not
  been told to trust, and at every start in the home folder. The daemon took
  it for something that is not a permission prompt and showed nothing, so a
  session started from the app in such a folder never got past "starting".
  It is now put to you on the starting session with its two choices.
- **OpenCode: a session whose subagents are at work is working, and what a
  subagent asks reaches the phone.** A subagent OpenCode runs in the
  background outlives the turn that started it. The daemon read only the
  session's own state, so the session showed **ready** and sent its "done"
  notification while subagents were still running. Worse, a subagent that
  stopped at a permission prompt showed nothing at all: the prompt was in
  the session's window only, the session read **ready**, and the subagent
  waited, in one case from one evening to the next morning. The session is
  now **working** while a subagent is, its strip lists the subagents with
  their transcripts, and a subagent's permission prompt or question is
  shown on the session, marked with the subagent's task, and answered from
  the app. No app update is needed.
- **OpenCode: `/new` and `/clear` from the app start a new session.** The
  command was typed into OpenCode's window and worked there, but the daemon
  went on taking the window for the session it had shown: the app stayed on
  it, and the next message was sent to the session you had just left. The
  daemon now reads the window's row of tabs. A window on "New session" is
  shown as a new OpenCode session, the app moves to it, and your next
  message starts it. Changing tabs at the machine is followed the same way.
- **OpenCode: a session started from the app with a model or a mode is
  opened in its window again.** OpenCode 2.6 searches its session list by
  title, and the session the daemon has just made has none: the window
  stayed on "New session" while the session ran. It is now picked by its row
  in the list. When that fails the daemon's log says so; it used to be
  silent.
- `/clear` is among the slash commands offered for an OpenCode session.
- **A command's window can be typed into, and given a password.** **Run in
  a window** was view-only from the app: a `sudo` or an `ssh` that asked for
  a password, or for a "yes", could only be answered at the machine. With
  the app below, the window takes a line of text and the key bar's keys,
  and a command that is waiting for a password says so on its card. The
  password is typed only while the window reads a line it does not show; at
  any other moment the daemon refuses, so it cannot end up on screen, in the
  saved output or in what is sent to the agent. It is never an argument of a
  process and never logged.
- **A long answer arrives whole.** Every block of text sent to the app was
  cut at 16 KB, an answer like a tool's output: a file or a brief asked for
  in one code block came with "(truncated; full text on the machine)" and
  could not be copied in full. An answer and a prompt now have 256 KB each,
  for every agent. A tool's output and a model's thinking keep the 16 KB
  limit. A session that is open in the app shows the full text after
  **Reload** in its menu, or when it is opened again.

- From the security review before this release:
    - A page of a transcript is bounded by the text it carries (4 MB) as
      well as by its count, now that a prompt or an answer may be 256 KB.
      What does not fit is the next page.
    - A password that could not be pasted into a tmux window is dropped
      from tmux whatever ended the call, a timeout included.

App 1.4.2:

- **Notifications stack per machine.** Every session was a notification
  thread of its own, so the notifications of five waiting sessions were five
  separate entries and never a group. They now fold into one stack per
  machine, and the machine has a line of its own under the session's title
  (it used to trail the title, where a long title cut it off). A newer
  notification for a session still takes the place of its older one. With
  **Show session names** off there is one stack and no machine in it.
- **The keyboard capitalises sentences in the chat box.** No field asked the
  keyboard for capitals, so on iOS every sentence started in lower case. The
  message box, the first prompt of a new session and a typed answer or note
  on a question now ask for them. The row under the terminal view, a
  command's window and the password entry are left exactly as typed.
- A session that is waiting for its first message is not taken for another
  agent's session in the same terminal session. The app looked for the real
  session behind such a placeholder by the terminal session's name as well
  as by its pane, and in a terminal session with several panes it jumped to
  the agent in another one. The daemon of this release keeps that name from
  the placeholder of a new OpenCode session, so app 1.4 does not jump
  either.
- The window of a running command has an input row and a working key bar,
  and **Enter password** on the card and beside the input row. Needs the
  daemon above; with an older one the window stays view-only. **Run with !**
  says that it cannot take a password.
- A session that ran outside every repository can be resumed. The Resume
  screen took its folder from the list of repositories the machine offers
  for new sessions; a session started in your home folder, say, was in none
  of them, and Resume stayed greyed out. It now shows the folder the session
  ran in and resumes it there. The daemon always allowed this.

## 0.4.1 (2026-12-28)

Works with every app version. Update to it if Claude Code on the machine is
2.1.358 or newer: with an older daemon its approvals do not reach the app as
cards. The app changes below arrive with app 1.4.1.

Daemon:

- **A session whose agent has stopped no longer reads as working because a
  background command is still running.** Claude Code reports a session as
  busy for as long as a shell command the agent started in the background is
  alive, and the daemon showed that as working: a poll loop or a watcher left
  running kept a session under Working for days, and its "done" notice never
  came. The daemon now reads Claude Code's own record of the session, which
  tells a turn in progress from one that is over. Such a session is ready as
  soon as the turn ends, and the row says how many commands are still
  running ("ready · 2 shells"). A session whose subagent is still working
  stays "working · 1 agent".
- The "done" notice of such a turn is sent when the command ends, or after
  30 minutes if it does not. It was never sent.
- **Approvals and questions are read off the terminal again with Claude Code
  2.1.358 and newer.** That version redraws its dialogs: the key hints under
  an approval are in lower case and in another order, the plan dialog names
  its plan file elsewhere, and a question has a new header row and a "Type
  something else" row. The daemon found none of them, so an approval the
  hook did not hold (no hooks, a terminal attached to the session, or nobody
  answering in time) never became a card: the app said "An approval is
  waiting in the terminal" and it could only be answered there, a plan
  approval came without its plan, and without hooks a question did not
  arrive at all. Both layouts are read now.
- An approval card says why Claude Code asked when a rule made it ask in
  auto mode ("Rule Bash(touch:*) from user settings overrides auto
  mode.").
- A session waiting on an approval stays "needs approval". Claude Code's
  list of sessions says what a waiting session waits for; the daemon took
  every wait for a question, so the status went back and forth between
  "needs approval" and "waiting for you" every few seconds until the dialog
  was read, and a second, wrong notification could follow the first.
- An approval card goes when its session ends. It stayed, and its buttons
  did nothing.
- **A plan approval shows its plan for a session started in your home
  folder.** Claude Code names the plan file relative to the session's folder
  when the file is under it (".claude/plans/…" rather than "~/.claude/plans/…"),
  and the daemon could not find it: the card had its buttons and no plan. The
  path is read from the session's folder now, and is still held to the plans
  folders. When the file cannot be read at all, the card shows the start of
  the plan as the terminal shows it, and says so.
- A plan approval also shows its plan for a session started through an
  account switcher that gives Claude Code a home of its own (`cswap run`):
  the plan is in that home, which is not the profile the session is listed
  under, and the daemon looked in the profile only.
- From the security review before this release:
    - A plan file is read only when it is a plain file. A pipe or a device
      under a plan's name could hold up the daemon's reading of every
      session's screen.
    - The record Claude Code keeps of a process is read up to a fixed size.

App 1.4.1:

- A ready session says when background commands its agent started are still
  running: "ready · 2 shells". With this daemon, app 1.4 already lists those
  sessions under Ready; the note arrives with 1.4.1.
- The keyboard no longer covers the mode selector. In a session, the mode
  sheet opens with the keyboard put away, and closing it does not bring the
  keyboard back. In New session, opening Repository, Permission mode, Model
  or Effort puts the keyboard away, and so does a tap beside the fields or
  dragging the form; before, nothing there did.

## 0.4.0 (2026-12-20)

Works with every app version. App 1.4 was sent to App Review on the same
day; its changes are listed below and arrive with it.

Daemon:

- **Ready sessions are in the order they finished.** The time a session was
  last active is now the time of its last turn. Before, a session Claude
  Code had compacted while idle was dated with the day it started and sank
  to the bottom of the list, a compaction alone could make a session look
  freshly active, and hooks moved the time back and forth between scans.
  Every app version shows the corrected order.
- **Agents of your own.** An `[[agent]]` table in the configuration turns
  Claude Code run from another home, for instance against your own model
  server, into an agent with its own name, colour, history and entry under
  **New session**, started by your launcher. Such a session was shown as
  plain Claude, labelled with whichever account the default home was on,
  and lost from the history when it ended. See
  [Configuration](../guide/config.md#agent-your-own-agents).
- **Token counts.** The daemon adds up the tokens each Claude Code session,
  and each session of an agent built on it, used: by day and by model, kept
  across restarts and after the session files are gone. With prices set for
  an agent, an estimated cost.
- **Claude Code's login without claude-swap.** The daemon asks Claude Code
  who is signed in, shows the account and plan, and tags each session with
  the account of the home it runs from.
- **Allowances without claude-swap.** `porthole install-statusline` has
  Claude Code report its five-hour and weekly allowance through its status
  line, around a status line you already have. Optional, like hooks. See
  [Accounts and usage](../guide/sessions.md#accounts-and-usage).
- **Modes follow the home.** The permission modes offered for Claude Code
  and for an agent built on it are the ones the home's `settings.json`
  allows: Auto is left out where it is switched off, and **New session**
  starts in the home's default mode. `modes` in an `[[agent]]` table lists
  them by hand.
- **Accounts & usage lists what was found.** A Codex section no longer
  appears on a machine where nobody is signed in to Codex.
- **Folders that are not repositories.** A folder listed under `repos`, or
  added with `porthole add --folder`, is offered under **New session** as it
  is. Before, only a git repository was offered, even when listed by hand.
- `install-hooks`, `uninstall-hooks` and the two status line commands take
  `--agent <id>`; `wrap` takes an agent's id; `doctor` and `status` list
  your agents.
- **A session that is still working no longer shows "waiting for you".** With
  the optional hooks installed, Claude Code reports that its prompt has been
  quiet for a minute, and it does so while a background agent or command is
  still running. The daemon read that as a request for an answer. It now
  reads it as the end of a turn: the session shows ready, or working while
  background work runs, and no "needs input" notice is sent for it. A session
  missing from Claude Code's own session list stayed on "waiting for you"
  until its next turn; that no longer happens.
- Every change of a session's status is written to the log with what caused
  it (a hook, the three-second reading, or the terminal screen), so a status
  that looks wrong can be traced:
  `journalctl --user -u porthole | grep msg=status`.
- **OpenCode.** OpenCode 2 is a built-in agent: its sessions appear in the
  app from history and live, are started and resumed from the app, and are
  driven like the others. Its sessions are read from its database, which
  the daemon opens read-only. Permission requests (with OpenCode's own
  three choices: allow once, always allow, reject), questions, prompts,
  **Interrupt** and changes of agent, model and variant go through
  OpenCode's own local server, so a request or a question can be answered
  for a session that is read-only otherwise. Models are listed under the
  service that runs them, and usage shows the tokens and the cost OpenCode
  recorded, by service and model. `[opencode]` takes `launch` and
  `profiles` for OpenCode run from a wrapper such as a sandbox. See
  [OpenCode](../guide/sessions.md#opencode) and
  [Security](security.md#opencodes-local-server).
- **OpenCode: lists are those of the session's folder.** The daemon asked
  OpenCode for its agents and models without naming a folder, so a session
  that had moved to a worktree was checked against the folder its window
  was started in, which OpenCode loaded for the purpose. Every such request
  now names the session's folder. A change of mode, model or effort is
  reported only once the session's record shows it, its outcome is in the
  daemon's log, and a session that moved to a worktree is still matched to
  its window after the daemon restarts.
- The daemon binary is about 4 MB larger: it now reads SQLite, with a
  library in Go, so it is still one static file.
- `session.interrupt` stops a turn the way the session's agent wants it
  stopped; `doctor` reports OpenCode's launcher and whether each of its
  data folders is read; `porthole wrap opencode` starts it in tmux.
- **A question that cannot be answered says so.** With hooks installed, a
  question from a Claude Code session outside tmux or a Crabitty window is
  sent to the app marked read-only, and the mark follows the session if it
  later runs in a terminal.
- From the security review before this release:
    - A process that belongs to another user of the machine is never taken
      for a session. One named like an agent could be, and could keep a
      session of yours from being driven from the phone.
    - A session is started only in a mode its agent offers. The app showed
      only those; the daemon now refuses any other.
    - A read of an OpenCode session that failed half way, for instance on a
      busy database, could leave gaps in the transcript on the phone. Such
      a read now delivers nothing and is done again.
    - `install-statusline` knows its own command by the arguments it
      writes. A binary under another name was wrapped once more by every
      install, and a status line of your own with both words in its command
      could be taken for Porthole's.
    - The token counts leave out a record whose figures cannot be figures,
      and read only plain files. A reset time that is no time no longer
      stops the account figures from updating.
    - The text of a permission request from OpenCode is cut at 16 KiB and
      says so, like a transcript's.

App 1.4. It works with an older daemon; OpenCode, agents of your own,
token counts and Claude Code's login need daemon 0.4.0:

- **OpenCode** sessions: Build and Plan as modes, the three-way permission
  card, and models under the service that runs them, in **New session**
  and in a running session's model sheet. A model's variants are offered as
  its efforts.
- **The model has a line of its own** under a session's title, with the
  service that runs it and, for OpenCode, the effort. Tapping it opens the
  model sheet where the model can be changed.
- **Usage** lists models under their service for an agent that fronts
  several, and says when a cost is the agent's own record and not an
  estimate.
- **Interrupt** stops the turn through the machine where it can, instead of
  pressing Escape.
- Models an agent could only list once one of its sessions ran now appear
  without reconnecting.
- The demo has an OpenCode session, its models under two services and its
  recorded cost.

- **A question from a read-only session opens to read, not to answer.** The
  app used to offer **Answer** for it, let you work through every question,
  and refuse only at **Submit**. Now the line says **Answer at the machine**,
  **View** shows the questions and their options on one page with nothing to
  select, and the session list reads **question at the machine**. With an
  older daemon the app decides by whether the session is read-only.
- **Code blocks wrap.** Long lines in a code block break at the edge of the
  screen, so a changelog or a message an agent wrote in a block reads
  without scrolling sideways. A button on each block, and **Wrap code
  blocks** in Settings, switch every block back to whole lines that scroll.
- **Working sessions keep their places.** The Working group is in the order
  the sessions were started and no longer reshuffles as agents write.
  Sessions with the same time no longer swap places.
- **Accounts & usage** shows who is signed in to Claude Code without
  claude-swap, the allowances from the status line, a token card per agent
  (today, 7 days, 30 days, by model, with an estimated cost where prices
  are set), and a section for each agent of your own, in its colour. It has
  a section only for an agent found on the machine, and no longer mentions
  claude-swap where it is not installed.
- The mode sheet of a session offers only the modes its home allows.
- A session that waits on an approval the app has no card for now says so,
  "An approval is waiting in the terminal", with **Open terminal**. It showed
  nothing, so the session looked as if it was working. See
  [troubleshooting](troubleshooting.md#sessions).
- The demo has an agent of the owner's and token counts.

## App 1.3

On the App Store since 2026-12-14. It follows 1.1 there and has everything
listed under App 1.2 below as well; 1.2 was on TestFlight only.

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
