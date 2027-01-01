# Troubleshooting

Start with `porthole doctor` and `porthole status` on the machine. Daemon logs: `journalctl --user -u porthole -f` on Linux,
`~/Library/Logs/porthole.log` for the launchd agent on macOS, or run `porthole serve
--log-level debug` in a terminal.

## Pairing and connecting

**`porthole pair` says "no VPN or private address is bound"**
:   The daemon found nothing but loopback to listen on. Bring the VPN up (or
    join the Wi-Fi) and restart the daemon; `listen = ["auto"]` picks up
    private and VPN addresses at start.

**The app cannot reach the machine**
:   The phone needs a private route to the host shown by `porthole pair`: the
    same network, or the VPN connected on the phone too. The daemon refuses
    connections from public addresses. Run `porthole status` on the machine:
    it lists the bound addresses with their kind (lan or vpn) and the recent
    connection attempts. If the phone's attempts do not show up there, the
    traffic is not reaching the daemon: wrong address, wrong network, or a
    firewall. `porthole doctor` reports an active host firewall and prints
    the command that opens TCP port 7433 (or your `port`). VPN traffic often
    bypasses the host firewall; LAN traffic does not.

**The VPN address times out while the LAN address works**
:   The phone's VPN client must be a peer of the same network as the machine,
    with a policy that lets it reach this peer. `porthole status` shows whether
    any attempt arrived from the VPN range; if none did, the phone has no
    route to that address. With NetBird, the phone must appear in
    `netbird status --detail` on the machine, under the same controller. The app
    keeps working over the LAN address and shows the VPN address as
    unreachable under **Machines**.

**"Certificate fingerprint mismatch"**
:   The daemon's certificate changed because its state directory
    (`~/.local/state/porthole/`) was deleted or the daemon moved to a new
    machine. Forget the machine in the app and pair again.

**The pairing code is rejected**
:   Codes are single use and expire after two minutes. Five wrong attempts in
    a minute lock that source address out for a minute. Run `porthole pair`
    again.

**A phone was lost**
:   `porthole devices` then `porthole devices revoke <id>`. Its connections
    close within a second and its token stops working.

## Sessions

