package core

import (
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/opencode/opencodetest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// A session that is a row in a database and not a file goes through the
// registry like any other: it is listed in the history, opened, followed
// while it is written, and its data folder comes from the configuration
// when a wrapper keeps it somewhere of its own.
func TestDatabaseSessionThroughTheRegistry(t *testing.T) {
	home := pinHome(t)
	dir := filepath.Join(home, "sandbox", "share")
	path, w := opencodetest.Seed(t, dir)
	cfg := config.Default()
	cfg.Opencode.Profiles = []string{dir}
	r := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.discoverProfiles(nil)
	if ps := r.profilesOf("opencode"); len(ps) != 1 || ps[0].Dir != dir {
		t.Fatalf("profiles %+v", ps)
	}
	r.indexHistory()
	key := "opencode:" + opencodetest.Session
	s, ok := r.Get(key)
	if !ok {
		t.Fatalf("the session is not in the history: %v", r.Sessions())
	}
	if s.Title != "Unix timestamp command" || s.Cwd != opencodetest.Cwd || s.Model != "local/qwen3.8:27b" || s.Status != transcript.StatusExited || s.Running {
		t.Errorf("card %+v", s)
	}
	if want := path + "#" + opencodetest.Session; s.TranscriptPath != want || s.Profile != dir {
		t.Errorf("transcript %q in profile %q, want %q in %q", s.TranscriptPath, s.Profile, want, dir)
	}

	evs, more, err := r.Subscribe(key, 0, 500)
	if err != nil || more || len(evs) == 0 {
		t.Fatalf("subscribe: %d events, more=%v, %v", len(evs), more, err)
	}
	if evs[0].Type != transcript.TypeUser || !strings.HasPrefix(evs[0].Text, "Use your shell tool") || evs[0].Seq != 1 {
		t.Errorf("first event %+v", evs[0])
	}
	last := evs[len(evs)-1].Seq

	// What is written next reaches the follower as a continuation.
	rec := &keyEvents{key: key}
	r.AddListener(rec)
	now := time.Now().UnixMilli()
	if _, err := w.Exec(`insert into session_message values ('msg_new', ?, 'user', 900, ?, ?, '{"text":"and again"}')`, opencodetest.Session, now, now); err != nil {
		t.Fatal(err)
	}
	r.pumpAll()
	got := rec.evs
	if len(got) != 2 || got[0].Type != transcript.TypeUser || got[0].Text != "and again" || got[0].Seq != last+1 {
		t.Fatalf("after a new prompt the listeners got %+v", got)
	}
	// The card is summarized again, because the database changed.
	r.indexHistory()
	if s, _ := r.Get(key); s.LastPrompt != "and again" {
		t.Errorf("last prompt %q", s.LastPrompt)
	}
}

// keyEvents keeps the events the registry hands out for one key.
type keyEvents struct {
	recorder
	key string
	evs []transcript.Event
}

func (k *keyEvents) Events(key, _ string, evs []transcript.Event) {
	if key == k.key {
		k.evs = append(k.evs, evs...)
	}
}
