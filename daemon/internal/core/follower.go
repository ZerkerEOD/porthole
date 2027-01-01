package core

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// maxCached caps the in-memory events per followed session. Older events are
// dropped from memory; history before that is re-read from disk on demand.
const maxCached = 20000

// maxDelta caps the events one subscribe returns to a client that asks for
// what it missed. A client further behind is told to load the latest page.
const maxDelta = 1000

// procEpoch marks this run of the daemon. Event numbers mean nothing to a
// client that got them from another run.
var procEpoch = func() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b)
}()

// follower tails one transcript and keeps its parsed events.
type follower struct {
	key       string
	path      string
	newParser func() transcript.Parser
	src       transcript.Source

	// pumpMu orders reading new lines and handing them to listeners, so two
	// callers cannot deliver their batches out of order.
	pumpMu sync.Mutex

	mu      sync.Mutex
	parser  transcript.Parser
	events  []transcript.Event
	nextSeq int64
	// resets counts the times the file was read again from its start; it is
	// part of the epoch.
	resets  int
	lastUse time.Time
	// status derived from the transcript, for providers that report busy and
	// idle only there.
	status string
	model  string
}

// newFollower follows the transcript src reads, which path names. resets is
// the count an earlier follower of the same key reached, so its numbering is
// not mistaken for this one's.
func newFollower(key string, newParser func() transcript.Parser, path string, src transcript.Source, resets int) *follower {
	f := &follower{key: key, path: path, newParser: newParser, parser: newParser(), src: src, nextSeq: 1, resets: resets, lastUse: time.Now(), status: transcript.StatusUnknown}
	return f
}

// epoch names the numbering of this follower's events: it changes when the
// daemon restarts and when the transcript is read again from its start.
func (f *follower) epoch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return procEpoch + "." + strconv.Itoa(f.resets)
}

func (f *follower) resetCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resets
}

// pump reads new lines and returns the new events (already appended). reset
// reports that the file was truncated or replaced: everything read before is
// dropped, the events are numbered from 1 again under a new epoch, and fresh
// is the whole file.
func (f *follower) pump() (fresh []transcript.Event, reset bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	onReset := func() {
		reset = true
		fresh = nil
		f.events = nil
		f.nextSeq = 1
		f.resets++
		f.parser = f.newParser()
		f.status, f.model = transcript.StatusUnknown, ""
	}
	err = f.src.Read(onReset, func(line []byte) error {
		evs, perr := f.parser.ParseLine(line)
		if perr != nil {
			return nil // a bad line is skipped, never fatal
		}
		for _, ev := range evs {
			ev.Seq = f.nextSeq
			f.nextSeq++
			if ev.Type == transcript.TypeStatus && ev.Status != "" {
				f.status = ev.Status
			}
			if ev.Model != "" {
				f.model = ev.Model
			}
			fresh = append(fresh, ev)
		}
		return nil
	})
	if len(fresh) > 0 {
		f.events = append(f.events, fresh...)
		if len(f.events) > maxCached {
			f.events = append([]transcript.Event(nil), f.events[len(f.events)-maxCached:]...)
		}
	}
	return fresh, reset, err
}

// pageTextMax bounds the text of the prompts and answers in one page.
const pageTextMax = 4 << 20

// page returns up to limit events with Seq < before (before<=0 means latest).
func (f *follower) page(before int64, limit int) (out []transcript.Event, hasMore bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastUse = time.Now()
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	end := len(f.events)
	if before > 0 {
		// Binary search for first seq >= before.
		lo, hi := 0, len(f.events)
		for lo < hi {
			mid := (lo + hi) / 2
			if f.events[mid].Seq < before {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		end = lo
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	// A prompt or an answer may be a quarter of a megabyte: a page is also
	// bounded by how much text it carries, newest first, and never empty.
	// What does not fit is the next page.
	size := 0
	for i := end - 1; i >= start; i-- {
		size += len(f.events[i].Text)
		if size > pageTextMax && i < end-1 {
			start = i + 1
			break
		}
	}
	out = append([]transcript.Event(nil), f.events[start:end]...)
	hasMore = start > 0 || (len(f.events) > 0 && f.events[0].Seq > 1)
	return out, hasMore
}

// since returns the events with Seq > after. ok is false when they cannot be
// given as a continuation: after is ahead of the newest event, older than
// the cache, or more than max events behind.
func (f *follower) since(after int64, max int) (out []transcript.Event, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastUse = time.Now()
	last := f.nextSeq - 1
	if after < 0 || after > last {
		return nil, false
	}
	if after == last {
		return nil, true
	}
	if len(f.events) == 0 || after+1 < f.events[0].Seq || last-after > int64(max) {
		return nil, false
	}
	// Seq is contiguous in the cache.
	i := int(after + 1 - f.events[0].Seq)
	return append([]transcript.Event(nil), f.events[i:]...), true
}
