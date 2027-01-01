# Sessions

A session is one conversation with an agent CLI: Claude Code, Codex,
Antigravity CLI, GitHub Copilot CLI or OpenCode. The daemon finds sessions by
reading what the CLIs write: transcript files (`~/.claude/projects`,
`~/.codex/sessions`, `~/.gemini/antigravity-cli/brain` and
`~/.copilot/session-state`, plus any `profiles` you configure), and for
OpenCode its database (`~/.local/share/opencode/opencode.db`, plus the
folders under [`[opencode] profiles`](config.md#opencode)). Every session the
CLIs record appears in the app, whether or not Porthole started it.

## What each agent supports

Every agent gets the chat, live and from history, starting and resuming from
the app, typing into a [controllable](#controllable-or-read-only) session, the terminal view, its
slash commands, and a notification when a turn ends. The rest depends on
what the CLI reports:

| | Claude Code | Codex | Antigravity CLI | Copilot CLI | OpenCode |
|---|---|---|---|---|---|
| Working and ready status | Claude Code's own list of sessions | the transcript | the transcript and the terminal screen | the transcript and the terminal screen | its database |
| Permission prompts on the phone | for controllable sessions; with [hooks](#hooks-optional), for any session | in the terminal view | for controllable sessions | for controllable sessions; with [hooks](#hooks-optional), for any session | for any session, through [its own server](#opencode) |
| Multiple-choice questions | answered on the phone for controllable sessions; shown to read for a read-only one | in the terminal view | yes, for controllable sessions | in the terminal view | for any session |
| Permission mode | chosen at start, changed while running | none | chosen at start, changed while running | chosen at start, changed while running | its agents, Build and Plan: chosen at start, changed while running |
| Model and effort | chosen at start, changed while running | chosen at start | chosen at start | chosen at start | chosen at start, changed while running; the effort is the model's variant |
| Queued messages, **Run with !**, images in the transcript | yes | no | no | no | no |
| Subagents | yes | no | no | no | yes: which ones work for the session, their transcripts, and [what they stop to ask](#opencode) |
| Attachments, and opening files an agent names by path | yes | yes | yes | yes | yes |
| Account and usage | the login and token counts; allowances with the status line or claude-swap | live rate limits | live limits per model group | live plan quotas, with the GitHub CLI | token counts and the cost OpenCode recorded, by service and model |

The sections below that describe prompts, modes, queued messages, commands,
images and subagents are about Claude Code unless they say otherwise.

### OpenCode

Porthole supports OpenCode 2. It differs from the other agents in three
ways.

**Sessions are rows in a database.** The daemon opens
`opencode.db` read-only and never writes to it. It copies nothing out of
it: a transcript is read from the database each time. A database from a
version of OpenCode whose tables it does not know is left alone;
`porthole doctor` says so.

**What a session waits on is asked of OpenCode itself.** Every OpenCode
terminal interface is a client of a local server: one it starts for itself
(`opencode --standalone`), or OpenCode's background service. A permission
request and a question exist only there, so the daemon asks that server,
on `127.0.0.1`, every three seconds. Answers go the same way, and so do a
prompt, **Interrupt**, and a change of agent, model or variant. None of
that needs the terminal:

- A permission request shows OpenCode's own three choices: **Allow once**,
  **Always allow** (with the pattern OpenCode would save, for this project)
  and **Reject**. For a shell command the card shows the whole line the
  model wrote, with what joins its parts (a `cd` in front, a pipe), and
  not only the commands OpenCode asks about.
- A request or a question can be answered for a session that is read-only.
  Its input bar, its terminal view and its mode and model stay read-only,
  as for every agent.
- When the server cannot be reached, the session is still shown and a
  prompt is typed into the terminal as for any other agent. Requests and
  questions are then answered at the machine.

How the server is found and what is sent to it is in
[Security](../reference/security.md#opencodes-local-server).

**The mode and the model are the session's own.** The app shows the agent
(Build, Plan) and the model OpenCode has recorded for the session, and a
change made in the app is reported only once that record shows it; if it
does not, the app says OpenCode did not switch. A change takes effect from
the model's next reply, also in the middle of a turn. OpenCode's own window
follows a change made in the app. It also keeps a selection of its own: a
model picked there is used for what you type there and is written to the
session with that prompt, not before. So the window can show a model the
session has not used yet, while a prompt sent from the app runs on the
recorded one. The line under the title in the app is the recorded one.

A session OpenCode moved to a worktree stays the session of the window it
was started in, and is asked about in the folder it moved to.

**The session is the one its window shows.** OpenCode keeps several
sessions open as tabs in one window, and the daemon reads the row of tabs
to know which one that window is on. A slash command is typed into the
window, so it does there what it does at the keyboard. `/new` and `/clear`
leave the session for one that does not exist yet: the app moves to a "New
OpenCode session" with you, the session you left goes to the history, and
your next message starts the new one. Switch to another tab at the machine
and the app's session for that window follows. A window whose tabs cannot
be read (another view covers them) is taken to be where it was. The row is
read as OpenCode 2.6 draws it; where the daemon cannot read it at all, it
works out the session from when each was last active, as before.

**Subagents work for the session, and ask through it.** A subagent OpenCode
starts is a session of its own. One started in the background outlives the
turn that started it: the session's own turn ends and OpenCode wakes it when
the subagent reports back. Until then the session is **working**, with the
number of subagents, and its strip lists them with their transcripts (see
[Subagents](#subagents)). The notification for the end of the turn waits
until the last of them is back.

A subagent that stops at a permission prompt or a question puts it to you
in the session's window, and stands still until you answer, with everything
that waits for it. The app shows that request on the session, marked
**Subagent:** and its task, and the session reads **needs approval**; your
answer goes to the subagent. The daemon before 0.4.2 looked only at what the
session itself asked, so a session whose subagent was waiting for you read
**ready**, for as long as nobody looked at the terminal.

A record of a subagent that a stopped OpenCode left behind as "running" does
not count: only work that began under the server that runs now does.

**It fronts other services.** A model is named `service/model`
(`venice/…`, `openrouter/…`, or a provider of your own from
`opencode.jsonc`), and the app lists models under the service that runs
them. The list is what a running session's server offers, so it is complete
once one OpenCode session runs; before that the app offers the models of
your recent sessions. A service's list is cut at 60 models, the ones your
sessions used first; any other can be named by hand. A model's variants
are its efforts. Usage is counted
from what OpenCode recorded for each reply, tokens and cost, and shown by
service and model. Porthole holds no key for any of those services and asks
none of them anything.

OpenCode started from a wrapper of your own (a sandbox, a script that sets
keys) keeps its data where the wrapper puts it. Name that folder under
[`[opencode] profiles`](config.md#opencode) to see its sessions, and the
wrapper under `launch` to start sessions with it from the app.

Starting a session with a model, a variant or the Plan agent takes a few
seconds longer than without: OpenCode's terminal interface has no flag for
them, so the daemon creates the session at the server with what you chose,
opens it in the interface, and then sends your prompt. A session started
without any of them gets its prompt on the command line.

## Controllable or read-only

The app can read any session the daemon can see. It can type into a session
only when that session runs in a terminal the daemon can drive, because that
terminal is how the daemon delivers keystrokes and reads the screen. Such a
session is called controllable on this site. Porthole drives two terminals:

- **tmux.** An agent running in a tmux pane is controllable.
- **Crabitty.** An agent running in a Crabitty window is controllable, with
  nothing started first: every Crabitty window, tab and split is a session
  of Crabitty's background service, which the daemon reads and types into
  while the window stays open and usable at the machine. Crabitty is a
  terminal by Porthole's author. It is in pre-release: its source is
  [public](https://github.com/ZerkerEOD/crabitty) and it is built from
  there, with no released builds yet.

There are three ways to get a controllable session:

- Start the agent in a Crabitty window, the way you start it anywhere.
  A window opened with a one-off command (`crabitty -e …`) or its own
  configuration file is an ordinary window, not a session, and an agent in
  it is read-only.

- Start it from another terminal with `porthole wrap`:

    ```sh
    cd ~/code/my-project
    porthole wrap claude            # or: codex, antigravity, copilot
    porthole wrap claude --resume   # extra arguments go to the CLI
    ```

    `wrap` opens a tmux session in the current directory and runs the CLI in
    it, attaching your terminal. If you are already inside tmux, it opens a new
    window instead of nesting. In a Crabitty window it starts the CLI in
    place, since that is already controllable.

- Start it from the app with **New session**. These run in a terminal session
  named `ph-<provider>-<id>` that nobody is looking at; you can attach to it
  from a terminal (tmux) or open it in a Crabitty window. With both
  terminals installed the app offers the choice and starts in Crabitty
  unless you pick tmux; [`[terminal] default`](config.md#terminal) sets it
  for the machine.

A session started any other way (plain `claude` in another terminal, an IDE
integration) is shown read-only: you can follow it, but the input bar and the
terminal view are disabled, and a question it asks can be read but not
answered from the app. Once it has finished, **Resume in tmux…** (or
**Resume in Crabitty…**) restarts it in a terminal and makes it controllable.

## Closing sessions and terminals

Closing and the **Terminals** screen need daemon 0.3.0 and app 1.1 or
newer.

![Close: its pane, its tab or the whole session](../assets/screens/close.png){ width="260" }
![Terminals: every session on the machine](../assets/screens/terminals.png){ width="260" }

A controllable session's menu (⋮) has **Close…**. It asks how much to close
and says what each choice takes:

- **Its pane**: the agent ends and its pane closes. A window or session
  goes with it when that was its last pane.
- **Its window** (tmux) or **Its tab** (Crabitty): every pane in it.
- **The whole session**: every window or tab of the terminal session.

Closing hangs the programs up, as closing a terminal window does. An agent
that ignores the hang-up is ended within about five seconds. The
conversation stays in the history and can be resumed.

**Terminals**, in a machine's menu on the home screen and in the machine
view's top bar, lists every tmux and Crabitty session on the machine with
its windows or tabs and its panes: the ones an agent runs in, commands
started from the app, and shells nothing of Porthole's runs in. Each pane,
window or tab, and session has its own close button, with the same
confirmation. The daemon closes only what was listed: if a pane changed
hands between the list and your tap, it refuses and the list is read
again.

A session started from the app keeps its pane after the agent exits, so
the last screen can be read at the machine. The daemon closes that pane ten
minutes later. It never closes anything on its own that it did not start.

## Choosing where sessions start

**New session** lists the repositories the daemon offers. `porthole repos`
prints the same list, which comes from three sources:

1. Recent directories: every directory the daemon has seen an agent session
   in, from the profiles it watches. These need no configuration.
2. Repositories recorded with `porthole add`, or listed under `repos` in
   `config.toml`. Use this for a repository you have not run an agent in yet:

    ```sh
    cd ~/code/new-project
    porthole add            # finds the git top level, asks to confirm
    porthole add ~/code/other-project --yes
    ```

3. Workspaces: parent folders scanned two levels deep for git repositories,
   recorded with `porthole add --workspace ~/code` or listed under
   `workspaces` in `config.toml`.

`porthole add` writes to `~/.config/porthole/repos.toml`, a file the CLI
manages. It does not edit `config.toml`. A running daemon picks the change up
at once; otherwise it applies at the next start. `porthole remove [dir]` takes
an entry out again (entries you wrote in `config.toml` yourself are edited
there). The daemon logs a warning at start when no repositories or workspaces
are configured; recent directories still work.

A new session's directory must be inside a configured repository or
workspace, or be one of the recent directories. The app cannot start an agent
in any other path.

## Status, prompts and notifications

The daemon has to know three things about a running session: whether the
agent is working, whether it is waiting for you, and when a turn has ended.
It reads all three itself, every three seconds, and installs nothing in the
agent to do so:

- **Claude Code**: the status comes from `claude agents --json`, Claude
  Code's own list of its running sessions.
- **Codex**: the status comes from the end of the session's rollout file.
- **Antigravity CLI** and **Copilot CLI**: the status comes from the
  session's transcript, and for a controllable session from the terminal
  screen as well.

A permission prompt, a plan waiting for approval or a question is read off
the terminal screen of a [controllable](#controllable-or-read-only) session
and shown in the app as a card with the choices the terminal offers. Tapping
one presses that choice's keys in the terminal.

Notifications come from the same readings:

- **A finished turn**, when a session that was working stops. It arrives
  about five seconds after the turn ends: up to three for the next reading,
  and two more so that a prompt you chain straight after it does not count as
  an ending.
- **An input request**, when a session starts waiting on a question or
  another prompt.
- **A permission prompt**, when a permission dialog appears.

Each is sent once per wait. A session that picks its work up again by itself,
for example when a background task reports back, does not announce a
finished turn a second time; the next one comes after you have sent it
something or answered a prompt.

A read-only session has no screen the daemon can read. Its status and its
finished turns are reported the same way. A prompt that Claude Code or
Copilot CLI is waiting on is announced, but has to be answered at the
machine.

A multiple-choice question is answered by pressing the dialog's keys, so it
needs the terminal too. With [hooks](#hooks-optional), the question of a
read-only Claude Code session still reaches the phone, to read: the line
says **Answer at the machine**, and **View** opens every question and its
options on one page with nothing to select. The session list labels it
**question at the machine**. Nothing you fill in can be lost this way: the
app offers the answer screen only when the answer can be delivered.

### Hooks (optional)

Every agent CLI can also run a program on its own events, and
`porthole install-hooks` registers Porthole as that program. Nothing above
depends on it: hooks are an extra you choose, and `porthole install` does not
add them unless you ask.

What hooks add:

| | With hooks | Without |
|---|---|---|
| Notifications and status changes | within a second | about five seconds later |
| A permission request from Claude Code or Copilot CLI | held for the phone and answered there with **Allow** or **Deny**, for a read-only session too | read off the terminal and answered by pressing the dialog's keys, for controllable sessions only |
| A Claude Code permission card | the tool and its whole input | what the terminal dialog shows |
| A Claude Code question with several parts | all parts on one card; for a read-only session, shown to read and answered at the machine | one part at a time, as the terminal shows them, for controllable sessions only |
| The note that auto mode blocked an action (Claude Code) | shown | not shown |

For Codex and Antigravity CLI, hooks add only the speed.

What hooks cost:

- **They change the agents' own configuration.** The entries go into Claude
  Code's `settings.json`, Codex's `config.toml`, Antigravity's
  `config/hooks.json` and a file of Porthole's own in Copilot's `hooks`
  folder. Everything else in those files is kept, and
  `porthole uninstall-hooks` removes only what was added.
- **They run `porthole` on every event of every session** of that agent,
  including sessions you never open in the app. A run is short, and does
  nothing when the daemon is not running.
- **They depend on the binary staying where it is.** A hook names the path of
  the `porthole` binary. When that file is moved or deleted the hooks stop
  reporting and say nothing about it. `porthole doctor` reports hooks that
  point at a file that is not there, and `porthole install-hooks` points them
  at the binary you run it from. Remove the hooks before you delete the
  binary.
- **They apply to sessions started after they were installed.** Running
  sessions keep the hooks they started with.
- **A permission request waits for the phone first.** With hooks, Claude Code
  and Copilot CLI draw their own terminal prompt only after the phone has had
  its time to answer, in the cases listed [below](#a-permission-request-held-by-a-hook).
  Without hooks the terminal prompt appears at once.

To install them, add them later, or remove them:

```sh
porthole install --hooks      # while installing or upgrading
porthole install-hooks        # at any time later
porthole uninstall-hooks      # remove them again
```

Hooks that are already installed are kept working across an upgrade:
`porthole install` points them at the installed binary. It does that only for
an agent that already has Porthole's hooks, and `--no-hooks` stops it.
`porthole doctor` prints, for each agent profile, whether the hooks are
installed and whether they work.

#### What is installed for each agent

For Claude Code, one entry for each of `SessionStart`, `SessionEnd`,
`UserPromptSubmit`, `Stop`, `Notification`, `PermissionRequest`,
`PermissionDenied` and `PostModelSwitch` in `settings.json`. For Codex, the
`notify` setting in `config.toml`, which reports finished turns.

For Antigravity CLI, one entry named `porthole` in
`~/.gemini/config/hooks.json`, for `SessionStart`, `PreInvocation` and `Stop`:
the start of a conversation, each prompt, and the end of a turn. A turn that
ends while a background command is still running is not reported as finished
until that command is done. The Antigravity app and IDE read the same file;
the daemon ignores their events.

For Copilot CLI, one file of Porthole's own, `~/.copilot/hooks/porthole.json`,
for `sessionStart`, `userPromptSubmitted`, `agentStop`, `sessionEnd`,
`notification` and `permissionRequest`. Porthole installs no `preToolUse`
hook: Copilot treats a failing one as a refusal of the tool call.

#### A permission request held by a hook

When Claude Code or Copilot CLI asks for permission and its hook is
installed, the hook tells the daemon, which decides who should answer:

1. A phone has the session open: the daemon holds the prompt for
   `permission_timeout_s` (60 s by default) and shows it on the phone with the
   tool name and input. Tap **Allow** or **Deny**; the answer goes back
   through the hook, bound to that request's id.
2. No phone is watching, but you opened the session from a phone and no
   terminal is attached to its terminal session (no tmux client, no Crabitty
   window): the daemon holds the prompt for
   `permission_timeout_detached_s` (5 minutes) and sends a push, so you have
   time to open the app and answer.
3. A terminal is attached and no phone is watching: the hook returns at once
   and the CLI draws its own prompt in the terminal, so the person at the
   keyboard is not kept waiting.

In the last case, and whenever a held prompt times out, the daemon reads the
prompt off the terminal screen, as it does without hooks. If the daemon is
not running, nothing is held and the terminal prompt appears as usual.

The plan approval dialog is never held by the hook, because a hook decision
can only say yes or no. It is always read off the terminal.

### Prompts read off the terminal

For Claude Code the card offers what the dialog offers: **Yes**, **Yes, and
always allow…**, **Yes, and switch to auto mode**, **No**, or for a plan
**Yes, and use auto mode**, **Yes, manually approve edits**, **Tell Claude
what to change**. A plan's card shows the whole plan from the plan file, not
only the part the dialog has room for. After **Tell Claude what to change**,
type the change in the message box.

Before Claude Code starts in a folder it has not been told to trust, it
asks **Trust this folder?**, and in your home folder it asks at every start
(its Yes there lasts for that session only). Nothing has started while that
check is up, so a session started from the app shows it as a card on the
session that is starting: the folder, what Claude Code says about it, and
its two choices, **No, exit** and **Yes, I trust this folder**. Trusting a
folder lets the files in it run code without asking, as it does at the
keyboard. The daemon before 0.4.2 did not read this check, and such a
session stayed "starting" until someone answered it at the terminal.

For Antigravity CLI, a command that needs approval, a question from the model
and the "Do you trust this folder?" check at the first start in a directory
each appear as a card. **Deny** presses Esc, which Antigravity treats as
declining and which ends the turn. Antigravity's own menus (models, settings,
conversations) are not read. The transcript does not record a turn you
cancel at the keyboard, so the daemon takes that from the screen; a
read-only session can show as working after you cancel a turn, until its
next turn ends.

For Copilot CLI, a permission prompt and the "Do you trust the files in this
folder?" check when a session starts in a folder Copilot has not seen each
appear as a card; **Deny** presses Esc, which stops the turn.

An Antigravity conversation does not exist until its first message. A session
started from the app without a prompt therefore shows as "New Antigravity
session", ready for that message, and becomes the conversation once you send
it.

## Permission mode

Each Claude session runs in a permission mode: **Manual** (ask before each
tool), **Accept edits**, **Plan**, **Auto**, and the launch-only **Don't ask**
and **Bypass**. The mode shows as a chip in the session header and after the
status in the session list. Tap the chip to change it: the daemon presses
Shift+Tab in the terminal until the status bar names the mode you chose, the
same thing you would do at the keyboard. Auto is offered only when the
account has it; Bypass only when the session was started with it. The mode
cannot be changed while a prompt or question is open, because Tab means
something else inside a dialog.

Which modes are offered follows the `settings.json` of the home the session
runs from. A home that switches Auto off (`"disableAutoMode": "disable"`,
at the top or under `permissions`) is not offered Auto, and the mode named
by `permissions.defaultMode` is the one **New session** starts in when you
pick none. The daemon reads that one file; for an
[agent of your own](config.md#agent-your-own-agents) whose modes are decided
somewhere else, list them with `modes` in its table. Claude Code has a fixed
set of modes and no way to define another.

An Antigravity CLI session has four modes: **Manual**, **Accept edits**,
**Plan** and **Auto**. Choose one under **New session**; a session started
without one runs in Manual, even where the CLI on its own would start in
another mode. For a controllable session the chip shows the mode the terminal's
status bar names, and tapping it changes the mode the same way as for Claude
Code. Auto exists only on some accounts. Plan mode has no approval step: the
agent writes its plan to a file and says so in the chat.

A Copilot CLI session is **Interactive** (ask before each command or edit),
**Plan** or **Autopilot**. One started from the app without a choice is
Interactive, whatever `defaultMode` your Copilot settings name. In Autopilot,
Copilot refuses anything that would need your approval and keeps going, so no
prompt reaches the phone.

In auto mode, actions the classifier blocks never open a prompt; the session
header notes the last one ("Auto mode blocked Bash, 2m ago") and the terminal
lists them under `/permissions`. After several blocks Claude Code pauses auto
mode and prompts normally, which the app then shows as above.

## Model and effort

**New session** has a **Model** and an **Effort** list under the permission
mode. Left on **Agent default**, Porthole passes nothing and the agent starts
as it would at the keyboard. The app remembers the last choice for each agent.

Where the model list comes from depends on the agent:

| Agent | Models offered | Effort |
|---|---|---|
| Claude Code | the aliases `fable`, `opus`, `sonnet` and `haiku`, then the full names your recent sessions ran on | `--effort`: low, medium, high, extra high, max |
| Codex | the list the CLI keeps in `models_cache.json`, in the order its own picker shows | the efforts that file gives for the chosen model |
| Antigravity CLI | what `agy models` prints for your account | `--effort`: low to max. Many of its model names already end in an effort |
| Copilot CLI | `auto` and the models your recent sessions ran on; the CLI shows its full list only in its own `/model` dialog | `--reasoning-effort`; which levels work depends on the model |

**Custom…** takes any name the agent's own `--model` flag accepts, for a
model that is not listed. To replace a list, set `models` in that agent's
section of the [configuration](config.md). The daemon reads the lists when it
starts and every six hours; the app gets them when it connects.

A name the agent does not know is the agent's to refuse: the session opens
and shows its error in the terminal view.

### Changing them in a running session

The session's model is on a line of its own under the title: the service
that runs it (for an agent with several), the model and, where the agent
records it, the effort. Where it can be changed, tapping that line opens
the sheet that does.

For a controllable Claude Code session, the session menu (⋮) has **Model and
effort…**; tapping the model line opens the same sheet. It
lists the models with the current one marked, takes another name by hand,
and has a button for each effort. The daemon types `/model <name>` or
`/effort <level>` into the session, as you would at the keyboard, and the
app shows Claude Code's own answer ("Model set to Fable 5.2").

Two things follow from it being the agent's own command:

- It needs the agent at its prompt. While a turn is running, a prompt or
  question is open, or messages are queued, the app says so and sends
  nothing.
- Claude Code saves a model or effort set this way as its default for new
  sessions on that machine as well. The sheet says so before you choose.
  Picking a model or effort under **New session** does not: that applies
  to the one session.

An OpenCode session is switched through its own server, with nothing typed:
see [OpenCode](#opencode). It can be switched while a turn runs.

Codex, Antigravity CLI and Copilot CLI sessions cannot be switched from
the app yet; use the terminal view and the agent's own `/model` command.

## Where a chat opens

A chat opens at the bottom, and stays pinned there while you are at the
bottom, so new messages and images that finish loading never leave you a
screen above the end. **Open chats at** in Settings can change that to the
top of Claude's latest reply, or to where you left off: the app remembers,
per session and only on the phone, which message was at the top of the
screen when you last scrolled, and draws a thin "New since you were here"
line above anything that arrived after that. If the remembered message is
far back, the app loads a few earlier pages to find it, and falls back to
the bottom with a short note if it cannot.

## Messages sent while Claude is busy

Claude Code does not interrupt a turn for a new message. Type one while it
is working, at the keyboard or from the phone, and the CLI holds it in a
queue, draws it above the spinner, and sends it when the turn ends or when
it next reports back from a tool. A queued message is not in the transcript
yet, so the app cannot read it from there. Instead it shows it two ways.

- A message you send from the phone appears at the bottom of the chat as
  soon as you tap send, faded, with a line under it: "Sending…", then
  "Queued · sends when Claude finishes the current turn" while the session
  is busy. When the message reaches the transcript the placeholder is
  replaced by the real one. If the daemon could not type it, the bubble
  says why and offers **Retry**.
- Messages queued from anywhere else, including the keyboard and another
  phone, are read off the terminal screen by the daemon and shown the same
  way, in the order they will be sent. They disappear when the CLI sends
  them.

While messages are queued, **Run with !** is unavailable, because the `!`
command would only join the queue behind them; the block says how many are
ahead. **Run in a window** still works. To send the queued messages at
once, open the terminal view and tap **Send now** on the key bar; it
presses ctrl+x ctrl+s, the CLI's own key for that.

## Running a suggested command

Every code block in a reply has **Copy**, and a button beside it that
decides whether long lines wrap at the edge of the screen (the default) or
stay whole while the block scrolls sideways. The choice applies to every
block and is kept; it is also in Settings as **Wrap code blocks**.

When Claude's reply contains a shell block, the block carries three actions:
**Copy**, **Run with !** and **Run in a window**. Both run paths show the
exact command first and wait for you to confirm.

A block counts as shell when it is labelled as one (`sh`, `bash`, `zsh`,
`fish`, `shell`, `console`), or, without a label, when it starts like a
command: a `$ ` prompt, a common command word (`git`, `bash`, `npm`, `gh`
and the like, also after `NAME=value` settings), a path, or the `! ` an
agent writes when it wants you to run something yourself. The prompt and
the `!` are not part of what runs.

**Run with !** uses a feature of Claude Code itself: a line that starts
with `!` is run in a shell instead of being sent to the model, and the
command and its output are written into the conversation, so Claude sees
them on its next turn. The app asks the daemon to type `!` into the
session, wait for the terminal to show its shell prompt, then type the
command and press Enter, exactly what you would do at the keyboard. The
chat shows the result as a command block: the command line, then its
output, then any errors. Because `!` only works while the session is
waiting at its prompt, the action is greyed out while Claude is working,
and if the terminal does not switch to its shell prompt within a second or
two the daemon takes the `!` back and tells you the session is busy or has
unsent text in its input box. The action is offered only for blocks whose
lines are plain commands (no heredocs, no line continuations); several
lines are joined with `&&`.

**Run in a window** is for long commands, multi-line blocks, or a session
that is busy. The daemon opens a new window in the session's tmux session
(a new tab in its Crabitty session), without showing it to anyone looking
at the session, runs the command there and streams the last lines into a card under the
session header, with **Stop**, **Open window** and **Dismiss**. **Open
window** shows that window in the terminal view while the command runs;
**Back to session** returns to the session's own pane. When the command
exits, the daemon types one message into the session with the command, the
last 120 lines of output and the exit code, so the result reaches Claude
the same way a pasted message would. If the session was busy, Claude Code
queues that message as the next turn and the card says so. Switch **Send
output to the session** off in the confirmation to keep the output on the
card only. The finished window or tab stays, named `ph-run-` and the run's
id, for ten minutes and is then closed; **Dismiss** closes it at once. Apart
from a [close you ask for](#closing-sessions-and-terminals), the daemon only
closes what it opened itself. The card keeps the output
either way.

A read-only session takes no typed input, so **Run with !** is unavailable
there. **Run in a window** still works: the command runs in a terminal
session of its own, named `ph-run-` and the run's id, in the session's
folder. Its output stays on the card and is not sent
to the agent.

Both actions run with your account on the machine, exactly as typing into
the terminal would; the daemon logs every run with the device that asked
and the exit code, and `porthole status` lists the last ten.

**Typing into the window.** With **Open window** on screen, the row under
it types a line into the command's window and presses Enter, and the key
bar presses keys there (Enter, Ctrl-C, the arrows, `y`, `n`): enough to
answer a "yes/no" from `ssh` or to stop a pager. None of it goes to the
agent, and no draft is kept.

A command that asks for a password (`sudo`, `ssh`) writes its prompt to the
terminal, not to its output, so the card shows no prompt. The daemon sees
that the window is reading a line it does not show, and the card says
**Waiting for a password** with **Enter password**; the key button beside
the input row opens the same entry. What you type there is hidden, is sent
once and is kept nowhere. The daemon types it only while the window is
still reading a hidden line and refuses otherwise, since a password typed
at any other moment would appear in the window, in the saved output and in
what is sent to the agent. **Run with !** cannot be given a password at
all: Claude Code runs that command without a terminal. Use **Run in a
window** for a command that will ask. How the password travels is in
[Security](../reference/security.md#what-a-phone-can-do).

Runs are written to disk, so a command that restarts the daemon itself (a
rebuild followed by `porthole install`) is picked up by the new daemon: it
finishes the card, sends the output to the session if you asked for it, and
closes the window after ten minutes. A card marked "recovered" went through
that. **Full output** on a finished card shows the whole log.

## Images and files

Files travel both ways between the phone and the machine, and never anywhere
else.

### Sending files to an agent

The attach button in the message box offers **Camera**, **Photos and
videos** and **Files**. Pick up to ten; each uploads to the daemon with its
progress shown, and your message gets one line per file with its path on the
machine: `Attached image: …` for a picture, `Attached file: …` for anything
else. The agent reads the file from there, so you can hand it a screenshot,
a PDF brief, a recording or a video to cut.

Any kind of file is accepted, up to 250 MB each
(`[files] max_upload_mb` in the [configuration](config.md)). Video straight
from a phone camera at 1080p runs 60 to 130 MB a minute, so the limit is
two to four minutes of it; a clip exported for social media is far smaller,
usually 10 to 60 MB a minute. Photos from the camera or the library are
scaled to 2048 pixels on the long side first. Uploads live under the daemon's state directory in
`uploads/`, readable only by your user, and are removed after seven days.

**New session** has the same button under the first prompt. The files go up
before the session starts and are named at the end of its first prompt.

### Opening what an agent made

- Images in the transcript are shown inline: what you pasted in the terminal
  and what Claude looked at with its Read tool. Tap one to view it full size.
  Images over 1.5 MB are listed by size instead of shown.
- An image an agent refers to by path, or embeds in markdown, is fetched
  from the machine and shown inline.
- A video, audio file, PDF or text file an agent names by path gets a tile
  under the message with its name and size. **Download** fetches it to the
  phone, showing progress; an interrupted download carries on where it
  stopped. **Open** then hands it to the phone: Quick Look on iOS, the app
  you choose on Android. Porthole has no video player of its own. Markdown,
  text, CSV, JSON and log files up to 2 MB open inside the app.
- A link in a reply is tappable: a web address opens in the browser, and a
  link to a file opens that file the same way.

The copy on the phone sits in the app's temporary storage, which the system
clears when it needs room.

The path has to be one the daemon serves. By default that is: the session's
own folder (text files in its hidden folders excepted), its scratch space,
the uploads, and any picture, video, audio,
PDF or text file under your home directory or `/tmp` that is not inside a
hidden folder. `[files] roots` in the [configuration](config.md) changes the
last part; [what a phone can read](../reference/security.md#what-a-phone-can-read)
has the exact rule. A path the daemon will not serve stays plain text in the
chat.

A daemon older than this feature takes one image of up to 10 MB at a time
and serves images only; the app then offers just that.

## Subagents

When Claude Code hands work to a subagent (its Agent tool), the CLI writes
that agent's transcript to its own file next to the session's. The daemon
reads those files, so a session with subagents shows a strip under its title:
"3 agents · 2 working · 190k tokens". Tap it for the list: each agent's type,
what it was asked to do, how long it has run, tokens in and out, tool uses and
its last line of output. Open one to read its transcript as it is written.

OpenCode's subagents are listed the same way, by the agent that ran them
(Explore, General, or one of your own) and their task, without the token
and tool counts.

Subagents run inside the session's own process and have no input of their
own, so the agent view is read-only. To steer one, message the session;
**Message the session** on the agent view puts an opening line in the
composer for you. When a background agent finishes, the session's chat shows
one line with its summary, tokens, tool uses and duration.

The session's own token total (without its agents) appears at the end of the
header line once the daemon has read it.

## Reading the states

A session row shows a glyph and a word for what the agent is doing. The
colours mean one thing each: blue is working, amber is waiting for you,
green is ready, grey is over, and crimson is reserved for errors.

| Glyph | Label | Meaning |
|---|---|---|
| spinning ring | working | The agent is in a turn, or a subagent is working for it. With subagents the label counts them. |
| filled question mark | needs your answer | A multiple-choice question is open. |
| filled question mark | question at the machine | A multiple-choice question is open in a read-only session. The app shows it; the answer has to be given at the machine. |
| shield | needs approval | A permission prompt is waiting. |
| checklist | plan ready to approve | Plan mode has written a plan and asks how to proceed. |
| speech bubble | waiting for you | The agent asks for something the app has no card for. Answer it in the terminal. |
| check | ready | The turn is over and nothing is asked. "ready · 2 shells" says that background commands the agent started are still running. |
| stop | ended | The CLI exited. **Resume in tmux…** or **Resume in Crabitty…** restarts it. |
| eye (trailing) | read-only | Not in tmux or a Crabitty window, so the app can watch but not type. |
| crimson corner mark | blocked … | Auto mode refused an action in the last 15 minutes. |

Machines use a different set: a link for online, a spinning sync for
connecting or reconnecting, a broken link for offline (crimson when every
address failed its last check), and a warning sign for "pair again". The
same table is in the app under the **(i)** button on the home screen.

## Status and attention

Each session carries a status: `idle`, `busy`, `waiting_permission`,
`waiting_input`, `exited` or `unknown`. Sessions that need you sort to the top
of the home screen.

A machine with more than three running sessions shows them in three groups.
**Needs you** comes first. **Working** is in the order the sessions were
started, the latest first, so a row stays where it is while its agent
works. **Ready** is in the order the agents finished, the latest on top:
the session at the top of Ready is the one that most recently stopped, even
if it was started days ago. The time on each row is when its last turn
ended.

A session is working while its agent is in a turn, and while a subagent is
working for it ("working · 1 agent"). A shell command the agent started in
the background does not count: it is as often a watcher, a poll loop or a
development server as it is work, and it can outlive the work by days. Once
the turn is over the session is ready, and the row says how many such
commands are still running: "ready · 2 shells". The number is read from the
terminal; for a read-only session the row says "ready · shells". If the
command reports back, the agent wakes by itself and the session is working
again.

Notifications follow three rules. They are sent only for sessions you opened
from the phone in the last seven days (viewed in the app at least once), and
for sessions started from the app with **New session**. They are sent only when the session needs you: a permission prompt, a
question, or a turn that has finished and is waiting for your next message.
Each of those sends one notice per wait; a new message from you starts the
next wait. A turn that ends while subagents or background commands are still
running is not finished for this purpose, even though the session already
shows as ready: the notice waits until that work is done and the
session has stayed idle for a moment, and if the work wakes Claude again
nothing is sent. A background command that is still running after 30 minutes
is no longer waited for. Sessions running in your own terminals that you never
opened in the app stay silent.

With **Notify while connected** on, the app raises those notices itself while
it is open, and on Android also in the background when **Stay connected in the
background** is on. For notifications while the app is closed, see
[Push notifications](push.md).

## Multiple machines

Pair the phone with each machine. Each runs its own daemon with its own
pairing. The app merges their sessions into one list and lets you filter by
machine.

## Accounts and usage

**Accounts & usage** has a section for each agent found on the machine: who
is signed in, how much of the account's allowance is used where the agent
has one, and how many tokens its sessions used. An agent nobody is signed in
to and that was never used has no section, and a tool that is not installed
is not mentioned.

### Claude Code

The daemon asks Claude Code who is signed in (`claude auth status`, which
answers from its own files) and shows the account, the organisation and the
plan. Each session is tagged with the account of the home it runs from.

The five-hour and weekly allowances come from one of two places:

- **The status line.** Claude Code tells its status line command, and
  nothing else, how much of a plan's allowance is used. Run
  `porthole install-statusline` on the machine and Porthole's command
  becomes the status line and passes the figures to the daemon. A status
  line you already have keeps working: Porthole's command runs it and shows
  what it prints. Without one, a short line with the model, the folder and
  the two figures is shown. The figures arrive with each reply, so the page
  says how old they are; a session has to be started after the install, and
  they appear after its first reply. `porthole uninstall-statusline` puts
  back what was there. Like hooks, this is never installed unasked.
- **[claude-swap](https://github.com/ZerkerEOD/claude-swap).** If it is on
  the machine's `PATH`, the daemon reads its cached account list, and the
  page shows every account it manages with its allowances. Its figures are
  used for the accounts it lists. Turn this off with
  `[cswap] enabled = false` in [config.toml](config.md).

A login with a key instead of a plan has no such allowance, and the page
says so.

### Token counts

The daemon adds up the tokens each agent's sessions used from the agent's
own session files: input, output, cache read and cache written, the number
of replies and of sessions, for today, the last 7 days and the last 30, in
all and by model. The counts are kept in the daemon's state directory, so
they survive a restart and outlast the session files, which Claude Code
removes after a month. On its first run the daemon reads the session files
of the last 45 days; the page says so while that is going on.

This needs no account, so it is what an [agent of your own](config.md#agent-your-own-agents)
shows: an agent pointed at your own model server has no login and no
allowance, and its section is its token counts. With `price_in` and
`price_out` set for it, the page also shows what the tokens come to. That is
an estimate from the counts, not the server's bill.

Token counts cover Claude Code and the agents built on it. Days are cut at
midnight in the machine's time zone.

### The other agents

The other agents each get a section when someone is signed in. When you
open the page, the daemon asks each agent's own CLI for the account's
current usage and keeps the answer for five minutes; pulling the page down
asks again (at most every 30 seconds). Each section says whether its figures
are **live** or **from files**, and how old they are. Nothing is asked while
nobody is looking at the page.

| Agent | Account | Live usage | Without it |
|---|---|---|---|
| Codex | the address in its sign-in file | The 5-hour and weekly limits and the plan, as the service has them now: the same figures as the usage page on the web, whichever of Codex, ChatGPT Work or another surface used them. The daemon runs `codex app-server` and makes one request. | The limits Codex last wrote to a session file on this machine, which can be months old. Once their windows have reset the page says so and draws no bars. |
| Copilot | the GitHub login | Each quota of the plan (premium requests, chat, completions), what is left and when it resets, for the whole account. The Copilot CLI has no command for this, so the daemon runs `gh api /copilot_internal/user` with the GitHub CLI, which needs `gh` installed and signed in as the same account. | The AI credits and premium requests its CLI sessions on this machine have used since the first of the month. Copilot in an editor or on another machine is not in that figure. |
| Antigravity | the address its CLI last signed in as, from its log | The weekly and 5-hour limit of each model group. The CLI shows these only in its `/usage` view, so the daemon starts `agy` in a terminal session nobody is looking at, in an empty folder of its own, opens that view, reads it and ends the session. No prompt is sent. This takes about six seconds and is kept for fifteen minutes. | None: the CLI keeps no copy of its quota. |

The daemon holds no credential for any of this and calls no service
itself: each tool signs its own request. If a tool cannot be asked (not
signed in, offline, an older version), the section keeps the figures it
had and says why. To go back to files only, set `live = false` under
`[accounts]` in the [configuration](config.md).
