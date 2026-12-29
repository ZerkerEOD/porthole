package opencode

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Parser turns the records of a source into neutral events.
type Parser struct {
	model string
}

// NewParser returns a parser for one session.
func NewParser() *Parser { return &Parser{} }

// assistantData is an assistant message.
type assistantData struct {
	Agent  string   `json:"agent"`
	Model  modelRef `json:"model"`
	Finish string   `json:"finish"`
	Cost   float64  `json:"cost"`
	Tokens *struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// toolData is a tool part.
type toolData struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State struct {
		Status  string          `json:"status"`
		Input   json.RawMessage `json:"input"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	} `json:"state"`
}

// ParseLine implements transcript.Parser.
func (p *Parser) ParseLine(raw []byte) ([]transcript.Event, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	base := transcript.Event{TS: ms(r.TS), Model: p.model}
	switch r.K {
	case "status":
		if r.Status != transcript.StatusBusy && r.Status != transcript.StatusIdle {
			return nil, nil
		}
		base.Type, base.Status = transcript.TypeStatus, r.Status
		return []transcript.Event{base}, nil
	case "msg":
		return p.message(r, base), nil
	case "part":
		return p.part(r, base), nil
	}
	return nil, nil
}

func status(base transcript.Event, st string) transcript.Event {
	base.Type, base.Status = transcript.TypeStatus, st
	base.ID, base.Text = "", ""
	return base
}

func (p *Parser) message(r record, base transcript.Event) []transcript.Event {
	base.ID = r.ID
	switch r.Type {
	case "user":
		var u struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(r.Data, &u)
		ev := base
		ev.Type = transcript.TypeUser
		ev.Text, ev.Truncated = transcript.ClipMessage(u.Text)
		// A prompt starts a turn. The row that says so is the session's
		// own, which the scan reads; this is the same news for whoever
		// only follows the messages.
		return []transcript.Event{ev, status(base, transcript.StatusBusy)}
	case "assistant":
		var a assistantData
		_ = json.Unmarshal(r.Data, &a)
		var out []transcript.Event
		if m := a.Model.name(); m != "" {
			p.model = m
			base.Model = m
		}
		if !r.Final {
			return []transcript.Event{status(base, transcript.StatusBusy)}
		}
		if a.Tokens != nil {
			ev := base
			ev.Type = transcript.TypeUsage
			ev.MessageID = r.ID
			// The CLI counts reasoning apart from the rest of the output
			// and prices both as output.
			ev.Usage = &transcript.Usage{InputTokens: a.Tokens.Input, OutputTokens: a.Tokens.Output + a.Tokens.Reasoning, CacheReadTokens: a.Tokens.Cache.Read, CacheCreationTokens: a.Tokens.Cache.Write, TotalCostUSD: a.Cost}
			out = append(out, ev)
		}
		if a.Error != nil && a.Error.Type != "aborted" && a.Error.Message != "" {
			ev := base
			ev.Type, ev.Level = transcript.TypeSystem, "error"
			ev.Text, ev.Truncated = transcript.Clip(a.Error.Message)
			out = append(out, ev)
		}
		return out
	case "idle":
		return []transcript.Event{status(base, transcript.StatusIdle)}
	case "agent-switched":
		var s struct {
			Agent    string `json:"agent"`
			Previous string `json:"previous"`
		}
		_ = json.Unmarshal(r.Data, &s)
		if s.Agent == "" {
			return nil
		}
		ev := base
		ev.Type = transcript.TypeMeta
		ev.Meta = map[string]any{"permission_mode": s.Agent, "agent": s.Agent, "previous_agent": s.Previous}
		return []transcript.Event{ev}
	case "model-switched":
		var s struct {
			Model    modelRef `json:"model"`
			Previous modelRef `json:"previous"`
		}
		_ = json.Unmarshal(r.Data, &s)
		to := s.Model.name()
		if to == "" {
			return nil
		}
		p.model = to
		ev := base
		ev.Type, ev.Model = transcript.TypeModelSwitch, to
		ev.Meta = map[string]any{"from": s.Previous.name(), "to": to}
		if s.Model.Variant != "" {
			ev.Meta["effort"] = s.Model.Variant
		}
		return []transcript.Event{ev}
	case "compaction":
		ev := base
		ev.Type = transcript.TypeCompact
		return []transcript.Event{ev}
	case "synthetic":
		// What the CLI tells the model by itself: a command or a subagent
		// left in the background has finished. It starts the next reply, so
		// the transcript says what did.
		var s struct {
			Description string `json:"description"`
			Metadata    struct {
				Source string `json:"source"`
				State  string `json:"state"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal(r.Data, &s)
		what := map[string]string{"shell": "Background command", "subagent": "Subagent"}[s.Metadata.Source]
		if what == "" || s.Description == "" {
			return nil
		}
		ev := base
		ev.Type, ev.Level = transcript.TypeSystem, "info"
		ev.Text, ev.Truncated = transcript.Clip(what + " " + firstNonEmpty(s.Metadata.State, "finished") + ": " + s.Description)
		return []transcript.Event{ev, status(base, transcript.StatusBusy)}
	}
	// system (the CLI's notes to the model about its instructions), shell
	// and whatever a later version adds: not shown.
	return nil
}

func (p *Parser) part(r record, base transcript.Event) []transcript.Event {
	if r.Model != "" {
		base.Model = r.Model
	}
	base.MessageID = r.ID
	base.ID = r.ID + ":" + strconv.Itoa(r.Ord)
	switch r.Type {
	case "text", "reasoning":
		if !r.Final {
			return nil
		}
		var t struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(r.Data, &t)
		if strings.TrimSpace(t.Text) == "" {
			return nil
		}
		if r.Type == "reasoning" {
			base.Type = transcript.TypeThinking
			base.Text, base.Truncated = transcript.Clip(t.Text)
			return []transcript.Event{base}
		}
		base.Type = transcript.TypeText
		base.Text, base.Truncated = transcript.ClipMessage(t.Text)
		return []transcript.Event{base}
	case "tool":
		var t toolData
		_ = json.Unmarshal(r.Data, &t)
		id := firstNonEmpty(r.Call, t.ID, base.ID)
		if t.Name == "" {
			return nil
		}
		if !r.Final {
			in := t.State.Input
			if len(in) > transcript.MaxInlineText {
				in = json.RawMessage(`{"_truncated":true}`)
				base.Truncated = true
			}
			base.Type = transcript.TypeToolUse
			base.Tool = &transcript.ToolUse{ID: id, Name: t.Name, Input: in}
			return []transcript.Event{base}
		}
		base.Type = transcript.TypeToolResult
		base.ID += ":result"
		base.Result = &transcript.ToolResult{ToolUseID: id, IsError: t.State.Status == "error"}
		var sb strings.Builder
		for _, c := range t.State.Content {
			if c.Text == "" {
				continue
			}
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(c.Text)
		}
		if sb.Len() == 0 && t.State.Error != nil {
			sb.WriteString(t.State.Error.Message)
		}
		base.Text, base.Truncated = transcript.Clip(sb.String())
		base.Meta = map[string]any{"tool": t.Name}
		return []transcript.Event{base}
	}
	return nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
