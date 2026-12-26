// Package core is the daemon's model: the registry of sessions discovered
// through tmux, the CLIs' own session lists and their transcripts, plus the
// followers that stream normalized events to subscribers.
package core

import (
	"reflect"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Session is what the app lists. Key is "<provider>:<session id>".
type Session struct {
	Key            string `json:"key"`
	ID             string `json:"id"`
	Provider       string `json:"provider"` // a provider name, e.g. claude
	Title          string `json:"title,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	Repo           string `json:"repo,omitempty"` // basename of cwd
	Branch         string `json:"branch,omitempty"`
	Profile        string `json:"profile,omitempty"`
	TranscriptPath string `json:"-"`
	Status         string `json:"status"`
	Running        bool   `json:"running"`
	Controllable   bool   `json:"controllable"`
	PaneID         string `json:"pane_id,omitempty"`
	// TmuxSession is the name of the terminal session the pane is in, of
	// whichever terminal: the field kept the name apps already read.
	// Terminal names that terminal ("tmux", "crabitty").
	TmuxSession string `json:"tmux_session,omitempty"`
	Terminal    string `json:"terminal,omitempty"`
	PID         int    `json:"pid,omitempty"`
	Kind        string `json:"kind,omitempty"` // interactive|background
	Model       string `json:"model,omitempty"`
	// Effort is the reasoning effort the session is set to, for an agent
	// whose own records say it.
	Effort     string    `json:"effort,omitempty"`
	Account    string    `json:"account,omitempty"`
	LastPrompt string    `json:"last_prompt,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
	Size       int64     `json:"size,omitempty"`
	Spawned    bool      `json:"spawned,omitempty"`
	Sidechain  bool      `json:"sidechain,omitempty"`
	// Pending is set on a placeholder created by Spawn before the CLI has
	// written its transcript; the key is then "<provider>:pending:<pane>".
	Pending bool `json:"pending,omitempty"`
	// Question is set while the CLI shows an AskUserQuestion dialog (reported
	// by the PermissionRequest hook) that has not been answered yet.
	Question *Question `json:"question,omitempty"`
	// PermissionMode is the Claude Code mode (default, acceptEdits, plan, auto,
	// dontAsk, bypassPermissions) from the last hook or the status bar.
	PermissionMode string `json:"permission_mode,omitempty"`
	// Queued holds the messages the CLI keeps until the current turn ends,
	// in send order, read from the screen; they are not in the transcript
	// until submitted.
	Queued []string `json:"queued,omitempty"`
	// LastDenied records the most recent action auto mode refused, which the
	// CLI reports through the PermissionDenied hook without opening a dialog.
	LastDenied *DeniedTool `json:"last_denied,omitempty"`
	// Agents lists the subagent runs (Claude Code Agent tool calls) of the
	// session, oldest first.
	Agents []transcript.AgentInfo `json:"agents,omitempty"`
	// AgentsTotal counts every subagent found, including finished ones the
	// Agents list leaves out.
	AgentsTotal int `json:"agents_total,omitempty"`
	// Usage is the session's own token usage (subagents excluded), summed
	// over its assistant messages.
	Usage *transcript.Usage `json:"usage,omitempty"`
	// PendingTasks counts background tasks (background Agent and Bash calls)
	// launched in the last pendingTaskMaxAge that have not reported
	// completion. Kept off the wire; it feeds status and notices.
	PendingTasks int `json:"-"`
	// PendingAgents counts the background subagents among PendingTasks. Only
	// these hold a session busy; see holdBusy.
	PendingAgents int `json:"-"`
	// Shells is set while the turn is over and background shell commands the
	// session started are still running: their number as the terminal shows
	// it, or -1 when the terminal cannot be read. The session is idle then; a
	// background command is a watcher, a poll loop or a server as often as it
	// is work, so it never makes a session read as working.
	Shells int `json:"shells,omitempty"`
	// footerShells is the number of background shell commands last read off
	// the terminal's status bar, kept between scans like Queued.
	footerShells int
	// listPermission is set while the provider's own list of sessions says
	// this one waits on a permission dialog. A busy from that list then
	// means the dialog has closed.
	listPermission bool
	// scanned is where the live scan read Status from, for the status log.
	// finishLive clears it before the session is stored.
	scanned string
}

// sameSession reports whether a and b hold the same values. Session holds
// slices, so it cannot be compared with ==.
func sameSession(a, b Session) bool { return reflect.DeepEqual(a, b) }

// Question is a pending AskUserQuestion call: the tool input as the hook
// reported it plus an opaque id, which question.answer echoes back.
type Question struct {
	ID        string         `json:"id"`
	Questions []QuestionItem `json:"questions"`
	// Recovered is set when the dialog was read off the pane rather than
	// reported by the hook: only the current question is visible, so the
	// dialog is served one question at a time and Remaining counts the
	// unanswered questions that follow.
	Recovered bool `json:"recovered,omitempty"`
	Remaining int  `json:"remaining,omitempty"`
	// ReadOnly is set when nothing the daemon has can deliver an answer:
	// the agent does not run in a terminal the daemon types into. The app
	// then shows the question for reading and offers no way to answer it.
	// Always sent: an app that does not find it is talking to a daemon from
	// before the mark, and goes by whether the session is controllable.
	ReadOnly bool `json:"read_only"`
	// SetAt is when the dialog was recorded; the transcript is silent while
	// it is open, so a later record means it closed.
	SetAt time.Time `json:"-"`
	// Remote is set for a question the agent's own service reported: the
	// service's name for it, by which it is answered there and not by keys.
	Remote string `json:"-"`
}

// QuestionItem is one question of the dialog.
type QuestionItem struct {
	Question    string           `json:"question"`
	Header      string           `json:"header"`
	MultiSelect bool             `json:"multiSelect"`
	Options     []QuestionOption `json:"options"`
}

// QuestionOption is one choice of a question. Preview carries the optional
// code or layout sample the CLI shows for the option.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Preview     string `json:"preview,omitempty"`
}

