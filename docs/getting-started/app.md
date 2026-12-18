# The app

The Porthole app runs on Android and iOS. It talks to the daemons you paired
with and, if you turn it on, to a push relay. It has no accounts and no
purchases.

## Install it

- iOS and iPadOS: [Porthole: Agent Remote](https://apps.apple.com/app/id6837403745) on the App Store.
  Builds that are still being tested are on the public TestFlight link,
  <https://testflight.apple.com/join/wYZrvvYa>.
- Android: the app is in closed testing on Google Play and is not public
  yet. Until it is, [build the app yourself](../self-host/app.md).

Closing sessions, the **Terminals** screen and the choice of terminal for a
new session came with app 1.1. Version 1.0 has everything else on this page.

## Build it yourself

`app/` is a Flutter project. `flutter build apk` or `flutter build ipa` gives
you a build without push. To build with push against your own Firebase project
and relay, follow [Build the app yourself](../self-host/app.md).

## First launch

The app is one half of Porthole: it needs the daemon on the computer your
agents run on, and without it there is nothing to pair with. Until a machine
is paired, the home screen is a setup guide that says so and walks through
the three steps:

1. **Install the daemon on your computer.** The guide shows a short address
   to open there, `zerkersec.io/porthole`, which has the install command.
   **Send to my computer** hands the link to the share sheet (AirDrop, mail,
   a message to yourself), and the copy button puts it on the clipboard.
2. **Put the phone and the computer on one private network**: the same
   Wi-Fi, or one you have set up between the two.
3. **Pair this phone**: run `porthole pair` on the computer and scan the code.

Two buttons stay at the bottom of the screen:

- **Scan pairing code** starts [pairing](pairing.md).
- **Try the demo** loads two sample machines with canned sessions so you can
  look around before pairing.

The guide can be opened again at any time from **Settings → Set up a
computer**, for instance to add a second machine. It came with app 1.3;
versions 1.1 and 1.2 show a short text and a link to
[Install the daemon](install.md) in its place.

## Around the app

The pictures on this page come from the app's built-in demo (**Try the
demo** on the first screen), not from a real machine.

### Home

![Home](../assets/screens/home.png){ width="260" }

