package claude

import "testing"

func TestUnwrapPasted(t *testing.T) {
	in := "\n\n<pasted_content id=\"a7ac\">\nI ran this in a separate window:\n```\n$ echo hi\nhi\n[exit 0]\n```\n</pasted_content id=\"a7ac\">\n"
	want := "I ran this in a separate window:\n```\n$ echo hi\nhi\n[exit 0]\n```"
	if got := unwrapPasted(in); got != want {
		t.Fatalf("got %q", got)
	}
	if got := unwrapPasted("plain text"); got != "plain text" {
		t.Fatalf("plain text changed: %q", got)
	}
}

// Claude Code 2.1 writes a pasted message as a plain string content, the
// envelope included. Shown as written, the message would not match the one
// the phone sent, and its pending bubble would never clear.
func TestPastedMessageAsPlainString(t *testing.T) {
	line := `{"type":"user","uuid":"u1","timestamp":"2026-11-29T22:32:46.000Z","message":{"role":"user","content":"\n\n<pasted_content id=\"6dc7\">\nhome dir is fine.\n\nand tmp as well\n</pasted_content id=\"6dc7\">\n"}}`
	evs := parseLines(t, line)
	if len(evs) != 1 || evs[0].Text != "home dir is fine.\n\nand tmp as well" {
		t.Fatalf("events = %+v", evs)
	}
	// An envelope around nothing a person wrote stays hidden.
	if evs := parseLines(t, `{"type":"user","uuid":"u2","message":{"role":"user","content":"<pasted_content id=\"a\">\n<system-reminder>x</system-reminder>\n</pasted_content id=\"a\">"}}`); len(evs) != 0 {
		t.Fatalf("injected text shown: %+v", evs)
	}
}
