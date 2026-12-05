package core

import (
	"os"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// Notices without hooks.
//
// An agent's hooks tell the daemon when a prompt goes in and when a turn
// ends, and the notice gate turns those into pushes. Hooks are optional, so
// the scan works the same things out for itself: each running session has a
// watch that reads what is new in its transcript on every scan and remembers
// what the session was doing at the end of the scan before. The gate sends
// each notice once per wait, so a session that has hooks as well is not told
// about twice.

// watchWindow is how far back from the end of a transcript a new watch
// starts reading. It only has to reach the last status the file records.
const watchWindow = 256 * 1024

// watch is what the scan keeps about one running session.
type watch struct {
	path   string
	tailer *transcript.Tailer
	parser transcript.Parser
	// skip drops the first line read: a watch that starts inside the file
	// starts inside a line.
	skip bool
	// begun is set once the transcript has been read for the first time.
	// What that first read holds is the past, not news.
	begun bool
	// status is the last status the transcript gave, for providers that
	// record busy and idle there.
	status string
	// pumped is when the transcript was last read.
	pumped time.Time

	// prompted is set when the latest read held a prompt; since is when the
	// transcript had been read before that, so the prompt went in after it.
	prompted bool
	since    time.Time

	// seen is set once the session has been through a notice pass, and last
	// is its status at the end of that pass.
	seen bool
	last string
	// turn is set while a turn has started that no end has been seen for.
	turn bool
}

// watchNews is what one read of a transcript added.
type watchNews struct {
	// first: this was the first read, so nothing in it is new.
	first bool
	// status is the last status among the lines read, "" when none.
	status string
}

// readWatch reads what is new in the transcript of a running session and
// returns it with the last status the transcript ever gave. A session with
// no transcript yet still gets a watch, for its status between scans.
func (r *Registry) readWatch(key, prov, path string) (news watchNews, status string) {
	r.watchMu.Lock()
	defer r.watchMu.Unlock()
	w := r.watches[key]
	if w == nil || w.path != path {
		old := w
		w = &watch{path: path, status: transcript.StatusUnknown}
		if old != nil {
			// The session moved to another file; what it was doing holds.
			w.seen, w.last, w.turn = old.seen, old.last, old.turn
		}
		r.watches[key] = w
	}
	if path == "" {
		return watchNews{first: true}, w.status
	}
	if w.tailer == nil {
		p, ok := r.Provider(prov)
		if !ok {
			return watchNews{first: true}, w.status
		}
		st, err := os.Stat(path)
		if err != nil {
			return watchNews{first: true}, w.status // not written yet
		}
		w.parser = p.NewParser()
		w.tailer = &transcript.Tailer{Path: path}
		if st.Size() > watchWindow {
			w.tailer.Offset, w.skip = st.Size()-watchWindow, true
		}
	}
	news.first = !w.begun
	prompted := false
	w.tailer.OnReset = func() {
		// Truncated or replaced: the whole file is read again, and none of
		// it is news.
		if p, ok := r.Provider(prov); ok {
			w.parser = p.NewParser()
		}
		w.skip, w.status = false, transcript.StatusUnknown
		news.first, news.status, prompted = true, "", false
	}
	before := w.pumped
	_, err := w.tailer.ReadAvailable(func(line []byte) error {
		if w.skip {
			w.skip = false
			return nil
		}
		evs, perr := w.parser.ParseLine(line)
		if perr != nil {
			return nil
		}
		for _, ev := range evs {
			if ev.Sidechain {
				continue
			}
			switch ev.Type {
			case transcript.TypeUser:
				prompted = true
			case transcript.TypeStatus:
				if ev.Status != "" {
					news.status, w.status = ev.Status, ev.Status
				}
			}
		}
		return nil
	})
	if err != nil {
		return watchNews{first: !w.begun}, w.status
	}
	w.begun, w.pumped = true, time.Now()
	if prompted && !news.first {
		if !w.prompted {
			w.since = before
		}
		w.prompted = true
	}
	return news, w.status
}

// dropWatch forgets a session that is gone or no longer runs.
func (r *Registry) dropWatch(key string) {
	r.watchMu.Lock()
	delete(r.watches, key)
	r.watchMu.Unlock()
}

// inTurn reports whether a status means the agent is in the middle of a
// turn.
func inTurn(status string) bool {
	return status == transcript.StatusBusy || status == transcript.StatusWaitingPermission
}

// scanNotices runs at the end of a scan. It compares every running session
// with what it was doing at the end of the scan before and tells the notice
// gate what a hook would have told it:
//
//   - a prompt went in: a new wait starts;
//   - a turn that was running is over: the done notice;
//   - the session began waiting for an answer nothing else has reported:
//     the input notice, or the permission notice when it is a permission
//     prompt.
//
// A session seen for the first time sends nothing, so a daemon that starts
// beside sessions that are already waiting stays quiet.
func (r *Registry) scanNotices() {
	type item struct {
		s        Session
		prev     string
		prompted bool
		since    time.Time
		turn     bool
	}
	var items []item
	r.mu.RLock()
	r.watchMu.Lock()
	for key, s := range r.sessions {
		w := r.watches[key]
		if w == nil || !s.Running || s.Pending {
			continue
		}
		prev, seen, prompted, since := w.last, w.seen, w.prompted, w.since
		w.last, w.seen, w.prompted = s.Status, true, false
		if prompted || inTurn(s.Status) {
			w.turn = true
		}
		if !seen {
			continue
		}
		it := item{s: *s, prev: prev, prompted: prompted, since: since, turn: w.turn}
		// The status was read a moment before the transcript, so beside a
		// prompt that has just gone in it may still say idle. The turn stays
		// open and the next scan decides.
		if !prompted && (s.Status == transcript.StatusIdle || s.Status == transcript.StatusWaitingInput) {
			w.turn = false
		}
		items = append(items, it)
	}
	r.watchMu.Unlock()
	r.mu.RUnlock()
	for _, it := range items {
		key := it.s.Key
		if it.prompted {
			r.gate.Prompted(key, it.since)
			continue
		}
		switch it.s.Status {
		case transcript.StatusIdle:
			if it.turn {
				r.gate.Stop(key, it.s.Title)
			}
		case transcript.StatusWaitingInput:
			// A question or a permission dialog raises its own notice.
			if it.prev != transcript.StatusWaitingInput && it.s.Question == nil && !r.perm.HasPending(key) {
				r.gate.Input(key, it.s.Title)
			}
		case transcript.StatusWaitingPermission:
			// A prompt the transcript reports for a session with no screen
			// to read it from. One read off a screen, or reported by a hook,
			// has sent this already and the gate drops the repeat.
			if it.prev != transcript.StatusWaitingPermission {
				r.gate.Permission(key, it.s.Title)
			}
		}
	}
}
