package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/ledger"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Provider is one agent CLI the daemon can watch and drive. Everything the
// registry, the hook endpoint and the command line need to know about a CLI
// goes through this interface; nothing outside a provider's own package
// names the CLI.
//
// A provider that offers more than the baseline also implements the optional
// interfaces below (HookInstaller, HookDecoder, SessionExtras,
// AccountReader, UsageReader, LiveUsageReader, ModelLister, SettingSwitcher,
// LegacyHookRoute),
// which callers find by type
// assertion.
type Provider interface {
	// Name is the stable id: the prefix of session keys ("<name>:<id>"), the
	// configuration section and the key in hello.features.
	Name() string
	// Label is the name shown to people.
	Label() string
	// DefaultBinary is the command run when the configuration names none.
	DefaultBinary() string
	// DefaultProfileDir is the CLI's home directory for this user.
	DefaultProfileDir() string
	// Caps says what sessions of this provider support.
	Caps() Caps

	// Match reports whether a process is this CLI.
	Match(p proc.Process) bool
	// Profiles unions the default home, homes named in the environment of
	// running CLI processes and the extra directories, without duplicates.
	Profiles(extra []string, procs map[int]proc.Process) []Profile
	// Live returns the sessions that are running now.
	Live(ctx context.Context, env LiveEnv) []Live
	// List returns the transcripts under a profile, newest first, skipping
	// files smaller than minSize. Only Path, SessionID, Size and UpdatedAt
	// need to be set.
	List(p Profile, minSize int64) ([]Info, error)
	// Summarize reads what a session card shows from one transcript.
	Summarize(path string) (*Info, error)
	// NewParser returns a parser for one transcript of this provider.
	NewParser() transcript.Parser

	// SpawnArgv builds the command line that starts or resumes a session.
	// It must refuse any request value that could be read as another flag.
	SpawnArgv(binary string, req SpawnRequest) ([]string, error)
	// Skills lists the slash commands available under a profile and, when
	// repo is not empty, in that repository.
	Skills(profileDir, repo string) []Skill
	// OwnsTranscript reports whether path (symlinks already resolved) lies
	// inside the session store of one of profileDirs or of the default home.
	OwnsTranscript(profileDirs []string, path string) bool
}

// Caps describes what sessions of a provider support. The exported JSON
// fields are sent to the app in hello.providers.
type Caps struct {
	// Hooks: the CLI reports lifecycle events to the daemon.
	Hooks bool `json:"hooks,omitempty"`
	// Approvals: a permission request can be answered from the app.
	Approvals bool `json:"approvals,omitempty"`
	// Questions: a question dialog can be answered from the app.
	Questions bool `json:"questions,omitempty"`
	// Modes lists the permission modes a session can be started in.
	Modes []string `json:"modes,omitempty"`
	// ModeSwitch: the mode of a running session can be changed.
	ModeSwitch bool `json:"mode_switch,omitempty"`
	// Queue: messages typed during a turn are queued and shown.
	Queue bool `json:"queue,omitempty"`
	// Bang: "!command" runs a shell command in the session.
	Bang bool `json:"bang,omitempty"`
	// Subagents: sessions have subagent transcripts.
	Subagents bool `json:"subagents,omitempty"`
	// Images: transcripts carry images.
	Images bool `json:"images,omitempty"`
	// Efforts lists the reasoning efforts a session can be started with,
	// lowest first; empty when the CLI has no such setting. A model that
	// takes a different set says so itself (Model.Efforts).
	Efforts []string `json:"efforts,omitempty"`
	// ModelSwitch and EffortSwitch: the model or the effort of a running
	// session can be changed. A provider that sets either implements
	// SettingSwitcher.
	ModelSwitch  bool `json:"model_switch,omitempty"`
	EffortSwitch bool `json:"effort_switch,omitempty"`
	// SwitchPersists: the CLI also keeps a model or effort changed in a
	// running session as its default for new sessions, so the app says so
	// before it makes the change.
	SwitchPersists bool `json:"switch_persists,omitempty"`

	// PromptHook: a hook reports each submitted prompt. Without one, the
	// transcript turning busy is what starts a new wait for notices.
	PromptHook bool `json:"-"`
	// TranscriptStatus: busy and idle are read from transcript events.
	TranscriptStatus bool `json:"-"`
	// RateLimits: transcript usage events carry the account's rate limits.
	RateLimits bool `json:"-"`
	// Screen: the daemon reads this CLI's terminal screen for dialogs, the
	// mode bar and the message queue. A provider other than Claude Code
	// that sets it implements ScreenReader.
	Screen bool `json:"-"`
}

