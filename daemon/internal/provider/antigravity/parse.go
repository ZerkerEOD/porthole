// Package antigravity understands Google's Antigravity CLI (agy): its
// conversation transcripts, running processes, hooks and skills. Nothing here
// talks to Google.
package antigravity

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// step is one line of transcript_full.jsonl. The CLI appends a line when a
// step completes and never rewrites one.
type step struct {
	Index           *int   `json:"step_index"`
	Source          string `json:"source"` // USER_EXPLICIT|MODEL|SYSTEM
	Type            string `json:"type"`   // USER_INPUT|PLANNER_RESPONSE|GENERIC|SYSTEM_MESSAGE
	Status          string `json:"status"` // DONE|RUNNING|ERROR
	CreatedAt       string `json:"created_at"`
	Content         string `json:"content"`
	Error           string `json:"error"`
	Thinking        string `json:"thinking"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"input_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	ToolCalls       []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
}

// Step types the parser reads.
const (
	stepUser    = "USER_INPUT"
	stepPlanner = "PLANNER_RESPONSE"
	stepGeneric = "GENERIC"
	stepSystem  = "SYSTEM_MESSAGE"
)

// deniedByUser is how the CLI words the error of a tool call the user
// declined at its permission prompt.
const deniedByUser = "user denied permission"

type call struct{ id, name string }

// Parser converts transcript lines into normalized events.
type Parser struct {
	model string
	// pending are the tool calls of the last model step that have no result
	// yet. The transcript names no call ids: results follow in call order.
	pending []call
}

// NewParser returns a fresh parser.
func NewParser() *Parser { return &Parser{} }

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// between returns the lines between a <tag> line and the last </tag> line.
// The tags are matched as whole lines: the CLI's own preamble mentions them
// in running text, and what the user typed may too.
func between(s, tag string) (string, bool) {
	open, close := "<"+tag+">\n", "\n</"+tag+">"
	i := 0
	if !strings.HasPrefix(s, open) {
		if i = strings.Index(s, "\n"+open); i < 0 {
			return "", false
		}
		i++
	}
	// Keep the newline that ends the opening line, so an empty body still
	// has one in front of its closing tag.
	rest := s[i+len(open)-1:]
	j := strings.LastIndex(rest, close)
	if j < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:j]), true
}

// userRequest strips the envelope the CLI wraps around what the user typed
// (the request, then metadata and settings notes meant for the model).
func userRequest(content string) string {
	if req, ok := between(content, "USER_REQUEST"); ok {
		return req
	}
	return strings.TrimSpace(content)
}

// systemText strips the preamble around a message the CLI injected.
func systemText(content string) string {
	if msg, ok := between(content, "SYSTEM_MESSAGE"); ok {
		return msg
	}
	return strings.TrimSpace(content)
}

// resultText drops the "Created At:" and "Completed At:" lines the CLI puts
// in front of every tool result.
func resultText(content string) string {
	for {
		line, rest, _ := strings.Cut(content, "\n")
		if !strings.HasPrefix(line, "Created At: ") && !strings.HasPrefix(line, "Completed At: ") {
			return content
		}
		content = rest
	}
}

// ParseLine implements transcript.Parser.
func (p *Parser) ParseLine(raw []byte) ([]transcript.Event, error) {
	var s step
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if s.Index == nil {
		return nil, nil
	}
	idx := strconv.Itoa(*s.Index)
	base := transcript.Event{TS: parseTime(s.CreatedAt), Model: p.model}
	status := func(st string) transcript.Event {
		ev := base
		ev.Type, ev.Status = transcript.TypeStatus, st
		return ev
	}
	switch s.Type {
	case stepUser:
		p.pending = nil
		ev := base
		ev.Type, ev.ID = transcript.TypeUser, "step-"+idx
		ev.Text, ev.Truncated = transcript.ClipMessage(userRequest(s.Content))
		return []transcript.Event{ev, status(transcript.StatusBusy)}, nil

	case stepSystem:
		// A notice to the model (a background task finished, the session was
		// resumed); the model answers it, so the session is busy again.
		ev := base
		ev.Type, ev.Level, ev.ID = transcript.TypeSystem, "info", "step-"+idx
		ev.Text, ev.Truncated = transcript.Clip(systemText(s.Content))
		return []transcript.Event{ev, status(transcript.StatusBusy)}, nil

	case stepPlanner:
		var out []transcript.Event
		if s.Model != "" && s.Model != p.model {
			if p.model != "" {
				ev := base
				ev.Type, ev.Model = transcript.TypeModelSwitch, s.Model
				ev.Meta = map[string]any{"from": p.model, "to": s.Model}
				out = append(out, ev)
			}
			p.model = s.Model
			base.Model = s.Model
		}
		base.MessageID = "step-" + idx
		if strings.TrimSpace(s.Thinking) != "" {
			ev := base
			ev.Type = transcript.TypeThinking
			ev.Text, ev.Truncated = transcript.Clip(strings.TrimSpace(s.Thinking))
			out = append(out, ev)
		}
		if strings.TrimSpace(s.Content) != "" {
			ev := base
			ev.Type = transcript.TypeText
			ev.Text, ev.Truncated = transcript.ClipMessage(s.Content)
			out = append(out, ev)
		}
		// Calls a turn ended on without running (a refused command) never
		// get a result; they must not take the next step's.
		p.pending = nil
		for i, tc := range s.ToolCalls {
			id := "step-" + idx + "." + strconv.Itoa(i)
			p.pending = append(p.pending, call{id: id, name: tc.Name})
			ev := base
			ev.Type = transcript.TypeToolUse
			in := tc.Args
			if !json.Valid(in) {
				in = nil
			}
			if len(in) > transcript.MaxInlineText {
				in, ev.Truncated = json.RawMessage(`{"_truncated":true}`), true
			}
			ev.Tool = &transcript.ToolUse{ID: id, Name: tc.Name, Input: in}
			out = append(out, ev)
		}
		if s.InputTokens > 0 || s.OutputTokens > 0 || s.CacheReadTokens > 0 {
			ev := base
			ev.Type = transcript.TypeUsage
			ev.Usage = &transcript.Usage{InputTokens: s.InputTokens, OutputTokens: s.OutputTokens, CacheReadTokens: s.CacheReadTokens}
			out = append(out, ev)
		}
		if len(s.ToolCalls) == 0 {
			// The model answered without asking for a tool: the turn is over.
			out = append(out, status(transcript.StatusIdle))
		}
		return out, nil

	case stepGeneric:
		// The result of the oldest call still waiting for one.
		if len(p.pending) == 0 {
			return nil, nil
		}
		c := p.pending[0]
		p.pending = p.pending[1:]
		ev := base
		ev.Type = transcript.TypeToolResult
		ev.Result = &transcript.ToolResult{ToolUseID: c.id}
		ev.Text, ev.Truncated = transcript.Clip(resultText(s.Content))
		ev.Meta = map[string]any{"tool": c.name}
		switch s.Status {
		case "RUNNING":
			// The command went to the background; its outcome arrives later
			// as a system message.
			ev.Meta["background"] = true
		case "ERROR":
			ev.Result.IsError = true
			if strings.TrimSpace(ev.Text) == "" {
				ev.Text, ev.Truncated = transcript.Clip(s.Error)
			}
			if strings.Contains(s.Error, deniedByUser) {
				// Declining a tool call ends the turn; no hook reports it.
				return []transcript.Event{ev, status(transcript.StatusIdle)}, nil
			}
		}
		return []transcript.Event{ev}, nil
	}
	return nil, nil
}
