// Package copilot understands GitHub Copilot CLI: its session event logs,
// running processes, hooks and skills. Nothing here talks to GitHub.
package copilot

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// event is one line of a session's events.jsonl. The CLI appends a line per
// event; the ones the parser does not name (hook runs, accounting, the
// system prompt) are skipped.
type event struct {
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	ID        string          `json:"id"`
	Timestamp string          `json:"timestamp"`
}

// data holds the fields read from an event's data, across event types.
type data struct {
	// session.start
	SessionID      string `json:"sessionId"`
	CopilotVersion string `json:"copilotVersion"`
	Context        *struct {
		Cwd string `json:"cwd"`
	} `json:"context"`

	// user.message, assistant.message, system notices
	Content       string `json:"content"`
	MessageID     string `json:"messageId"`
	TurnID        string `json:"turnId"`
	Model         string `json:"model"`
	ReasoningText string `json:"reasoningText"`
	ToolRequests  []struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
	} `json:"toolRequests"`

	// tool.execution_complete
	ToolCallID string `json:"toolCallId"`
	Success    *bool  `json:"success"`
	Result     *struct {
		Content string `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`

	// session.mode_changed, session.warning, session.error
	NewMode string `json:"newMode"`
	Message string `json:"message"`
}

// Parser converts event log lines into normalized events.
type Parser struct {
	model string
	// tools maps a tool call id to the tool's name, to label its result.
	tools map[string]string
}

// NewParser returns a fresh parser.
func NewParser() *Parser { return &Parser{tools: map[string]string{}} }

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ParseLine implements transcript.Parser.
func (p *Parser) ParseLine(raw []byte) ([]transcript.Event, error) {
	var e event
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	if e.Type == "" {
		return nil, nil
	}
	var d data
	if len(e.Data) > 0 {
		// Data that does not have the shape this parser knows is an event
		// it does not read.
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return nil, nil
		}
	}
	base := transcript.Event{TS: parseTime(e.Timestamp), Model: p.model, ID: e.ID}
	status := func(st string) transcript.Event {
		ev := transcript.Event{TS: base.TS, Model: p.model}
		ev.Type, ev.Status = transcript.TypeStatus, st
		return ev
	}
	switch e.Type {
	case "session.start":
		m := map[string]any{"session_id": d.SessionID, "cli_version": d.CopilotVersion}
		if d.Context != nil {
			m["cwd"] = d.Context.Cwd
		}
		base.Type, base.Meta = transcript.TypeMeta, m
		return []transcript.Event{base}, nil

	case "user.message":
		base.Type, base.TurnID = transcript.TypeUser, d.TurnID
		base.Text, base.Truncated = transcript.ClipMessage(d.Content)
		return []transcript.Event{base, status(transcript.StatusBusy)}, nil

	case "assistant.message":
		var out []transcript.Event
		if d.Model != "" && d.Model != p.model {
			if p.model != "" {
				ev := transcript.Event{TS: base.TS, Type: transcript.TypeModelSwitch, Model: d.Model}
				ev.Meta = map[string]any{"from": p.model, "to": d.Model}
				out = append(out, ev)
			}
			p.model = d.Model
			base.Model = d.Model
		}
		base.MessageID, base.TurnID = d.MessageID, d.TurnID
		base.ID = "" // one line becomes several events
		if strings.TrimSpace(d.ReasoningText) != "" {
			ev := base
			ev.Type = transcript.TypeThinking
			ev.Text, ev.Truncated = transcript.Clip(strings.TrimSpace(d.ReasoningText))
			out = append(out, ev)
		}
		if strings.TrimSpace(d.Content) != "" {
			ev := base
			ev.Type = transcript.TypeText
			ev.Text, ev.Truncated = transcript.ClipMessage(d.Content)
			out = append(out, ev)
		}
		for _, tr := range d.ToolRequests {
			p.tools[tr.ToolCallID] = tr.Name
			ev := base
			ev.Type = transcript.TypeToolUse
			in := tr.Arguments
			if !json.Valid(in) {
				in = nil
			}
			if len(in) > transcript.MaxInlineText {
				in, ev.Truncated = json.RawMessage(`{"_truncated":true}`), true
			}
			ev.Tool = &transcript.ToolUse{ID: tr.ToolCallID, Name: tr.Name, Input: in}
			out = append(out, ev)
		}
		if len(d.ToolRequests) == 0 {
			// The model answered without asking for a tool: the turn is over.
			out = append(out, status(transcript.StatusIdle))
		}
		return out, nil

	case "tool.execution_complete":
		if d.ToolCallID == "" {
			return nil, nil
		}
		base.Type = transcript.TypeToolResult
		base.Result = &transcript.ToolResult{ToolUseID: d.ToolCallID, IsError: d.Success != nil && !*d.Success}
		text := ""
		switch {
		case d.Result != nil && d.Result.Content != "":
			text = d.Result.Content
		case d.Error != nil:
			text = d.Error.Message
		}
		base.Text, base.Truncated = transcript.Clip(text)
		if n, ok := p.tools[d.ToolCallID]; ok {
			base.Meta = map[string]any{"tool": n}
		}
		return []transcript.Event{base}, nil

	case "permission.requested":
		return []transcript.Event{status(transcript.StatusWaitingPermission)}, nil
	case "permission.completed":
		return []transcript.Event{status(transcript.StatusBusy)}, nil

	case "abort":
		// The user stopped the turn (Esc, Ctrl+C or a declined tool call).
		// No hook reports it.
		return []transcript.Event{status(transcript.StatusIdle)}, nil

	case "session.mode_changed":
		if d.NewMode == "" {
			return nil, nil
		}
		base.Type, base.Meta = transcript.TypeMeta, map[string]any{"permission_mode": d.NewMode}
		return []transcript.Event{base}, nil

	case "session.warning", "session.error":
		if strings.TrimSpace(d.Message) == "" {
			return nil, nil
		}
		base.Type, base.Level = transcript.TypeSystem, "warn"
		if e.Type == "session.error" {
			base.Level = "error"
		}
		base.Text, base.Truncated = transcript.Clip(d.Message)
		return []transcript.Event{base}, nil
	}
	return nil, nil
}