// HasModes reports whether sessions have permission modes at all.
func (c Caps) HasModes() bool { return len(c.Modes) > 0 }

// Profile is one home directory of a CLI.
type Profile struct {
	Dir   string // as configured or seen in a process environment
	Store string // real path of the directory that holds its sessions
}

// Info is what a session card shows, read from a transcript.
type Info struct {
	SessionID  string
	Path       string
	Cwd        string
	GitBranch  string
	Title      string
	LastPrompt string
	Model      string
	StartedAt  time.Time
	UpdatedAt  time.Time
	Size       int64
	// Sidechain marks a transcript that belongs to a subagent, not a session.
	Sidechain bool
}

// Proc is a running process of the CLI.
type Proc struct {
	PID int
	// PaneCwd is the working directory of the tmux pane it runs in, if any.
	PaneCwd string
}

// LiveEnv is what Live works from.
type LiveEnv struct {
	Binary   string
	Profiles []Profile
	Procs    []Proc
	// Table is the whole process table the scan saw, for a CLI whose
	// session is known to a process it started and not to itself.
	Table map[int]proc.Process
	// Debug logs a message that is only useful when investigating.
	Debug func(msg string, args ...any)
	// Screen returns the visible lines of the pane one of Procs runs in,
	// top to bottom, with their escape sequences; nil when the process is
	// in no pane the daemon reads. It is nil itself where nothing can be
	// read. A provider asks only for the processes whose window tells it
	// something its records do not.
	Screen func(pid int) []string
}

// Live is one running session.
type Live struct {
	SessionID  string
	Cwd        string
	ProfileDir string
	Path       string // transcript; may not exist yet
	PID        int
	Kind       string // interactive|background
	Title      string
	Status     string // a transcript.Status* value
	// Detail is where Status came from, in the CLI's own words, for the log.
	Detail string
	// Shells is set when the turn is over and all that still runs is one or
	// more background shell commands. Status is idle then.
	Shells    bool
	StartedAt time.Time
	// Mode is the permission mode the session is in, when the provider
	// knows it without a hook or the screen.
	Mode string
	// Effort is the reasoning effort the session is set to, when the
	// provider's own records say.
	Effort string
	// Fresh is set, with no SessionID, for a process whose terminal
	// interface has left the session it showed for one that does not exist
	// yet: the next prompt typed there makes it. The session the process
	// had is no longer running in its pane.
	Fresh bool
}

// SpawnRequest is what the app may ask for when starting a session.
type SpawnRequest struct {
	Resume         string // session id to resume
	Prompt         string
	PermissionMode string
	Model          string
	// Effort is the reasoning effort, one of Caps.Efforts or of the chosen
	// model's own list.
	Effort string
}

// Model is one model a session can be started with.
type Model struct {
	// ID is what the CLI's model flag takes.
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	// Group is what the model is listed under when a CLI fronts more than
	// one service: the name of the service that runs it.
	Group string `json:"group,omitempty"`
	// Efforts replaces Caps.Efforts for this model, when the CLI says which
	// efforts the model takes.
	Efforts []string `json:"efforts,omitempty"`
}

// ModelEnv is what Models works from.
type ModelEnv struct {
	Binary     string
	ProfileDir string
	// Seen are the models of this provider's recent sessions, newest
	// first, as their transcripts name them.
	Seen []string
}

// ModelLister is implemented by providers that can say which models their
// CLI offers. It may run the CLI or read its files; the registry calls it
// in the background and keeps the answer. Every ID must pass SafeArg.
type ModelLister interface {
	Models(ctx context.Context, env ModelEnv) []Model
}

