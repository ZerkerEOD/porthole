package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// How long the CLI gets to answer a model or effort change, how often its
// transcript is read meanwhile, and how much of it at most.
var (
	// Longer than a scan takes to come round, which is what finds the
	// transcript of a session that had none.
	settingWait = 10 * time.Second
	settingPoll = 150 * time.Millisecond
)

const maxSettingRead = 512 * 1024

// SetModel changes the model of a running session and returns the CLI's
// own name for the model it reports having set.
func (r *Registry) SetModel(ctx context.Context, key, model string) (string, error) {
	return r.setSetting(ctx, key, provider.SettingModel, model)
}

// SetEffort changes the reasoning effort of a running session.
func (r *Registry) SetEffort(ctx context.Context, key, effort string) (string, error) {
	return r.setSetting(ctx, key, provider.SettingEffort, effort)
}

// setSetting types the provider's command for the change at the session's
// prompt, then reads what the CLI wrote to the transcript in answer. It
// refuses unless the session is at its prompt: during a turn the CLI
// queues what is typed, and in a dialog the keys mean something else.
func (r *Registry) setSetting(ctx context.Context, key, setting, value string) (string, error) {
	s, ok := r.Get(key)
	if !ok {
		return "", errors.New("unknown session")
	}
	if reached, handled, err := r.setSettingRemote(ctx, s, setting, value); handled {
		return reached, err
	}
	if !s.Controllable {
		return "", errors.New("session is not controllable")
	}
	p, _ := r.Provider(s.Provider)
	sw, can := p.(provider.SettingSwitcher)
	caps := r.caps(s.Provider)
	if !can || (setting == provider.SettingModel && !caps.ModelSwitch) || (setting == provider.SettingEffort && !caps.EffortSwitch) {
		return "", errors.New("this agent's " + setting + " cannot be changed while it runs")
	}
	input, err := sw.SwitchInput(setting, value)
	if err != nil {
		return "", err
	}
	if s.Pending {
		return "", errors.New("the session is still starting")
	}
	if s.Question != nil || s.Status == transcript.StatusWaitingPermission || r.perm.HasPending(key) {
		return "", errors.New("answer the open dialog first")
	}
	if s.Status == transcript.StatusBusy {
		return "", errors.New("wait until the agent has finished its turn")
	}
	if len(s.Queued) > 0 {
		return "", errors.New("messages are queued ahead of it; wait until they have gone")
	}
	r.mu.Lock()
	if r.answering[key] {
		r.mu.Unlock()
		return "", errors.New("session is busy with another request")
	}
	r.answering[key] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.answering, key)
		r.mu.Unlock()
	}()

	// Only what the CLI writes from here on is its answer. A session that
	// has not been sent anything yet has no transcript; the CLI starts one
	// with this command, and the next scan finds it.
	path := s.TranscriptPath
	var from int64
	if fi, err := os.Stat(path); path != "" && err == nil {
		from = fi.Size()
	}
	if err := r.tm.SendText(ctx, s.PaneID, input, true); err != nil {
		return "", err
	}
	r.log.Info("setting request", "session", key, "setting", setting, "value", value)
	deadline := time.Now().Add(settingWait)
	for {
		if path == "" {
			if cur, ok := r.Get(key); ok {
				path = cur.TranscriptPath
			}
		}
		var lines [][]byte
		if path != "" {
			lines = linesSince(path, from)
		}
		reached, done, err := sw.SwitchResult(setting, value, lines)
		if done {
			if err != nil {
				r.log.Warn("setting refused", "session", key, "setting", setting, "value", value, "err", err)
				return "", err
			}
			r.log.Info("setting changed", "session", key, "setting", setting, "value", value, "reached", reached)
			if setting == provider.SettingModel {
				r.modelChanged(key, value)
			}
			return reached, nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("the agent did not confirm the change; look at the terminal view")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(settingPoll):
		}
	}
}

// modelChanged shows the model a session was switched to until its next
// reply names the model itself.
func (r *Registry) modelChanged(key, model string) {
	r.mu.RLock()
	f := r.followers[key]
	r.mu.RUnlock()
	if f != nil {
		f.mu.Lock()
		f.model = model
		f.mu.Unlock()
	}
	if s, ok := r.Get(key); ok && s.Model != model {
		s.Model = model
		r.upsert(s)
	}
}

// linesSince returns the complete lines of path from offset on, at most
// maxSettingRead bytes of them.
func linesSince(path string, from int64) [][]byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSettingRead))
	if err != nil {
		return nil
	}
	// A line still being written has no newline yet.
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	} else {
		return nil
	}
	return bytes.Split(b, []byte{'\n'})
}
