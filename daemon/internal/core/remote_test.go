package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/config"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider/providertest"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// remoteFake is an agent with a service of its own: it reports what a
// session waits on and records what it is told.
type remoteFake struct {
	*providertest.Fake
	asks    []provider.Ask
	down    bool
	calls   []string
	answers []provider.AskAnswer
	models  []provider.Model
	current string // the model the session is on
}

func (f *remoteFake) err() error {
	if f.down {
		return provider.ErrUnreachable
	}
	return nil
}

func (f *remoteFake) Asks(context.Context, provider.Target) ([]provider.Ask, error) {
	return f.asks, f.err()
}

func (f *remoteFake) Answer(_ context.Context, t provider.Target, id string, a provider.AskAnswer) error {
	if err := f.err(); err != nil {
		return err
	}
	f.calls = append(f.calls, "answer "+t.SessionID+" "+id)
	f.answers = append(f.answers, a)
	return nil
}

func (f *remoteFake) Prompt(_ context.Context, t provider.Target, text string) error {
	if err := f.err(); err != nil {
		return err
	}
	f.calls = append(f.calls, "prompt "+t.SessionID+" "+text)
	return nil
}

func (f *remoteFake) Interrupt(_ context.Context, t provider.Target) (bool, error) {
	if err := f.err(); err != nil {
		return false, err
	}
	f.calls = append(f.calls, "interrupt "+t.SessionID)
	return true, nil
}

func (f *remoteFake) SetMode(_ context.Context, _ provider.Target, mode string) (string, error) {
	if err := f.err(); err != nil {
		return "", err
	}
	f.calls = append(f.calls, "mode "+mode)
	return mode, nil
}

func (f *remoteFake) SetModel(_ context.Context, _ provider.Target, model, effort string) (string, string, error) {
	if err := f.err(); err != nil {
		return "", "", err
	}
	// As a provider must: only what it offers. The effort alone is of the
	// model the session is on.
	on := firstNonEmpty(model, f.current)
	ok := false
	for _, m := range f.models {
		if m.ID == on && (effort == "" || provider.HasEffort(m.Efforts, effort)) {
			ok = true
		}
	}
	if !ok {
		return "", "", errors.New("not offered")
	}
	f.current = on
	f.calls = append(f.calls, "model "+model+" effort "+effort)
	return model, effort, nil
}

func (f *remoteFake) Models(context.Context, provider.ModelEnv) []provider.Model { return f.models }
func (f *remoteFake) ValidModel(id string) bool                                  { return provider.SafeModelID(id) }

const remoteKey = "svc:s1"

// remoteRig is a registry with one running session of a remote agent that
// is in no terminal the daemon types into.
func remoteRig(t *testing.T) (*Registry, *remoteFake, *[]string) {
	t.Helper()
	f := &remoteFake{Fake: &providertest.Fake{ID: "svc", Home: t.TempDir(), CapsV: provider.Caps{TranscriptStatus: true, Approvals: true, Questions: true, Modes: []string{"build", "plan"}, ModeSwitch: true, ModelSwitch: true, EffortSwitch: true}}}
	f.models = []provider.Model{{ID: "venice/glm", Efforts: []string{"low", "high"}}, {ID: "local/qwen"}}
	f.current = "venice/glm"
	r := NewWith(config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)), []provider.Provider{f})
	r.RefreshModels(t.Context())
	var notices []string
	r.OnAttention(func(kind, key, text string) { notices = append(notices, kind+"|"+text) })
	r.upsert(Session{Key: remoteKey, ID: "s1", Provider: "svc", Running: true, Status: transcript.StatusBusy, PID: 42, Model: "venice/glm", PermissionMode: "build"})
	return r, f, &notices
}

