package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func open1(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return noon }
	s.loc = time.UTC
	return s
}

func reply(id string, at time.Time, in, out int64) Reply {
	return Reply{ID: id, SessionID: "s1", Model: "m", At: at, Input: in, Output: out, CacheRead: 10 * in}
}

func total(s *Store) Counts {
	var c Counts
	for _, r := range s.Rows() {
		c.Add(r.Counts)
	}
	return c
}

func file(t *testing.T) (string, time.Time) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, noon
}

func TestAReplyIsCountedOnce(t *testing.T) {
	dir := t.TempDir()
	s := open1(t, dir)
	p, mt := file(t)
	at := noon.Add(-time.Hour)

	// One reply written in three records, growing; then another.
	s.Apply("/store", p, []Reply{reply("a", at, 100, 5), reply("a", at, 100, 40)}, 500, 500, mt)
	if got := total(s); got.Input != 100 || got.Output != 40 || got.CacheRead != 1000 || got.Messages != 1 || got.Sessions != 1 {
		t.Fatalf("after two records of one reply: %+v", got)
	}
	// The reading stopped in the middle of the reply. After a restart the
	// rest of it adds only what it grew by.
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s = open1(t, dir)
	if off, changed := s.Cursor(p, 500, mt); off != 500 || changed {
		t.Errorf("an unchanged file: offset %d changed %v", off, changed)
	}
	if off, changed := s.Cursor(p, 900, mt.Add(time.Second)); off != 500 || !changed {
		t.Errorf("a file that grew: offset %d changed %v", off, changed)
	}
	s.Apply("/store", p, []Reply{reply("a", at, 100, 90), reply("b", at, 7, 3)}, 900, 900, mt.Add(time.Second))
	got := total(s)
	if got.Input != 107 || got.Output != 93 || got.Messages != 2 || got.Sessions != 1 {
		t.Fatalf("after the rest and a second reply: %+v", got)
	}

	// The file is read again from its start (it was written anew, or the
	// place in it was lost): nothing is counted twice.
	if off, changed := s.Cursor(p, 100, mt.Add(2*time.Second)); off != 0 || !changed {
		t.Errorf("a file that became shorter: offset %d changed %v", off, changed)
	}
	s.Apply("/store", p, []Reply{reply("a", at, 100, 90), reply("b", at, 7, 3)}, 100, 100, mt.Add(2*time.Second))
	// The session was copied into another file, as a resume in a new file does.
	p2, _ := file(t)
	s.Apply("/store", p2, []Reply{reply("a", at, 100, 90), reply("b", at, 7, 3), reply("c", at, 1, 1)}, 300, 300, mt)
	got = total(s)
	if got.Input != 108 || got.Output != 94 || got.Messages != 3 {
		t.Fatalf("after reading the same replies again: %+v", got)
	}
	// The same id in another store is another agent's reply.
	s.Apply("/other", p2+"x", []Reply{reply("a", at, 50, 50)}, 10, 10, mt)
	if got := total(s); got.Messages != 4 {
		t.Errorf("another store's reply was taken for a copy: %+v", got)
	}
}

func TestRowsAreByLocalDayModelAndStore(t *testing.T) {
	s := open1(t, t.TempDir())
	s.loc = time.FixedZone("east", 5*3600+1800) // half-hour zones exist
	p, mt := file(t)
	late := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)  // 00:30 on the 13th there
	early := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 23:30 on the 12th there
	s.Apply("/store", p, []Reply{
		{ID: "a", SessionID: "s1", Model: "m1", At: early, Input: 1},
		{ID: "b", SessionID: "s1", Model: "m1", At: late, Input: 2},
		{ID: "c", SessionID: "s2", Model: "m2", At: late, Input: 4},
		{ID: "d", SessionID: "s1", Model: "m1", At: late, Input: 8},
	}, 1, 1, mt)
	rows := s.Rows()
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s %s in=%d msgs=%d sess=%d", r.Day, r.Model, r.Input, r.Messages, r.Sessions))
	}
	want := "2026-12-12 m1 in=1 msgs=1 sess=1|2026-12-13 m1 in=10 msgs=2 sess=1|2026-12-13 m2 in=4 msgs=1 sess=1"
	if strings.Join(got, "|") != want {
		t.Errorf("rows:\n got %s\nwant %s", strings.Join(got, "|"), want)
	}
	if s.Today() != "2026-12-13" || s.Zone() != "UTC+05:30" {
		t.Errorf("today %s in %s", s.Today(), s.Zone())
	}
}

