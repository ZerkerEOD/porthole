package claude

import (
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// The three records Claude Code writes for a message sent while it is busy
// and taken up mid-turn, as recorded from a real session (2.1.319).
const (
	queuedEnqueue = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-11-29T21:59:29.636Z","sessionId":"s1","content":"Attached image: /home/u/.local/state/porthole/uploads/s1/1-shot.png"}`
	queuedRemove  = `{"type":"queue-operation","operation":"remove","timestamp":"2026-11-29T21:59:53.134Z","sessionId":"s1","content":"Attached image: /home/u/.local/state/porthole/uploads/s1/1-shot.png","reason":"absorbed_mid_turn","commandUuid":"c1","deliveryId":"d1"}`
	queuedAttach  = `{"parentUuid":"p1","isSidechain":false,"attachment":{"type":"queued_command","prompt":"Attached image: /home/u/.local/state/porthole/uploads/s1/1-shot.png","source_uuid":"c1","delivery_id":"d1","commandMode":"prompt","origin":{"kind":"human"},"timestamp":"2026-11-29T21:59:29.522Z","humanTurn":true},"type":"attachment","uuid":"u1","timestamp":"2026-11-29T21:59:29.522Z"}`
)

func parseLines(t *testing.T, lines ...string) []transcript.Event {
	t.Helper()
	p := NewParser()
	var out []transcript.Event
	for _, l := range lines {
		evs, err := p.ParseLine([]byte(l))
		if err != nil {
			t.Fatalf("parse %q: %v", l, err)
		}
		out = append(out, evs...)
	}
	return out
}

// A message taken up mid-turn has no user record: the queued_command
// attachment is the only place it is written, and it shows once.
func TestQueuedPromptBecomesUserEvent(t *testing.T) {
	evs := parseLines(t, queuedEnqueue, queuedRemove, queuedAttach)
	if len(evs) != 1 {
		t.Fatalf("events = %+v, want one user event", evs)
	}
	ev := evs[0]
	if ev.Type != transcript.TypeUser || ev.ID != "u1" || ev.ParentID != "p1" {
		t.Fatalf("event = %+v", ev)
	}
	if want := "Attached image: /home/u/.local/state/porthole/uploads/s1/1-shot.png"; ev.Text != want {
		t.Fatalf("text = %q, want %q", ev.Text, want)
	}
	if ev.TS.IsZero() {
		t.Fatal("no timestamp")
	}
}

func TestQueuedPromptWithImageBlock(t *testing.T) {
	line := `{"attachment":{"type":"queued_command","prompt":[{"type":"text","text":"why is it thrashing? [Image #1]"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + tinyPNG + `"}}],"commandMode":"prompt","origin":{"kind":"human"}},"type":"attachment","uuid":"u2","timestamp":"2026-11-29T21:59:29.522Z"}`
	evs := parseLines(t, line)
	if len(evs) != 1 || evs[0].Type != transcript.TypeUser {
		t.Fatalf("events = %+v", evs)
	}
	if want := "why is it thrashing? [Image #1]\n\n_[image attached]_"; evs[0].Text != want {
		t.Fatalf("text = %q, want %q", evs[0].Text, want)
	}
	if len(evs[0].Images) != 1 || evs[0].Images[0].MediaType != "image/png" || evs[0].Images[0].Data == "" {
		t.Fatalf("images = %+v", evs[0].Images)
	}
}

// The same attachment carries task notices and other agents' messages;
// those are not a person's words and stay out of the chat.
func TestQueuedCommandFromOthersIsNotShown(t *testing.T) {
	for name, line := range map[string]string{
		"task notice":      `{"attachment":{"type":"queued_command","prompt":"<task-notification>\n<task-id>a1</task-id>\n</task-notification>","commandMode":"task-notification","origin":{"kind":"task-notification"}},"type":"attachment","uuid":"u3"}`,
		"old task notice":  `{"attachment":{"type":"queued_command","prompt":"<task-notification>\n</task-notification>","commandMode":"task-notification"},"type":"attachment","uuid":"u4"}`,
		"peer":             `{"attachment":{"type":"queued_command","prompt":"status?","commandMode":"prompt","origin":{"kind":"peer"},"isMeta":true},"type":"attachment","uuid":"u5"}`,
		"no origin":        `{"attachment":{"type":"queued_command","prompt":"hello","commandMode":"prompt"},"type":"attachment","uuid":"u6"}`,
		"injected":         `{"attachment":{"type":"queued_command","prompt":"<system-reminder>x</system-reminder>","commandMode":"prompt","origin":{"kind":"human"}},"type":"attachment","uuid":"u7"}`,
		"empty":            `{"attachment":{"type":"queued_command","prompt":"  ","commandMode":"prompt","origin":{"kind":"human"}},"type":"attachment","uuid":"u8"}`,
		"other attachment": `{"attachment":{"type":"plan_mode","prompt":"x","origin":{"kind":"human"}},"type":"attachment","uuid":"u9"}`,
		"bash mode":        `{"attachment":{"type":"queued_command","prompt":"ls","commandMode":"bash","origin":{"kind":"human"}},"type":"attachment","uuid":"u10"}`,
	} {
		if evs := parseLines(t, line); len(evs) != 0 {
			t.Errorf("%s: events = %+v, want none", name, evs)
		}
	}
}

// A message that waited until the turn ended is written as an ordinary user
// record after its dequeue; nothing else about it becomes an event.
func TestDequeuedPromptShowsOnce(t *testing.T) {
	evs := parseLines(t,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-11-29T21:59:29.636Z","sessionId":"s1","content":"and then run the tests"}`,
		`{"type":"queue-operation","operation":"dequeue","timestamp":"2026-11-29T21:59:53.134Z","sessionId":"s1"}`,
		`{"type":"user","uuid":"u11","timestamp":"2026-11-29T21:59:53.200Z","message":{"role":"user","content":"and then run the tests"}}`,
	)
	if len(evs) != 1 || evs[0].Type != transcript.TypeUser || evs[0].Text != "and then run the tests" {
		t.Fatalf("events = %+v", evs)
	}
}