// Sourcer is implemented by a provider whose sessions are not files: a
// database, for one. What it gives as Path (in Live, List and Info) is then
// a reference only it can read, and the registry asks it for the records
// where it would open a file. The reference must still be unique to the
// session: the registry keys what it knows about a transcript by it.
type Sourcer interface {
	// OpenSource reads the transcript ref names. With tail, only what says
	// what the session is doing now needs to be delivered.
	OpenSource(ref string, tail bool) transcript.Source
	// Stamp changes whenever Summarize(ref) would give another answer; ok
	// is false when ref names nothing that exists.
	Stamp(ref string) (stamp string, ok bool)
}

// The settings SettingSwitcher changes.
const (
	SettingModel  = "model"
	SettingEffort = "effort"
)

// SettingSwitcher is implemented by providers whose CLI changes the model
// or the reasoning effort of a running session when told to at its prompt.
type SettingSwitcher interface {
	// SwitchInput is the line to type at the prompt, without the Enter, to
	// set setting to value. It refuses a value it would not pass to the CLI.
	SwitchInput(setting, value string) (string, error)
	// SwitchResult reads the transcript lines written since that line was
	// typed, looking for the CLI's answer to this change. done is false
	// while it has not answered. Once it has, reached is what the CLI says
	// it set (its own name for it), or err is what it said instead.
	SwitchResult(setting, value string, lines [][]byte) (reached string, done bool, err error)
}

// HasEffort reports whether e is in list.
func HasEffort(list []string, e string) bool {
	for _, x := range list {
		if x == e {
			return true
		}
	}
	return false
}

// SeenModels turns the model names of recent sessions into list entries,
// keeping those keep accepts, each once, up to max.
func SeenModels(seen []string, max int, keep func(string) bool) []Model {
	var out []Model
	have := map[string]bool{}
	for _, m := range seen {
		if len(out) >= max {
			break
		}
		if have[m] || !SafeArg(m) || (keep != nil && !keep(m)) {
			continue
		}
		have[m] = true
		out = append(out, Model{ID: m})
	}
	return out
}

// ModelValidator is implemented by a provider whose model names are not
// what SafeArg accepts: a CLI that fronts several services names a model
// "service/model", and never takes it as a flag value.
type ModelValidator interface {
	ValidModel(id string) bool
}

// ValidModel reports whether id may be offered and asked for as a model of
// p: what the provider itself accepts, or SafeArg.
func ValidModel(p Provider, id string) bool {
	if v, ok := p.(ModelValidator); ok {
		return v.ValidModel(id)
	}
	return SafeArg(id)
}

// SafeModelID is SafeArg for a model named "service/model": slashes divide
// its parts, none of which is empty or "..", and it may be longer. It is not
// for a value that reaches a command line through a shell.
func SafeModelID(s string) bool {
	if s == "" || len(s) > 128 || s[0] == '-' {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." || part[0] == '-' {
			return false
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':' || c == '@' || c == '+') {
				return false
			}
		}
	}
	return true
}

// SafeArg reports whether s can be passed as the value of a flag: short,
// not starting with a dash (which a CLI would read as another flag), and
// made of characters that mean nothing to a shell.
func SafeArg(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '-' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':' || c == '[' || c == ']') {
			return false
		}
	}
	return true
}

// HookOptions tune what InstallHooks writes.
type HookOptions struct {
	// PermissionTimeoutS is how long the daemon may hold a permission
	// request; the CLI's own hook timeout is set a little above it.
	PermissionTimeoutS int
}

// HookInstaller is implemented by providers whose CLI can be configured to
// report events to the daemon.
type HookInstaller interface {
	// InstallHooks adds the daemon's entries to the CLI's configuration under
	// profileDir, keeping everything else in it. file is what was written.
	InstallHooks(profileDir, binary string, opt HookOptions) (changed bool, file string, err error)
	// UninstallHooks removes only the entries InstallHooks wrote.
	UninstallHooks(profileDir string) (changed bool, err error)
	// HooksInstalled reports whether the entries are present.
	HooksInstalled(profileDir string) bool
}