// A permission request the service reports becomes a card with the
// service's own choices, is answered there, and goes when the service no
// longer reports it.
func TestRemotePermission(t *testing.T) {
	r, f, notices := remoteRig(t)
	f.asks = []provider.Ask{{ID: "per_1", Kind: provider.AskKindPermission, Tool: "shell", Detail: "date -u", Options: []string{"Allow once", "Always allow date *", "Reject"}, Allow: 0, Deny: 2}}
	r.scanRemotes(t.Context())
	pend := r.Permissions().Pending()
	if len(pend) != 1 || pend[0].ID != "api:svc:s1:per_1" || !pend[0].Recovered || pend[0].ToolName != "shell" || pend[0].Detail != "date -u" || len(pend[0].Options) != 3 {
		t.Fatalf("pending %+v", pend)
	}
	if s, _ := r.Get(remoteKey); s.Status != transcript.StatusWaitingPermission {
		t.Errorf("status %s", s.Status)
	}
	if !reflect.DeepEqual(*notices, []string{"permission|shell"}) {
		t.Errorf("notices %v", *notices)
	}
	// The next scans change nothing.
	r.scanRemotes(t.Context())
	if len(r.Permissions().Pending()) != 1 || len(*notices) != 1 {
		t.Fatalf("a second scan: %+v, %v", r.Permissions().Pending(), *notices)
	}
	// The session is in no terminal, and the answer goes through all the same.
	if err := r.Permissions().AnswerRecovered(t.Context(), pend[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"answer s1 per_1"}) || f.answers[0].Option != 1 {
		t.Fatalf("calls %v, answers %+v", f.calls, f.answers)
	}
	if len(r.Permissions().Pending()) != 0 {
		t.Error("the request is still pending after its answer")
	}
	if s, _ := r.Get(remoteKey); s.Status != transcript.StatusBusy {
		t.Errorf("status after the answer: %s", s.Status)
	}

	// Plain allow and deny mean the choices the service says they mean,
	// and a refusal with no choice named is a denial.
	for _, c := range []struct {
		behavior string
		want     int
	}{{"allow", 0}, {"deny", 2}} {
		f.asks[0].ID = "per_" + c.behavior
		r.scanRemotes(t.Context())
		id := "api:svc:s1:per_" + c.behavior
		if err := r.Permissions().AnswerAny(t.Context(), id, c.behavior); err != nil {
			t.Fatal(err)
		}
		if got := f.answers[len(f.answers)-1].Option; got != c.want {
			t.Errorf("%s answered with option %d, want %d", c.behavior, got, c.want)
		}
	}

	// Answered in the terminal: the service stops reporting it.
	f.asks[0].ID = "per_9"
	r.scanRemotes(t.Context())
	f.asks = nil
	r.scanRemotes(t.Context())
	if len(r.Permissions().Pending()) != 0 {
		t.Error("a request the service no longer reports is still pending")
	}
	if s, _ := r.Get(remoteKey); s.Status != transcript.StatusBusy {
		t.Errorf("status after the request went: %s", s.Status)
	}
	// With the service gone, nothing is offered that could not be answered.
	f.asks = []provider.Ask{{ID: "per_10", Kind: provider.AskKindPermission, Tool: "shell", Options: []string{"Allow once", "Always allow", "Reject"}, Deny: 2}}
	r.scanRemotes(t.Context())
	f.down = true
	r.scanRemotes(t.Context())
	if len(r.Permissions().Pending()) != 0 {
		t.Error("a request is offered while the service cannot be reached")
	}
}

