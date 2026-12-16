package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// These tests drive the scan with no hook at all: every notice has to come
// from what the scan itself sees.

// noticeRig is a registry with one fake session whose status the test sets,
// the way `claude agents` reports it, and a record of the notices sent.
type noticeRig struct {
	t      *testing.T
	r      *Registry
	f      *providertest.Fake
	path   string
	status string
	procs  map[int]proc.Process

	mu    sync.Mutex
	kinds []string
}

const noticeKey = "fake:s1"

func newNoticeRig(t *testing.T, caps provider.Caps, evs ...transcript.Event) *noticeRig {
	t.Helper()
	n := &noticeRig{t: t, status: transcript.StatusIdle}
	n.f = &providertest.Fake{ID: "fake", Home: t.TempDir(), CapsV: caps}
	base := []transcript.Event{{Type: transcript.TypeMeta, TS: time.Now(), Meta: map[string]any{"cwd": "/work/repo", "title": "a fake session"}}}
	path, err := n.f.WriteTranscript("s1", append(base, evs...)...)
	if err != nil {
		t.Fatal(err)
	}
	n.path = path
	n.f.Running = func(env provider.LiveEnv) []provider.Live {
		var out []provider.Live
		for _, pr := range env.Procs {
			out = append(out, provider.Live{SessionID: "s1", Cwd: "/work/repo", ProfileDir: n.f.Home, Path: path, PID: pr.PID, Kind: "interactive", Status: n.status})
		}
		return out
	}
	n.r, _ = fakeRegistry(t, n.f)
	n.r.gate.delay = 20 * time.Millisecond
	n.r.OnAttention(func(kind, key, text string) {
		if key != noticeKey {
			return
		}
		n.mu.Lock()
		n.kinds = append(n.kinds, kind)
		n.mu.Unlock()
	})
	n.procs = map[int]proc.Process{11: {PID: 11, PPID: 1, Name: "fake", Args: "fake"}}
	return n
}

// scan runs one scan with the session in status, then lets a done notice
// that is due go out.
func (n *noticeRig) scan(status string) {
	n.t.Helper()
	n.status = status
	n.r.scanWith(context.Background(), n.procs, nil)
	time.Sleep(4 * n.r.gate.delay)
}

// write appends events to the session's transcript.
func (n *noticeRig) write(evs ...transcript.Event) {
	n.t.Helper()
	var b strings.Builder
	for _, ev := range evs {
		ev.TS = time.Now()
		line, err := json.Marshal(ev)
		if err != nil {
			n.t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	f, err := os.OpenFile(n.path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		n.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		n.t.Fatal(err)
	}
}

func (n *noticeRig) prompt(text string) {
	n.write(transcript.Event{Type: transcript.TypeUser, Text: text})
}

func (n *noticeRig) want(kinds ...string) {
	n.t.Helper()
	n.mu.Lock()
	got := append([]string(nil), n.kinds...)
	n.mu.Unlock()
	if strings.Join(got, ",") != strings.Join(kinds, ",") {
		n.t.Fatalf("notices %v, want %v", got, kinds)
	}
}

const (
	busy    = transcript.StatusBusy
	idle    = transcript.StatusIdle
	waitIn  = transcript.StatusWaitingInput
	unknown = transcript.StatusUnknown
)

// A turn that ends sends one done, and scans of a session that stays idle
// send no more.
func TestScanNoticeTurnEnd(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.prompt("fix the login")
	n.scan(busy)
	n.want()
	n.scan(idle)
	n.want("done")
	n.scan(idle)
	n.scan(idle)
	n.want("done")
}

// A daemon that starts beside sessions that are already waiting says
// nothing about them, but a session it found busy is news when it ends.
func TestScanNoticeFirstSight(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true}, transcript.Event{Type: transcript.TypeUser, Text: "an old prompt"})
	n.scan(idle)
	n.scan(idle)
	n.want()

	m := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true}, transcript.Event{Type: transcript.TypeUser, Text: "an old prompt"})
	m.scan(busy)
	m.scan(idle)
	m.want("done")
}

// The same words sent twice are two prompts: each turn end is news.
func TestScanNoticeSamePromptTwice(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	for i := 0; i < 2; i++ {
		n.prompt("continue")
		n.scan(busy)
		n.scan(idle)
	}
	n.want("done", "done")
}