// HookBinaryReporter is implemented by a HookInstaller that can say which
// program its installed entries run, so a check can tell when that program
// is no longer there.
type HookBinaryReporter interface {
	// HookBinary returns the path the installed entries run, "" when none
	// are installed or the path cannot be read.
	HookBinary(profileDir string) string
}

// ErrHookConflict is wrapped by InstallHooks when the CLI's configuration
// already uses the one slot the daemon needs; the user has to merge by hand.
var ErrHookConflict = errors.New("hook slot already in use")

// Hook event kinds, the provider-neutral meaning of a hook payload.
const (
	HookSessionStart      = "session_start"      // a session started or resumed
	HookSessionEnd        = "session_end"        // the CLI exited
	HookPrompt            = "prompt"             // the user submitted a prompt
	HookStop              = "stop"               // the turn ended
	HookWaitingPermission = "waiting_permission" // a permission dialog is on screen
	HookWaitingInput      = "waiting_input"      // the CLI waits for the user
	HookIdle              = "idle"               // the prompt has sat unused for a while; nothing is asked
	HookPermissionRequest = "permission_request" // a decision is requested; the reply may carry it
	HookQuestion          = "question"           // a question dialog is about to open; ToolInput holds it
	HookQuestionClosed    = "question_closed"    // the question dialog was answered
	HookPlanRequest       = "plan_request"       // a plan awaits approval in the terminal
	HookDenied            = "denied"             // the CLI refused a tool call on its own
	HookModelSwitch       = "model_switch"       // the model or account changed
)

// HookEvent is a hook payload reduced to what the daemon acts on.
type HookEvent struct {
	Kind string // one of the Hook* kinds; "" for an event the daemon ignores
	Name string // the CLI's own name for the event, for the log
	// Detail refines Name (a notification type, for example), for the log.
	Detail string

	SessionID string
	// TranscriptPath, when set, registers a session the scanner has not
	// seen yet. It is checked against the provider's session stores first.
	TranscriptPath string
	Cwd            string
	// Mode is the session's permission mode, when the payload carries it.
	Mode      string
	Tool      string
	ToolInput map[string]any
	// Message is the notice text: what the CLI is waiting for, or the end
	// of the reply on HookStop.
	Message string
}

// Errors DecodeHook returns for a payload the endpoint answers with 400.
var (
	ErrHookPayload = errors.New("bad hook payload")
	ErrHookSession = errors.New("missing session")
)

// HookDecoder is implemented by providers whose CLI posts events to the
// daemon.
type HookDecoder interface {
	// DecodeHook reduces a payload to a HookEvent. An event without a
	// SessionID is acknowledged and ignored.
	DecodeHook(body []byte) (HookEvent, error)
	// EncodeDecision renders the answer ("allow" or "deny") to a
	// HookPermissionRequest in the form the CLI expects.
	EncodeDecision(ev HookEvent, behavior string) any
}

// LegacyHookRoute is implemented by providers whose installed hooks post to
// a path older than /hook/<name>; the endpoint keeps serving it.
type LegacyHookRoute interface {
	LegacyHookRoute() string
}

// PendingTask is a background task a session launched that has not reported
// completion.
type PendingTask struct {
	LaunchedAt time.Time
	// Shell is set for a background shell command, as opposed to a subagent
	// run in the background. A shell command may be a watcher or a server
	// that never ends, so it does not make a session count as working.
	Shell bool
}

// SessionExtras is implemented by providers whose transcripts record
// subagents, background tasks and token usage.
type SessionExtras interface {
	// ListAgents returns the subagent runs of a session, oldest first.
	ListAgents(transcriptPath string) ([]transcript.AgentInfo, error)
	// PendingTasks returns the background tasks that have not reported
	// completion.
	PendingTasks(transcriptPath string) ([]PendingTask, error)
	// TranscriptUsage sums the session's own token usage.
	TranscriptUsage(transcriptPath string) (transcript.Usage, error)
}