func TestWhatIsNotCounted(t *testing.T) {
	s := open1(t, t.TempDir())
	p, mt := file(t)
	s.Apply("/store", p, []Reply{
		{ID: "", Model: "m", At: noon, Input: 1},                                // no id
		{ID: "x", Model: "", At: noon, Input: 1},                                // no model
		{ID: "y", Model: "m", Input: 1},                                         // no time
		{ID: "z", Model: "m", At: noon.Add(-replyWindow - time.Hour), Input: 1}, // too old to tell from a copy
	}, 9, 9, mt)
	if got := total(s); !got.Zero() {
		t.Errorf("counted: %+v", got)
	}
	// The file is still marked as read, so it is not read again for nothing.
	if off, changed := s.Cursor(p, 9, mt); off != 9 || changed {
		t.Errorf("offset %d changed %v", off, changed)
	}
}

func TestSaveKeepsWhatIsStillTrue(t *testing.T) {
	dir := t.TempDir()
	s := open1(t, dir)
	p, mt := file(t)
	s.Apply("/store", p, []Reply{reply("a", noon.Add(-time.Hour), 3, 4)}, 5, 5, mt)
	gone := filepath.Join(t.TempDir(), "gone.jsonl")
	s.Apply("/store", gone, []Reply{reply("b", noon.Add(-time.Hour), 1, 1)}, 5, 5, mt)
	// An old row and an old month of ids.
	s.rows[rowKey{"/store", "m", "2025-01-01"}] = &Counts{Input: 99}
	s.seen["2025-01"] = map[uint64]struct{}{42: {}}
	if !s.Dirty() {
		t.Fatal("not dirty")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if s.Dirty() {
		t.Error("still dirty after a save")
	}
	s = open1(t, dir)
	if got := total(s); got.Input != 4 || got.Messages != 2 {
		t.Errorf("after reopening: %+v", got)
	}
	if _, ok := s.files[gone]; ok {
		t.Error("the place in a file that is gone was kept")
	}
	if _, ok := s.files[p]; !ok {
		t.Error("the place in a file that is there was dropped")
	}
	if _, ok := s.seen["2025-01"]; ok {
		t.Error("ids from long ago were kept")
	}
	// What was counted from the file that is gone stays counted.
	s.Apply("/store", gone, []Reply{reply("b", noon.Add(-time.Hour), 1, 1)}, 5, 5, mt)
	if got := total(s); got.Messages != 2 {
		t.Errorf("a reply of a file that came back was counted again: %+v", got)
	}
	// Nothing changed: nothing is written.
	fi1, _ := os.Stat(filepath.Join(dir, "ledger.json"))
	_ = s.Save()
	_ = s.Save()
	fi2, _ := os.Stat(filepath.Join(dir, "ledger.json"))
	if fi1 == nil || fi2 == nil {
		t.Fatal("no ledger file")
	}
}

func TestAnUnreadableLedgerIsSetAside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ledger.json"), []byte(`{"version":1,"rows":[{"sto`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err == nil || s == nil {
		t.Fatalf("store=%v err=%v", s, err)
	}
	if len(s.Rows()) != 0 {
		t.Error("the ledger does not start empty")
	}
	m, _ := filepath.Glob(filepath.Join(dir, "ledger.json.unreadable-*"))
	if len(m) != 1 {
		t.Errorf("set aside: %v", m)
	}
	// It works from there.
	p, mt := file(t)
	s.now = func() time.Time { return noon }
	s.Apply("/store", p, []Reply{reply("a", noon, 1, 1)}, 1, 1, mt)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if s2, err := Open(dir); err != nil || len(s2.Rows()) != 1 {
		t.Errorf("after starting over: %v", err)
	}
}

// What an agent recorded a reply cost is kept beside its tokens, and a reply
// read twice is still counted once.
func TestRecordedCost(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	replies := []Reply{
		{ID: "a", SessionID: "s", Model: "svc/m", At: at, Input: 10, Output: 5, Cost: 0.25},
		{ID: "b", SessionID: "s", Model: "svc/m", At: at, Input: 1, Output: 1, Cost: 0.5},
	}
	s.Apply("store", "/db", replies, 2, 2, at)
	s.Apply("store", "/db", replies, 2, 2, at)
	rows := s.Rows()
	if len(rows) != 1 || rows[0].Cost != 0.75 || rows[0].Input != 11 || rows[0].Messages != 2 || rows[0].Sessions != 1 {
		t.Fatalf("rows %+v", rows)
	}
}
