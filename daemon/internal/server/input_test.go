package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/tmux"
)

// inputEnv is a hub over a registry whose tmux is a recorder, with one
// spawned (so controllable) session of a fake provider.
type inputEnv struct {
	t   *testing.T
	h   *hub
	log string // the recorder's call log
	key string
}

func newInputEnv(t *testing.T) *inputEnv {
	t.Helper()
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "tmux"), filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\037' \"$a\" >> '" + calls + "'; done\n" +
		"printf '\\n' >> '" + calls + "'\n" +
		"case \"$1\" in new-session) echo '%1';; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tmux.Binary = bin
	cfg.Workspaces = []string{ws}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f := &providertest.Fake{ID: "fake", Home: t.TempDir()}
	reg := core.NewWith(cfg, log, []provider.Provider{f})
	ph, err := reg.Spawn(context.Background(), core.SpawnRequest{Provider: "fake", Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	return &inputEnv{t: t, h: newHub(reg, log), log: calls, key: ph.Key}
}

// conn is a connection of the named device.
func (e *inputEnv) conn(device string) *conn {
	c := &conn{h: e.h, log: e.h.log, device: Device{ID: device}, lim: rate.NewLimiter(rate.Inf, 1), subs: map[string]bool{}, paneSubs: map[string]bool{},
		send: make(chan []byte, 64), pane: map[string]*tmux.Screen{}, paneKick: make(chan struct{}, 1)}
	e.h.add(c)
	e.t.Cleanup(func() { e.h.remove(c) })
	return c
}

func (e *inputEnv) input(c *conn, req InputReq) ResultMsg {
	e.t.Helper()
	b, _ := json.Marshal(req)
	c.handle(context.Background(), Message{Type: "session.input", ID: "1", Payload: b})
	for {
		select {
		case raw := <-c.send:
			var m Message
			if err := json.Unmarshal(raw, &m); err != nil {
				e.t.Fatal(err)
			}
			if m.Type != "result" {
				continue
			}
			var res ResultMsg
			_ = json.Unmarshal(m.Payload, &res)
			return res
		case <-time.After(5 * time.Second):
			e.t.Fatal("no reply")
		}
	}
}

// typed counts how often text was typed into a pane.
func (e *inputEnv) typed(text string) int {
	e.t.Helper()
	b, err := os.ReadFile(e.log)
	if err != nil {
		e.t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		args := strings.Split(strings.TrimSuffix(line, "\x1f"), "\x1f")
		if len(args) > 1 && args[0] == "send-keys" && args[len(args)-1] == text {
			n++
		}
	}
	return n
}

// A send repeated with the same client id (the first answer was lost with
// the connection) is acknowledged and not typed a second time, also when
// the repeat arrives on another connection of the same device.
func TestRepeatedInputIsTypedOnce(t *testing.T) {
	e := newInputEnv(t)
	first, second := e.conn("phone"), e.conn("phone")
	req := InputReq{Key: e.key, Text: "run the tests", Enter: true, ClientID: "a1"}
	if res := e.input(first, req); !res.OK {
		t.Fatalf("first send: %s", res.Error)
	}
	if res := e.input(second, req); !res.OK {
		t.Fatalf("repeat: %s", res.Error)
	}
	if n := e.typed("run the tests"); n != 1 {
		t.Fatalf("typed %d times, want 1", n)
	}

	// Another id, another device, or no id at all is a send of its own.
	other := req
	other.ClientID = "a2"
	e.input(first, other)
	e.input(e.conn("tablet"), req)
	bare := req
	bare.ClientID = ""
	e.input(first, bare)
	e.input(first, bare)
	if n := e.typed("run the tests"); n != 5 {
		t.Fatalf("typed %d times, want 5", n)
	}
}

// A send that failed did not happen: the same id may be tried again.
func TestFailedInputCanBeRetried(t *testing.T) {
	e := newInputEnv(t)
	c := e.conn("phone")
	req := InputReq{Key: "fake:nobody", Text: "hello", Enter: true, ClientID: "b1"}
	if res := e.input(c, req); res.OK {
		t.Fatal("send to an unknown session succeeded")
	}
	req.Key = e.key
	if res := e.input(c, req); !res.OK {
		t.Fatalf("retry: %s", res.Error)
	}
	if n := e.typed("hello"); n != 1 {
		t.Fatalf("typed %d times, want 1", n)
	}
	if res := e.input(c, InputReq{Key: e.key, Text: "x", ClientID: strings.Repeat("z", maxClientIDLen+1)}); res.OK {
		t.Fatal("an over-long client id was accepted")
	}
}

func TestAppliedForgetsOldIDs(t *testing.T) {
	a := newApplied()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if !a.claim("d", "x", now) || a.claim("d", "x", now.Add(time.Minute)) {
		t.Fatal("a repeated id within the window was not recognised")
	}
	if !a.claim("d", "x", now.Add(appliedKeep+time.Second)) {
		t.Fatal("an id was remembered past the window")
	}
}

// A subscribe that names what the client holds is answered with what came
// later, and the answer names the epoch.
func TestSubscribeCarriesEpochAndCursor(t *testing.T) {
	env := newFakeHookEnv(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := newHub(env.reg, log)
	key := env.reg.RegisterFromHook("fake", "s1", env.path, "/work/repo").Key
	c := &conn{h: h, log: log, lim: rate.NewLimiter(rate.Inf, 1), subs: map[string]bool{}, paneSubs: map[string]bool{},
		send: make(chan []byte, 64), pane: map[string]*tmux.Screen{}, paneKick: make(chan struct{}, 1)}
	h.add(c)
	defer h.remove(c)
	call := func(req SubscribeReq) HistoryMsg {
		t.Helper()
		b, _ := json.Marshal(req)
		c.handle(context.Background(), Message{Type: "session.subscribe", ID: "1", Payload: b})
		for {
			var m Message
			if err := json.Unmarshal(<-c.send, &m); err != nil {
				t.Fatal(err)
			}
			if m.Type != "result" {
				continue
			}
			var res ResultMsg
			_ = json.Unmarshal(m.Payload, &res)
			if !res.OK {
				t.Fatalf("subscribe: %s", res.Error)
			}
			var hist HistoryMsg
			_ = json.Unmarshal(res.Data, &hist)
			return hist
		}
	}
	first := call(SubscribeReq{Key: key, Limit: 50})
	if first.Epoch == "" || first.Reset || len(first.Events) != 1 || first.Events[0].Seq != 1 {
		t.Fatalf("first page %+v", first)
	}
	again := call(SubscribeReq{Key: key, After: 1, Epoch: first.Epoch, Limit: 50})
	if again.Reset || again.Epoch != first.Epoch || len(again.Events) != 0 {
		t.Fatalf("continuation %+v", again)
	}
	stale := call(SubscribeReq{Key: key, After: 1, Epoch: "another-run.0", Limit: 50})
	if !stale.Reset || len(stale.Events) != 1 {
		t.Fatalf("stale cursor %+v", stale)
	}
}

// request sends one request over the connection and returns its answer.
func (e *inputEnv) request(c *conn, typ string, payload any) ResultMsg {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	c.handle(context.Background(), Message{Type: typ, ID: "9", Payload: b})
	for {
		select {
		case raw := <-c.send:
			var m Message
			if err := json.Unmarshal(raw, &m); err != nil {
				e.t.Fatal(err)
			}
			if m.Type != "result" {
				continue
			}
			var res ResultMsg
			_ = json.Unmarshal(m.Payload, &res)
			return res
		case <-time.After(5 * time.Second):
			e.t.Fatal("no reply")
		}
	}
}

// session.model and session.effort reach the registry, which refuses for
// an agent that cannot switch; nothing is typed.
func TestSettingRequests(t *testing.T) {
	e := newInputEnv(t)
	c := e.conn("phone")
	before, _ := os.ReadFile(e.log)
	for typ, payload := range map[string]SettingReq{
		"session.model":  {Key: e.key, Model: "fast-1"},
		"session.effort": {Key: e.key, Effort: "high"},
	} {
		res := e.request(c, typ, payload)
		if res.OK || !strings.Contains(res.Error, "cannot be changed while it runs") {
			t.Errorf("%s: %+v", typ, res)
		}
	}
	if res := e.request(c, "session.model", SettingReq{Key: "fake:nope", Model: "m"}); res.OK || res.Error != "unknown session" {
		t.Errorf("unknown session: %+v", res)
	}
	if res := e.request(c, "session.model", map[string]any{"model": "m"}); res.OK || res.Error != "bad payload" {
		t.Errorf("no key: %+v", res)
	}
	if after, _ := os.ReadFile(e.log); string(after) != string(before) {
		t.Errorf("tmux was called: %q", strings.TrimPrefix(string(after), string(before)))
	}
}
