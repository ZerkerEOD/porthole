package core

import (
	"context"
	"errors"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

// What a session's agent is asked through a service of its own
// (provider.Remote), where another agent is typed to: the requests it waits
// on are read from there on every scan, and answers, prompts, an interrupt
// and changes of mode or model go there. None of it needs the terminal, so
// a request can be answered for a session that is read-only otherwise.

// remoteTimeout bounds one request to an agent's service.
const remoteTimeout = 5 * time.Second

// remotePerm is what a permission request reported by an agent's service
// keeps beside what the app is shown.
type remotePerm struct {
	askID       string
	allow, deny int
}

// errUnreachable is what the person is told when the service is not there.
func errUnreachable(label string) error {
	return errors.New(label + " cannot be reached through its own service right now; the terminal still works")
}

// remoteOf returns the service of a running session's agent.
func (r *Registry) remoteOf(s Session) (provider.Remote, provider.Target, bool) {
	if !s.Running || s.Pending {
		return nil, provider.Target{}, false
	}
	p, ok := r.Provider(s.Provider)
	if !ok {
		return nil, provider.Target{}, false
	}
	rm, ok := p.(provider.Remote)
	if !ok {
		return nil, provider.Target{}, false
	}
	return rm, provider.Target{SessionID: s.ID, Ref: s.TranscriptPath, ProfileDir: s.Profile, PID: s.PID}, true
}

// isRemote reports whether the provider's CLI is driven through a service.
func (r *Registry) isRemote(prov string) bool {
	p, ok := r.Provider(prov)
	if !ok {
		return false
	}
	_, ok = p.(provider.Remote)
	return ok
}

// scanRemotes asks the service of every running session what the session
// waits on, and brings the permission requests and the question the app
// shows in line with the answer.
func (r *Registry) scanRemotes(ctx context.Context) {
	for _, s := range r.Sessions() {
		rm, t, ok := r.remoteOf(s)
		if !ok {
			continue
		}
		c, cancel := context.WithTimeout(ctx, remoteTimeout)
		asks, err := rm.Asks(c, t)
		cancel()
		if err != nil {
			if !errors.Is(err, provider.ErrUnreachable) {
				r.log.Debug("agent service", "session", s.Key, "err", err)
			}
			// Nothing can be answered there now, so nothing is offered.
			asks = nil
		}
		r.syncAsks(s, asks)
	}
}

// syncAsks makes what is published for a session match what its service
// says it waits on.
func (r *Registry) syncAsks(s Session, asks []provider.Ask) {
	var perms []PermissionRequest
	var question *provider.Ask
	for i, a := range asks {
		switch a.Kind {
		case provider.AskKindPermission:
			if a.ID == "" || len(a.Options) == 0 {
				continue
			}
			perms = append(perms, PermissionRequest{ID: "api:" + s.Key + ":" + a.ID, SessionKey: s.Key, ToolName: a.Tool, Cwd: s.Cwd, CreatedAt: time.Now(), Recovered: true, Description: a.Description, Detail: a.Detail, Options: a.Options, remote: &remotePerm{askID: a.ID, allow: a.Allow, deny: a.Deny}})
		case provider.AskKindQuestion:
			if question == nil && a.ID != "" && len(a.Questions) > 0 {
				question = &asks[i]
			}
		}
	}
	added, dropped := r.perm.syncRemote(s.Key, perms)
	for _, req := range added {
		r.log.Info("permission request from the agent's service", "session", s.Key, "id", req.ID, "tool", req.ToolName, "options", len(req.Options))
		r.gate.Permission(s.Key, req.ToolName)
	}
	cur, _ := r.Get(s.Key)
	switch {
	case len(perms) > 0 && cur.Status != transcript.StatusWaitingPermission && cur.Question == nil:
		r.SetStatusVia(s.Key, transcript.StatusWaitingPermission, "request at the agent's service")
	case len(perms) == 0 && dropped > 0 && cur.Status == transcript.StatusWaitingPermission:
		// Answered somewhere else: in the terminal, or by another client.
		r.gate.Reset(s.Key)
		r.SetStatusVia(s.Key, transcript.StatusBusy, "request gone from the agent's service")
	}

	cur, _ = r.Get(s.Key)
	switch {
	case question != nil && (cur.Question == nil || cur.Question.Remote != question.ID):
		var items []QuestionItem
		for _, q := range question.Questions {
			it := QuestionItem{Question: q.Question, Header: q.Header, MultiSelect: q.Multi, Options: []QuestionOption{}}
			for _, o := range q.Options {
				it.Options = append(it.Options, QuestionOption{Label: o.Label, Description: o.Description})
			}
			items = append(items, it)
		}
		r.setQuestion(s.Key, items, question.ID)
	case question == nil && cur.Question != nil && cur.Question.Remote != "":
		r.ClearQuestion(s.Key, cur.Question.ID)
	}
}

// answerRemoteQuestion hands the answers to a question to the service that
// asked it.
func (r *Registry) answerRemoteQuestion(ctx context.Context, s Session, answers []Answer) (AnswerResult, error) {
	q := s.Question
	if err := validateAnswers(q, answers); err != nil {
		return AnswerResult{Reason: err.Error()}, nil
	}
	rm, t, ok := r.remoteOf(s)
	if !ok {
		return AnswerResult{}, errors.New("session is not running")
	}
	parts := make([]provider.PartAnswer, len(answers))
	for i, a := range answers {
		if a.Index != nil {
			parts[i].Choices = []int{*a.Index}
		}
		parts[i].Choices = append(parts[i].Choices, a.Indices...)
		parts[i].Text = a.Text
	}
	c, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	if err := rm.Answer(c, t, q.Remote, provider.AskAnswer{Parts: parts}); err != nil {
		if errors.Is(err, provider.ErrUnreachable) {
			return AnswerResult{}, errUnreachable(r.label(s.Provider))
		}
		return AnswerResult{Reason: err.Error()}, nil
	}
	r.log.Info("question answered through the agent's service", "session", s.Key, "id", q.ID)
	r.ClearQuestion(s.Key, q.ID)
	return AnswerResult{OK: true}, nil
}

// label is the name people know a provider by.
func (r *Registry) label(prov string) string {
	if p, ok := r.Provider(prov); ok {
		return p.Label()
	}
	return prov
}

// Interrupt stops the turn a session is in: through the agent's service
// when it has one, with Escape in its terminal otherwise.
func (r *Registry) Interrupt(ctx context.Context, key string) error {
	s, ok := r.Get(key)
	if !ok {
		return errors.New("unknown session")
	}
	if rm, t, ok := r.remoteOf(s); ok {
		c, cancel := context.WithTimeout(ctx, remoteTimeout)
		_, err := rm.Interrupt(c, t)
		cancel()
		if err == nil {
			r.log.Info("interrupt through the agent's service", "session", key)
			return nil
		}
		if !errors.Is(err, provider.ErrUnreachable) {
			return err
		}
	}
	return r.SendKeys(ctx, key, []string{"Escape"})
}

// setModeRemote changes the mode of a session through its agent's service.
// handled is false when the session has no such service.
func (r *Registry) setModeRemote(ctx context.Context, s Session, target string) (reached string, handled bool, err error) {
	rm, t, ok := r.remoteOf(s)
	if !ok {
		return "", false, nil
	}
	if !r.modeKnown(s.Provider, target) {
		return "", true, errors.New("unknown permission mode")
	}
	if !r.caps(s.Provider).ModeSwitch {
		return "", true, errors.New("this session's mode cannot be changed while it runs")
	}
	c, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	reached, err = rm.SetMode(c, t, target)
	if err != nil {
		if errors.Is(err, provider.ErrUnreachable) {
			return "", true, errUnreachable(r.label(s.Provider))
		}
		return "", true, err
	}
	if cur, ok := r.Get(s.Key); ok && cur.PermissionMode != reached {
		cur.PermissionMode = reached
		r.upsert(cur)
	}
	return reached, true, nil
}

// setSettingRemote changes the model or the effort of a session through its
// agent's service. The provider refuses what the agent does not offer.
func (r *Registry) setSettingRemote(ctx context.Context, s Session, setting, value string) (reached string, handled bool, err error) {
	rm, t, ok := r.remoteOf(s)
	if !ok {
		return "", false, nil
	}
	p, _ := r.Provider(s.Provider)
	caps := p.Caps()
	if (setting == provider.SettingModel && !caps.ModelSwitch) || (setting == provider.SettingEffort && !caps.EffortSwitch) {
		return "", true, errors.New("this agent's " + setting + " cannot be changed while it runs")
	}
	var model, effort string
	switch setting {
	case provider.SettingModel:
		// Whether the agent offers the model here is the provider's to
		// say: the list the daemon keeps for the app is cut short, and is
		// that of whichever session was asked last.
		if !provider.ValidModel(p, value) {
			return "", true, errors.New("bad model")
		}
		model = value
	case provider.SettingEffort:
		if !provider.SafeArg(value) {
			return "", true, errors.New("bad effort")
		}
		effort = value
	default:
		return "", true, errors.New("unknown setting")
	}
	c, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	gotModel, gotEffort, err := rm.SetModel(c, t, model, effort)
	if err != nil {
		if errors.Is(err, provider.ErrUnreachable) {
			return "", true, errUnreachable(p.Label())
		}
		return "", true, err
	}
	if gotModel != "" {
		r.modelChanged(s.Key, gotModel)
	}
	if cur, ok := r.Get(s.Key); ok && setting == provider.SettingEffort && cur.Effort != gotEffort {
		cur.Effort = gotEffort
		r.upsert(cur)
	}
	if setting == provider.SettingEffort {
		return gotEffort, true, nil
	}
	return gotModel, true, nil
}

// promptRemote sends a prompt to a session through its agent's service.
// sent is false when it has to be typed instead: no service, or one that
// cannot be reached.
func (r *Registry) promptRemote(ctx context.Context, s Session, text string) (sent bool, err error) {
	rm, t, ok := r.remoteOf(s)
	if !ok {
		return false, nil
	}
	c, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	if err := rm.Prompt(c, t, text); err != nil {
		if errors.Is(err, provider.ErrUnreachable) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
