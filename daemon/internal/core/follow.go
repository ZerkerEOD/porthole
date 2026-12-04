package core

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// A terminal that implements term.Follower reports a pane's screen when it
// changes, so the panes of such a terminal are not asked for their screen
// four times a second. One follow runs per terminal, for all its subscribed
// panes; it is started again when that set changes. While a follow cannot
// run (the terminal refuses, or its panes are gone), the panes are polled
// like any other.

// followRetry is how long a terminal's panes are polled after its follow
// ended, before a follow is tried again.
const followRetry = 5 * time.Second

type followState struct {
	// set names what is followed: every "key=pane" pair, sorted. gen
	// counts the follows started for the terminal, so one that was replaced
	// can tell it is no longer the current one.
	set    string
	gen    int
	cancel context.CancelFunc
	// alive is cleared by the follow's goroutine when it returns.
	alive bool
	// retryAt is when a follow that ended may be started again.
	retryAt time.Time
}

type follows struct {
	mu sync.Mutex
	by map[string]*followState // by terminal name
}

// syncFollow makes the running follows match ts and returns the panes a
// follow serves now, which the caller must not poll.
func (r *Registry) syncFollow(ctx context.Context, ts []paneTarget) map[string]bool {
	served := map[string]bool{}
	type group struct {
		f     term.Follower
		keys  map[string][]paneTarget // pane -> its subscriptions
		panes []string
		pairs []string
	}
	groups := map[string]*group{}
	for _, t := range ts {
		b, err := r.tm.Of(t.pane)
		if err != nil {
			continue
		}
		f, ok := b.(term.Follower)
		if !ok {
			continue
		}
		g := groups[b.Name()]
		if g == nil {
			g = &group{f: f, keys: map[string][]paneTarget{}}
			groups[b.Name()] = g
		}
		if _, seen := g.keys[t.pane]; !seen {
			g.panes = append(g.panes, t.pane)
		}
		g.keys[t.pane] = append(g.keys[t.pane], t)
		g.pairs = append(g.pairs, t.key+"="+t.pane)
	}
	r.follows.mu.Lock()
	defer r.follows.mu.Unlock()
	if r.follows.by == nil {
		r.follows.by = map[string]*followState{}
	}
	// Stop the follows nothing is subscribed to any more.
	for name, st := range r.follows.by {
		if groups[name] == nil {
			if st.cancel != nil {
				st.cancel()
			}
			delete(r.follows.by, name)
		}
	}
	now := time.Now()
	for name, g := range groups {
		sort.Strings(g.pairs)
		sort.Strings(g.panes)
		set := strings.Join(g.pairs, "\n")
		st := r.follows.by[name]
		if st == nil {
			st = &followState{}
			r.follows.by[name] = st
		}
		if st.alive && st.set == set {
			for _, p := range g.panes {
				served[p] = true
			}
			continue
		}
		if st.alive {
			// The set changed: the old follow goes, a new one starts.
			st.cancel()
			st.alive = false
		} else if now.Before(st.retryAt) {
			continue
		}
		fctx, cancel := context.WithCancel(ctx)
		st.gen++
		st.set, st.cancel, st.alive = set, cancel, true
		keys, panes, f, gen := g.keys, g.panes, g.f, st.gen
		go func() {
			err := f.Follow(fctx, panes, 200, func(pane string, scr *term.Screen) {
				for _, t := range keys[pane] {
					r.deliverPane(t.key, scr, t.run)
				}
			})
			cancel()
			r.follows.mu.Lock()
			// Only the follow that is still the terminal's own marks it
			// ended; one replaced by a newer set has nothing to say.
			if cur := r.follows.by[name]; cur == st && st.gen == gen {
				st.alive = false
				st.retryAt = time.Now().Add(r.followRetryOr())
			}
			r.follows.mu.Unlock()
			if err != nil && fctx.Err() == nil {
				r.log.Debug("follow ended", "terminal", name, "err", err)
			}
		}()
		for _, p := range g.panes {
			served[p] = true
		}
	}
	return served
}

func (r *Registry) followRetryOr() time.Duration {
	if r.followRetry > 0 {
		return r.followRetry
	}
	return followRetry
}

// unpinAttached lets a session the daemon started take the size of the
// window a person attached to it. Such a session starts at a size of its
// own and keeps it whoever looks; once someone does, their window decides,
// as it does in tmux.
func (r *Registry) unpinAttached(ctx context.Context, panes []term.Pane) {
	done := map[string]bool{}
	for _, p := range panes {
		k := p.Backend + "\x00" + p.SessionID
		if !p.SizePinned || p.Attached <= 0 || done[k] || !r.startedHere(p.SessionName) {
			continue
		}
		done[k] = true
		b, ok := r.tm.Backend(p.Backend)
		if !ok {
			continue
		}
		u, ok := b.(term.Unpinner)
		if !ok {
			continue
		}
		if err := u.Unpin(ctx, p.SessionID); err != nil {
			r.log.Debug("session size not released", "terminal", p.Backend, "terminal_session", p.SessionName, "err", err)
			continue
		}
		r.log.Info("session takes the attached window's size", "terminal", p.Backend, "terminal_session", p.SessionName)
	}
}
