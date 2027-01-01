package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

var _ provider.Remote = Provider{}

// The choices of a permission request, in the order the CLI's own dialog
// has them, and what each is called when it is answered.
var decisions = []string{"once", "always", "reject"}

const (
	optionOnce   = 0
	optionAlways = 1
	optionReject = 2
)

type permissionRequest struct {
	ID        string   `json:"id"`
	SessionID string   `json:"sessionID"`
	Action    string   `json:"action"`
	Resources []string `json:"resources"`
	Save      []string `json:"save"`
	Message   string   `json:"message"`
	// Source names the tool call the request is for.
	Source struct {
		Type      string `json:"type"`
		MessageID string `json:"messageID"`
		ID        string `json:"id"`
	} `json:"source"`
}

// command returns the command of the shell call a request is for, as the
// model wrote it. The request itself lists the commands the CLI took the
// line apart into, without what joins them (a cd before them, a pipe, an
// "or else"), and the owner decides on the line that will run.
func (p permissionRequest) command(sessionRef string) string {
	if p.Action != "shell" || p.Source.Type != "tool" || p.Source.MessageID == "" || p.Source.ID == "" {
		return ""
	}
	dbPath, id, ok := parseRef(sessionRef)
	if !ok {
		return ""
	}
	var data string
	err := storeFor(dbPath).query(func(ctx context.Context, db *sql.DB) error {
		return db.QueryRowContext(ctx, "select data from session_part where session_id = ? and message_id = ? and type = 'tool' and call_id = ?", id, p.Source.MessageID, p.Source.ID).Scan(&data)
	})
	if err != nil {
		return ""
	}
	var t struct {
		State struct {
			Input struct {
				Command string `json:"command"`
			} `json:"input"`
		} `json:"state"`
	}
	_ = json.Unmarshal([]byte(data), &t)
	return strings.TrimSpace(t.State.Input.Command)
}

type formOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type formField struct {
	Key         string       `json:"key"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Type        string       `json:"type"`
	Options     []formOption `json:"options"`
	Custom      bool         `json:"custom"`
}

type form struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Metadata struct {
		Kind string `json:"kind"`
	} `json:"metadata"`
	Fields []formField `json:"fields"`
}

// askable reports whether a form is a question the app can show: every
// field a choice among options, one or several.
func (f form) askable() bool {
	if len(f.Fields) == 0 {
		return false
	}
	for _, fl := range f.Fields {
		if (fl.Type != "string" && fl.Type != "multiselect") || len(fl.Options) == 0 || fl.Key == "" {
			return false
		}
	}
	return true
}

func sessionPath(id, rest string) (string, error) {
	if !sessionID.MatchString(id) {
		return "", errors.New("bad session id")
	}
	return "/api/session/" + id + rest, nil
}

// clipAsk bounds a text of a permission request as a transcript's text is
// bounded, and says so where it cut: a request is sent to every phone, and a
// command of megabytes is not read on one anyway. What was cut is read at
// the machine.
func clipAsk(s string) string {
	c, cut := transcript.Clip(s)
	if !cut {
		return s
	}
	return c + fmt.Sprintf("\n… cut here: %d more bytes. Read the rest at the machine before you allow it.", len(s)-len(c))
}

// Asks implements provider.Remote: the permission requests and the question
// the session waits on, as its server lists them. Neither is in the
// database while it is open.
//
// What a subagent of the session asks is listed with it: the CLI puts it to
// the person in the session's own window, and the subagent, with everything
// that waits for it, stands still until it is answered.
func (Provider) Asks(ctx context.Context, t provider.Target) ([]provider.Ask, error) {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return nil, err
	}
	out, err := asksOf(ctx, ep, t.SessionID, t.Ref, "")
	if err != nil {
		return out, err
	}
	dbPath, _, _, _, _, at, _ := workingFor(t.Ref)
	own := map[string]string{}
	for i, a := range at {
		if i >= maxSubagents {
			break
		}
		// One that cannot be asked about leaves the rest as they are.
		asks, err := asksOf(ctx, ep, a.row.ID, ref(dbPath, a.row.ID), firstNonEmpty(a.row.Title, a.row.Agent, "subagent"))
		if err != nil {
			continue
		}
		for _, k := range asks {
			own[k.ID] = a.row.ID
		}
		out = append(out, asks...)
	}
	noteOwners(t.SessionID, own)
	return out, nil
}

// asksOf lists what one session waits on. from names the subagent it is,
// for a request that is not the session's own.
func asksOf(ctx context.Context, ep *endpoint, session, sessionRef, from string) ([]provider.Ask, error) {
	path, err := sessionPath(session, "/permission")
	if err != nil {
		return nil, err
	}
	var perms struct {
		Data []permissionRequest `json:"data"`
	}
	if err := ep.call(ctx, http.MethodGet, path, nil, &perms); err != nil {
		return nil, notFoundIsNone(err)
	}
	by := ""
	if from != "" {
		by = "Subagent: " + from
	}
	var out []provider.Ask
	for _, p := range perms.Data {
		if !permissionID.MatchString(p.ID) {
			continue
		}
		always := "Always allow"
		if len(p.Save) > 0 {
			always += " " + strings.Join(p.Save, ", ") + " in this project"
		}
		detail := firstNonEmpty(p.command(sessionRef), strings.Join(p.Resources, "\n"))
		desc := p.Message
		if by != "" {
			desc = strings.TrimSpace(by + "\n" + desc)
		}
		out = append(out, provider.Ask{ID: p.ID, Kind: provider.AskKindPermission, Tool: firstNonEmpty(p.Action, "permission"), Description: clipAsk(desc), Detail: clipAsk(detail), Options: []string{"Allow once", clipAsk(always), "Reject"}, Allow: optionOnce, Deny: optionReject})
	}
	path, _ = sessionPath(session, "/form")
	var forms struct {
		Data []form `json:"data"`
	}
	if err := ep.call(ctx, http.MethodGet, path, nil, &forms); err != nil {
		return out, notFoundIsNone(err)
	}
	for _, f := range forms.Data {
		if !formID.MatchString(f.ID) || !f.askable() {
			continue
		}
		a := provider.Ask{ID: f.ID, Kind: provider.AskKindQuestion}
		for _, fl := range f.Fields {
			q := provider.AskQuestion{Header: fl.Title, Question: firstNonEmpty(fl.Description, fl.Title), Multi: fl.Type == "multiselect"}
			for _, o := range fl.Options {
				q.Options = append(q.Options, provider.AskChoice{Label: firstNonEmpty(o.Label, o.Value), Description: o.Description})
			}
			a.Questions = append(a.Questions, q)
		}
		out = append(out, a)
	}
	return out, nil
}

// notFoundIsNone treats "no such session at this server" as nothing
// waiting: the server knows only the sessions it has loaded.
func notFoundIsNone(err error) error {
	var st *errStatus
	if errors.As(err, &st) && st.code == http.StatusNotFound {
		return nil
	}
	return err
}

// Answer implements provider.Remote.
func (Provider) Answer(ctx context.Context, t provider.Target, askID string, a provider.AskAnswer) error {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return err
	}
	switch {
	case permissionID.MatchString(askID):
		if a.Option < 0 || a.Option >= len(decisions) {
			return errors.New("option out of range")
		}
		path, err := sessionPath(ownerOf(t.SessionID, askID), "/permission/"+askID+"/reply")
		if err != nil {
			return err
		}
		return gone(ep.call(ctx, http.MethodPost, path, map[string]string{"decision": decisions[a.Option]}, nil))
	case formID.MatchString(askID):
		path, err := sessionPath(ownerOf(t.SessionID, askID), "/form/"+askID)
		if err != nil {
			return err
		}
		// The form is read again: the answer is given in its own values,
		// which the app never saw.
		var got struct {
			Data form `json:"data"`
		}
		if err := ep.call(ctx, http.MethodGet, path, nil, &got); err != nil {
			return gone(err)
		}
		f := got.Data
		if !f.askable() || len(a.Parts) != len(f.Fields) {
			return errors.New("the question has changed; look again")
		}
		answer := map[string]any{}
		for i, fl := range f.Fields {
			part := a.Parts[i]
			var vals []string
			for _, c := range part.Choices {
				if c < 0 || c >= len(fl.Options) {
					return errors.New("option out of range")
				}
				vals = append(vals, fl.Options[c].Value)
			}
			if text := strings.TrimSpace(part.Text); text != "" {
				if !fl.Custom {
					return errors.New("this question takes one of its options only")
				}
				vals = append(vals, text)
			}
			switch {
			case len(vals) == 0:
				return errors.New("a part of the question has no answer")
			case fl.Type == "multiselect":
				answer[fl.Key] = vals
			case len(vals) != 1:
				return errors.New("a part of the question takes one answer")
			default:
				answer[fl.Key] = vals[0]
			}
		}
		return gone(ep.call(ctx, http.MethodPost, path+"/reply", map[string]any{"answer": answer}, nil))
	}
	return errors.New("unknown request")
}

// gone words a "not found" for something that was just there.
func gone(err error) error {
	var st *errStatus
	if errors.As(err, &st) && st.code == http.StatusNotFound {
		return errors.New("it has been answered already")
	}
	return err
}

// Prompt implements provider.Remote. The prompt is taken into the turn in
// progress when there is one, as the terminal interface does it.
func (Provider) Prompt(ctx context.Context, t provider.Target, text string) error {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return err
	}
	path, err := sessionPath(t.SessionID, "/prompt")
	if err != nil {
		return err
	}
	return ep.call(ctx, http.MethodPost, path, map[string]string{"text": text}, nil)
}

// Interrupt implements provider.Remote.
func (Provider) Interrupt(ctx context.Context, t provider.Target) (bool, error) {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return false, err
	}
	path, err := sessionPath(t.SessionID, "/interrupt")
	if err != nil {
		return false, err
	}
	var out struct {
		Interrupted bool `json:"interrupted"`
	}
	if err := ep.call(ctx, http.MethodPost, path, nil, &out); err != nil {
		return false, err
	}
	return out.Interrupted, nil
}

// SetMode implements provider.Remote. A mode is one of the CLI's primary
// agents. The server takes any name it is given and would set an agent
// that does not exist, so the name is checked against its own list first:
// the list of the folder the session is in.
func (Provider) SetMode(ctx context.Context, t provider.Target, mode string) (string, error) {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return "", err
	}
	dir, err := folderOf(t)
	if err != nil {
		return "", err
	}
	agents, err := ep.agents(ctx, dir)
	if err != nil {
		return "", err
	}
	if !agents[mode] && mode != "" {
		// A folder the server has only just loaded may not list all of
		// its agents yet: it is asked once more before the name is refused.
		if !pause(ctx, listAgain) {
			return "", ctx.Err()
		}
		ep.forgetLists()
		if agents, err = ep.agents(ctx, dir); err != nil {
			return "", err
		}
	}
	if !agents[mode] {
		return "", errors.New("OpenCode has no agent called " + mode + " to switch to")
	}
	path, err := sessionPath(t.SessionID, "/agent")
	if err != nil {
		return "", err
	}
	if err := ep.call(ctx, http.MethodPost, path, map[string]string{"agent": mode}, nil); err != nil {
		return "", err
	}
	if !recorded(ctx, t, func(r *row) bool { return r.Agent == mode }) {
		return "", errors.New("OpenCode did not switch the session to " + mode)
	}
	return mode, nil
}

// listAgain is how long a list that lacks what was asked for is left before
// it is read once more, confirmWait how long a change is given to show in
// the session's own record.
var (
	listAgain   = 400 * time.Millisecond
	confirmWait = 2 * time.Second
)

// pause waits for d, and reports false when ctx ended first.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// folderOf returns the folder a session is in, as its record has it: a
// session may have moved away from the folder its terminal interface was
// started in. A session that has no record yet is in the interface's own
// folder.
func folderOf(t provider.Target) (string, error) {
	if db, id, ok := parseRef(t.Ref); ok {
		if r, err := storeFor(db).session(id); err == nil && r.Dir != "" {
			return r.Dir, nil
		}
	}
	if dir := windowDir(t.PID); dir != "" {
		return dir, nil
	}
	return "", errors.New("the session's folder is not known")
}

// recorded reports whether the session's record shows a change that was
// just asked for. The server answers a switch with success whatever became
// of it; what the app is told is what the record says. A session without a
// record to read (one being set up) is taken at the server's word.
func recorded(ctx context.Context, t provider.Target, done func(*row) bool) bool {
	db, id, ok := parseRef(t.Ref)
	if !ok {
		return true
	}
	deadline := time.Now().Add(confirmWait)
	for {
		if r, err := storeFor(db).session(id); err == nil && done(r) {
			return true
		}
		if time.Now().After(deadline) || !pause(ctx, 50*time.Millisecond) {
			return false
		}
	}
}

// SetModel implements provider.Remote. An effort is a variant of the
// model; the server would take any model and any variant, so both are
// checked against what it lists.
func (Provider) SetModel(ctx context.Context, t provider.Target, model, effort string) (string, string, error) {
	ep, err := endpointOf(t.PID)
	if err != nil {
		return "", "", err
	}
	if model == "" {
		// The effort alone: of the model the session is on.
		db, id, ok := parseRef(t.Ref)
		if !ok {
			return "", "", errors.New("the session's model is not known")
		}
		r, err := storeFor(db).session(id)
		if err != nil || r.model() == "" {
			return "", "", errors.New("the session's model is not known")
		}
		model = r.model()
	}
	service, name, ok := strings.Cut(model, "/")
	if !ok || !provider.SafeModelID(model) {
		return "", "", errors.New("bad model")
	}
	dir, err := folderOf(t)
	if err != nil {
		return "", "", err
	}
	find := func() (*apiModel, error) {
		list, err := ep.models(ctx, dir)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].ProviderID == service && list[i].ID == name {
				return &list[i], nil
			}
		}
		return nil, nil
	}
	found, err := find()
	if err != nil {
		return "", "", err
	}
	if found == nil {
		// As for an agent: a list that was read too early is read again.
		if !pause(ctx, listAgain) {
			return "", "", ctx.Err()
		}
		ep.forgetLists()
		if found, err = find(); err != nil {
			return "", "", err
		}
	}
	if found == nil {
		return "", "", errors.New("OpenCode does not list " + model + " in this session")
	}
	ref := map[string]string{"providerID": service, "id": name}
	if effort != "" {
		has := false
		for _, v := range found.Variants {
			has = has || v.ID == effort
		}
		if !has {
			return "", "", errors.New(model + " has no variant called " + effort)
		}
		ref["variant"] = effort
	}
	path, err := sessionPath(t.SessionID, "/model")
	if err != nil {
		return "", "", err
	}
	if err := ep.call(ctx, http.MethodPost, path, map[string]any{"model": ref}, nil); err != nil {
		return "", "", err
	}
	if !recorded(ctx, t, func(r *row) bool {
		return r.ProviderID == service && r.ModelID == name && (effort == "" || r.Variant == effort)
	}) {
		return "", "", errors.New("OpenCode did not switch the session to " + model)
	}
	return model, effort, nil
}

// ---- what a server lists ----

type apiModel struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Name       string `json:"name"`
	Enabled    *bool  `json:"enabled"`
	Variants   []struct {
		ID string `json:"id"`
	} `json:"variants"`
}

// listKeep is how long a server's lists of agents and models are kept.
const listKeep = time.Minute

type lists struct {
	at     time.Time
	agents map[string]bool
	models []apiModel
	names  map[string]string // service id to its name
}

// place is a folder as one server has it: its agents, models and services
// are those of the folder.
type place struct {
	pid int // the server process
	dir string
}

var (
	listMu sync.Mutex
	listOf = map[place]*lists{}
)

func (ep *endpoint) cached(dir string) *lists {
	listMu.Lock()
	defer listMu.Unlock()
	at := place{ep.pid, dir}
	l := listOf[at]
	if l == nil || time.Since(l.at) > listKeep {
		l = &lists{at: time.Now()}
		listOf[at] = l
	}
	return l
}

// agents returns the agents a session in dir can be switched to: the
// primary ones that are not hidden.
func (ep *endpoint) agents(ctx context.Context, dir string) (map[string]bool, error) {
	l := ep.cached(dir)
	listMu.Lock()
	have := l.agents
	listMu.Unlock()
	if have != nil {
		return have, nil
	}
	var got struct {
		Data []struct {
			ID     string `json:"id"`
			Mode   string `json:"mode"`
			Hidden bool   `json:"hidden"`
		} `json:"data"`
	}
	if err := ep.callAt(ctx, dir, "/api/agent", &got); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, a := range got.Data {
		if a.Mode == "primary" && !a.Hidden && a.ID != "" {
			out[a.ID] = true
		}
	}
	if len(out) == 0 {
		// As with the models: an empty list is one read too early.
		return out, nil
	}
	listMu.Lock()
	l.agents = out
	listMu.Unlock()
	return out, nil
}

// models returns the models a server offers in dir, and learns the names
// of the services behind them.
func (ep *endpoint) models(ctx context.Context, dir string) ([]apiModel, error) {
	l := ep.cached(dir)
	listMu.Lock()
	have := l.models
	listMu.Unlock()
	if have != nil {
		return have, nil
	}
	var got struct {
		Data []apiModel `json:"data"`
	}
	if err := ep.callAt(ctx, dir, "/api/model", &got); err != nil {
		return nil, err
	}
	var out []apiModel
	for _, m := range got.Data {
		if m.ID == "" || m.ProviderID == "" || (m.Enabled != nil && !*m.Enabled) {
			continue
		}
		out = append(out, m)
	}
	names := map[string]string{}
	var provs struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := ep.callAt(ctx, dir, "/api/provider", &provs); err == nil {
		for _, p := range provs.Data {
			names[p.ID] = p.Name
		}
	}
	if len(out) == 0 {
		// A server that has just started has not read its catalogue yet:
		// an empty list is not kept.
		return out, nil
	}
	listMu.Lock()
	l.models, l.names = out, names
	for id, name := range names {
		if name != "" {
			serviceNames[id] = name
		}
	}
	listMu.Unlock()
	return out, nil
}

// serviceNames are the names of the services behind the models, by id, as
// the servers asked so far gave them (guarded by listMu). They outlive the
// servers: usage is reported when none runs.
var serviceNames = map[string]string{}

// serviceName is what a service is called: its own name when a server has
// said it, its id otherwise.
func serviceName(id string) string {
	listMu.Lock()
	defer listMu.Unlock()
	if n := serviceNames[id]; n != "" {
		return n
	}
	return id
}

// forgetLists drops what is kept of a server's lists, so that the next
// question is put to the server again.
func (ep *endpoint) forgetLists() {
	listMu.Lock()
	for at := range listOf {
		if at.pid == ep.pid {
			delete(listOf, at)
		}
	}
	listMu.Unlock()
}

// forgetListsExcept drops the lists of every server that is not in used: a
// server that is gone is never asked again, and its lists would stay for as
// long as the daemon runs.
func forgetListsExcept(used map[int]bool) {
	listMu.Lock()
	for at := range listOf {
		if !used[at.pid] {
			delete(listOf, at)
		}
	}
	listMu.Unlock()
}

// liveModels lists the models of every server running now, each once. A
// server lists the services it has a key for, so two of them (one in a
// sandbox that is given keys, the background service that is not) may list
// different ones. Each is asked about the folders its sessions are in, and
// about no other.
func liveModels(ctx context.Context) []provider.Model {
	var out []provider.Model
	have := map[string]bool{}
	for _, at := range knownPlaces() {
		ep, err := endpointOfServer(at.pid)
		if err != nil {
			continue
		}
		list, err := ep.models(ctx, at.dir)
		if err != nil {
			continue
		}
		listMu.Lock()
		names := cachedNamesLocked(at)
		listMu.Unlock()
		for _, m := range list {
			id := modelName(m.ProviderID, m.ID)
			if have[id] || !(Provider{}).ValidModel(id) {
				continue
			}
			have[id] = true
			e := modelEntry(id, m.Name, names[m.ProviderID])
			for _, v := range m.Variants {
				if provider.SafeArg(v.ID) {
					e.Efforts = append(e.Efforts, v.ID)
				}
			}
			out = append(out, e)
		}
	}
	return out
}

func cachedNamesLocked(at place) map[string]string {
	if l := listOf[at]; l != nil && l.names != nil {
		return l.names
	}
	return map[string]string{}
}
