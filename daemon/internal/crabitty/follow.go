package crabitty

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/term"
)

// A stream sends a pane's scrollback with its first frame only, so the
// rows above the screen are read again with a capture while the screen
// keeps changing (at most every historyEvery) and once more when it has
// been still for historySettle.
const (
	historyEvery  = 2 * time.Second
	historySettle = 700 * time.Millisecond
	streamLineMax = 4 << 20 // one frame is at most 960 KiB of text, escaped
)

// streamLine is one line of `stream --json`.
type streamLine struct {
	Kind string `json:"kind"`
	Pane int64  `json:"pane"`
	frame
	Reason string `json:"reason"`
}

type followed struct {
	history []string
	last    *frame
	// stale is set when the screen changed since the history was read.
	stale     bool
	changedAt time.Time
	readAt    time.Time
}

// Follow implements term.Follower with one `crabitty stream` for all the
// panes: the service sends a pane's screen when it changes and nothing
// while it does not, which replaces a capture per pane several times a
// second.
func (c *Client) Follow(ctx context.Context, panes []string, scrollback int, each func(paneID string, s *term.Screen)) error {
	if len(panes) == 0 {
		return nil
	}
	if !c.features(ctx)["stream"] {
		return errors.New("crabitty: this Crabitty has no stream")
	}
	history := clampHistory(scrollback)
	args := []string{"stream", "--json", "--styled", "--interval", "100"}
	if history > 0 {
		args = append(args, "--history", strconv.Itoa(history))
	}
	state := map[string]*followed{}
	for _, p := range panes {
		id, err := native(p)
		if err != nil {
			return err
		}
		args = append(args, "-t", id)
		state[p] = &followed{}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	type read struct {
		line streamLine
		err  error // the command's error object
	}
	in := make(chan read)
	go func() {
		defer close(in)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), streamLineMax)
		for sc.Scan() {
			var r read
			var eo struct {
				Error *struct {
					Name    string `json:"name"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &eo) == nil && eo.Error != nil {
				r.err = errors.New("crabitty stream: " + eo.Error.Message)
			} else if json.Unmarshal(sc.Bytes(), &r.line) != nil {
				continue
			}
			select {
			case in <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var failed error
	for {
		select {
		case r, ok := <-in:
			if !ok {
				werr := cmd.Wait()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if failed != nil {
					return failed
				}
				return werr
			}
			if r.err != nil {
				failed = r.err
				continue
			}
			id := wire(r.line.Pane)
			st := state[id]
			if st == nil || r.line.Kind != "screen" {
				continue
			}
			f := r.line.frame
			now := time.Now()
			if st.last == nil {
				// The first frame carries the rows above the screen.
				st.history, st.readAt = lines(f.History), now
			} else {
				st.stale, st.changedAt = true, now
			}
			st.last = &f
			each(id, screen(&f, st.history))
		case <-tick.C:
			if history == 0 {
				continue
			}
			now := time.Now()
			for id, st := range state {
				if !st.stale || (now.Sub(st.changedAt) < historySettle && now.Sub(st.readAt) < historyEvery) {
					continue
				}
				nid, _ := native(id)
				f, err := c.capture(ctx, nid, history)
				st.readAt = now
				if err != nil {
					// The pane may be gone, which the stream says itself.
					st.stale = false
					continue
				}
				st.history, st.last, st.stale = lines(f.History), f, false
				each(id, screen(f, st.history))
			}
		case <-ctx.Done():
			_ = cmd.Wait()
			return ctx.Err()
		}
	}
}
