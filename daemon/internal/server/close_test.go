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

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/core"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
)

// newCloseEnv is newInputEnv with a tmux stand-in that also lists the pane
// of the session it was asked to start.
func newCloseEnv(t *testing.T) *inputEnv {
	t.Helper()
	dir := t.TempDir()
	bin, calls, name := filepath.Join(dir, "tmux"), filepath.Join(dir, "calls.log"), filepath.Join(dir, "name")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\037' \"$a\" >> '" + calls + "'; done\n" +
		"printf '\\n' >> '" + calls + "'\n" +
		"case \"$1\" in\n" +
		"new-session) printf '%s' \"$7\" > '" + name + "'; echo '%1';;\n" +
		"list-panes) printf '%s\\t0\\t0\\t%%1\\t4242\\t/tmp\\tsh\\t/dev/pts/1\\t80\\t24\\t0\\t$0\\t@0\\t0\\tmain\\n' \"$(cat '" + name + "')\";;\n" +
		"display-message) echo '$0';;\n" +
		"esac\n"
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

// ask sends one request and returns its result.
func (e *inputEnv) ask(c *conn, typ string, payload any) ResultMsg {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	c.handle(context.Background(), Message{Type: typ, ID: "1", Payload: b})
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

// called reports whether the tmux stand-in was run with exactly these words.
func (e *inputEnv) called(words ...string) bool {
	e.t.Helper()
	b, err := os.ReadFile(e.log)
	if err != nil {
		e.t.Fatal(err)
	}
	want := strings.Join(words, "\x1f")
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSuffix(line, "\x1f") == want {
			return true
		}
	}
	return false
}

func TestTerminalListAndClose(t *testing.T) {
	e := newCloseEnv(t)
	c := e.conn("phone")

	res := e.ask(c, "terminal.list", nil)
	if !res.OK {
		t.Fatalf("terminal.list: %+v", res)
	}
	var list TerminalList
	if err := json.Unmarshal(res.Data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 1 || len(list.Sessions[0].Tabs) != 1 || len(list.Sessions[0].Tabs[0].Panes) != 1 {
		t.Fatalf("list %+v", list)
	}
	s := list.Sessions[0]
	p := s.Tabs[0].Panes[0]
	if s.Terminal != "tmux" || !s.StartedHere || p.PaneID != "%1" || p.Kind != "agent" || p.SessionKey != e.key || p.Token == "" {
		t.Fatalf("session %+v pane %+v", s, p)
	}

	for _, bad := range []TerminalCloseReq{
		{PaneID: "%1", Token: "nope", Scope: "pane"},
		{PaneID: "%1", Token: "", Scope: "pane"},
		{PaneID: "%1", Token: p.Token, Scope: "everything"},
		{PaneID: "%2", Token: p.Token, Scope: "pane"},
		{PaneID: "$0", Token: p.Token, Scope: "session"},
		{Token: p.Token, Scope: "pane"},
	} {
		if res := e.ask(c, "terminal.close", bad); res.OK {
			t.Fatalf("terminal.close %+v accepted", bad)
		}
	}
	if e.called("kill-pane", "-t", "%1") {
		t.Fatal("a refused close reached tmux")
	}
	if res := e.ask(c, "terminal.close", TerminalCloseReq{PaneID: "%1", Token: p.Token, Scope: "pane"}); !res.OK {
		t.Fatalf("terminal.close: %+v", res)
	}
	if !e.called("kill-pane", "-t", "%1") {
		t.Fatal("pane not closed")
	}
}

func TestSessionClose(t *testing.T) {
	e := newCloseEnv(t)
	c := e.conn("phone")
	for _, bad := range []CloseReq{
		{Key: e.key, Scope: ""},
		{Key: e.key, Scope: "window"},
		{Key: "fake:other", Scope: "pane"},
		{Scope: "pane"},
	} {
		if res := e.ask(c, "session.close", bad); res.OK {
			t.Fatalf("session.close %+v accepted", bad)
		}
	}
	if res := e.ask(c, "session.close", CloseReq{Key: e.key, Scope: "tab"}); !res.OK {
		t.Fatalf("session.close tab: %+v", res)
	}
	if !e.called("kill-window", "-t", "%1") {
		t.Fatal("tab not closed")
	}
	// The session is closed by the id tmux gives for the pane, never by name.
	if res := e.ask(c, "session.close", CloseReq{Key: e.key, Scope: "session"}); !res.OK {
		t.Fatalf("session.close session: %+v", res)
	}
	if !e.called("kill-session", "-t", "$0") {
		t.Fatal("session not closed by its id")
	}
}