**A session is read-only**
:   Only sessions running inside tmux or a Crabitty window can be controlled.
    Start them with `porthole wrap claude` (or `codex`, `antigravity`, `copilot`, `opencode`), in a Crabitty window,
    or from the app's **New session**. A finished session can be restarted in
    a terminal with **Resume in tmux…** or **Resume in Crabitty…**. An agent in
    a Crabitty window that still shows read-only: run `porthole doctor`,
    which says when the installed Crabitty or its running service is too old
    (restart Crabitty after an upgrade), and check that the window was not
    opened with a one-off command or its own configuration file, which makes
    an ordinary window.
    See [Sessions](../guide/sessions.md#controllable-or-read-only).

**A session is missing**
:   The daemon reads `~/.claude/projects`, `~/.codex/sessions`,
    `~/.gemini/antigravity-cli/brain` and `~/.copilot/session-state`. A CLI
    using another `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `COPILOT_HOME` is found
    while it runs;
    add the directory to `profiles` in config.toml to watch it always. Check
    `porthole sessions`.

**A session started from the app stays "starting"**
:   The agent is waiting at something it asks before it starts. For Claude
    Code that is **Trust this folder?**, asked once for a folder it has not
    seen and at every start in your home folder. From daemon 0.4.2 it is a
    card on the starting session. With an older daemon, open the terminal
    the session was started in on the machine (its session is named
    `ph-claude-` and an id) and answer it there.

**An OpenCode session is missing**
:   OpenCode's sessions are read from `~/.local/share/opencode/opencode.db`.
    OpenCode started from a wrapper (a sandbox, for one) keeps its database
    elsewhere, and unlike the other agents the running process does not say
    where: list the folder under
    [`[opencode] profiles`](../guide/config.md#opencode). `porthole doctor`
    lists the folders it reads and says **NOT READ** for a database from a
    version of OpenCode it does not know; Porthole reads OpenCode 2. A
    terminal interface that has not been given a prompt yet has no session,
    and shows as starting until it has. With two OpenCode windows in one
    folder, started outside the app, the daemon can only work out which
    shows which session: after a daemon restart the two may be swapped
    until each is used again.

**An OpenCode request or question does not appear, or a switch is refused**
:   Those go through OpenCode's own server on `127.0.0.1`. The daemon finds
    it from the running process, so it has to run as the same user, and a
    server in a network namespace of its own cannot be reached: a sandbox
    has to share the host's network for this. "cannot be reached through
    its own service" in the app means exactly that; the session is still
    shown and typing still works. A model or variant is refused when the
    session's server does not list it: a server lists the services it has a
    key for, so one started without a key does not offer that service's
    models. "OpenCode did not switch the session" means its server took
    the request and the session's record did not change; the daemon's log
    has the reason for every mode, model and effort request
    (`journalctl --user -u porthole | grep "not changed"`). See
    [OpenCode](../guide/sessions.md#opencode).

**OpenCode's window shows another model than the app**
:   The app shows the model OpenCode recorded for the session, which is
    what a prompt from the app runs on. The window keeps its own selection
    and writes it to the session only with a prompt typed there, and it
    opens on the `model` set in `opencode.jsonc`. Pick the model in the app
    to set the session and the window together, or set the default you
    want in `opencode.jsonc`.

**A session of my own agent shows as Claude**
:   Claude Code run from another home against your own server is plain
    Claude to the daemon until an
    [`[[agent]]` table](../guide/config.md#agent-your-own-agents) names that
    home. Restart the daemon after adding it. `porthole doctor` lists each
    agent and says when one was left out: a home whose `projects` directory
    is a link into `~/.claude` keeps its sessions there and cannot be told
    apart from Claude Code.

**My agent does not start from the app**
:   The session is started by the `launch` command in its `[[agent]]` table,
    with the CLI's flags after it. Attach to the terminal session to see
    what it printed. The usual causes: a fish launcher without `"--"` as its
    last element, so fish reads the flags as its own; a launcher that does
    not pass its arguments on; or one that needs something from your login
    shell (a key store, a variable) that the daemon's terminal does not have.

**The ready sessions are not in the order they finished**
:   They are ordered by each session's last turn. Daemon 0.3.1 and older
    lost track of that for a session Claude Code had compacted while idle,
    and showed it with the date it was started. Update the daemon.

**No repositories in New session**
:   Nothing has been recorded and no session has run anywhere yet. Run
    `porthole add` inside a repository, or `porthole add --workspace ~/code`
    for a folder of them, then check `porthole repos`.

**Permission prompts do not appear on the phone**
:   Without hooks, a prompt is read off the terminal, so the session has to
    be [controllable](../guide/sessions.md#controllable-or-read-only): a
    read-only session's prompt is announced but answered at the machine. With
    the optional hooks, they apply only to sessions started after
    `porthole install-hooks` ran; restart the session. A held prompt also
    falls back to the terminal after `permission_timeout_s` (60 s) with no
    answer, so an old prompt may already have been answered at the keyboard.

**A session says "needs approval" but there is no approval to answer**
:   The app shows "An approval is waiting in the terminal". The prompt is
    open on the machine, and the daemon could not hand it to the phone: with
    hooks nobody answered within `permission_timeout_s`, and after that (or
    without hooks) the prompt is read off the terminal screen. A terminal
    window too small to show the prompt cannot be read; a panel squeezed to
    one or two rows is the usual case. Make that window taller on the machine
    and the approval appears in the app, or tap **Open terminal** and answer
    it there.

    If it happens with every approval, compare versions: Claude Code 2.1.358
    redrew its dialogs, and daemon 0.4.0 and older cannot read them. Update
    the daemon. Until then, answer in the terminal view; approvals the hook
    holds while the session is open in the app still arrive as cards.

**A session says "working" although its agent has stopped**
:   With daemon 0.4.0 and older this happens whenever the agent left a
    command running in the background: Claude Code reports the session as
    busy until that command ends. A newer daemon shows such a session as
    "ready · 2 shells". It needs the record Claude Code keeps for each of its
    processes (`sessions/<pid>.json` in its configuration directory); a
    session without one still reads as working while the command lives. A
    session whose subagent is still running is working, and says
    "working · 1 agent". To end a command that is no longer needed, open the
    terminal: the bar under the input box says "↓ to manage", which opens
    the list of what is still running.

**A session shows the wrong status**
:   The daemon logs every status change with its cause. On Linux:
    `journalctl --user -u porthole | grep msg=status`. A line reads
    `msg=status session=claude:… from=busy to=idle via="hook Stop"`; `via` is
    a hook event, `scan` (the three-second reading, with what Claude Code
    itself reported) or `screen`.

**Hooks are installed but nothing arrives faster, or `doctor` says "NOT WORKING"**
:   The hooks name the path of the `porthole` binary they were installed
    from. If that file was moved or deleted (an install run from a download
    or build folder that is gone, for example), the agent runs a command that
    is not there and reports nothing. Porthole keeps working from its own
    readings, a few seconds slower. `porthole doctor` prints the path the
    hooks run. `porthole install-hooks` points them at the current binary;
    `porthole uninstall-hooks` removes them.

**Run with ! says the session is busy, has unsent text, or has messages queued**
:   `!` only enters Claude Code's shell mode when the session is waiting at
    its prompt with an empty input box and nothing queued. Wait for the turn
    and the queued messages to go through, or open the terminal view and
    clear anything typed there, then try again. If the session is busy for a
    while, **Run in a window** runs the command anyway and sends the output
    into the session when it exits.

**A message I sent from the phone is not in the chat**
:   If Claude was busy, the CLI queued it; the chat shows it as a faded
    "Queued" bubble until the turn ends. If the bubble says "Could not
    send", the daemon could not type into the pane; the reason is on the
    bubble and **Retry** sends it again. A message that shows neither way
    was typed into a terminal the app is not following; check the terminal
    view.

**A run card stays on "running", or the terminal shows a dead window**
:   The daemon that started the run has restarted, usually because the
    command itself reinstalled it. The new daemon picks the run up from
    disk, finishes the card and sends the output if asked; the card then
    says "recovered". A window or tab whose command has ended stays for ten
    minutes and is closed by the daemon; the app never follows a dead window,
    so use **Full output** on the card instead.

**Session status stays "unknown"**
:   The status is read every three seconds: from `claude agents --json` for
    Claude Code, and from the session's transcript for the others. A Claude
    Code build too old to have `claude agents` reports nothing that way;
    update it, or install the [hooks](../guide/sessions.md#hooks-optional).
    A Codex, Antigravity or Copilot session shows "unknown" until its
    transcript records the start or the end of a turn.

**No allowance figures for Claude Code**
:   The page shows who is signed in and the token counts without any setup.
    The five-hour and weekly figures need one of two things. Run
    `porthole install-statusline` on the machine, then start a new session:
    the figures appear after its first reply, and only for a login to a
    plan. Or install [claude-swap](https://github.com/ZerkerEOD/claude-swap),
    which must be on the daemon's `PATH`; the systemd unit and launchd agent
    set a fixed `PATH`, so edit it if cswap lives elsewhere, and
    `[cswap] enabled` must not be `false`.

**The token counts look too low**
:   On its first run the daemon reads the session files of the last 45 days
    and says so on the page while it does. Sessions older than that, and
    sessions whose files were already removed, were never counted. Days are
    cut at midnight in the machine's time zone, not the phone's.

## Notifications

**Nothing arrives while the app is closed**
:   Direct notifications need the app open (or, on Android, **Stay connected
    in the background**). Everything else needs a push relay: a relay URL in
    **Settings → Push relay**, `[push] relay_url` set on every machine, and
    the daemon restarted afterwards. See [Push notifications](../guide/push.md).

**"Relay: not active"**
:   The relay answered 402: the credential in your relay URL is not active
    (lapsed, unknown, or mistyped). Check it with whoever runs the relay; for
    the hosted relay that is <https://zerkersec.io/supporter>.

**"Relay: could not verify"**
:   The relay could not be reached. The app keeps using its last grant and
    retries; **Re-check** forces a retry now.

**"Apple has not issued this phone a push token yet"**
:   The app asks Apple for a push token the first time you save a relay URL,
    and Apple can take a few seconds. Make sure the phone is online, then
    save the URL again. TestFlight build 1 never asked Apple for a token and
    fails here every time; update the app.

**Relay is connected but one machine never pushes**
:   That daemon has no `relay_url`, or the machine is muted under
    **Machines**. The daemon refuses push registrations until the URL is set
    and it is restarted.

**There is no Push relay field in Settings**
:   This build was made without the Firebase options, so it cannot receive
    push at all. Install a store build, or build with
    `--dart-define-from-file=dart_defines/store.json`.

**iOS alerts arrive late or not at all without a relay**
:   iOS suspends the connection shortly after the app leaves the foreground. See [iOS background behavior](ios-background.md).

## The daemon

**"refusing to run as root"**
:   Run the daemon as the user who owns the sessions. The service files do
    this already; do not wrap them in `sudo`.

**"listen ... is a public address; refusing"**
:   An explicit `listen` entry is a public IP. Use a private or VPN address
    instead. `--allow-public-bind-i-understand` overrides the check; see
    [Security](security.md).

**The service does not come back after a reboot (Linux)**
:   User services only run while you are logged in unless linger is enabled:
    `sudo loginctl enable-linger "$USER"`. `porthole install` tries this and
    prints the command if it could not.

**`claude` or `codex` not found by the daemon but fine in a shell**
:   The service runs with a fixed `PATH` (`~/.local/bin`, `/usr/local/bin`,
    `/usr/bin`, `/bin`, plus `/opt/homebrew/bin` on macOS). Add the directory
    your CLI lives in to the unit's `Environment=PATH=…` line (Linux) or the
    plist's `PATH` (macOS), or point `binary` in config.toml at the full path.

**Changes to config.toml do nothing**
:   Only `repos.toml` and `workspaces` reload live (on `SIGHUP` or when
    `porthole add` runs). Everything else needs
    `systemctl --user restart porthole`. See [Reloading](../guide/config.md#reloading).
