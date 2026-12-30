# Security

This page describes how Porthole secures the paths between the phone, the
daemon, the agent CLIs and the optional push relay. The pairing steps are in
[Pair a phone](../getting-started/pairing.md) and the push setup is in
[Push notifications](../guide/push.md).

## Components and boundaries

The phone app talks to the daemon over a WebSocket on a LAN or VPN address,
with TLS 1.3 and a self-signed certificate the app pins at pairing. The daemon
runs as the user who owns the agent sessions and refuses to start as root. It
reads agent transcripts from disk, receives hook events over a local unix
socket, drives terminals through tmux and Crabitty, and, when a relay URL is configured,
posts encrypted notices to the relay, which forwards them through FCM. The
phone and the hook process cross a boundary (the pinned certificate with the
device token, and the socket file permission); the daemon and the user's
terminal panes and transcript files do not, since the daemon has the same
access as the user. The daemon reaches Crabitty only by running the
`crabitty` command as that user, which Crabitty's session service accepts
from the same account on the same machine and from no other.

```
[Phone app] ──wss, TLS 1.3, pinned certificate, bearer device token──┐
   (LAN or VPN address only)                                          ▼
                                                      [porthole daemon, runs as the user]
                                                        │        │           │
   transcript JSONL (read only) ◄───────────────────────┘        │           ├──► [tmux] send-keys, paste-buffer, capture-pane, kill-pane
   the agents' own session folders                               │           └──► [crabitty] send, capture, stream, new, kill
                                                                 │
   [agent CLI hook process] ──unix socket, mode 0600────────────►┘
                                                                 │
   [relay (Cloudflare Worker)] ◄──https {grant, ciphertext, collapse}──┘  (only when push.relay_url is set)
          │
          └──► [FCM] ──► [Apple or Google push service] ──► [Phone]
```

## Phone authentication

`porthole pair` asks the daemon over the local socket for a pairing code and
prints a QR code carrying the daemon name, the advertised addresses, the port,
the certificate fingerprint and the code. The code is 8 characters of base32
from 5 random bytes, valid for 120 seconds, and deleted on first use. The
daemon keeps only a SHA-256 hash of it in memory and compares hashes in
constant time. A source address that fails five times in one minute is refused
until the window passes. `POST /v1/pair` admits one request every two seconds
per source address, with a burst of ten, and ten a second across all sources,
with a burst of one hundred.

A successful pairing returns a device id and a 32-byte random token, base64url
encoded, sent to the app once. The daemon stores the token's SHA-256 in
`devices.json` (mode 0600, written through a temporary file and a rename)
under the state directory, `$XDG_STATE_HOME/porthole` or
`~/.local/state/porthole`, mode 0700. The app stores the token with the hosts,
port and fingerprint in the platform keystore. Every request carries
`Authorization: Bearer <token>`; a WebSocket client may instead pass it as the
subprotocol `porthole.token.<token>`. Tokens do not expire. `porthole devices`
lists paired devices and `porthole devices revoke <id>` removes one; the daemon
closes that device's open connections within one second, and the app treats
the next 401 as a revocation and asks the user to pair again.

On first run the daemon generates an ECDSA P-256 self-signed certificate valid
for ten years and writes `tls.crt` and `tls.key` to the state directory with
mode 0600. The fingerprint in the QR code is the base64url SHA-256 of the
certificate's DER encoding. The app builds its TLS context with no trusted
roots and accepts a certificate only when its fingerprint matches the stored
one; a different certificate fails the handshake and the app reports
"Certificate changed. Pair again." The daemon accepts TLS 1.3 only. Deleting
`tls.crt` and `tls.key` and restarting the daemon rotates the certificate, and
every phone must then re-pair.

## Network exposure

With the default `listen = ["auto"]` the daemon binds every loopback,
link-local IPv4, RFC 1918, CGNAT (100.64.0.0/10) and IPv6 ULA address on an
interface that is up, plus every address on an interface whose name starts
with `tailscale`, `wg`, `utun`, `tun`, `nebula` or `zt`; interfaces named
`docker`, `br-`, `veth`, `virbr`, `lxc`, `cni`, `flannel` or `podman` are
skipped. 127.0.0.1 is always bound, the list is re-evaluated every ten seconds
so a VPN interface that appears later is picked up, and the default port is
7433. An explicit listen address outside those ranges is refused at startup
unless `porthole serve` is given `--allow-public-bind-i-understand`.
Independently of binding, every accepted request is checked against the same
address classes and a public source address receives 403 unless that flag is
set. Without a valid token a caller reaches only `POST /v1/pair`; every other
route returns 401 with an empty body.

