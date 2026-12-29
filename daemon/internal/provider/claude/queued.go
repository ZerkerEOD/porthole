package claude

import (
	"encoding/json"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// queuedCommand is the attachment Claude Code writes when a message that
// waited in its queue is handed to the model in the middle of a turn. A
// message taken up that way gets no user record of its own.
type queuedCommand struct {
	Type        string          `json:"type"`
	Prompt      json.RawMessage `json:"prompt"`
	CommandMode string          `json:"commandMode"`
	Origin      struct {
		Kind string `json:"kind"`
	} `json:"origin"`
}

// queuedPrompt turns a queued_command attachment written for a person's
// message into the user event that message never got. Notices from
// background tasks and messages from other agents use the same attachment
// and are left out: a task notice is shown from its enqueue record.
func queuedPrompt(e entry, base transcript.Event) (transcript.Event, bool) {
	if len(e.Attachment) == 0 {
		return transcript.Event{}, false
	}
	var a queuedCommand
	if json.Unmarshal(e.Attachment, &a) != nil || a.Type != "queued_command" || a.Origin.Kind != "human" {
		return transcript.Event{}, false
	}
	if a.CommandMode != "" && a.CommandMode != "prompt" {
		return transcript.Event{}, false
	}
	text, imgs := promptContent(a.Prompt)
	text = unwrapPasted(text)
	if strings.TrimSpace(text) == "" || isSystemInjected(text) {
		return transcript.Event{}, false
	}
	ev := base
	ev.Type = transcript.TypeUser
	ev.Text, ev.Truncated = transcript.ClipMessage(text)
	ev.Images = imgs
	return ev, true
}

// promptContent reads a prompt that is either a plain string or a block
// list of text and images, the way a user record's content is read.
func promptContent(raw json.RawMessage) (string, []transcript.Image) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return "", nil
	}
	var text strings.Builder
	var imgs []transcript.Image
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if text.Len() > 0 {
				text.WriteString("\n\n")
			}
			text.WriteString(b.Text)
		case "image":
			if text.Len() > 0 {
				text.WriteString("\n\n")
			}
			// The marker stays for apps that do not show images.
			text.WriteString("_[image attached]_")
			imgs = appendImage(imgs, b)
		}
	}
	return text.String(), imgs
}