// A session that resumes on its own (background work reporting back) stays
// in the same wait: its second turn end is not news.
func TestScanNoticeResumeIsNotNews(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.prompt("run the tests in the background")
	n.scan(busy)
	n.scan(idle)
	n.scan(busy) // no prompt went in
	n.scan(idle)
	n.want("done")
}

// A turn shorter than the time between two scans never shows as busy; the
// prompt in the transcript is what says it ran. The status is read a moment
// before the transcript, so the scan that finds the prompt does not yet
// trust an idle status; the next one does.
func TestScanNoticeShortTurn(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.prompt("what time is it")
	n.scan(idle)
	n.want()
	n.scan(idle)
	n.want("done")
}

// A prompt that has only just gone in, read beside a status from before it,
// must not send a done for a turn that is still running.
func TestScanNoticePromptBesideStaleIdle(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.prompt("a long task")
	n.scan(idle) // stale: the agent is already working
	n.scan(busy)
	n.scan(busy)
	n.want()
	n.scan(idle)
	n.want("done")
}

// A session that starts waiting for an answer sends one input notice, and
// none when a permission dialog or a question already raised its own.
func TestScanNoticeWaitingInput(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.prompt("deploy it")
	n.scan(busy)
	n.scan(waitIn)
	n.want("input")
	n.scan(waitIn)
	n.want("input")

	m := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	m.scan(idle)
	m.prompt("deploy it")
	m.scan(busy)
	m.r.perm.addRecovered(PermissionRequest{ID: "screen:" + noticeKey + ":x", SessionKey: noticeKey, ToolName: "Bash", Recovered: true})
	m.scan(waitIn)
	m.want()
}

// A permission prompt the transcript reports, in a session with no screen
// to read it from, is announced once.
func TestScanNoticePermissionFromTranscript(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true, TranscriptStatus: true})
	n.scan(unknown)
	n.prompt("deploy it")
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: busy})
	n.scan(unknown)
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: transcript.StatusWaitingPermission})
	n.scan(unknown)
	n.scan(unknown)
	n.want("permission")
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: busy})
	n.scan(unknown)
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: idle})
	n.scan(unknown)
	n.want("permission", "done")
}

// With hooks installed as well, the hook and the scan report the same
// prompt and the same turn end: one done goes out, not two.
func TestScanNoticeBesideHooks(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	// A short turn: the hooks report all of it before the scan sees any.
	n.prompt("what time is it")
	n.r.SetStatus(noticeKey, busy) // UserPromptSubmit
	n.r.Attention().Reset(noticeKey)
	n.r.SetStatus(noticeKey, idle) // Stop
	n.r.Attention().Stop(noticeKey, "t")
	time.Sleep(4 * n.r.gate.delay)
	n.want("done")
	n.scan(idle)
	n.scan(idle)
	n.want("done")

	// A longer turn, the scan seeing each step after its hook.
	n.prompt("fix the login")
	n.r.SetStatus(noticeKey, busy)
	n.r.Attention().Reset(noticeKey)
	n.scan(busy)
	n.r.SetStatus(noticeKey, idle)
	n.r.Attention().Stop(noticeKey, "t")
	n.scan(idle)
	n.scan(idle)
	n.want("done", "done")
}

// Every status change leaves one line saying where it came from; a scan
// that changes nothing leaves none.
func TestStatusChangeIsLogged(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	var buf bytes.Buffer
	n.r.log = slog.New(slog.NewTextHandler(&buf, nil))
	n.scan(idle)
	n.scan(idle)
	if strings.Contains(buf.String(), "msg=status") {
		t.Fatalf("a first sight or an unchanged scan was logged:\n%s", buf.String())
	}
	n.scan(busy)
	n.r.SetStatusVia(noticeKey, idle, "hook Stop")
	n.r.SetStatus(noticeKey, waitIn)
	for _, want := range []string{
		"msg=status session=fake:s1 from=idle to=busy via=scan",
		`msg=status session=fake:s1 from=busy to=idle via="hook Stop"`,
		"msg=status session=fake:s1 from=idle to=waiting_input via=update",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, buf.String())
		}
	}
	if got := strings.Count(buf.String(), "msg=status"); got != 3 {
		t.Errorf("%d status lines, want 3:\n%s", got, buf.String())
	}
}