// A question the service reports can be answered although the session is
// in no terminal, and the answer is given to the service part by part.
func TestRemoteQuestion(t *testing.T) {
	r, f, _ := remoteRig(t)
	f.asks = []provider.Ask{{ID: "frm_1", Kind: provider.AskKindQuestion, Questions: []provider.AskQuestion{
		{Header: "Colour", Question: "Which colour?", Options: []provider.AskChoice{{Label: "red"}, {Label: "green"}}},
		{Header: "Fruit", Question: "Which fruits?", Multi: true, Options: []provider.AskChoice{{Label: "apple"}, {Label: "pear"}, {Label: "plum"}}},
	}}}
	r.scanRemotes(t.Context())
	s, _ := r.Get(remoteKey)
	q := s.Question
	if q == nil || q.ReadOnly || q.Remote != "frm_1" || len(q.Questions) != 2 || !q.Questions[1].MultiSelect || s.Status != transcript.StatusWaitingInput {
		t.Fatalf("question %+v, status %s", q, s.Status)
	}
	// The same question on the next scan keeps its id.
	r.scanRemotes(t.Context())
	if s, _ := r.Get(remoteKey); s.Question == nil || s.Question.ID != q.ID {
		t.Fatal("the question changed its id on the next scan")
	}
	one := 1
	if res, err := r.AnswerQuestion(t.Context(), remoteKey, q.ID, []Answer{{Index: &one}}); err != nil || res.OK || !strings.Contains(res.Reason, "expected 2 answers") {
		t.Fatalf("a short answer: %+v, %v", res, err)
	}
	res, err := r.AnswerQuestion(t.Context(), remoteKey, q.ID, []Answer{{Index: &one}, {Indices: []int{0, 2}, Text: "figs"}})
	if err != nil || !res.OK {
		t.Fatalf("answer: %+v, %v", res, err)
	}
	want := provider.AskAnswer{Parts: []provider.PartAnswer{{Choices: []int{1}}, {Choices: []int{0, 2}, Text: "figs"}}}
	if !reflect.DeepEqual(f.calls, []string{"answer s1 frm_1"}) || !reflect.DeepEqual(f.answers[0], want) {
		t.Fatalf("calls %v, answer %+v", f.calls, f.answers)
	}
	if s, _ := r.Get(remoteKey); s.Question != nil {
		t.Error("the question is still there after its answer")
	}
	// Answered at the machine: gone from the service, gone from the card.
	r.scanRemotes(t.Context())
	f.asks = nil
	r.scanRemotes(t.Context())
	if s, _ := r.Get(remoteKey); s.Question != nil {
		t.Error("a question the service no longer reports is still shown")
	}
}

// Mode, model and effort are set at the service, and only to what the
// agent lists; a prompt and an interrupt go there too.
func TestRemoteSwitchesAndInput(t *testing.T) {
	r, f, _ := remoteRig(t)
	if got, err := r.SetMode(t.Context(), remoteKey, "plan"); err != nil || got != "plan" {
		t.Fatalf("SetMode: %q, %v", got, err)
	}
	if s, _ := r.Get(remoteKey); s.PermissionMode != "plan" {
		t.Errorf("mode on the card: %q", s.PermissionMode)
	}
	// A Claude Code mode name is not one of this agent's.
	if _, err := r.SetMode(t.Context(), remoteKey, "acceptEdits"); err == nil {
		t.Error("a mode the agent does not list was accepted")
	}
	if got, err := r.SetModel(t.Context(), remoteKey, "local/qwen"); err != nil || got != "local/qwen" {
		t.Fatalf("SetModel: %q, %v", got, err)
	}
	if s, _ := r.Get(remoteKey); s.Model != "local/qwen" {
		t.Errorf("model on the card: %q", s.Model)
	}
	if _, err := r.SetModel(t.Context(), remoteKey, "venice/not-listed"); err == nil {
		t.Error("a model the agent does not list was accepted")
	}
	// The session is on local/qwen now, which has no efforts.
	if _, err := r.SetEffort(t.Context(), remoteKey, "high"); err == nil {
		t.Error("an effort the model does not take was accepted")
	}
	if _, err := r.SetModel(t.Context(), remoteKey, "venice/glm"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.SetEffort(t.Context(), remoteKey, "high"); err != nil || got != "high" {
		t.Fatalf("SetEffort: %q, %v", got, err)
	}
	if err := r.Interrupt(t.Context(), remoteKey); err != nil {
		t.Fatal(err)
	}
	want := []string{"mode plan", "model local/qwen effort ", "model venice/glm effort ", "model  effort high", "interrupt s1"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls:\n got %v\nwant %v", f.calls, want)
	}

	// A prompt goes to the service; a command of the terminal interface
	// does not, and with no terminal it cannot be typed.
	s, _ := r.Get(remoteKey)
	s.Controllable, s.PaneID = true, "%1"
	r.upsert(s)
	f.calls = nil
	if err := r.SendText(t.Context(), remoteKey, "fix the test", true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"prompt s1 fix the test"}) {
		t.Fatalf("calls %v", f.calls)
	}

	// With the service gone the person is told so, in words.
	f.down = true
	if _, err := r.SetMode(t.Context(), remoteKey, "build"); err == nil || !strings.Contains(err.Error(), "cannot be reached") || errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("SetMode with the service gone: %v", err)
	}
	if _, err := r.SetModel(t.Context(), remoteKey, "local/qwen"); err == nil || !strings.Contains(err.Error(), "cannot be reached") {
		t.Errorf("SetModel with the service gone: %v", err)
	}
}