// PlanKeeper is implemented by providers whose CLI keeps the plan it asks
// approval for as a file under the home its process runs from. That home
// is the process's own, and need not be the profile its session is listed
// under: an account switcher starts the CLI from a home of its own that
// shares the profile's sessions.
type PlanKeeper interface {
	// PlansDir returns the folder a running process writes its plans to,
	// or "" when that cannot be told.
	PlansDir(pid int) string
}

// ScreenReader is implemented by providers whose terminal screen tells the
// daemon what neither a hook nor the transcript does: a prompt that waits
// for an answer, the permission mode, and whether the CLI is working. It is
// only consulted for sessions that run in tmux. (Claude Code's screen is
// read by drivers in the registry that are older than this interface.)
type ScreenReader interface {
	// ReadScreen interprets the visible lines of a pane, top to bottom,
	// with terminal escape sequences already removed.
	ReadScreen(lines []string) Screen
	// DialogKeys returns the tmux key names that choose option i (counted
	// from 0) of a dialog ReadScreen returned; i < 0 dismisses the dialog.
	DialogKeys(d Dialog, option int) []string
}

// Screen is what a pane shows. A zero field means the screen does not say.
type Screen struct {
	// Status is transcript.StatusBusy or transcript.StatusIdle.
	Status string
	// Mode is the permission mode the CLI names, one of Caps.Modes.
	Mode string
	// Dialog is the prompt waiting for an answer.
	Dialog *Dialog
}

// Dialog is a prompt drawn in the terminal: what is asked and the choices,
// in the order and wording the CLI shows them.
type Dialog struct {
	Tool        string // what kind of prompt it is: "Command", "Question"
	Description string
	Detail      string // the command, the file, the folder
	Prompt      string // the question line above the options
	Options     []string
}

// AccountReader is implemented by providers that can name the signed-in
// account from files under the profile, without touching credentials.
type AccountReader interface {
	AccountEmail(profileDir string) string
}

// Identity is who a CLI is signed in as under one home.
type Identity struct {
	// SignedIn is false when the home holds no login: nobody signed in, or
	// the CLI is pointed at a server by whatever starts it.
	SignedIn bool
	Email    string
	Org      string
	// Plan is the account's plan as the CLI names it ("max", "team").
	Plan string
	// Auth is how the CLI is signed in: AuthSubscription, or the CLI's own
	// word for anything else (an API key, a cloud provider).
	Auth string
}

// AuthSubscription is Identity.Auth for a login to a plan with allowances
// that renew, as opposed to a key that is billed by use.
const AuthSubscription = "subscription"

// IdentityReader is implemented by providers whose CLI can say who is
// signed in under a home. It runs the CLI, so the registry calls it in the
// background and keeps the answer; it must not use the network or read a
// credential itself.
type IdentityReader interface {
	Identity(ctx context.Context, binary, profileDir string) (Identity, error)
}

// StatusFeed is what a CLI hands its status line command that says how
// much of the account's allowance is used.
type StatusFeed struct {
	SessionID      string
	TranscriptPath string
	// RateLimits are nil when the CLI gave none: a login without renewing
	// allowances, or a session that has not had its first reply.
	RateLimits *transcript.RateLimits
}

// StatusLine is implemented by providers whose CLI runs a status line
// command and gives it the account's usage. The command is Porthole's own
// and forwards what it is given; the daemon holds no credential and asks
// no service.
type StatusLine interface {
	// ParseStatusLine reads what the CLI gave the command.
	ParseStatusLine(body []byte) (StatusFeed, error)
	// InstallStatusLine makes binary's command the status line of a home,
	// around the one the person has. stateDir is where what was there is
	// remembered. It returns the file it wrote.
	InstallStatusLine(profileDir, binary, stateDir string) (changed bool, file string, err error)
	// UninstallStatusLine puts back what was there.
	UninstallStatusLine(profileDir, stateDir string) (changed bool, err error)
	StatusLineInstalled(profileDir string) bool
	// StatusLineBinary is the program the installed command runs, "" when
	// it is not installed.
	StatusLineBinary(profileDir string) string
}

// UsageFile is a session file whose replies' token use can be read.
type UsageFile struct {
	Path    string
	Size    int64
	ModTime time.Time
}