Home lists every session from every connected machine, filtered by **All**, a
machine, or an agent (the agent filters appear once sessions of more than one
agent are listed). Each row shows a glyph and a word for what
the session is doing: blue means working, amber means it is waiting for you,
green means ready and grey means it has ended. The **(i)** button explains
every glyph; so does [Reading the states](../guide/sessions.md#reading-the-states).
Sessions that need you (a permission prompt, a question, a plan to approve)
move to the top with a badge. Finished sessions are under
**History**. **New session** starts an agent on a repository of a connected
machine. A machine's menu offers **Connect now** while it is offline,
**Accounts & usage** and **Terminals** while it is online, **Mute
notifications**, **Open machine view** and **Manage machines**.

### Session

![A conversation](../assets/screens/chat.png){ width="260" }
![A permission prompt](../assets/screens/permission.png){ width="260" }
![The terminal view](../assets/screens/terminal.png){ width="260" }

The session screen renders the conversation from the CLI's own transcript:
prompts, replies, tool calls and results, and with **Show thinking** the
model's thinking. It opens at the bottom unless you change **Open chats at**
in Settings, and while you are at the bottom it stays there as new messages
and images arrive. Scroll up to **Load earlier**. The input bar types into the
session's terminal pane, so slash commands and your own skills work as they do
at the keyboard.

- **Terminal view** switches to the live terminal pane for menus, prompts and
  anything the chat view cannot show, with a key bar for Enter, Escape, arrows
  and control keys.
- **Interrupt (Esc)** stops the agent mid-turn.
- **Resume in tmux…** (or **Resume in Crabitty…**) restarts a finished session
  in a terminal so it becomes controllable.
- **Close…** ends the agent and closes its pane, its window or tab, or its
  whole terminal session; see [Closing sessions and terminals](../guide/sessions.md#closing-sessions-and-terminals).
- A permission prompt or a plan waiting for approval appears as a card with
  the same choices the terminal offers. With the optional hooks installed, a
  permission request is held for the phone and appears with the tool name,
  its input, and **Allow** and **Deny** buttons; see
  [permission prompts](../guide/sessions.md#status-prompts-and-notifications).
- The **mode chip** in the header (Manual, Edits, Plan, Auto) shows the
  session's permission mode. Tap it to change it; see
  [Permission mode](../guide/sessions.md#permission-mode).
- The **model line** under the title names the session's model, the
  service that runs it for an agent with several, and its effort where the
  agent records one. Tap it, or **Model and effort…** in the session menu,
  to change the model or the reasoning effort of a running Claude Code or
  OpenCode session; see
  [Model and effort](../guide/sessions.md#model-and-effort).
- A shell command in one of Claude's replies has **Copy**, **Run with !**
  and **Run in a window** under it. Either run path shows you the command
  and asks before running; see
  [Running a suggested command](../guide/sessions.md#running-a-suggested-command).
  Commands run with `!`, from the phone or at the keyboard, appear in the
  chat as a command block with their output.
- A message you send while Claude is busy shows at once as a faded bubble
  marked "Queued", and so do messages queued at the keyboard; see
  [Messages sent while Claude is busy](../guide/sessions.md#messages-sent-while-claude-is-busy).
- The **attach** button in the message box sends photos, videos or any
  other files to the agent, several at once. Images in the conversation show
  inline; a video, PDF or text file an agent names by path gets a tile to
  download and open. See
  [Images and files](../guide/sessions.md#images-and-files).
- A session that has started subagents shows a strip under its title with
  their count, how many are still working and their tokens. Tap it for the
  list; see [Subagents](../guide/sessions.md#subagents).

The header shows the machine, session status, repository and the account
doing the work, and the model on the line below. A session that is not running in tmux or a Crabitty
window shows a read-only notice, and a question it asks opens to read, not to
answer; see [Sessions](../guide/sessions.md#controllable-or-read-only).

### New session

![New session](../assets/screens/new-session.png){ width="260" }

Pick the machine, the agent (the ones that machine has installed: **Claude
Code**, **Codex**, **Antigravity**, **Copilot**), a repository (see
[choosing where sessions start](../guide/sessions.md#choosing-where-sessions-start)),
a permission mode where the agent has them (**Manual**, **Plan mode**,
**Accept edits**, **Auto mode**), a [model and effort](../guide/sessions.md#model-and-effort)
if you do not want the agent's defaults, and an optional first prompt with
any files to go with it. The session runs inside a tmux session
you can also attach to from a terminal, or, where Crabitty is installed, in
a Crabitty session you can open in a window.

### Machines

![Machines](../assets/screens/machines.png){ width="260" }

Machines shows one entry per paired daemon with its reported name, version and
running sessions. Rename it, toggle **Auto-connect** (connect when the app
opens), **Mute notifications** (no alerts or push from this machine),
**Connect now**, or **Forget** it. **Pair machine** adds another.

Each entry lists the machine's addresses as the daemon advertises them, with
the result of the last check and which one carries the connection. Tap an
address to prefer it. Hold one for **Ignore this address**: the app stops
dialling and checking it, and it stays in the list struck through until you
hold it again and choose **Stop ignoring**. Addresses the daemon stops
advertising drop out of the list on the next connection by themselves. This
is the only place the app talks about addresses; everywhere else a machine is
just online, reconnecting, offline or unreachable.

### Accounts & usage

![Accounts and usage](../assets/screens/accounts.png){ width="260" }

One section per agent. Claude Code's section shows who is signed in and the
plan, and how many tokens its sessions used today, in the last 7 days and in
the last 30. Its five-hour and weekly allowances appear once the machine
has the [status line](../guide/sessions.md#accounts-and-usage) installed or
runs [claude-swap](https://github.com/ZerkerEOD/claude-swap), which also
lists every account it manages. An
[agent of your own](../guide/config.md#agent-your-own-agents) has a section
with its token counts, and an estimated cost if you gave it prices. Codex,
Antigravity and Copilot each show their account, plan and limits; opening
the page has the machine ask each tool for current figures, and each
section says whether what it shows is live or read from the tool's files.
See [Accounts and usage](../guide/sessions.md#accounts-and-usage) for what
each figure covers. Pull down to ask again; the back arrow returns to the
list.

### Settings

![Settings](../assets/screens/settings.png){ width="260" }

- **Open chats at** chooses where a conversation opens: **Bottom** (the
  newest message, the default), **Top of the last message** (the start of
  Claude's latest reply), or **Last read position** (where you left off,
  with a thin "New since you were here" line above anything that arrived
  since). The position is remembered on the phone for each session.
- **Wrap code blocks** (on by default) breaks long lines in a code block at
  the edge of the screen. Off, each line stays whole and the block scrolls
  sideways, which keeps columns of aligned output in line. The button beside
  **Copy** on any code block changes the same setting.
- **Notify while connected** shows local notifications for permission prompts
  and input requests while the app is open or kept alive.
- **Show session names in notifications** (app 1.2, on by default) decides
  whether a notification names the session and the machine or says only
  that a session needs you. See
  [What a notification says](../guide/push.md#what-a-notification-says).
- **Stay connected in the background** (Android) runs a foreground service
  that keeps the connection to the daemon open, with a persistent
  notification. Alerts then arrive from the daemon directly, without a relay.
- **Push relay** enables notifications while the app is closed. See
  [Push notifications](../guide/push.md).
- **Machines** shows how many machines are paired and opens the same list as
  above.
- **About** shows the app's version (from app 1.2) and links to the
  documentation, the privacy policy, the terms of service and the source code.