The control socket `porthole.sock` lives in `$XDG_RUNTIME_DIR/porthole` (or
`run/` under the state directory when that variable is unset), with the
directory at 0700 and the socket at 0600. It carries the CLI commands (pair,
devices, revoke, status, config reload) and the hook events, with no
authentication beyond the file permission: any process running as the same
user can use it, which equals that user's shell access.

## What a phone can do

Every paired phone holds the same rights; there are no per-device scopes. Over
the WebSocket a phone can:

- list sessions, including title and working directory, and subscribe to the
  transcript events and the terminal screen of any session the daemon discovers;
- page through transcript history (the daemon only reads transcript files);
- send text to a session that has a pane in tmux or Crabitty. The daemon
  passes the text to tmux's `send-keys -l` (or `set-buffer` and
  `paste-buffer` for multi-line text) or to `crabitty send` (after `--`, or
  on standard input for a paste) as a separate argument, never through a
  shell, and takes the pane id from its own session list rather than from
  the client;
- press named keys from a fixed allowlist (Enter, Escape, arrows, C-c and the
  like) or single printable characters, up to 32 per message;
- type text and press those keys in the window of a command it started
  with **Run in a window**, while that command runs;
- give such a command a password. This is the one thing a phone sends that
  the daemon treats as a secret: it is one line of at most 1024 bytes; the
  daemon reads the settings of the window's terminal itself and types the
  password only while that terminal takes a line without showing it (echo
  off, line mode: what `sudo`, `ssh` and `read -s` set), refusing otherwise;
  it hands the password to tmux (`load-buffer -`, then `paste-buffer -d`,
  which deletes the buffer) or Crabitty (`send --paste -`) on standard
  input, never as an argument, because every user of the machine can read
  the arguments of a running process; and it writes neither the password
  nor its length to its log, its run records or anywhere else. The app does
  not show it, keeps no draft of it and does not send it again by itself.
  It crosses the network inside the same pinned TLS connection as
  everything else;
- answer a pending permission prompt with allow or deny. Where the hooks are
  installed, the daemon holds the hook open while a phone subscribes to that
  session, for `hooks.permission_timeout_s` (default 60), or, when no phone
  is watching, the session was opened from a phone and no terminal is
  attached to it, for `hooks.permission_timeout_detached_s` (default 300). It
  gives each prompt a random id and accepts an answer only for an id that is
  still pending. After the wait the hook returns no decision and the terminal
  prompt appears as usual;
- list every tmux and Crabitty session of the user, with or without an
  agent in it: its name, its windows or tabs, and for each pane the program
  running, its working directory and its title, with control characters
  removed;
- close a pane, the window or tab that holds it, or a whole terminal
  session, which ends the programs in it, an agent or not. For an agent
  session the daemon first checks that the pane still holds that agent's
  process. For a pane from the list the phone must return the token listed
  with it, which stops matching once the pane, its session or its program
  is another one. The daemon names what to close by the terminal's own ids,
  never by a name the phone sent, and refuses the session it uses to read
  an account's usage. An agent whose pane was closed and which still runs
  is sent SIGTERM after two seconds and SIGKILL three seconds later, and
  only while its process id still names the same process. On Linux,
  Crabitty itself ends what is left in a closed pane after two seconds;
- start a session, in tmux or Crabitty. The daemon builds the argv itself from the configured
  binary, the `--resume`, `--permission-mode` and `--model` values (at most 64
  characters each, letters, digits and `-_.:[]` only), an effort from the
  agent's own list, and the prompt after `--`. The directory passes `insideWorkspace` in
  `daemon/internal/core/registry.go`: after symlink resolution it is inside a
  configured workspace or an added repository, or it is exactly a directory an
  agent session has already run in;
