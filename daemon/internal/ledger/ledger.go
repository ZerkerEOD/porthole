// Package ledger keeps how many tokens each agent's sessions used, by day
// and by model, across restarts and after the agent's own session files are
// gone.
//
// It is fed the replies found in session files, a file at a time and from
// where the last reading stopped. A reply is counted once however often it
// is read: the place reached in each file is kept together with the totals,
// in one file that is replaced whole, and the ids of the replies counted
// are kept beside them for the cases where a place in a file is no help
// (a session copied into a new file, a file read again from its start).
package ledger

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Counts is the token use of a set of replies.
type Counts struct {
	Input      int64 `json:"input,omitempty"`
	Output     int64 `json:"output,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
	// Messages is the number of replies, Sessions the number of sessions
	// that had one.
	Messages int64 `json:"messages,omitempty"`
	Sessions int64 `json:"sessions,omitempty"`
	// Cost is what the replies cost as the agent itself recorded it, in
	// dollars; zero for an agent that records none.
	Cost float64 `json:"cost,omitempty"`
}

// Add adds o to c.
func (c *Counts) Add(o Counts) {
	c.Input += o.Input
	c.Output += o.Output
	c.CacheRead += o.CacheRead
	c.CacheWrite += o.CacheWrite
	c.Messages += o.Messages
	c.Sessions += o.Sessions
	c.Cost += o.Cost
}

// Tokens is every token counted, read or written.
func (c Counts) Tokens() int64 { return c.Input + c.Output + c.CacheRead + c.CacheWrite }

// Zero reports whether nothing was counted.
func (c Counts) Zero() bool { return c == Counts{} }

// Reply is one reply of an agent as a session file records it. A file may
// record one reply several times while it is written, each time with the
// counters as they stood: the largest of each is the reply's use.
type Reply struct {
	// ID names the reply; SessionID the session it is part of.
	ID, SessionID string
	Model         string
	At            time.Time
	Input         int64
	Output        int64
	CacheRead     int64
	CacheWrite    int64
	// Cost is what the agent recorded the reply cost, when it records that.
	Cost float64
}

// Row is the use of one model on one day in one store, a store being the
// directory an agent keeps its sessions in.
type Row struct {
	Store string `json:"store"`
	Model string `json:"model"`
	Day   string `json:"day"` // the local date, 2006-01-02
	Counts
}

type rowKey struct{ store, model, day string }

// fileState is how far a session file was read, and the reply that was
// being written when the reading stopped.
type fileState struct {
	Offset  int64  `json:"offset"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"` // unix nanoseconds
	Open    *open  `json:"open,omitempty"`
	Store   string `json:"store"`
}

type open struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Day   string `json:"day"`
	Counts
}

// How long things are kept. A reply older than replyWindow is not counted
// when it is first read, so the ids of counted replies need to be kept only
// a little longer than that.
const (
	rowDays     = 400
	replyWindow = 45 * 24 * time.Hour
	seenMonths  = 3
)

// Store is the ledger of one machine.
type Store struct {
	mu    sync.Mutex
	path  string
	rows  map[rowKey]*Counts
	files map[string]*fileState
	// seen holds the replies and the sessions already counted, as hashes,
	// by the month they were counted in.
	seen  map[string]map[uint64]struct{}
	dirty bool
	now   func() time.Time
	loc   *time.Location
}

// state is the file the ledger is kept in.
type state struct {
	Version int                   `json:"version"`
	Rows    []Row                 `json:"rows"`
	Files   map[string]*fileState `json:"files"`
	// Seen is, per month, the hashes as 8 bytes each, base64.
	Seen map[string]string `json:"seen"`
}

// Open reads the ledger kept in dir, or starts an empty one there. A file
// that cannot be read is set aside and the ledger starts over: what the
// session files still hold is counted again from them.
func Open(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "ledger.json"), rows: map[rowKey]*Counts{}, files: map[string]*fileState{}, seen: map[string]map[uint64]struct{}{}, now: time.Now, loc: time.Local}
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var st state
	if json.Unmarshal(b, &st) != nil || st.Version != 1 {
		aside := fmt.Sprintf("%s.unreadable-%d", s.path, s.now().Unix())
		_ = os.Rename(s.path, aside)
		return s, fmt.Errorf("the usage ledger could not be read and was set aside as %s", aside)
	}
	for _, r := range st.Rows {
		c := r.Counts
		s.rows[rowKey{r.Store, r.Model, r.Day}] = &c
	}
	if st.Files != nil {
		s.files = st.Files
	}
	for month, enc := range st.Seen {
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			continue
		}
		set := make(map[uint64]struct{}, len(raw)/8)
		for i := 0; i+8 <= len(raw); i += 8 {
			set[binary.LittleEndian.Uint64(raw[i:])] = struct{}{}
		}
		s.seen[month] = set
	}
	return s, nil
}