// A CLI that records busy and idle only in its transcript (Codex) has its
// status read there on every scan, with no phone reading the session, and
// its turn ends are news the same way.
func TestScanNoticeTranscriptStatus(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{TranscriptStatus: true},
		transcript.Event{Type: transcript.TypeUser, Text: "an old prompt"},
		transcript.Event{Type: transcript.TypeStatus, Status: busy},
		transcript.Event{Type: transcript.TypeStatus, Status: idle},
	)
	n.scan(unknown)
	if s, _ := n.r.Get(noticeKey); s.Status != idle {
		t.Fatalf("status = %s, want idle from the transcript", s.Status)
	}
	n.prompt("list files")
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: busy})
	n.scan(unknown)
	if s, _ := n.r.Get(noticeKey); s.Status != busy {
		t.Fatalf("status = %s, want busy from the transcript", s.Status)
	}
	n.want()
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: idle})
	n.scan(unknown)
	if s, _ := n.r.Get(noticeKey); s.Status != idle {
		t.Fatalf("status = %s, want idle from the transcript", s.Status)
	}
	n.want("done")
	n.scan(unknown)
	n.want("done")
}

// A watch that starts on a long transcript reads only its end, and takes
// the last status from there.
func TestWatchStartsNearTheEnd(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{TranscriptStatus: true}, transcript.Event{Type: transcript.TypeStatus, Status: busy})
	pad := transcript.Event{Type: transcript.TypeText, Text: strings.Repeat("x", 4096)}
	for i := 0; i < 100; i++ {
		n.write(pad)
	}
	n.write(transcript.Event{Type: transcript.TypeStatus, Status: idle})
	n.scan(unknown)
	if s, _ := n.r.Get(noticeKey); s.Status != idle {
		t.Fatalf("status = %s, want idle from the end of the transcript", s.Status)
	}
	// That the read began inside the file is the source's to prove
	// (transcript.TestFileSourceTail); here the file only has to be long
	// enough for it to matter.
	if st, _ := os.Stat(n.path); st.Size() < watchWindow {
		t.Fatalf("the transcript is %d bytes, shorter than the window", st.Size())
	}
}

// A session that has gone leaves no watch behind.
func TestWatchDroppedOnExit(t *testing.T) {
	n := newNoticeRig(t, provider.Caps{Hooks: true, PromptHook: true})
	n.scan(idle)
	n.r.scanWith(context.Background(), map[int]proc.Process{}, nil)
	n.r.watchMu.Lock()
	left := len(n.r.watches)
	n.r.watchMu.Unlock()
	if left != 0 {
		t.Fatalf("%d watches left", left)
	}
}

// A permission dialog read off the screen is the notice when no hook
// announced it, for Claude Code as for the other CLIs; drawn again or
// replaced within the same wait it is not announced twice.
func TestRecoveredPermissionNotifiesWithoutHook(t *testing.T) {
	r := New(config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	var kinds []string
	r.OnAttention(func(kind, key, text string) { kinds = append(kinds, kind) })
	r.upsert(Session{Key: "claude:s", ID: "s", Provider: "claude", Running: true, Controllable: true, PaneID: "%1", Status: transcript.StatusBusy})
	scr := screenOf(readLines(t, "perm_bash.txt"))
	r.recoverPermission("claude:s", scr)
	r.recoverPermission("claude:s", scr)
	if strings.Join(kinds, ",") != "permission" {
		t.Fatalf("notices %v, want one permission", kinds)
	}
	// With a hook the notice has already gone out for this wait.
	r2 := New(config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	kinds = nil
	r2.OnAttention(func(kind, key, text string) { kinds = append(kinds, kind) })
	r2.upsert(Session{Key: "claude:s", ID: "s", Provider: "claude", Running: true, Controllable: true, PaneID: "%1", Status: transcript.StatusBusy})
	r2.Attention().Permission("claude:s", "Bash")
	r2.recoverPermission("claude:s", scr)
	if strings.Join(kinds, ",") != "permission" {
		t.Fatalf("notices %v, want one permission", kinds)
	}
}