// UsageScanner is implemented by providers whose session files record what
// each reply used, so that the daemon can keep totals by day and model. It
// reads the agent's own files and nothing else.
type UsageScanner interface {
	// UsageFiles lists the session files under a store that changed since
	// a time, those of subagents included.
	UsageFiles(store string, since time.Time) []UsageFile
	// ScanUsage reads the replies recorded in path from offset on. next is
	// where the next reading starts: after the last whole line read, which
	// is before the end of the file when its last line is still being
	// written or when there was more than one call should take in.
	ScanUsage(path string, offset int64) (replies []ledger.Reply, next int64, err error)
}

// ModelGrouper is implemented by a provider whose CLI fronts several
// services and names a model "service/model": it says which service a
// model is of, and what the model is called within it.
type ModelGrouper interface {
	ModelGroup(model string) (group, label string)
}

// AccountStat is one figure about an account that has no place in the
// rate-limit windows: a labelled value with an optional line of detail.
type AccountStat struct {
	Label  string `json:"label"`
	Value  string `json:"value"`
	Detail string `json:"detail,omitempty"`
}

// AccountLimit is one allowance of an account and how much of it is used,
// for limits that are not the five-hour and weekly pair of RateLimits.
type AccountLimit struct {
	Label       string    `json:"label"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
	// Detail is a short figure beside the bar: "140 of 300 left".
	Detail string `json:"detail,omitempty"`
}

// AccountUsage is what is known about how much of an account's allowance
// is used: from a CLI's own files (UsageReader) or asked for just now
// (LiveUsageReader).
type AccountUsage struct {
	// RateLimits as last reported to the CLI, and when that was. Nil when
	// there are none.
	RateLimits *transcript.RateLimits
	SeenAt     time.Time
	// Limits are allowances of any other shape.
	Limits []AccountLimit
	// Plan names the account's plan, when known.
	Plan string
	// Stats are figures with no bar to draw.
	Stats []AccountStat
	// Note says, in a sentence for the person, what the figures cover or
	// why there are none.
	Note string
}

// UsageReader is implemented by providers whose files under the profile say
// something about usage. It reads files only: it never calls the provider
// and never touches credentials.
type UsageReader interface {
	AccountUsage(profileDir string, now time.Time) AccountUsage
}

// LiveUsageEnv is what LiveUsage works from.
type LiveUsageEnv struct {
	// Binary is the provider's CLI.
	Binary     string
	ProfileDir string
	// Account is the signed-in account as AccountReader names it.
	Account string
	// Term and WorkDir are for a CLI that shows its usage only on its own
	// screen: a terminal to start it in, out of sight, and a directory that
	// belongs to the daemon to start it from. Term is nil when there is
	// none.
	Term    term.Backend
	WorkDir string
}

// UsageWindowPrefix starts the name of a terminal session and tab a provider
// opens to read usage off its CLI's screen. The registry does not take a
// CLI running in one for a session.
const UsageWindowPrefix = "ph-usage-"

// LiveUsagePacer is implemented by a LiveUsageReader that costs more to ask
// than the configured pace allows for: keep is the least time an answer is
// kept, floor the least time between two attempts whoever asks.
type LiveUsagePacer interface {
	LiveUsagePace() (keep, floor time.Duration)
}

// ErrNoLiveSource is wrapped by LiveUsage when there is nothing on this
// machine to ask (a companion tool is missing, or signed in as someone
// else). The rest of the message says what would change that, as a
// sentence for the person. It is not a failure to retry soon.
var ErrNoLiveSource = errors.New("no live source")

// LiveUsageReader is implemented by providers that can ask for an account's
// current usage. It runs the provider's own CLI, or a tool that carries its
// own sign-in, and so reaches the provider's service; it never reads a
// credential itself. The registry calls it only when someone looks at the
// account view, and keeps the answer for a while.
type LiveUsageReader interface {
	LiveUsage(ctx context.Context, env LiveUsageEnv) (AccountUsage, error)
}

// ---- a CLI driven through a service of its own ----

// Target names a running session for Remote.
type Target struct {
	SessionID string
	// Ref is the session's transcript (what Live gave as Path), ProfileDir
	// its home.
	Ref, ProfileDir string
	// PID is the CLI process the session runs in.
	PID int
}

// The kinds of Ask.
const (
	AskKindPermission = "permission"
	AskKindQuestion   = "question"
)

// Ask is something a session waits on the person for.
type Ask struct {
	// ID names the request for Answer. It is the provider's own.
	ID   string
	Kind string
	// A permission request: what a permission card shows, and the choices
	// in the CLI's own order and words. Allow and Deny index the choices a
	// plain "allow" and a plain "deny" stand for.
	Tool, Description, Detail string
	Options                   []string
	Allow, Deny               int
	// A question: its parts.
	Questions []AskQuestion
}

// AskQuestion is one part of a question.
type AskQuestion struct {
	Header, Question string
	Multi            bool
	Options          []AskChoice
}

// AskChoice is one option of a question part.
type AskChoice struct {
	Label, Description string
}

// AskAnswer answers an Ask: Option for a permission request, one
// PartAnswer per part for a question.
type AskAnswer struct {
	Option int
	Parts  []PartAnswer
}

// PartAnswer is the answer to one part of a question: the options chosen,
// by index, and what was typed.
type PartAnswer struct {
	Choices []int
	Text    string
}

// ErrUnreachable is wrapped by Remote when the CLI's service is not there
// to ask: the process is gone, or it is one the daemon cannot find the
// address or the password of. What can be done through the terminal still
// can.
var ErrUnreachable = errors.New("the agent's own service cannot be reached")

// Remote is implemented by a provider whose CLI is a client of a local
// service that takes requests from others as well. Where it can, the
// daemon asks that service instead of typing into the terminal: for the
// requests a session waits on, to answer them, to send a prompt, to
// interrupt, and to change the mode, the model or the effort. A provider
// that reaches a service this way reaches it on this machine only, with
// what the CLI itself left to find it by, and keeps no credential.
type Remote interface {
	// Asks returns what the session waits on now. It is called on every
	// scan, so it must be cheap.
	Asks(ctx context.Context, t Target) ([]Ask, error)
	Answer(ctx context.Context, t Target, askID string, a AskAnswer) error
	Prompt(ctx context.Context, t Target, text string) error
	// Interrupt stops the turn in progress; it reports whether one was.
	Interrupt(ctx context.Context, t Target) (bool, error)
	// SetMode and SetModel return what the session is set to afterwards.
	// SetModel takes "" for the one of model and effort that stays. Both
	// refuse a name the agent does not offer for the session: the service
	// itself may take whatever it is given.
	SetMode(ctx context.Context, t Target, mode string) (string, error)
	SetModel(ctx context.Context, t Target, model, effort string) (reachedModel, reachedEffort string, err error)
}

// ProfileChecker is implemented by a provider that can say whether it is
// able to read the sessions of a home: a store in a format that changes
// with the CLI's version may be one this build does not know.
type ProfileChecker interface {
	CheckProfile(p Profile) error
}

// Starter is implemented by a provider whose CLI has no flag for some of
// what a session can be started with (the model, the mode), and takes it
// once it runs. SpawnArgv leaves those out, and the prompt with them when
// they have to be in place before it.
type Starter interface {
	// NeedsStart reports whether Start has anything to do for req.
	NeedsStart(req SpawnRequest) bool
	// Start is called once, when the CLI the daemon started runs as
	// env.PID. It may take a while: it waits for the CLI to be ready.
	Start(ctx context.Context, env StartEnv, req SpawnRequest) error
}

// StartEnv is what Start works with: the CLI's process, the homes of the
// provider, and the terminal the CLI runs in.
type StartEnv struct {
	PID      int
	Dir      string
	Profiles []Profile
	// Keys presses keys in the CLI's terminal (tmux names), Type types
	// text there without Enter, and Screen reads what it shows.
	Keys   func(keys ...string) error
	Type   func(text string) error
	Screen func() ([]string, error)
	// Debug logs a message that is only useful when investigating, Warn
	// one about a step that failed and left the session short of what was
	// asked for.
	Debug func(msg string, args ...any)
	Warn  func(msg string, args ...any)
}

// ---- the owner's own agents ----

// InstanceSpec describes one agent of the owner's: a built-in provider's CLI
// run from a home directory of its own, under a name of its own.
type InstanceSpec struct {
	// ID is the agent's provider name, Label what people see.
	ID, Label string
	// Base names the built-in provider whose CLI this is.
	Base string
	// Home is the CLI's home directory for this agent.
	Home string
	// Launch starts a session of the agent; the provider's own flags follow
	// it. Empty, the base binary is run with the home set.
	Launch []string
	// Modes are the permission modes to offer for the agent, when the
	// owner lists them; empty, the provider works them out.
	Modes []string
}

// Instancer is a built-in provider whose CLI can be run from other homes as
// other agents.
type Instancer interface {
	// WithInstances returns this provider told which homes are no longer
	// its own, and one provider per spec that can be an agent. A spec that
	// cannot comes back in skipped, by id, with the reason.
	WithInstances(specs []InstanceSpec) (base Provider, instances []Provider, skipped map[string]string)
}

// Based is a provider that may be an agent built on another: Base names
// the built-in provider, and is empty for a built-in one.
type Based interface {
	Base() string
}

// BaseOf returns the built-in provider p is an agent of, or "" when p is
// built in.
func BaseOf(p Provider) string {
	if b, ok := p.(Based); ok {
		return b.Base()
	}
	return ""
}

// Family is the built-in provider p belongs to: its base, or itself.
func Family(p Provider) string {
	if b := BaseOf(p); b != "" {
		return b
	}
	return p.Name()
}

// Configure registers the owner's agents after their bases, replacing the
// agents of an earlier call. It returns what the owner should be told about
// agents that were left out, and an error when a spec names a base that
// cannot have agents.
func Configure(specs []InstanceSpec) (warnings []string, err error) {
	regMu.Lock()
	defer regMu.Unlock()
	var builtin []Provider
	for _, p := range regAll {
		if BaseOf(p) == "" {
			builtin = append(builtin, p)
		}
	}
	byBase := map[string][]InstanceSpec{}
	for _, sp := range specs {
		var base Provider
		for _, p := range builtin {
			if p.Name() == sp.ID {
				return nil, fmt.Errorf("agent %q: that name is a built-in agent's", sp.ID)
			}
			if p.Name() == sp.Base {
				base = p
			}
		}
		if base == nil {
			return nil, fmt.Errorf("agent %q: base %q is not an agent this build knows", sp.ID, sp.Base)
		}
		if _, ok := base.(Instancer); !ok {
			return nil, fmt.Errorf("agent %q: %s cannot be run as another agent yet", sp.ID, base.Label())
		}
		byBase[sp.Base] = append(byBase[sp.Base], sp)
	}
	var out []Provider
	for _, p := range builtin {
		in, ok := p.(Instancer)
		if !ok {
			out = append(out, p)
			continue
		}
		base, insts, skipped := in.WithInstances(byBase[p.Name()])
		out = append(append(out, base), insts...)
		for _, sp := range byBase[p.Name()] {
			if why := skipped[sp.ID]; why != "" {
				warnings = append(warnings, fmt.Sprintf("agent %q is not used: %s", sp.ID, why))
			}
		}
	}
	regAll = out
	return warnings, nil
}

// ---- registry ----

var (
	regMu  sync.RWMutex
	regAll []Provider
)

// Register adds a provider. Order is kept: when two providers match the same
// process, the one registered first wins. Registering a name twice replaces
// the earlier entry in place.
func Register(p Provider) {
	regMu.Lock()
	defer regMu.Unlock()
	for i, old := range regAll {
		if old.Name() == p.Name() {
			regAll[i] = p
			return
		}
	}
	regAll = append(regAll, p)
}

// All returns the registered providers in registration order.
func All() []Provider {
	regMu.RLock()
	defer regMu.RUnlock()
	return append([]Provider(nil), regAll...)
}

// Get returns the provider registered under name.
func Get(name string) (Provider, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	for _, p := range regAll {
		if p.Name() == name {
			return p, true
		}
	}
	return nil, false
}
