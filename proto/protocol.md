# Porthole wire protocol v1

Transport: `wss://<host>:<port>/v1/ws`, TLS 1.3, self-signed certificate
pinned by SHA-256 of the DER leaf (base64url, no padding). Header
`Authorization: Bearer <device-token>`. Subprotocol `porthole.v1`.

Every frame is a JSON text message:

```json
{"type": "<name>", "id": "<optional request id>", "payload": { ... }}
```

Client requests carry an `id`; the daemon answers with `{"type":"result","id":...,"payload":{"ok":bool,"error"?:string,"data"?:any}}`.
Unsolicited daemon messages have no `id`. Max frame 64 KiB from the client, except `file.put`, which may be up to 16 MiB;
the daemon may send larger history pages (up to ~1 MiB).

## Pairing (HTTPS, no auth)

`POST /v1/pair` `{"code":"ABCDEFGH","device_name":"iPhone","push_key"?:"<b64 X25519 pub>"}` →
`{"device_id","token","name","version","protocol","push","push_pub"?}` (`push`: a relay is configured; `push_pub`: the daemon's X25519 key, when `push_key` was sent). The code comes from
`porthole pair` as a QR with URL `porthole://pair?d=<base64url JSON>` where the
JSON is `{"v":1,"name","hosts":[...],"port","fp","code","exp"}`. Codes are single
use, expire after 120 s, and five failures per minute per source address lock
that source out for a minute.

## Daemon → client

| type | payload |
|---|---|
| `hello` | `{name, version, protocol, device, hosts?:[string], sessions:[Session], accounts, permissions:[PermissionRequest], runs:[Run], features:{<provider id>…,push,tmux,run_detached,files_http,close,terminals}, providers:[Provider], terminals:[Terminal]}` sent once after connect. `terminals` lists the terminals the daemon drives, the one new sessions start in first; a daemon from before this list sends none and drives tmux only. `features.tmux` is set when any of them is available (the name is kept for apps from before the list), `features.close` when `session.close` works, `features.terminals` when `terminal.list` and `terminal.close` do. `features` has one boolean per provider (`claude`, `codex`, `antigravity`, `copilot`, …): whether it is enabled. `providers` lists the same agents in the order to offer them, with what their sessions support; a daemon from before this list existed sends no `providers`, and the app then assumes Claude and Codex. `hosts` is optional: the daemon's current advertised addresses, VPN first, in the same form as the pairing payload, so the app can refresh the addresses it stored at pairing |
| `session.upsert` | `Session` |
| `session.replaced` | `{old, new}` when a spawn placeholder (`<provider>:pending:<pane>`) becomes a real session: sent after the real session's `session.upsert` and before the placeholder's `session.removed` |
| `session.removed` | `{key}` |
| `event` | `{key, epoch, events:[Event]}` for subscribed sessions |
| `pane.snapshot` | `{key, run_id?, pane_id?, screen:{lines:[ansi strings], cursor_x, cursor_y, width, height, in_mode}}` for pane subscriptions; coalesced so only the latest is delivered. `run_id`/`pane_id` are set for a run window |
| `agent.events` | `{key, agent_id, epoch, events:[Event]}` for subscribed subagent transcripts |
| `run.update` | `Run` whenever a command run from the phone starts, prints, exits or is dismissed |
| `permission.pending` | `PermissionRequest` |
| `permission.resolved` | `{id, behavior: allow\|deny\|timeout\|cancelled\|gone\|replaced}` (`gone`/`replaced` for prompts read off the terminal that left the screen) |
| `accounts.update` | `AccountsSnapshot` |

## Client → daemon

| type | payload | result data |
|---|---|---|
| `ping` | `{}` | `{pong}` |
| `session.list` | `{}` | `[Session]` |
| `session.subscribe` | `{key, before?, limit?, after?, epoch?}` | `{key, epoch, events, has_more, reset?}` latest page; then `event` pushes. With `after` (the seq of the newest event the client holds) and the `epoch` it got that event under: only the events after it, see *Event numbering* |
| `session.unsubscribe` | `{key}` | |
| `history.page` | `{key, before, limit, agent_id?}` | `{key, agent_id?, epoch, events, has_more}` events with seq < before; with `agent_id`, from that subagent's transcript |
| `agent.subscribe` | `{key, agent_id, before?, limit?}` | `{key, agent_id, epoch, events, has_more}` latest page of a subagent transcript (read-only); then `agent.events` pushes |
| `agent.unsubscribe` | `{key, agent_id}` | |
| `session.mode` | `{key, mode}` | `{key, mode}` presses Shift+Tab in the pane until the status bar names `mode`, one of the provider's `caps.modes` (for Claude Code: default, acceptEdits, plan, auto; bypassPermissions only when the session started with it). Fails with the mode reached when the target is not in the cycle or a dialog is open. For an agent with a service of its own (OpenCode) the mode is set there, with no key pressed |
| `session.model` | `{key, model}` | `{key, reached}` changes the model of a running session, for providers with `caps.model_switch`. The daemon types the provider's own command at the session's prompt and reads the CLI's answer from the transcript; `reached` is the CLI's name for the model it reports having set. Refused with the reason when the session is mid-turn, has a dialog open or has messages queued, when `model` is not a plain name, when the CLI says no (its own words), or when it does not answer within 10 s |
| `session.effort` | `{key, effort}` | `{key, reached}` the same for the reasoning effort, for providers with `caps.effort_switch`; `effort` must be one the provider lists |
| `session.run` | `{key, command, feed}` | `{id}` runs `command` with `sh` in a new tmux window, or Crabitty tab, next to the session (`ph-run-<id>`), streaming `run.update`; with `feed` the output is typed into the session as a message when the command exits. For a running session whose agent is in neither terminal (`controllable` false), the command runs in a terminal session of its own with that name and `feed` is ignored; `hello.features.run_detached` says the daemon does this. At most 4 running per session; `command` ≤ 4 KB |
| `run.stop` | `{key, id}` | | sends Ctrl-C to the run window |
| `run.dismiss` | `{key, id}` | | kills the window and drops the run |
| `session.close` | `{key, scope: pane\|tab\|session}` | | closes the pane the session's agent runs in, the tab that holds it (a tmux window) or its whole terminal session, which ends the programs in them. Refused when the session is not running in a pane, or when that pane no longer holds the session's process. An agent still running 2 s later gets SIGTERM, and SIGKILL 3 s after that (in Crabitty on Linux the terminal ends what is left in the pane after 2 s) |
| `terminal.list` | `{}` | `{sessions:[TermSession]}` every session of every terminal the daemon drives, with or without an agent in it |
| `terminal.close` | `{pane_id, token, scope: pane\|tab\|session}` | | the same for a pane of `terminal.list`. `token` is the one listed with the pane; the daemon lists the terminals again and refuses ("the terminal changed since it was listed…") when the pane is gone or its token no longer matches. A pane of kind `usage` is refused; a `run` pane at scope `pane` or `tab` is dismissed as `run.dismiss` does |
| `run.list` | `{key?}` | `{runs:[Run]}` |
| `run.log` | `{key, id}` | `{id, text, truncated}` the run's log, up to 64 KB |
| `file.put` | `{key, name, media_type, data}` | `{path}` stores a base64 image (png, jpeg, webp, gif; ≤ 10 MB) under the daemon's `uploads/<session id>/` and returns its path, for an "Attached image: <path>" line in the next message. Kept for apps from before `PUT /v1/uploads` |
| `file.get` | `{key, path}` | `{media_type, data, bytes}` an image file (png, jpeg, webp, gif; ≤ 10 MB) the session may show, by the rule under [Files](#files-https-same-auth); anything else is refused. Kept for apps from before `GET /v1/files` |
| `session.input` | `{key, text, enter, client_id?}` | | types literal text into the session's pane (`enter` presses Enter). `client_id` (at most 64 characters, chosen by the client, new for every send) makes a retry safe: a request with an id this device already used in the last 10 minutes is answered `ok` without typing again |
| `session.interrupt` | `{key}` | | stops the turn in progress the way the session's agent wants it stopped: through the agent's own service where it has one, with Escape in the terminal otherwise. Announced by `features.interrupt`; without it, send `session.keys` with `Escape` |
| `session.keys` | `{key, keys:[...]}` | | named keys: Enter Escape Tab BTab Up Down Left Right Home End PageUp PageDown C-c C-d C-u C-l C-z … or single printable characters. The names are tmux's, in whichever terminal the session runs |
| `session.spawn` | `{provider, dir, resume?, prompt?, permission_mode?, model?, effort?, terminal?, attachments?:[path]}` (`terminal` is a `Terminal.id`; without it the daemon's default) | placeholder `Session` (`pending:true`); the real session replaces it with the same `pane_id` |
| `pane.subscribe` | `{key, run_id?, pane_id?}` | `{key, run_id?, pane_id?, screen}` then `pane.snapshot` pushes; with `run_id` or a run's `pane_id`, the run window instead of the session's pane |
| `pane.unsubscribe` | `{key, run_id?, pane_id?}` | |
| `pane.resize` | `{key, cols, rows}` | | only for sessions Porthole spawned. In Crabitty the whole session takes the size |
| `permission.answer` | `{id, behavior?: allow\|deny, option?}` | | for a hook-held prompt, `behavior`; for a prompt read off the terminal or reported by the agent's own service (`recovered`), `option` picks one of its `options` by index (`behavior` maps to the first Yes / No, or to the choices the service says allow and deny) |
| `question.answer` | `{key, id, answers:[Answer]}` | `{ok, reason?}` | answers the session's pending `question` (same `id`) by driving the dialog in the session's pane; one `Answer` per question, in order. `ok:false` with a `reason` when the dialog is not on screen, the answers do not fit the questions, or the screen ended up in a state the daemon does not recognize (`reason` then carries the last pane lines) |
| `repos.list` | `{}` | `[Repo]` |
| `skills.list` | `{provider?, repo?}` | `[Skill]` |
| `accounts.get` | `{force?}` | `AccountsSnapshot`, at once, with what the daemon holds. When live usage is on and an account's figures are older than `[accounts] live_ttl_s`, the daemon also asks that provider's CLI in the background and pushes `accounts.update` when it has answered; `force` (a person asking again) shortens how long an answer is kept to 30 s |
| `push.register` | `{grant, expires_at}` | | stores the relay grant for this device; refused unless the daemon has `[push] relay_url` set |
| `push.unregister` | `{}` | | drops the grant; the daemon stops pushing to this device |

## Types

**Session** `{key, id, provider: <provider id>, title, cwd, repo, branch, profile, status, running, controllable, pane_id?, tmux_session?, terminal?, pid?, kind?, model?, effort?, account?, last_prompt?, started_at, updated_at, size?, sidechain?, spawned?, pending?, question?, permission_mode?, queued?:[string], last_denied?, agents?:[AgentInfo], agents_total?, usage?:Usage}`
`controllable` is set while the agent runs in a pane of a terminal the daemon drives. `terminal` names that terminal (`tmux`, `crabitty`), `pane_id` the pane (`%12` in tmux, `c%12` in Crabitty: an opaque string to a client) and `tmux_session` the name of its terminal session, in either terminal; the field kept its name.

**Terminal** `{id, label, available, default?}` a terminal the daemon drives: `available` when a session can be started in it now, `default` on the one a session starts in when `session.spawn` names none.

**TermSession** `{terminal, name, id, attached, started_here?, tabs:[{id, name?, index, panes:[TermPane]}]}` one terminal session: `attached` counts the people looking at it at the machine, `started_here` marks one the daemon started for an agent (it closes such a session's pane ten minutes after the agent exits). **TermPane** `{pane_id, token, pid?, program?, cwd?, title?, width?, height?, dead?, kind?, session_key?, run_id?}`: `dead` when its program ended and the pane was kept; `kind` is `agent` (`session_key` is its session), `run` (`run_id` of `session_key`), `usage` (the daemon's own read of an account's usage) or absent. `program`, `cwd` and `title` are chosen by programs in the pane; the daemon removes control and formatting characters from them.


`effort` is the reasoning effort a running session is set to, for an agent whose own records say it (OpenCode: the variant of its model); absent otherwise. `permission_mode` is the Claude Code mode (`default acceptEdits plan auto dontAsk bypassPermissions`) from the last hook or the status bar. `last_denied` `{tool, at}` is the last action auto mode refused. `queued` lists the messages the CLI holds until the current turn ends, in send order; it is read from the screen, only for controllable Claude sessions, and empties when the turn ends and the CLI submits them. `agents` lists the session's subagents (every running one and the 40 most recent finished; `agents_total` counts all), `usage` the session's own token totals without them. A session whose transcript is idle but has running subagents or pending background tasks reports `busy`.

**AgentInfo** `{id, type, description, tool_use_id?, background, finished, running, started_at?, updated_at?, turns, tool_uses, usage:Usage, model?, last_text?}`. **Usage** `{input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens}` (all omitempty).

**Run** `{key, id, command, state: running|done|stopped, exit?, tail, started_at, ended_at?, fed, queued, pane_id, device, recovered?}`: a command started with `session.run`. `tail` is the last 40 lines (8 KB) of its output; `fed` says the output was typed into the session, `queued` that the session was busy and the CLI holds it for the next turn; `recovered` that the daemon reloaded the run from disk after a restart. Runs persist across daemon restarts.

**PermissionRequest** `{id, session_key, tool_name, tool_input?, cwd?, created_at, expires_at?, recovered?, prompt?, description?, detail?, options?:[string]}`. A hook-held request carries `tool_input` and takes `permission.answer {behavior}`. A `recovered` request describes the dialog the CLI drew in the terminal (read off the pane): `tool_name` is the dialog's header ("Bash command", "Create file", "Plan approval"), `detail` the command, file content or the full plan, `options` the choices as numbered on screen; answer it with `permission.answer {option}`. A request an agent's own service reported (OpenCode's) is published the same way, with the service's choices as `options` ("Allow once", "Always allow …", "Reject") and what is asked for as `detail`; its `id` starts with `api:`, and it can be answered for a session that is not `controllable`.

`status` ∈ `unknown idle busy waiting_permission waiting_input exited`. `key` is `<provider>:<session id>`.

`question` is present while a Claude Code `AskUserQuestion` dialog is open, or a question is open at an agent's own service (OpenCode's question tool), and `status` is then `waiting_input`:
`{id, questions:[{question, header, multiSelect, options:[{label, description, preview?}]}], recovered?, remaining?, read_only}`. `questions` is the tool input as the CLI reported it (`preview` is the optional code or layout sample attached to an option); `id` is opaque and is echoed in `question.answer`. The field disappears once the dialog is answered or dismissed. A push notice of kind `input` is sent for it.

`read_only` is `true` when the daemon has no way to deliver an answer (the agent does not run in a terminal it types into, so `question.answer` would be refused; a question reported by the agent's own service is answered there and is never read-only): the app shows the questions and their options without anything to select. It follows the session, so the same `question` is republished with the other value when the session gains or loses its terminal. A daemon from before this field omits it; an app then treats the question of a session that is not `controllable` as read-only.

When the daemon did not see the dialog open (no hook is installed, it restarted, or the hook never reached it) it reads the dialog off the terminal instead and sets `recovered: true`. Only the question on screen is visible then, so `questions` holds that one item (its `header` is the dialog's tab label, empty for a single-question dialog; `description` is what the screen shows and `preview` is never set) and `remaining` is how many unanswered questions follow it (absent when 0). Answer it with one `Answer`; on success the next question, if any, is published as a new `question` with a new `id`, and the last answer submits the dialog.

**Answer** `{index?, indices?:[int], text?, notes?}`: `index` picks one option of a single-select question, `indices` the options of a multi-select one, `text` fills the free-text row (alone for a single select; with or without `indices` for a multi select). Indices are zero-based positions in `options`. `notes` is a note on the chosen option and is only valid with `index` on a single select; this daemon accepts it but does not yet type it into the dialog (it is dropped with a log line).

**Event** `{seq, type, ts, id?, parent_id?, message_id?, turn_id?, sidechain?, agent_id?, text?, truncated?, tool?:{id,name,input}, result?:{tool_use_id,is_error}, status?, usage?, model?, level?, meta?, images?:[{media_type, data?, omitted?, bytes?}]}`

`images` carries image blocks from a user message or a tool result as base64 (`data`), at most three per event; an image over 1.5 MB is listed as `{media_type, omitted:true, bytes}` without data.

Event types include `user`, `assistant.text`, `assistant.thinking`, `tool.use`, `tool.result`, `status`, `compact`, `model_switch`, `usage`, `system` and `command`. A `command` event is a shell command the person ran in the session with the CLI's `!` prefix (`text` is the command, `meta` `{source:"bang", stdout, stderr}`, each capped at 20 KB) or a slash command's output (`text` empty, `meta.source:"slash"`). A `system` event with `meta.kind:"task_notification"` is the CLI's notice that a background subagent or command finished (`agent_id` names the agent; `text` reads like `Agent "…" finished · 64k tokens · 15 tool uses · 1m 32s`).

`type` ∈ `meta user command assistant.text assistant.thinking tool.use tool.result status usage model_switch compact system`.
Text over 16 KiB is clipped with `truncated:true`.

**Event numbering.** `seq` starts at 1 and rises by one per event of a transcript. The numbers belong to an `epoch`, an opaque string sent with every page and every push: within one epoch a `seq` always names the same event; across epochs the numbers cannot be compared. The epoch changes when the daemon restarts and when a transcript file is truncated or replaced.

A client keeps its events ordered by `seq` and without duplicates: the same event can arrive both in a page and in a push, and a push can arrive before the reply to the subscribe that started it. After a reconnect the client sends `session.subscribe` with `after` and `epoch`. The daemon answers with the events past `after` (`has_more` is then meaningless), or, when it cannot continue from there (another epoch, more than 1000 events behind, or a cursor it does not know), with the latest page and `reset: true`; the client then replaces what it holds. An `event` or `agent.events` push under another epoch than the one the client holds, possibly with no events, means the same: load the transcript again.

A message a person sends while Claude Code is busy and that the CLI takes up in the middle of the turn appears as a `user` event at the point where the model received it.

**AccountsSnapshot** `{fetched_at, claude?: {fetched_at, raw: <cswap list --json document>, active_email, schema_version}, codex?: {email, rate_limits:{plan, primary:{used_percent, window_minutes, resets_at}, secondary:{...}}, seen_at}, providers?: {<provider id>: {email?, rate_limits?, seen_at?, limits?, plan?, stats?, note?, source?, as_of?, refreshing?, live_error?}}}` (`codex` takes the same optional fields). `claude` and `codex` keep their own keys; the account of any other provider is under `providers`. Every account but `claude` may carry `stats: [{label, value, detail?}]`, figures the daemon added up from the CLI's own files (Copilot's AI credits this month), and `note`, a sentence for the person about what the figures cover or why there are none. `email` is whatever names the account (for Copilot a GitHub login). `rate_limits` are as old as `seen_at`; a window whose `resets_at` has passed no longer describes the account. `accounts.get` reads the files again before it answers. `limits: [{label, used_percent, resets_at?, detail?}]` are allowances that are not a five-hour and weekly pair (Copilot's quotas, Antigravity's per model group), each drawn as a bar. `source` is `live` when the figures are what the provider's CLI answered when asked, `files` when they are what it left on disk; `as_of` is when they were true. `refreshing` is set while a CLI is being asked, and `live_error` says why the last attempt failed (the figures held before it stay). An app from before these fields draws `rate_limits`, `stats` and `note` as it did.

`AccountsSnapshot` also has `direct?: {<provider id>: account}` and `usage?`. `direct` is what a built-in provider's own CLI says about the login of its default home, for now `direct.claude`: the fields above plus `org?`, `auth?` (`subscription`, or the CLI's word for a key), `home?`, `signed_out?` (the home holds no login) and `quota_feed?`. It is beside `claude` and never under `providers`: `claude` stays claude-swap's document, and an app from before `direct` draws every `providers` entry as a section of its own. `quota_feed` says where the status line feed stands for a login to a plan: `off` (the command is not installed in the home), `waiting` (installed, no session has reported yet) or `on`; with `on`, `rate_limits` are the figures the CLI gave its status line, `source` is `statusline` and `as_of` is when. An agent of the owner's (a `Provider` with `base`) has its account under `providers` like any other, with `signed_out` when its home holds no login.

`usage` is `{tz, today, backfilling?, agents: {<provider id>: {today, d7, d30, models?: [{model, group?, label?, today, d7, d30}], cost?: {today, d7, d30, source?}}}}`: the tokens each agent's sessions used, added up by the daemon from the agent's own session files. Each window is `{input, output, cache_read, cache_write, messages, sessions, cost?}` (zero fields are left out; `cost` is what the agent itself recorded its replies cost, for an agent that records it); `d7` and `d30` include today, and days are cut at midnight in the daemon's time zone, which `tz` gives as its offset from UTC (`UTC+01:00`) and where it is `today`. `models` is sorted by use over 30 days. `cost` is there when the owner gave the agent prices, and is then an estimate; or, with `source: "recorded"`, when the agent keeps its own record of what its replies cost, and is then that record. A model of an agent that fronts several services has the service's name as `group` and its own name within it as `label`. `backfilling` is set while session files from before the daemon kept counts are still being read. An agent of the owner's that was not used has an entry with empty windows; a built-in one that was not used has none. The same goes for accounts: a provider nobody is signed in to and that has no figures has no entry under `codex`, `providers` or `direct`, so that an app lists what was found on the machine and nothing else.

**Provider** `{id, label, enabled, installed, caps: {hooks?, approvals?, questions?, modes?:[string], mode_switch?, queue?, bang?, subagents?, images?, efforts?:[string], model_switch?, effort_switch?, switch_persists?}, models?:[{id, label?, group?, efforts?:[string]}]}`. `id` is the value of `Session.provider` and the prefix of session keys. `enabled` is the daemon's configuration switch and `installed` whether the CLI's binary was found, so a session can be started. `caps` says what the app may offer for a session of this provider: `approvals` and `questions` (answer permission requests and question dialogs), `modes` (the permission modes `session.spawn` accepts, in the provider's own spelling; the first is the one a session starts in when none is asked for) and `mode_switch` (`session.mode` works on a running session), `queue` (`Session.queued`), `bang` (`!command` input), `subagents` (`Session.agents`, `agent.subscribe`), `images` (events carry images), `hooks` (the CLI reports status changes as they happen), `efforts` (the reasoning efforts `session.spawn` accepts as `effort`, lowest first). `model_switch` and `effort_switch` say that `session.model` and `session.effort` work on a running session; `switch_persists` that the CLI also keeps such a change as its default for new sessions, which the app says before making one. A missing capability is false. `models` lists what `session.spawn` can be given as `model`: `id` is the value to send and `label` a name to show; a model with `efforts` of its own takes those and not the provider's, and `group` names the service that runs the model for an agent that fronts several (its models are then named `service/model`, and are listed under their service; the list holds at most 60 models of one service and 240 in all). The daemon reads the list from the CLI or its files in the background, so it can be missing just after the daemon starts, and it is a suggestion: `model` may be any name the CLI accepts, up to 64 characters of letters, digits and `-_.:[]` (for an agent whose models are named `service/model`, up to 128 with `/`, `@` and `+` as well). The list is sent again in a `providers.update` push (`{providers:[Provider]}`, the same shape as in `hello`) when the daemon reads it outside its regular reading, which is how the models of an agent that can only list them while a session of it runs arrive. An `effort` must be one the provider or the chosen model lists. An app that meets a `Session.provider` it has no entry for shows the id as the label and offers only what every session has: the transcript, text input and the terminal.

A `Provider` may also carry `base?` and `color?`. `base` marks an agent the owner defined in the daemon's configuration: the id of the built-in provider whose CLI it runs from another home. Its sessions behave like the base's, and where an app treats a built-in provider specially it goes by `base`. `color` is the owner's colour for it, `#RRGGBB`; without one the app uses the base's. Such an agent follows its base in the list and has no entry in `hello.features`. An app from before these fields shows it with its `label` and its `caps`, like any provider it does not know. When the owner defines an agent for a home whose sessions were shown as the base's, the daemon sends `session.replaced {old: "<base>:<id>", new: "<agent>:<id>"}` the first time it sees each such session.

**Repo** `{name, path, workspace?, source: workspace|repo|recent, branch?, last_used?, last_provider?}` · **Skill** `{name, description, source: user|project|plugin|builtin, provider, path?}`

## Notifications

Push notices (kinds `permission`, `input`, `done`) go only to devices that are not connected and have opened the session (`session.subscribe`, `pane.subscribe` or `session.spawn` from that device within the last 7 days), or for any session the daemon spawned. Each kind is sent at most once per wait: a wait starts when the session stops working and ends on the next prompt, permission answer or question answer (for Codex, also any return to busy). A turn end sends `done` only if the session is still idle 2 s later and has no running subagents or pending background tasks; while such work is pending the notice is held and sent once the work is done and the session has been idle for 20 s, or dropped if the session resumes. An idle prompt sends `input` only when neither `done` nor `input` went out in that wait.

## REST (same auth)

`GET /v1/health`, `GET /v1/sessions`, `GET /v1/sessions/{key}/history?before=&limit=`, `GET /v1/repos`, `GET /v1/skills?provider=&repo=`, `GET /v1/accounts`, `POST /v1/sessions/spawn`.

## Files (HTTPS, same auth)

Present when `hello.features.files_http` is true. Both routes stream, so a file does not have to fit in a WebSocket message.

`GET /v1/files?key=<session key>&path=<path>` (and `HEAD`) serves one file with `Content-Type`, `Content-Length`, `Last-Modified` and `Accept-Ranges: bytes`; `Range` and `If-Range` work, so a download can be continued. `path` is absolute, home-relative (`~/…`) or relative to the session's working directory. A file is served when its real path (symbolic links resolved) is a regular file with one of these extensions:

- images: `png jpg jpeg webp gif heic`
- video: `mp4 mov m4v webm`
- audio: `mp3 m4a wav ogg aac flac`
- `pdf`
- text: `md txt log csv tsv json html htm`

and is not a dotfile, and lies in one of:

- the daemon's uploads directory;
- the session's scratchpad;
- the session's working directory, unless that is the home directory or above it. A text file there is not served from below a hidden folder (a project's `.claude/settings.local.json`); a picture, video, audio file or PDF is;
- a directory in `[files] roots` (default `~` and `/tmp`), with no element of the path below the root starting with a dot. Below a root that is not inside the home directory, only files owned by the daemon's user.

Every refusal, including an unknown session and a missing file, is `404` with the same body.

`PUT /v1/uploads?name=<file name>[&key=<session key>][&client_id=<id>]` stores the request body, of any type, up to `[files] max_upload_mb` (default 250), and answers `{path, bytes}`. With `key` the file goes to `uploads/<session id>/`; without, to a directory of its own under `uploads/`, for `session.spawn {attachments}`. The stored name keeps only `[A-Za-z0-9._-]` and a short extension; the file is mode 0600 and removed after seven days. A repeated `client_id` (≤ 64 characters, per device, remembered for ten minutes) answers with the first result. `413` when too large, `429` when four uploads are already running.

`GET /v1/uploads/check?size=<bytes>[&key=][&client_id=]` says what an upload of that size would get, before any of it is sent: `{}` when it may go ahead, `{path, bytes}` when that `client_id` was already stored, otherwise the status and reason (`413` too large, `404` unknown session, `400` empty). A client asks first because a refusal of the upload itself arrives while the client is still writing the body, and is lost when the daemon closes the connection.

`session.spawn {attachments}` takes up to ten paths that `PUT /v1/uploads` returned. Each must be a file in the uploads directory; the daemon adds one line per file to the end of the prompt, `Attached image: <path>` for a png, jpeg, webp or gif and `Attached file: <path>` for anything else, which is also how a message names a file sent to a running session.

## Local control socket

`$XDG_RUNTIME_DIR/porthole/porthole.sock` (0600), plain HTTP: `GET /status`, `POST /pair/new`, `GET /devices`, `POST /devices/revoke`, `GET /sessions`, `GET /accounts` (the `AccountsSnapshot`), `GET /repos`, `GET /runs`, `GET /notes`, `POST /config/reload`, `POST /hook/<provider>` (the agent's hook JSON in, hook JSON out) for `claude`, `codex`, `antigravity` and `copilot`, and the older routes `POST /hook` (Claude Code) and `POST /codex-notify`. A hook of an agent the owner built on a provider arrives on that provider's route, since it is the same CLI and the same installed command; the daemon files it under whichever of them keeps the session's transcript. `POST /statusline/claude` takes the document Claude Code gives its status line command (`porthole statusline` posts it when it has `rate_limits`) and answers `{}`.