func hashOf(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func (s *Store) wasSeen(h uint64) bool {
	for _, set := range s.seen {
		if _, ok := set[h]; ok {
			return true
		}
	}
	return false
}

func (s *Store) markSeen(h uint64) {
	month := s.now().In(s.loc).Format("2006-01")
	set := s.seen[month]
	if set == nil {
		set = map[uint64]struct{}{}
		s.seen[month] = set
	}
	set[h] = struct{}{}
}

func (s *Store) row(store, model, day string) *Counts {
	k := rowKey{store, model, day}
	c := s.rows[k]
	if c == nil {
		c = &Counts{}
		s.rows[k] = c
	}
	return c
}

// Cursor returns where to read a session file from: the place reached
// before, or the start when the file is new or has become shorter. It
// reports false when the file has not changed since it was last read.
func (s *Store) Cursor(path string, size int64, mtime time.Time) (offset int64, changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[path]
	if f == nil {
		return 0, true
	}
	if size == f.Size && mtime.UnixNano() == f.ModTime {
		return f.Offset, false
	}
	if size < f.Offset {
		// Written anew. The replies already counted are known by their ids.
		return 0, true
	}
	return f.Offset, true
}

// Apply counts the replies read from a session file of a store, starting
// at the place Cursor gave, and records that the file was read up to next.
func (s *Store) Apply(store, path string, replies []Reply, next, size int64, mtime time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[path]
	if f == nil || next < f.Offset {
		f = &fileState{}
		s.files[path] = f
	}
	f.Store = store
	oldest := s.now().Add(-replyWindow)
	for _, r := range replies {
		if r.ID == "" || r.Model == "" || r.At.IsZero() || r.At.Before(oldest) {
			continue
		}
		now := Counts{Input: r.Input, Output: r.Output, CacheRead: r.CacheRead, CacheWrite: r.CacheWrite, Cost: r.Cost}
		if f.Open != nil && f.Open.ID == r.ID {
			// More of the reply that was being written: count what it
			// grew by.
			grown := Counts{
				Input:      max(now.Input, f.Open.Input) - f.Open.Input,
				Output:     max(now.Output, f.Open.Output) - f.Open.Output,
				CacheRead:  max(now.CacheRead, f.Open.CacheRead) - f.Open.CacheRead,
				CacheWrite: max(now.CacheWrite, f.Open.CacheWrite) - f.Open.CacheWrite,
				Cost:       max(now.Cost, f.Open.Cost) - f.Open.Cost,
			}
			if !grown.Zero() {
				s.row(store, f.Open.Model, f.Open.Day).Add(grown)
				f.Open.Counts.Add(grown)
				s.dirty = true
			}
			continue
		}
		// Another reply: the one before it is complete.
		f.Open = nil
		h := hashOf("r", store, r.ID)
		if s.wasSeen(h) {
			// Counted before, in this file or in the one this was copied from.
			continue
		}
		s.markSeen(h)
		day := r.At.In(s.loc).Format("2006-01-02")
		now.Messages = 1
		if sh := hashOf("s", store, day, r.Model, r.SessionID); !s.wasSeen(sh) {
			s.markSeen(sh)
			now.Sessions = 1
		}
		s.row(store, r.Model, day).Add(now)
		f.Open = &open{ID: r.ID, Model: r.Model, Day: day, Counts: Counts{Input: now.Input, Output: now.Output, CacheRead: now.CacheRead, CacheWrite: now.CacheWrite, Cost: now.Cost}}
		s.dirty = true
	}
	if f.Offset != next || f.Size != size || f.ModTime != mtime.UnixNano() {
		f.Offset, f.Size, f.ModTime = next, size, mtime.UnixNano()
		s.dirty = true
	}
}

// Rows returns every day row, oldest first.
func (s *Store) Rows() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rowsLocked()
}

func (s *Store) rowsLocked() []Row {
	out := make([]Row, 0, len(s.rows))
	for k, c := range s.rows {
		out = append(out, Row{Store: k.store, Model: k.model, Day: k.day, Counts: *c})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Store != b.Store {
			return a.Store < b.Store
		}
		return a.Model < b.Model
	})
	return out
}

// Today is the local date rows are filed under now.
func (s *Store) Today() string { return s.now().In(s.loc).Format("2006-01-02") }

// Zone says which time zone days are cut in, as its offset from UTC now
// ("UTC+01:00"): the machine's own zone has no name a phone could use.
func (s *Store) Zone() string { return "UTC" + s.now().In(s.loc).Format("-07:00") }

// Dirty reports whether there is something to save.
func (s *Store) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}

// Save writes the ledger when it changed, dropping what is past keeping:
// day rows older than rowDays, the ids of replies counted more than
// seenMonths months ago, and the places reached in files that are gone.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	now := s.now().In(s.loc)
	oldestDay := now.AddDate(0, 0, -rowDays).Format("2006-01-02")
	for k := range s.rows {
		if k.day < oldestDay {
			delete(s.rows, k)
		}
	}
	oldestMonth := now.AddDate(0, -(seenMonths - 1), 0).Format("2006-01")
	for m := range s.seen {
		if m < oldestMonth {
			delete(s.seen, m)
		}
	}
	for p := range s.files {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			delete(s.files, p)
		}
	}
	st := state{Version: 1, Rows: s.rowsLocked(), Files: s.files, Seen: map[string]string{}}
	for month, set := range s.seen {
		raw := make([]byte, 0, len(set)*8)
		for h := range set {
			raw = binary.LittleEndian.AppendUint64(raw, h)
		}
		st.Seen[month] = base64.StdEncoding.EncodeToString(raw)
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.dirty = false
	return nil
}
