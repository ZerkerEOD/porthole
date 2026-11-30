package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// switchingFake is a provider whose CLI takes "set <setting> <value>" at
// its prompt and answers in the transcript with a line "set <setting>
// <name>" or "no <setting>: <why>".
type switchingFake struct{ *providertest.Fake }

func (switchingFake) SwitchInput(setting, value string) (string, error) {
	if !provider.SafeArg(value) {
		return "", errors.New("bad " + setting)
	}
	return "set " + setting + " " + value, nil
}

func (switchingFake) SwitchResult(setting, _ string, lines [][]byte) (string, bool, error) {
	for _, l := range lines {
		var ev struct{ Text string }
		if json.Unmarshal(l, &ev) != nil {
			continue
		}
		if name, ok := strings.CutPrefix(ev.Text, "set "+setting+" "); ok {
			return name, true, nil
		}
		if why, ok := strings.CutPrefix(ev.Text, "no "+setting+": "); ok {
			return "", true, errors.New(why)
		}
	}
	return "", false, nil
}

type settingEnv struct {
	t    *testing.T
	r    *Registry
	path string // the session's transcript
	log  string // the tmux recorder's calls
	key  string
}

func newSettingEnv(t *testing.T, caps provider.Caps) *settingEnv {
	t.Helper()
	bin, log := fakeTmux(t)
	f := &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: caps}
	path, err := f.WriteTranscript("s1", transcript.Event{Type: transcript.TypeMeta, Meta: map[string]any{"cwd": "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	r := NewWith(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), []provider.Provider{switchingFake{f}})
	e := &settingEnv{t: t, r: r, path: path, log: log, key: "fake:s1"}
	e.put(func(s *Session) {})
	old, oldPoll := settingWait, settingPoll
	settingWait, settingPoll = 3*time.Second, 5*time.Millisecond
	t.Cleanup(func() { settingWait, settingPoll = old, oldPoll })
	return e
}

// put stores the session, at its prompt in a pane, changed by tune.
func (e *settingEnv) put(tune func(s *Session)) {
	s := Session{Key: e.key, ID: "s1", Provider: "fake", TranscriptPath: e.path, Status: transcript.StatusIdle, Running: true, Controllable: true, PaneID: "%1", Model: "old-model"}
	tune(&s)
	e.r.upsert(s)
}

// typed returns the text the registry typed into the pane, in order.
func (e *settingEnv) typed() []string {
	b, _ := os.ReadFile(e.log)
	var out []string
	for _, rec := range strings.Split(string(b), "\x1f\n") {
		args := strings.Split(rec, "\x1f")
		if len(args) >= 2 && args[0] == "send-keys" && args[len(args)-2] == "--" {
			out = append(out, args[len(args)-1])
		}
	}
	return out
}

// answer appends the CLI's reply to the transcript once something was typed.
func (e *settingEnv) answer(text string) {
	go func() {
		for i := 0; i < 600 && len(e.typed()) == 0; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		f, err := os.OpenFile(e.path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return
		}
		defer f.Close()
		line, _ := json.Marshal(map[string]string{"type": "system", "text": text})
		// In two writes: a line is read only once it is whole.
		_, _ = f.Write(line[:len(line)/2])
		time.Sleep(20 * time.Millisecond)
		_, _ = f.Write(append(line[len(line)/2:], '\n'))
	}()
}

var bothSwitches = provider.Caps{TranscriptStatus: true, ModelSwitch: true, EffortSwitch: true}

func TestSetModel(t *testing.T) {
	e := newSettingEnv(t, bothSwitches)
	// An answer from before the request is not an answer to it.
	if err := os.WriteFile(e.path, []byte(`{"type":"system","text":"set model Stale"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.answer("set model Fast One")
	got, err := e.r.SetModel(context.Background(), e.key, "fast-1")
	if err != nil || got != "Fast One" {
		t.Fatalf("SetModel = %q, %v", got, err)
	}
	if typed := e.typed(); len(typed) != 1 || typed[0] != "set model fast-1" {
		t.Fatalf("typed %q", typed)
	}
	// The card shows the model asked for until a reply names its own.
	if s, _ := e.r.Get(e.key); s.Model != "fast-1" {
		t.Fatalf("model on the card = %q", s.Model)
	}
}

// A session that was never sent anything has no transcript yet: the CLI
// starts one with the command, and a scan then tells the registry where.
func TestSetModelInAFreshSession(t *testing.T) {
	e := newSettingEnv(t, bothSwitches)
	path := e.path
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	e.put(func(s *Session) { s.TranscriptPath = "" })
	go func() {
		for i := 0; i < 600 && len(e.typed()) == 0; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		_ = os.WriteFile(path, []byte(`{"type":"system","text":"set model Fast One"}`+"\n"), 0o644)
		time.Sleep(30 * time.Millisecond)
		e.put(func(s *Session) {}) // the scan
	}()
	if got, err := e.r.SetModel(context.Background(), e.key, "fast-1"); err != nil || got != "Fast One" {
		t.Fatalf("SetModel = %q, %v", got, err)
	}
}

func TestSetEffort(t *testing.T) {
	e := newSettingEnv(t, bothSwitches)
	e.answer("set effort high")
	if got, err := e.r.SetEffort(context.Background(), e.key, "high"); err != nil || got != "high" {
		t.Fatalf("SetEffort = %q, %v", got, err)
	}
	if s, _ := e.r.Get(e.key); s.Model != "old-model" {
		t.Fatalf("an effort change touched the model: %q", s.Model)
	}
}

func TestSetModelRefusedByTheCLI(t *testing.T) {
	e := newSettingEnv(t, bothSwitches)
	e.answer("no model: not on this plan")
	if got, err := e.r.SetModel(context.Background(), e.key, "big-1"); err == nil || err.Error() != "not on this plan" || got != "" {
		t.Fatalf("SetModel = %q, %v", got, err)
	}
	if s, _ := e.r.Get(e.key); s.Model != "old-model" {
		t.Fatalf("model on the card = %q", s.Model)
	}
}

func TestSetModelWithoutAnAnswer(t *testing.T) {
	e := newSettingEnv(t, bothSwitches)
	settingWait = 60 * time.Millisecond
	start := time.Now()
	_, err := e.r.SetModel(context.Background(), e.key, "fast-1")
	if err == nil || !strings.Contains(err.Error(), "did not confirm") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("waited %s", d)
	}
	// The request is over: another can follow.
	e.answer("set model Fast One")
	settingWait = 3 * time.Second
	if _, err := e.r.SetModel(context.Background(), e.key, "fast-1"); err != nil {
		t.Fatalf("second request: %v", err)
	}
}

// Nothing is typed unless the session is at its prompt and the agent takes
// the change.
func TestSetSettingRefusals(t *testing.T) {
	cases := []struct {
		name string
		caps provider.Caps
		tune func(s *Session)
		call func(r *Registry, key string) (string, error)
		want string
	}{
		{"an unknown session", bothSwitches, nil, func(r *Registry, _ string) (string, error) { return r.SetModel(context.Background(), "fake:nope", "m") }, "unknown session"},
		{"a session outside tmux", bothSwitches, func(s *Session) { s.Controllable, s.PaneID = false, "" }, nil, "not controllable"},
		{"an agent that cannot switch", provider.Caps{TranscriptStatus: true}, nil, nil, "cannot be changed while it runs"},
		{"an agent that switches effort only", provider.Caps{TranscriptStatus: true, EffortSwitch: true}, nil, nil, "model cannot be changed"},
		{"a value that is not a name", bothSwitches, nil, func(r *Registry, key string) (string, error) {
			return r.SetModel(context.Background(), key, "m\n/clear")
		}, "bad model"},
		{"a session still starting", bothSwitches, func(s *Session) { s.Pending = true }, nil, "still starting"},
		{"mid-turn", bothSwitches, func(s *Session) { s.Status = transcript.StatusBusy }, nil, "finished its turn"},
		{"a permission prompt", bothSwitches, func(s *Session) { s.Status = transcript.StatusWaitingPermission }, nil, "open dialog"},
		{"a question", bothSwitches, func(s *Session) { s.Question = &Question{ID: "q"} }, nil, "open dialog"},
		{"messages queued", bothSwitches, func(s *Session) { s.Queued = []string{"next"} }, nil, "queued"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newSettingEnv(t, c.caps)
			if c.tune != nil {
				e.put(c.tune)
			}
			call := c.call
			if call == nil {
				call = func(r *Registry, key string) (string, error) { return r.SetModel(context.Background(), key, "fast-1") }
			}
			_, err := call(e.r, e.key)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if typed := e.typed(); len(typed) != 0 {
				t.Fatalf("typed %q", typed)
			}
		})
	}
}

func TestLinesSince(t *testing.T) {
	path := t.TempDir() + "/t.jsonl"
	if err := os.WriteFile(path, []byte("one\ntwo\nthr"), 0o644); err != nil {
		t.Fatal(err)
	}
	join := func(ls [][]byte) string {
		var out []string
		for _, l := range ls {
			out = append(out, string(l))
		}
		return strings.Join(out, "|")
	}
	if got := join(linesSince(path, 0)); got != "one|two" {
		t.Errorf("from the start: %q", got)
	}
	if got := join(linesSince(path, 4)); got != "two" {
		t.Errorf("from an offset: %q", got)
	}
	if got := linesSince(path, 8); got != nil {
		t.Errorf("an unfinished line: %q", got)
	}
	if got := linesSince(path+".missing", 0); got != nil {
		t.Errorf("a missing file: %q", got)
	}
}
