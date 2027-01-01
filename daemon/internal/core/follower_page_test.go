package core

import (
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// A page is bounded by the text it carries as well as by its count: long
// answers come a few to a page, newest first, and the rest is the next page.
func TestPageIsBoundedByItsText(t *testing.T) {
	f := &follower{nextSeq: 1}
	big := strings.Repeat("x", transcript.MaxMessageText)
	for i := 0; i < 40; i++ {
		f.events = append(f.events, transcript.Event{Seq: f.nextSeq, Type: "assistant", Text: big})
		f.nextSeq++
	}
	page, more := f.page(0, 200)
	want := pageTextMax / transcript.MaxMessageText
	if len(page) != want || !more || page[len(page)-1].Seq != 40 {
		t.Fatalf("latest page: %d events (want %d), more %v, last seq %d", len(page), want, more, page[len(page)-1].Seq)
	}
	// The page before it carries on where this one began, with none lost.
	older, _ := f.page(page[0].Seq, 200)
	if len(older) != want || older[len(older)-1].Seq != page[0].Seq-1 {
		t.Fatalf("older page: %d events ending at %d, before %d", len(older), older[len(older)-1].Seq, page[0].Seq)
	}
	// One event over the bound still comes: a page is never empty.
	g := &follower{nextSeq: 2, events: []transcript.Event{{Seq: 1, Text: strings.Repeat("y", pageTextMax+1)}}}
	if one, more := g.page(0, 200); len(one) != 1 || more {
		t.Fatalf("a single oversized event: %d events, more %v", len(one), more)
	}
	// Short events are counted as before.
	h := &follower{nextSeq: 1}
	for i := 0; i < 300; i++ {
		h.events = append(h.events, transcript.Event{Seq: h.nextSeq, Text: "hi"})
		h.nextSeq++
	}
	if p, more := h.page(0, 200); len(p) != 200 || !more {
		t.Fatalf("short events: %d, more %v", len(p), more)
	}
}
