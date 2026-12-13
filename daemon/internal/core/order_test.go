package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// UpdatedAt is when a session last did work, and the list is ordered by it.
// A hook, a dialog or a denied tool changes the card without being work, so
// none of them may move the time.
func TestDaemonChangesLeaveTheWorkTimeAlone(t *testing.T) {
	r := pinRegistry(t)
	worked := time.Date(2026, 12, 13, 15, 51, 14, 0, time.UTC)
	const key = "claude:abc"
	r.upsert(Session{Key: key, ID: "abc", Provider: "claude", Running: true, Status: transcript.StatusBusy, UpdatedAt: worked})

	steps := map[string]func(){
		"SetStatus":     func() { r.SetStatus(key, transcript.StatusIdle) },
		"SetDenied":     func() { r.SetDenied(key, "Bash") },
		"SetQuestion":   func() { r.SetQuestion(key, []QuestionItem{{Question: "Which one?"}}) },
		"ClearQuestion": func() { r.ClearQuestion(key, "") },
	}
	for _, name := range []string{"SetStatus", "SetDenied", "SetQuestion", "ClearQuestion"} {
		before := time.Now()
		steps[name]()
		s, _ := r.Get(key)
		if !s.UpdatedAt.Equal(worked) {
			t.Errorf("%s moved UpdatedAt to %v", name, s.UpdatedAt)
		}
		// The screen reader still learns that the session just changed.
		if got := r.lastChange(s); got.Before(before) {
			t.Errorf("%s left no trace for lastChange: %v", name, got)
		}
	}
}

// Sessions with the same time come out in the same order every call.
func TestSessionsOrderIsStable(t *testing.T) {
	r := pinRegistry(t)
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 24; i++ {
		started := at.Add(-time.Duration(i%3) * time.Hour)
		r.upsert(Session{Key: fmt.Sprintf("claude:s%02d", i), ID: fmt.Sprintf("s%02d", i), Provider: "claude", Running: true, StartedAt: started, UpdatedAt: at})
	}
	r.upsert(Session{Key: "claude:new", ID: "new", Provider: "claude", Running: true, UpdatedAt: at.Add(time.Minute)})
	r.upsert(Session{Key: "claude:gone", ID: "gone", Provider: "claude", UpdatedAt: at.Add(time.Hour)})

	keys := func() []string {
		var out []string
		for _, s := range r.Sessions() {
			out = append(out, s.Key)
		}
		return out
	}
	first := keys()
	if first[0] != "claude:new" || first[len(first)-1] != "claude:gone" {
		t.Fatalf("running sessions come first, newest work on top: %v", first)
	}
	// Among equal times: the later start first, then the key.
	if first[1] != "claude:s00" || first[2] != "claude:s03" {
		t.Errorf("ties are ordered by start and key: %v", first[:4])
	}
	for i := 0; i < 20; i++ {
		if got := keys(); fmt.Sprint(got) != fmt.Sprint(first) {
			t.Fatalf("order changed between calls:\n%v\n%v", first, got)
		}
	}
}