- change the model or reasoning effort of a running session. The daemon
  types a fixed command with one value, a plain name of at most 64
  characters or an effort from the agent's list, and only at the agent's
  prompt;
- send a file to the machine and read certain files from it, described under
  [What a phone can read](#what-a-phone-can-read);
- look at the account view, which makes the daemon run each agent's own
  CLI to ask for the account's usage; see
  [Account usage](#account-usage);
- register or clear its push grant.

Per connection the daemon reads at most 64 KiB per message, allows 60 messages
per second with a burst of 120, admits four connections per device, and
coalesces screen snapshots per session so a fast terminal cannot queue
unbounded output.

A stolen phone or token therefore reads code and conversations, types into
running agents, answers their permission prompts, starts new agents in the
allowed directories, and sees and closes the user's tmux and Crabitty
sessions, from any address that reaches the daemon. There is no
second factor; the mitigation is `porthole devices revoke`, which takes effect
within a second, and keeping the daemon reachable only over the VPN.

The daemon does not change the configuration of the agent CLIs on its own:
`porthole install` leaves it alone, and the hooks are installed only by
`porthole install --hooks` or `porthole install-hooks`. Without them the
daemon reads status and prompts from the CLIs' session files, from
`claude agents --json` and from the terminal screen.

Where they are installed, hook events arrive through `porthole hook`, which
is registered for the session, prompt, stop, notification, permission and
model-switch events,
and through the Codex `notify` program `porthole codex-notify`, which only
reports completed turns. Antigravity CLI calls `porthole hook` at the start
of a conversation, at each prompt and at the end of a turn; none of those can
approve anything. Copilot CLI's `permissionRequest` hook can: the daemon
answers it only with a decision from a paired phone, and with nothing at all
when no phone answered, which leaves the decision to Copilot's own prompt.
The daemon acts on a hook only when the transcript it
names, after symlink resolution, lies in the session folder of a watched
profile of that agent; otherwise it logs a warning and returns no decision.

## What a phone can read

Besides transcripts and terminal screens, a paired phone can fetch files by
path, so that a picture, video or document an agent wrote can be opened on
the phone. The daemon decides what is served; the app's own filtering is a
convenience.

A file is served only when all of this holds, checked on the real path after
symbolic links are resolved:

- it is a regular file whose extension is on a fixed list: images (`png`,
  `jpg`, `jpeg`, `webp`, `gif`, `heic`), video (`mp4`, `mov`, `m4v`, `webm`),
  audio (`mp3`, `m4a`, `wav`, `ogg`, `aac`, `flac`), `pdf`, and text (`md`,
  `txt`, `log`, `csv`, `tsv`, `json`, `html`, `htm`). A file with no
  extension is never served, nor a key, a database, a shell script, source
  code or a `.env` file;
- its name does not start with a dot;
- it lies in one of these places:
    - the daemon's uploads directory;
    - the scratch directory of the session the request names;
    - that session's working directory, unless the session runs in your home
      directory or above it. Text files there are not served from a hidden
      folder, so a project's `.claude/settings.local.json` or `.vscode`
      settings stay out; a screenshot in `.playwright-mcp` is served;
    - a folder listed in `[files] roots`, by default your home directory and
      `/tmp`, and then only when no folder on the way down from the root
      starts with a dot. That keeps `~/.ssh`, `~/.config`, `~/.gnupg`,
      `~/.aws` and each agent's own home (`~/.claude`, `~/.codex`,
      `~/.gemini`, `~/.copilot`), with the credentials they hold, out of
      reach. Under a root outside your home directory, such as the shared
      `/tmp`, only files owned by the daemon's user are served.

So with the defaults, a paired phone can read any picture, video, audio
file, PDF, Markdown, text, CSV, JSON, log or HTML file in a visible folder
of your home directory, whichever session it names. JSON and text files
outside hidden folders can hold secrets too (an exported service-account
key in `~/Downloads`, for example); the rule does not look inside files.
To narrow it, list only the folders agents write to, or nothing:

```toml
[files]
roots = ["~/Videos/marketing", "/tmp"]   # or [] for the session's own places only
```

The same phone can already type into an agent that runs as you, so this is
not a new level of access; it is a shorter path to the same files, and the
list above is what bounds it. Every fetch is written to the daemon's log
with the device and the path. Every refusal gets the same answer,
whether the file is missing, of another type or out of bounds, so a phone
cannot use the route to find out which files exist.

The file is opened with the kernel told to follow no symbolic link in the
resolved path (Linux 5.6 and later), so a folder swapped for a link between
the check and the read does not redirect it.

Uploads go the other way: a phone can store a file of any type and up to
`[files] max_upload_mb` (default 250 MB) in the daemon's state directory
under `uploads/`, mode 0600, under a name reduced to letters, digits and
`._-`. Nothing runs it; an agent reads it when a message names its path.
At most four uploads run at once, and files older than seven days are
removed. The daemon does not limit the total, so a paired phone can fill
the disk the state directory is on.

## Account usage

The account view shows each agent's limits as its service has them. The
daemon gets them without holding a credential and without calling a
service itself: it runs a program that carries its own sign-in, with fixed
arguments, and reads the answer. Nothing a phone sends reaches those
command lines; a phone can only cause the asking, by opening the page.

| Agent | What the daemon runs | What that program contacts |
| --- | --- | --- |
| Codex | `codex app-server`, one `account/rateLimits/read` request on its standard input, then it is stopped | OpenAI, as Codex does for its own status line |
| Copilot | `gh api /copilot_internal/user`, and only when its answer names the account Copilot is signed in as | GitHub's API, with the GitHub CLI's token |
| Antigravity | `agy` in a tmux or Crabitty session named `ph-usage-antigravity`, started in the empty directory `usage/antigravity` under the daemon's state directory; the daemon types `/usage`, reads the screen and ends the session | Google, as the CLI does when it starts |

Antigravity asks whether to trust the folder it is started in. The daemon
answers yes for that one directory, which it creates itself with mode 0700
and refuses to use unless it is empty, so the answer covers no file of
yours. The CLI then lists the directory under `trustedWorkspaces` in its
settings. No prompt is sent to any agent, so no conversation is created and
no quota is used.

Each program is asked at most once per `live_ttl_s` (five minutes by
default; Antigravity fifteen), a failure is not retried for a minute, and
each run is ended after at most 30 seconds if it has not answered. None of
these three is run while nobody looks at the page. `[accounts] live = false`
turns all of this off, and the view goes back to what the tools left in
their own files.

Claude Code is different in two ways.

**Who is signed in.** The daemon runs `claude auth status --json` for each
Claude Code home it watches, in the background: when it starts, when a
session starts or changes model, and otherwise at most every ten minutes.
The command prints the account, the organisation and the plan from Claude
Code's own files. It prints no token, and it contacts nothing. The daemon
runs it for one home at a time, with every `ANTHROPIC_*` and `CLAUDE_CODE_*`
variable of its own environment removed, and never for a home that does not
exist.

**Allowances.** The daemon does not ask for them at all. With
`porthole install-statusline`, Claude Code's status line command is
`porthole statusline`, which Claude Code itself runs and hands the figures
to. That command posts them to the daemon over the local socket, waits at
most 150 ms, and prints the status line; if the daemon is not there it
prints the line all the same. The daemon accepts them only for a session
kept in a home it watches, as it does for hooks, and stores the two
percentages and their reset times per account in `ledger/quota.json` under
its state directory. Installing changes one key, `statusLine`, in the home's
`settings.json`; what was there is remembered under `statusline/` in the
state directory and put back by `porthole uninstall-statusline`. With
claude-swap installed, its figures are used as before and it is claude-swap
that contacts the service.

**Token counts** are read from the agents' own session files and kept in
`ledger/ledger.json` under the state directory: totals per day and model,
and for each reply already counted a hash of its id, so that it is counted
once. Neither holds any text of a session.

## Your own agents

An `[[agent]]` table in the [configuration](../guide/config.md#agent-your-own-agents)
names a command that starts a session, `launch`. It is trusted like the
`binary` of a built-in agent: the daemon runs it as written, in the terminal
it starts, as you. Only the configuration file can set it. A phone that
starts a session of the agent supplies the same values it can for a
built-in one (a session id to resume, a permission mode, a model, an effort
and the prompt), each checked the same way and placed after the launcher,
the prompt behind `--`. The launcher is run without a shell unless it names
one, and a shell it names does not evaluate those values again.

The key your launcher gives the CLI stays with the launcher. The daemon
reads one variable of a running agent's environment, the one that names its
home, and nothing else of it. OpenCode is the one exception, described next.

## OpenCode's local server

OpenCode is not driven by keys typed into its terminal where that can be
avoided: its terminal interface is a client of a local server, and the
daemon asks that server. This is what the daemon reads and what it sends.

**The database.** Sessions are read from `opencode.db` in OpenCode's data
folder, and in the folders you list under `[opencode] profiles`. The
connection is read-only and refuses writes; the daemon never checkpoints
the database, changes its journal or opens it as immutable. Like any reader
of a SQLite database in write-ahead mode it maps the database's `-shm`
file, and may create that file when OpenCode is not running. Nothing read
is copied to another file.

**Which servers.** Only the server of a session whose data folder the
daemon watches is ever contacted. The folder is established by identity:
the server process holds `opencode.db` open, and that open file is compared
with the watched database, so a process in a sandbox that sees the file
under another path is matched correctly and one that merely has the same
path is not. An OpenCode process in a folder you have not listed is not
shown and its server is asked nothing.

**The address.** The port is a listening socket that the server process
itself owns, on `127.0.0.1`. The daemon connects to that address and port
whatever a URL would resolve to, uses no proxy and follows no redirect. A
server in a network namespace of its own cannot be reached and is not.

**The password.** OpenCode protects its server with a password it makes
itself: one per terminal interface started with `--standalone`, passed to
the server process in its environment, and one for the background service,
kept in `~/.local/state/opencode/service.json`. The daemon reads it from
there (the one variable `OPENCODE_PASSWORD`, or the one field of that
file), as the same user that runs OpenCode. It is kept in memory for as
long as that server process lives, is never written to disk or to the log,
and is never sent to the phone, the relay or anywhere but that server.

**The requests.** OpenCode's server does far more than the daemon uses: it
can write files, run commands and hand out stored credentials. The daemon
sends only the requests in a fixed table, and refuses any other before a
connection is made:

| Request | For |
|---|---|
| list the session's permission requests and questions | what the app shows as waiting |
| reply to one of them | **Allow once**, **Always allow**, **Reject**, and the answer to a question |
| send a prompt, interrupt | the input bar and **Interrupt** |
| set the session's agent, or its model and variant | the mode and model sheets |
| create a session | starting one from the app with a model, a variant or an agent |
| list agents, models and services, each time naming the session's folder | checking a name before it is sent, and the model list |

Session and request ids are checked for their form before they become part
of a path. The server accepts any agent or model name it is given and would
set one that does not exist, so the daemon checks a name against the
server's own lists first. Those lists are asked for the folder the session
is in, as OpenCode's own record has it, and never without one: the server
would answer for the folder it was started in, and load it to do so.

**What this adds to what a phone can do.** A paired phone could already
type into an OpenCode session in a terminal. Through the server it can also
answer a permission request or a question of a session that is in no
terminal the daemon types into, and choose **Always allow**, which OpenCode
saves as a rule for the project.

**The launcher.** `[opencode] launch` comes from `config.toml` only. What
the app sends follows it as OpenCode's own arguments: a session id of
OpenCode's form, and the prompt attached to its flag. A model, a variant
and an agent are never put on a command line.

## Push relay

Push is off until `push.relay_url` names an https URL. At pairing the app
generates an X25519 key pair and sends the public key; the daemon generates its
own pair, derives a 32-byte key with HKDF-SHA256 over the shared secret and the
info string `porthole-push-v1`, stores that key in `devices.json`, returns its
public key and discards its private key. The app derives the same key and
stores it in the keystore. On iOS, from app 1.2, a copy of the push keys and
the "Show session names" choice is kept in a second keychain item, in an
access group shared with the app's notification service extension, readable
after the first unlock and never leaving the device. Nothing else is shared
with the extension: not the pairing token, not the machine list.

A notice is a JSON object with the kind (permission, input or done), the
session key, the title clipped to 80 bytes, the daemon name and a timestamp.
The daemon seals it with XChaCha20-Poly1305 under the pairing key with a
random 24-byte nonce; the ciphertext is capped at 480 bytes. The relay, FCM
and the platforms carry only that ciphertext. The APNs alert the relay sends
is the fixed "A session needs your attention"; the text a user reads is
written on the phone, by the app on Android and by the app's notification
service extension on iOS, after the notice is opened there. The extension uses
no network. With "Show session names in notifications" off, the phone writes
a text without the title and the daemon name. `proto/testdata/push_vectors.json`
holds the test vectors the daemon, the app and the extension are checked
against.

The app obtains a grant with `POST /v1/grant`, sending a random device id it
generates, the platform, the FCM registration token, and the credential from
the relay URL's userinfo as a bearer token. The relay limits grant requests to
5 per minute per client IP, rejects device ids on its deny list, optionally
requires platform attestation (`ATTEST_MODE`; `android` verifies Play
Integrity, iOS verification is not implemented, so `all` refuses iOS), and
asks the entitlement service (an HTTPS endpoint sharing `ENTITLEMENT_SECRET`)
or, on a self-hosted relay, a static list of credential SHA-256 hashes whether
the credential is active. The grant is the JSON payload `{v, d, t, p, iat,
exp}` base64url encoded, a dot, and an Ed25519 signature over that encoding
made with a key held as a Worker secret; `GET /v1/pubkey` returns the
verification key. It expires at the end of the entitlement period or after 30
days, whichever is sooner. The app registers the grant with each daemon over
the WebSocket and renews it when fewer than three days remain.

The daemon posts `{grant, ct, collapse}` to `POST /v1/push` for each device
that holds a live grant and is not connected, at most once per device, session
and kind every 45 seconds; `collapse` is the first 32 hex characters of the
SHA-256 of the session key. The relay verifies the signature and expiry, checks
the deny list, enforces 10 pushes per minute per device id and 300 per day (a
KV counter that expires after two days), and forwards to FCM. A 400 or 404 from
FCM becomes a 410, on which the daemon drops the grant, as it does on 401 and
403. A 429 from either limit drops that push and keeps the grant.

At grant time the relay sees the relay credential, device id, platform, push
token and client IP; per push it sees the grant contents, the ciphertext, the
collapse digest and the time. It keeps no subscriber list; its KV namespace
holds the deny list (device ids the operator writes) and the daily counters.
Rotating the signing key invalidates every grant at once. A self-hosted relay
runs the same code with the static credential list in place of the entitlement
service; the encryption, grant format and limits are unchanged.

## Threat summary

| Threat | Control | Residual risk |
| --- | --- | --- |
| Public internet exposure | Bind and source-address policy admit only loopback, private, CGNAT, ULA and VPN addresses; public addresses need `--allow-public-bind-i-understand` | A host that sets the flag, or a VPN that admits strangers, exposes the daemon to anyone who can reach it |
| Stolen phone or device token | Token hashed at rest, kept in the phone keystore, revocable with `porthole devices revoke`, connections closed within a second | Until revocation the holder has every right a paired phone has; no second factor |
| Malicious prompt in a transcript driving the agent | Phone input is literal keystrokes; permission prompts reach the phone with tool name and input for a human decision | A prompt approved from the phone runs with the user's rights, as it would in the terminal |
| Relay compromise | Notices are encrypted end to end with a key the relay never holds; grants bind one device id and push token | The relay operator learns push tokens, device ids, timing and the per-session collapse digest, and can suppress or delay pushes |
| Hook tampering | Hook payloads are accepted only for transcripts under a watched profile; answers match a pending prompt id; a hook timeout yields no decision | Any process of the same user can connect to the socket and inject events, which equals that user's shell access |
| A paired phone reading files it should not | Fixed list of file types, no dotfiles or hidden folders, configured roots, ownership check outside the home directory, links resolved before the check | Any served type in a visible folder under a root is readable, including a secret someone saved as a JSON or text file there |
| Local user on the machine | State directory 0700, `devices.json`, `tls.key` and the socket 0600; the daemon refuses to run as root | The same user, or root, reads tokens, the push key and every transcript |
