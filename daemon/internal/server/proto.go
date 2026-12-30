package server

import (
	"encoding/json"

	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/term"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Message is the WebSocket envelope in both directions. The JSON Schemas in
// proto/ are generated from these types.
type Message struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"` // client request id, echoed in result
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Client -> server payloads.
type (
	// SubscribeReq opens a session's event stream. A client that already
	// holds events sends the seq of its newest one as After, with the Epoch
	// it got them under, and receives only what came later.
	SubscribeReq struct {
		Key    string `json:"key"`
		Before int64  `json:"before,omitempty"`
		After  int64  `json:"after,omitempty"`
		Epoch  string `json:"epoch,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}
	KeyReq struct {
		Key string `json:"key"`
	}
	// InputReq types text into a session. ClientID, when set, names this
	// send: a repeat with the same id from the same device is acknowledged
	// without typing again.
	InputReq struct {
		Key      string `json:"key"`
		Text     string `json:"text"`
		Enter    bool   `json:"enter"`
		ClientID string `json:"client_id,omitempty"`
	}
	KeysReq struct {
		Key  string   `json:"key"`
		Keys []string `json:"keys"`
	}
	ResizeReq struct {
		Key  string `json:"key"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	PermissionAnswerReq struct {
		ID       string `json:"id"`
		Behavior string `json:"behavior,omitempty"` // allow|deny
		// Option picks one of a recovered dialog's options by index instead.
		Option *int `json:"option,omitempty"`
	}
	ModeReq struct {
		Key  string `json:"key"`
		Mode string `json:"mode"`
	}
	ModeMsg struct {
		Key  string `json:"key"`
		Mode string `json:"mode"`
	}
	// SettingReq is session.model and session.effort: the value to change
	// a running session to.
	SettingReq struct {
		Key    string `json:"key"`
		Model  string `json:"model,omitempty"`
		Effort string `json:"effort,omitempty"`
	}
	// SettingMsg answers it: Reached is the CLI's own name for what it
	// reports having set.
	SettingMsg struct {
		Key     string `json:"key"`
		Reached string `json:"reached"`
	}
	QuestionAnswerReq struct {
		Key     string        `json:"key"`
		ID      string        `json:"id"`
		Answers []core.Answer `json:"answers"`
	}
	// HistoryReq pages a session transcript, or with AgentID one of its
	// subagent transcripts.
	HistoryReq struct {
		Key     string `json:"key"`
		AgentID string `json:"agent_id,omitempty"`
		Before  int64  `json:"before,omitempty"`
		Limit   int    `json:"limit,omitempty"`
	}
	AgentSubscribeReq struct {
		Key     string `json:"key"`
		AgentID string `json:"agent_id"`
		Before  int64  `json:"before,omitempty"`
		Limit   int    `json:"limit,omitempty"`
	}
	AgentKeyReq struct {
		Key     string `json:"key"`
		AgentID string `json:"agent_id"`
	}
	// PaneReq subscribes to (or leaves) a session's pane or, with RunID or
	// PaneID, the window of one of the session's runs.
	PaneReq struct {
		Key    string `json:"key"`
		RunID  string `json:"run_id,omitempty"`
		PaneID string `json:"pane_id,omitempty"`
	}
	// RunReq starts command in a new window of the session's tmux session.
	RunReq struct {
		Key     string `json:"key"`
		Command string `json:"command"`
		Feed    bool   `json:"feed"`
	}
	RunKeyReq struct {
		Key string `json:"key"`
		ID  string `json:"id"`
	}
	// RunInputReq is run.input: type into the window of a running command.
	// With Secret set the text is a password: it is typed only while the
	// window reads a hidden line, Enter always follows it, and it is never
	// logged or kept.
	RunInputReq struct {
		Key    string `json:"key"`
		ID     string `json:"id"`
		Text   string `json:"text"`
		Enter  bool   `json:"enter"`
		Secret bool   `json:"secret,omitempty"`
	}
	// RunKeysReq is run.keys: press keys in the window of a running
	// command.
	RunKeysReq struct {
		Key  string   `json:"key"`
		ID   string   `json:"id"`
		Keys []string `json:"keys"`
	}
	// CloseReq is session.close: close the pane the session's agent runs
	// in ("pane"), the tab that holds it ("tab") or its whole terminal
	// session ("session").
	CloseReq struct {
		Key   string `json:"key"`
		Scope string `json:"scope"`
	}
	// TerminalCloseReq is terminal.close: the same for a pane of
	// terminal.list, named by its id and the token listed with it.
	TerminalCloseReq struct {
		PaneID string `json:"pane_id"`
		Token  string `json:"token"`
		Scope  string `json:"scope"`
	}
	// TerminalList answers terminal.list.
	TerminalList struct {
		Sessions []core.TermSession `json:"sessions"`
	}
	RunStarted struct {
		ID string `json:"id"`
	}
	RunList struct {
		Runs []core.Run `json:"runs"`
	}
	// RunLogMsg is the start of a run's log, up to 64 KB.
	RunLogMsg struct {
		ID        string `json:"id"`
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
)

// Server -> client payloads.
type (
	Hello struct {
		Name        string                   `json:"name"`
		Version     string                   `json:"version"`
		Protocol    int                      `json:"protocol"`
		Device      string                   `json:"device"`
		Hosts       []string                 `json:"hosts,omitempty"`
		Sessions    []core.Session           `json:"sessions"`
		Accounts    core.AccountsSnapshot    `json:"accounts"`
		Permissions []core.PermissionRequest `json:"permissions"`
		Runs        []core.Run               `json:"runs"`
		Features    map[string]bool          `json:"features"`
		// Providers lists the agent CLIs this daemon handles, in the order
		// the app should offer them. Features also carries one key per
		// provider, which is all that apps older than this list read.
		Providers []ProviderInfo `json:"providers"`
		// Terminals lists the terminals this daemon can drive, the one new
		// sessions start in first. Apps older than this list read
		// Features["tmux"], which is set when any of them is available.
		Terminals []TerminalInfo `json:"terminals"`
	}
	// TerminalInfo is one terminal sessions can run in.
	TerminalInfo struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		// Available is whether a session can be started in it now; Default
		// marks the one a session starts in when the app names none.
		Available bool `json:"available"`
		Default   bool `json:"default,omitempty"`
	}
	// ProvidersMsg is the payload of providers.update: hello.providers again.
	ProvidersMsg struct {
		Providers []ProviderInfo `json:"providers"`
	}
	// ProviderInfo tells the app how to present one agent CLI and what its
	// sessions support.
	ProviderInfo struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		// Enabled is the configuration switch; Installed is whether the
		// CLI's binary was found, so a session can be started.
		Enabled   bool          `json:"enabled"`
		Installed bool          `json:"installed"`
		Caps      provider.Caps `json:"caps"`
		// Base is set for an agent of the owner's: the id of the built-in
		// agent whose CLI it is, which is what its sessions behave like.
		// Color is the colour the owner gave it, as #RRGGBB.
		Base  string `json:"base,omitempty"`
		Color string `json:"color,omitempty"`
		// Models are the models a session can be started with; empty when
		// the daemon cannot say, and then the app offers no choice.
		Models []provider.Model `json:"models,omitempty"`
	}
	// EventsMsg carries new events. Epoch names their numbering; a batch
	// under another epoch than the one a client holds (it may be empty)
	// means the client must load the transcript again.
	EventsMsg struct {
		Key    string             `json:"key"`
		Epoch  string             `json:"epoch,omitempty"`
		Events []transcript.Event `json:"events"`
	}
	// HistoryMsg is a page of a transcript. Reset is set on the answer to a
	// subscribe with After that could not be continued: Events is then the
	// latest page and replaces what the client holds.
	HistoryMsg struct {
		Key     string             `json:"key"`
		AgentID string             `json:"agent_id,omitempty"`
		Epoch   string             `json:"epoch,omitempty"`
		Events  []transcript.Event `json:"events"`
		HasMore bool               `json:"has_more"`
		Reset   bool               `json:"reset,omitempty"`
	}
	AgentEventsMsg struct {
		Key     string             `json:"key"`
		AgentID string             `json:"agent_id"`
		Epoch   string             `json:"epoch,omitempty"`
		Events  []transcript.Event `json:"events"`
	}
	// PaneMsg is a screen snapshot. RunID and PaneID are set for the
	// window of a run.
	PaneMsg struct {
		Key    string       `json:"key"`
		RunID  string       `json:"run_id,omitempty"`
		PaneID string       `json:"pane_id,omitempty"`
		Screen *term.Screen `json:"screen"`
	}
	ResultMsg struct {
		OK    bool            `json:"ok"`
		Error string          `json:"error,omitempty"`
		Data  json.RawMessage `json:"data,omitempty"`
	}
	PermissionResolvedMsg struct {
		ID       string `json:"id"`
		Behavior string `json:"behavior"`
	}
	ReplacedMsg struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
)
