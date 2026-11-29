package core

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// batchRec records the event batches the registry hands its listeners.
type batchRec struct {
	listenerFuncs
	mu      sync.Mutex
	batches []eventBatch
}

type eventBatch struct {
	key, epoch string
	seqs       []int64
}

func (b *batchRec) Events(key, epoch string, evs []transcript.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	eb := eventBatch{key: key, epoch: epoch}
	for _, ev := range evs {
		eb.seqs = append(eb.seqs, ev.Seq)
	}
	b.batches = append(b.batches, eb)
}

func (b *batchRec) take() []eventBatch {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.batches
	b.batches = nil
	return out
}

func textLines(texts ...string) string {
	var sb strings.Builder
	for _, t := range texts {
		line, _ := json.Marshal(transcript.Event{Type: transcript.TypeText, TS: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Text: t})
		sb.Write(line)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func seqsOf(evs []transcript.Event) []int64 {
	var out []int64
	for _, ev := range evs {
		out = append(out, ev.Seq)
	}
	return out
}

func sameSeqs(a []int64, b ...int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// followEnv is a registry with one fake session whose transcript holds
// three events.
func followEnv(t *testing.T) (r *Registry, rec *batchRec, key, path string) {
	t.Helper()
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true}}
	if err := os.MkdirAll(f.Store(), 0o755); err != nil {
		t.Fatal(err)
	}
	path = f.TranscriptPath("s1")
	if err := os.WriteFile(path, []byte(textLines("one", "two", "three")), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ = fakeRegistry(t, f)
	rec = &batchRec{}
	r.AddListener(rec)
	key = "fake:s1"
	r.upsert(Session{Key: key, ID: "s1", Provider: "fake", Running: true, TranscriptPath: path, Status: transcript.StatusIdle})
	return r, rec, key, path
}

// Events are numbered from 1. An app build that treated 0 as "no number"
// appended the whole replayed page again on every reconnect.
func TestEventsAreNumberedFromOne(t *testing.T) {
	r, _, key, _ := followEnv(t)
	evs, more, err := r.Subscribe(key, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !sameSeqs(seqsOf(evs), 1, 2, 3) || more {
		t.Fatalf("seqs = %v, more = %v", seqsOf(evs), more)
	}
	// Paging before the first event finds nothing and nothing older.
	evs, more, err = r.History(key, 1, 100)
	if err != nil || len(evs) != 0 || more {
		t.Fatalf("history before 1: %v, more = %v, err %v", seqsOf(evs), more, err)
	}
	evs, more, _ = r.History(key, 3, 1)
	if !sameSeqs(seqsOf(evs), 2) || !more {
		t.Fatalf("history before 3 limit 1: %v, more = %v", seqsOf(evs), more)
	}
}

// A client that says what it holds gets only what came later.
func TestSubscribeAfterReturnsTheMissedEvents(t *testing.T) {
	r, _, key, path := followEnv(t)
	first, err := r.SubscribePage(key, PageQuery{Limit: 100})
	if err != nil || first.Epoch == "" || first.Reset {
		t.Fatalf("first page %+v, err %v", first, err)
	}
	r.Unsubscribe(key) // the connection dropped

	appendFile(t, path, textLines("four", "five"))
	pg, err := r.SubscribePage(key, PageQuery{After: 3, Epoch: first.Epoch, Limit: 100})
	if err != nil || pg.Reset || pg.Epoch != first.Epoch || !sameSeqs(seqsOf(pg.Events), 4, 5) {
		t.Fatalf("after 3: %+v, err %v", pg, err)
	}
	r.Unsubscribe(key)

	// Nothing new is an empty continuation, not a reset.
	pg, _ = r.SubscribePage(key, PageQuery{After: 5, Epoch: first.Epoch, Limit: 100})
	if pg.Reset || len(pg.Events) != 0 {
		t.Fatalf("after 5: %+v", pg)
	}
	r.Unsubscribe(key)
}

// A cursor that cannot be continued is answered with the latest page and
// Reset, so the client replaces what it holds.
func TestSubscribeAfterResets(t *testing.T) {
	r, _, key, path := followEnv(t)
	first, _ := r.SubscribePage(key, PageQuery{Limit: 100})
	r.Unsubscribe(key)

	for name, q := range map[string]PageQuery{
		"another epoch":       {After: 2, Epoch: "from-another-run.0", Limit: 2},
		"no epoch":            {After: 2, Limit: 2},
		"ahead of the newest": {After: 9, Epoch: first.Epoch, Limit: 2},
	} {
		pg, err := r.SubscribePage(key, q)
		if err != nil || !pg.Reset || pg.Epoch != first.Epoch || !sameSeqs(seqsOf(pg.Events), 2, 3) || !pg.HasMore {
			t.Errorf("%s: %+v, err %v", name, pg, err)
		}
		r.Unsubscribe(key)
	}

	// Too far behind to send as one continuation.
	var many []string
	for i := 0; i < maxDelta+5; i++ {
		many = append(many, "x")
	}
	appendFile(t, path, textLines(many...))
	pg, err := r.SubscribePage(key, PageQuery{After: 3, Epoch: first.Epoch, Limit: 10})
	if err != nil || !pg.Reset || len(pg.Events) != 10 || pg.Events[9].Seq != int64(3+maxDelta+5) {
		t.Fatalf("far behind: reset %v, %d events, err %v", pg.Reset, len(pg.Events), err)
	}
}

// What one caller's read finds reaches the others who are subscribed: the
// follower returns each event once, so a read that kept it to itself left
// the other chats without it.
func TestAReadPassesNewEventsOn(t *testing.T) {
	r, rec, key, path := followEnv(t)
	if _, _, err := r.Subscribe(key, 0, 100); err != nil { // an open chat
		t.Fatal(err)
	}
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("opening a transcript pushed its history: %+v", got)
	}

	appendFile(t, path, textLines("four"))
	if _, _, err := r.History(key, 0, 10); err != nil { // someone pages history
		t.Fatal(err)
	}
	got := rec.take()
	if len(got) != 1 || got[0].key != key || !sameSeqs(got[0].seqs, 4) || got[0].epoch == "" {
		t.Fatalf("history read kept the new event to itself: %+v", got)
	}

	appendFile(t, path, textLines("five"))
	if _, _, err := r.Subscribe(key, 0, 10); err != nil { // a second connection opens the chat
		t.Fatal(err)
	}
	if got := rec.take(); len(got) != 1 || !sameSeqs(got[0].seqs, 5) {
		t.Fatalf("second subscribe kept the new event to itself: %+v", got)
	}

	// The regular pump has nothing left to send twice.
	r.pumpAll()
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("events sent twice: %+v", got)
	}
}

// A transcript that starts over is not sent again under new numbers: the
// events are numbered from 1 under a new epoch, and subscribers get an
// empty batch that tells them to load again.
func TestTruncatedTranscriptStartsANewEpoch(t *testing.T) {
	r, rec, key, path := followEnv(t)
	first, err := r.SubscribePage(key, PageQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(textLines("uno")), 0o644); err != nil {
		t.Fatal(err)
	}
	r.pumpAll()
	got := rec.take()
	if len(got) != 1 || len(got[0].seqs) != 0 || got[0].epoch == first.Epoch || got[0].epoch == "" {
		t.Fatalf("after truncation listeners got %+v (first epoch %s)", got, first.Epoch)
	}
	// The old cursor resets; the page is the new content from 1.
	pg, err := r.SubscribePage(key, PageQuery{After: 3, Epoch: first.Epoch, Limit: 100})
	if err != nil || !pg.Reset || pg.Epoch != got[0].epoch || !sameSeqs(seqsOf(pg.Events), 1) || pg.Events[0].Text != "uno" {
		t.Fatalf("page after truncation: %+v, err %v", pg, err)
	}
	// What is appended next is news again.
	appendFile(t, path, textLines("dos"))
	r.pumpAll()
	if got := rec.take(); len(got) != 1 || !sameSeqs(got[0].seqs, 2) || got[0].epoch != pg.Epoch {
		t.Fatalf("after the reset: %+v", got)
	}
}

// A file replaced by another of the same or larger size starts over too.
func TestReplacedTranscriptStartsANewEpoch(t *testing.T) {
	r, _, key, path := followEnv(t)
	first, _ := r.SubscribePage(key, PageQuery{Limit: 100})
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(textLines("a", "b", "c", "d")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	pg, err := r.SubscribePage(key, PageQuery{After: 3, Epoch: first.Epoch, Limit: 100})
	if err != nil || !pg.Reset || pg.Epoch == first.Epoch || !sameSeqs(seqsOf(pg.Events), 1, 2, 3, 4) || pg.Events[0].Text != "a" {
		t.Fatalf("page after replacement: %+v, err %v", pg, err)
	}
}

// A follower made again after the old one was collected does not reuse the
// epoch of numbering that a reset had ended.
func TestEpochSurvivesFollowerCollection(t *testing.T) {
	r, _, key, path := followEnv(t)
	first, _ := r.SubscribePage(key, PageQuery{Limit: 100})
	if err := os.WriteFile(path, []byte(textLines("uno")), 0o644); err != nil {
		t.Fatal(err)
	}
	second, _ := r.SubscribePage(key, PageQuery{Limit: 100})
	if second.Epoch == first.Epoch {
		t.Fatal("truncation kept the epoch")
	}
	r.Unsubscribe(key)
	r.Unsubscribe(key)
	s, _ := r.Get(key)
	s.Running = false
	r.upsert(s)
	r.mu.Lock()
	r.followers[key].lastUse = time.Now().Add(-time.Hour)
	r.mu.Unlock()
	r.gcFollowers()
	if r.Epoch(key) != "" {
		t.Fatal("follower was not collected")
	}
	third, err := r.SubscribePage(key, PageQuery{Limit: 100})
	if err != nil || third.Epoch != second.Epoch {
		t.Fatalf("epoch after collection = %q, want %q (err %v)", third.Epoch, second.Epoch, err)
	}
}