// Listener receives registry changes. Implementations must not block.
type Listener interface {
	SessionUpserted(s Session)
	// SessionReplaced precedes SessionRemoved(oldKey) when a spawn
	// placeholder turns into a real session.
	SessionReplaced(oldKey, newKey string)
	SessionRemoved(key string)
	// Events carries new transcript events of a followed key. epoch names
	// their numbering; an empty batch announces a new epoch.
	Events(key, epoch string, evs []transcript.Event)
	Pane(key string, screen *term.Screen)
	PermissionPending(p PermissionRequest)
	PermissionResolved(id string, behavior string)
	AccountsUpdated(a AccountsSnapshot)
	// RunUpdated reports a new run or a change to one (output, state,
	// feed-back, window closed).
	RunUpdated(r Run)
	// ModelsUpdated reports that the list of models some agent offers was
	// read again outside the regular reading.
	ModelsUpdated()
}

// DeniedTool is one action refused by auto mode.
type DeniedTool struct {
	Tool string    `json:"tool"`
	At   time.Time `json:"at"`
}

// PermissionRequest is a permission prompt the phone can answer: either a
// Claude PermissionRequest hook held open for a decision, or (Recovered) the
// dialog the CLI drew in the terminal, read off the pane, with its Options
// as the CLI numbers them.
type PermissionRequest struct {
	ID         string         `json:"id"`
	SessionKey string         `json:"session_key"`
	ToolName   string         `json:"tool_name"`
	ToolInput  map[string]any `json:"tool_input,omitempty"`
	Cwd        string         `json:"cwd,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	ExpiresAt  time.Time      `json:"expires_at,omitzero"`
	// Recovered requests describe the on-screen dialog instead of ToolInput.
	Recovered   bool     `json:"recovered,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Description string   `json:"description,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	Options     []string `json:"options,omitempty"`
	// remote is set for a request the agent's own service reported. It is
	// published like a dialog read off the screen (Recovered, with Options)
	// and answered at the service.
	remote *remotePerm
}

// AccountsSnapshot is the current view of the signed-in accounts. Claude
// and Codex keep the keys they had before providers were pluggable; any
// other provider's account is under Providers, by provider name.
type AccountsSnapshot struct {
	FetchedAt time.Time                   `json:"fetched_at"`
	Claude    any                         `json:"claude,omitempty"` // cswap JSON as-is (schemaVersion 1)
	Codex     *Codex                      `json:"codex,omitempty"`
	Providers map[string]*ProviderAccount `json:"providers,omitempty"`
	// Direct is what a built-in provider's own CLI says about the account
	// its default home is signed in to, by provider name. It is beside the
	// keys above and not in them: "claude" is claude-swap's document, and an
	// app from before this key would draw a second section for a "claude"
	// under Providers.
	Direct map[string]*ProviderAccount `json:"direct,omitempty"`
	// Usage is the tokens each agent's sessions used, by day and model,
	// when the daemon keeps a ledger of them.
	Usage *UsageSnapshot `json:"usage,omitempty"`
}

// Codex is the Codex account view assembled from auth.json and rollouts.
type Codex = ProviderAccount
