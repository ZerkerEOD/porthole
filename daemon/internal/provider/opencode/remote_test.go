package opencode

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZerkerEOD/porthole/daemon/internal/proc"
	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
	"github.com/ZerkerEOD/porthole/daemon/internal/transcript"
)

const fakePass = "s3cret-of-the-test-server"

// fakeServer stands for an OpenCode server: it has the routes the daemon
// calls, asks for the password, and records what it was sent.
type fakeServer struct {
	t  *testing.T
	ts *httptest.Server

	mu    sync.Mutex
	calls []string
	perms []permissionRequest
	forms []map[string]any
	// w writes the database of the session the server is asked about, as
	// the real server records a switch; deaf makes it answer a switch
	// with success and record nothing. early is how many times its lists
	// come back empty first, as from a folder that has only just loaded.
	w     *sql_DB
	deaf  bool
	early int
	// kids are the requests of other sessions the server has loaded: the
	// subagents of the fixture session.
	kids map[string][]permissionRequest
}

const fxForm = `{"id":"frm_1","sessionID":"SES","title":"Questions","metadata":{"kind":"question"},"fields":[
 {"key":"q0","title":"Colour","description":"Which colour?","type":"string","options":[{"value":"r","label":"red","description":"warm"},{"value":"g","label":"green"}],"custom":true},
 {"key":"q1","title":"Fruit","description":"Which fruits?","type":"multiselect","options":[{"value":"apple","label":"apple"},{"value":"pear","label":"pear"},{"value":"plum","label":"plum"}],"custom":true}]}`

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "opencode" || pass != fakePass {
			rw.Header().Set("WWW-Authenticate", `Basic realm="Secure Area"`)
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		// A list is that of a folder; the real server answers for the
		// folder it was started in when none is named, which is the
		// mistake this stands guard against.
		folder := r.URL.Query().Get("location[directory]")
		call := r.Method + " " + r.URL.Path + " " + string(body)
		if folder != "" {
			call = r.Method + " " + r.URL.Path + " in " + folder
		}
		f.mu.Lock()
		f.calls = append(f.calls, strings.TrimSpace(call))
		perms, forms := f.perms, f.forms
		kids := f.kids
		early := false
		if listed[r.URL.Path] && f.early > 0 {
			f.early--
			early = true
		}
		w, deaf := f.w, f.deaf
		f.mu.Unlock()
		if listed[r.URL.Path] && folder == "" {
			http.Error(rw, `{"error":"no folder"}`, http.StatusBadRequest)
			return
		}
		if early {
			_ = json.NewEncoder(rw).Encode(map[string]any{"data": []any{}})
			return
		}
		base := "/api/session/" + fxSession
		write := func(v any) { _ = json.NewEncoder(rw).Encode(v) }
		for kid, asked := range kids {
			at := "/api/session/" + kid
			switch {
			case r.Method == "GET" && r.URL.Path == at+"/permission":
				write(map[string]any{"data": asked})
				return
			case r.Method == "GET" && r.URL.Path == at+"/form":
				write(map[string]any{"data": []any{}})
				return
			case r.Method == "POST" && strings.HasPrefix(r.URL.Path, at+"/permission/") && strings.HasSuffix(r.URL.Path, "/reply"):
				rw.WriteHeader(http.StatusNoContent)
				return
			}
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + base + "/permission":
			write(map[string]any{"data": perms})
		case "GET " + base + "/form":
			write(map[string]any{"data": forms})
		case "GET " + base + "/form/frm_1":
			if len(forms) == 0 {
				http.Error(rw, `{"error":"not found"}`, http.StatusNotFound)
				return
			}
			write(map[string]any{"data": forms[0]})
		case "POST " + base + "/permission/per_1/reply", "POST " + base + "/form/frm_1/reply":
			rw.WriteHeader(http.StatusNoContent)
		case "POST " + base + "/agent", "POST " + base + "/model":
			var in struct {
				Agent string          `json:"agent"`
				Model json.RawMessage `json:"model"`
			}
			_ = json.Unmarshal(body, &in)
			if w != nil && !deaf {
				if in.Agent != "" {
					_, _ = w.Exec(`update session_v2 set agent = ?, time_updated = time_updated + 1 where id = ?`, in.Agent, fxSession)
				}
				if len(in.Model) > 0 {
					_, _ = w.Exec(`update session_v2 set model = ?, time_updated = time_updated + 1 where id = ?`, string(in.Model), fxSession)
				}
			}
			rw.WriteHeader(http.StatusNoContent)
		case "POST " + base + "/prompt":
			write(map[string]any{"data": map[string]any{"id": "msg_x"}})
		case "POST " + base + "/interrupt":
			write(map[string]any{"interrupted": true})
		case "GET /api/agent":
			write(map[string]any{"data": []map[string]any{{"id": "build", "mode": "primary"}, {"id": "plan", "mode": "primary"}, {"id": "explore", "mode": "subagent"}, {"id": "title", "mode": "primary", "hidden": true}}})
		case "GET /api/model":
			write(map[string]any{"data": []map[string]any{
				{"id": "glm-5", "providerID": "venice", "name": "GLM 5", "enabled": true, "variants": []map[string]any{{"id": "low"}, {"id": "high"}}},
				{"id": "qwen3.8:27b", "providerID": "local", "name": "Qwen (local)", "enabled": true},
				{"id": "off", "providerID": "venice", "name": "Disabled", "enabled": false},
			}})
		case "GET /api/provider":
			write(map[string]any{"data": []map[string]any{{"id": "venice", "name": "Venice"}, {"id": "local", "name": "Workstation"}}})
		default:
			http.Error(rw, `{"error":"not found"}`, http.StatusNotFound)
		}
	})
	f.ts = httptest.NewServer(mux)
	t.Cleanup(f.ts.Close)
	return f
}

func (f *fakeServer) port() int {
	_, p, _ := net.SplitHostPort(f.ts.Listener.Addr().String())
	n, _ := strconv.Atoi(p)
	return n
}

func (f *fakeServer) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// serve makes the fake the server of terminal interface tui, with this
// test process standing for the server process, and returns the target of
// the fixture session.
func (f *fakeServer) serve(t *testing.T, tui int, pass string) provider.Target {
	t.Helper()
	srv := os.Getpid()
	epMu.Lock()
	servers[tui] = srv
	endpoints[srv] = &endpoint{pid: srv, ident: proc.Identity(srv), port: f.port(), pass: pass}
	epMu.Unlock()
	(&endpoint{pid: srv}).forgetLists()
	t.Cleanup(func() {
		epMu.Lock()
		delete(servers, tui)
		delete(endpoints, srv)
		delete(where, tui)
		epMu.Unlock()
	})
	_, path, w := tempStore(t)
	f.mu.Lock()
	f.w = w
	f.mu.Unlock()
	// The interface shows the fixture session, which is in fxCwd.
	noteWhere(tui, fxCwd)
	return provider.Target{SessionID: fxSession, Ref: ref(path, fxSession), PID: tui}
}

func TestRemoteAsksAndAnswers(t *testing.T) {
	f := newFakeServer(t)
	tg := f.serve(t, 7001, fakePass)
	p := Provider{}
	if asks, err := p.Asks(t.Context(), tg); err != nil || len(asks) != 0 {
		t.Fatalf("with nothing waiting: %+v, %v", asks, err)
	}
	var fm map[string]any
	if err := json.Unmarshal([]byte(fxForm), &fm); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.perms = []permissionRequest{{ID: "per_1", SessionID: fxSession, Action: "shell", Resources: []string{"date -u +%s"}, Save: []string{"date *"}}, {ID: "../evil", Action: "shell"}}
	// A request that names its tool call shows the line the model wrote,
	// not the commands the CLI took it apart into; one that names a call
	// the database does not hold falls back to those.
	whole := permissionRequest{ID: "per_2", SessionID: fxSession, Action: "shell", Resources: []string{"date -u", "head -1"}}
	whole.Source.Type, whole.Source.MessageID, whole.Source.ID = "tool", "msg_27ec64919001WwcUQ5CR281H9M", "5xPxYFQKtQTsGoFo6JlIzilWXkM2y1Za"
	if got := whole.command(tg.Ref); got != "date -u +%s" {
		t.Errorf("command of the call = %q", got)
	}
	whole.Source.ID = "no-such-call"
	if got := whole.command(tg.Ref); got != "" {
		t.Errorf("command of a call that is not there = %q", got)
	}
	whole.Action = "edit"
	if got := whole.command(tg.Ref); got != "" {
		t.Errorf("command of an edit = %q", got)
	}
	f.forms = []map[string]any{fm, {"id": "frm_2", "title": "Number", "fields": []map[string]any{{"key": "n", "type": "number"}}}}
	f.mu.Unlock()
	f.took()
	asks, err := p.Asks(t.Context(), tg)
	if err != nil || len(asks) != 2 {
		t.Fatalf("asks %+v, %v", asks, err)
	}
	perm, q := asks[0], asks[1]
	if perm.Kind != provider.AskKindPermission || perm.ID != "per_1" || perm.Tool != "shell" || perm.Detail != "date -u +%s" || perm.Allow != 0 || perm.Deny != 2 ||
		!reflect.DeepEqual(perm.Options, []string{"Allow once", "Always allow date * in this project", "Reject"}) {
		t.Errorf("permission %+v", perm)
	}
	if q.Kind != provider.AskKindQuestion || q.ID != "frm_1" || len(q.Questions) != 2 || q.Questions[0].Header != "Colour" || q.Questions[0].Question != "Which colour?" || q.Questions[0].Multi || !q.Questions[1].Multi ||
		q.Questions[0].Options[0].Label != "red" || q.Questions[0].Options[0].Description != "warm" {
		t.Errorf("question %+v", q)
	}
	if got := f.took(); !reflect.DeepEqual(got, []string{"GET /api/session/" + fxSession + "/permission", "GET /api/session/" + fxSession + "/form"}) {
		t.Errorf("requests %v", got)
	}

	for option, decision := range map[int]string{0: "once", 1: "always", 2: "reject"} {
		if err := p.Answer(t.Context(), tg, "per_1", provider.AskAnswer{Option: option}); err != nil {
			t.Fatal(err)
		}
		if got := f.took(); len(got) != 1 || got[0] != `POST /api/session/`+fxSession+`/permission/per_1/reply {"decision":"`+decision+`"}` {
			t.Errorf("option %d sent %v", option, got)
		}
	}
	if err := p.Answer(t.Context(), tg, "per_1", provider.AskAnswer{Option: 3}); err == nil {
		t.Error("an option the dialog does not have was accepted")
	}

	// The answer to a question is given in the form's own values: an option
	// by its value, what was typed as it is.
	if err := p.Answer(t.Context(), tg, "frm_1", provider.AskAnswer{Parts: []provider.PartAnswer{{Choices: []int{1}}, {Choices: []int{0, 2}, Text: " figs "}}}); err != nil {
		t.Fatal(err)
	}
	got := f.took()
	if len(got) != 2 || got[1] != `POST /api/session/`+fxSession+`/form/frm_1/reply {"answer":{"q0":"g","q1":["apple","plum","figs"]}}` {
		t.Errorf("question answer sent %v", got)
	}
	if err := p.Answer(t.Context(), tg, "frm_1", provider.AskAnswer{Parts: []provider.PartAnswer{{Text: "teal"}, {Choices: []int{1}}}}); err != nil {
		t.Fatal(err)
	}
	if got := f.took(); len(got) != 2 || !strings.HasSuffix(got[1], `{"answer":{"q0":"teal","q1":["pear"]}}`) {
		t.Errorf("typed answer sent %v", got)
	}
	for name, bad := range map[string]provider.AskAnswer{
		"too few parts":          {Parts: []provider.PartAnswer{{Choices: []int{0}}}},
		"an option out of range": {Parts: []provider.PartAnswer{{Choices: []int{5}}, {Choices: []int{0}}}},
		"two for a single":       {Parts: []provider.PartAnswer{{Choices: []int{0, 1}}, {Choices: []int{0}}}},
		"nothing for a part":     {Parts: []provider.PartAnswer{{Choices: []int{0}}, {}}},
	} {
		f.took()
		if err := p.Answer(t.Context(), tg, "frm_1", bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
		for _, c := range f.took() {
			if strings.HasPrefix(c, "POST") {
				t.Errorf("%s: sent %s", name, c)
			}
		}
	}
	// Answered elsewhere in the meantime.
	f.mu.Lock()
	f.forms = nil
	f.mu.Unlock()
	if err := p.Answer(t.Context(), tg, "frm_1", provider.AskAnswer{Parts: []provider.PartAnswer{{Choices: []int{0}}, {Choices: []int{0}}}}); err == nil || !strings.Contains(err.Error(), "answered already") {
		t.Errorf("a question that is gone: %v", err)
	}
	for _, id := range []string{"", "per_1/../x", "frm_1?x=1", "msg_1"} {
		if err := p.Answer(t.Context(), tg, id, provider.AskAnswer{}); err == nil {
			t.Errorf("Answer(%q) accepted", id)
		}
	}
}

func TestRemotePromptInterruptAndSwitches(t *testing.T) {
	f := newFakeServer(t)
	tg := f.serve(t, 7002, fakePass)
	p := Provider{}
	base := "/api/session/" + fxSession
	if err := p.Prompt(t.Context(), tg, "say \"hi\"\nplease"); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.Interrupt(t.Context(), tg); err != nil || !ok {
		t.Fatalf("interrupt: %v, %v", ok, err)
	}
	if got := f.took(); !reflect.DeepEqual(got, []string{`POST ` + base + `/prompt {"text":"say \"hi\"\nplease"}`, `POST ` + base + `/interrupt`}) {
		t.Errorf("requests %v", got)
	}

	// The server would set any agent it is given; only its own primary
	// agents are asked for, and its list is read once.
	if got, err := p.SetMode(t.Context(), tg, "plan"); err != nil || got != "plan" {
		t.Fatalf("SetMode: %q, %v", got, err)
	}
	for _, bad := range []string{"nope", "explore", "title", ""} {
		if _, err := p.SetMode(t.Context(), tg, bad); err == nil {
			t.Errorf("SetMode(%q) accepted", bad)
		}
	}
	// The list is asked for again once, for a name that is not in it.
	if got := f.took(); !reflect.DeepEqual(got, []string{"GET /api/agent in " + fxCwd, `POST ` + base + `/agent {"agent":"plan"}`,
		"GET /api/agent in " + fxCwd, "GET /api/agent in " + fxCwd, "GET /api/agent in " + fxCwd}) {
		t.Errorf("requests %v", got)
	}

	if m, e, err := p.SetModel(t.Context(), tg, "venice/glm-5", "high"); err != nil || m != "venice/glm-5" || e != "high" {
		t.Fatalf("SetModel: %q %q %v", m, e, err)
	}
	if m, e, err := p.SetModel(t.Context(), tg, "local/qwen3.8:27b", ""); err != nil || m != "local/qwen3.8:27b" || e != "" {
		t.Fatalf("SetModel without an effort: %q %q %v", m, e, err)
	}
	got := f.took()
	want := []string{"GET /api/model in " + fxCwd, "GET /api/provider in " + fxCwd,
		`POST ` + base + `/model {"model":{"id":"glm-5","providerID":"venice","variant":"high"}}`,
		`POST ` + base + `/model {"model":{"id":"qwen3.8:27b","providerID":"local"}}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("requests:\n got %v\nwant %v", got, want)
	}
	for name, c := range map[string][2]string{
		"a model that is not listed":   {"venice/nope", ""},
		"a model that is switched off": {"venice/off", ""},
		"a variant the model lacks":    {"venice/glm-5", "ultra"},
		"a variant of a model without": {"local/qwen3.8:27b", "high"},
		"no service in the name":       {"glm-5", ""},
	} {
		if _, _, err := p.SetModel(t.Context(), tg, c[0], c[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The effort alone is a variant of the model the session is on, which
	// the fixture's row names: local/qwen3.8:27b has none.
	if _, _, err := p.SetModel(t.Context(), tg, "", "high"); err == nil {
		t.Error("an effort for a model without variants was accepted")
	}
	for _, c := range f.took() {
		if strings.HasPrefix(c, "POST ") {
			t.Errorf("a refused request reached the server: %v", c)
		}
	}

	models := liveModels(t.Context())
	b, _ := json.Marshal(models)
	wantModels := `[{"id":"venice/glm-5","label":"GLM 5","group":"Venice","efforts":["low","high"]},{"id":"local/qwen3.8:27b","label":"Qwen (local)","group":"Workstation"}]`
	if string(b) != wantModels {
		t.Errorf("models:\n got %s\nwant %s", b, wantModels)
	}
}

// quick shortens the waits of a switch for a test.
func quick(t *testing.T) {
	t.Helper()
	again, confirm := listAgain, confirmWait
	listAgain, confirmWait = 10*time.Millisecond, 150*time.Millisecond
	t.Cleanup(func() { listAgain, confirmWait = again, confirm })
}

// A session may have left the folder its terminal interface was started
// in. The lists are those of the folder the session is in now, and no list
// is asked for without naming one: the server would answer for the folder
// it was started in, and load it.
func TestRemoteListsAreThoseOfTheSessionsFolder(t *testing.T) {
	quick(t)
	f := newFakeServer(t)
	// The number of a process that has ended stands for the interface, so
	// that no folder can be read for it from the system.
	gone := osexec.Command("true")
	if err := gone.Run(); err != nil {
		t.Skip("cannot start a process:", err)
	}
	tg := f.serve(t, gone.Process.Pid, fakePass)
	p := Provider{}
	base := "/api/session/" + fxSession
	const moved = "/home/dev/worktrees/job-1"
	if _, err := p.SetMode(t.Context(), tg, "plan"); err != nil {
		t.Fatal(err)
	}
	run(t, f.w, `update session_v2 set directory = ?, time_updated = time_updated + 1 where id = ?`, moved, fxSession)
	if _, err := p.SetMode(t.Context(), tg, "build"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.SetModel(t.Context(), tg, "venice/glm-5", "low"); err != nil {
		t.Fatal(err)
	}
	// Each folder's list is read once and kept apart from the other's.
	if _, err := p.SetMode(t.Context(), tg, "plan"); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /api/agent in " + fxCwd, `POST ` + base + `/agent {"agent":"plan"}`,
		"GET /api/agent in " + moved, `POST ` + base + `/agent {"agent":"build"}`,
		"GET /api/model in " + moved, "GET /api/provider in " + moved, `POST ` + base + `/model {"model":{"id":"glm-5","providerID":"venice","variant":"low"}}`,
		`POST ` + base + `/agent {"agent":"plan"}`}
	if got := f.took(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests:\n got %v\nwant %v", got, want)
	}
	// A list without a folder, or with something that is no folder, is
	// not a request the daemon makes.
	ep, err := endpointOf(tg.PID)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	for _, path := range []string{"/api/agent", "/api/model", "/api/provider"} {
		if err := ep.call(t.Context(), http.MethodGet, path, nil, &out); err == nil {
			t.Errorf("%s was asked for without a folder", path)
		}
		for _, dir := range []string{"", "relative/folder", "/a\nb"} {
			if err := ep.callAt(t.Context(), dir, path, &out); err == nil {
				t.Errorf("%s was asked for in %q", path, dir)
			}
		}
	}
	if err := ep.callAt(t.Context(), moved, base+"/permission", &out); err == nil {
		t.Error("a request about a session was sent as a list of a folder")
	}
	if got := f.took(); len(got) != 0 {
		t.Errorf("refused requests reached the server: %v", got)
	}
	// A session with no record to read is in the folder its interface
	// runs in; one whose folder cannot be told is not asked about at all.
	if _, err := p.SetMode(t.Context(), provider.Target{SessionID: fxSession, PID: tg.PID}, "plan"); err == nil {
		t.Error("a mode was set for a session whose folder is not known")
	}
	if got := f.took(); len(got) != 0 {
		t.Errorf("requests for a session whose folder is not known: %v", got)
	}
}

// The server answers a switch with success whatever became of it. What the
// app is told is what the session's own record says afterwards.
func TestRemoteSwitchIsConfirmed(t *testing.T) {
	quick(t)
	f := newFakeServer(t)
	tg := f.serve(t, 7007, fakePass)
	p := Provider{}
	f.mu.Lock()
	f.deaf = true
	f.mu.Unlock()
	if got, err := p.SetMode(t.Context(), tg, "plan"); err == nil || got != "" || !strings.Contains(err.Error(), "did not switch") {
		t.Errorf("a switch that was not recorded: %q, %v", got, err)
	}
	if m, _, err := p.SetModel(t.Context(), tg, "venice/glm-5", "high"); err == nil || m != "" || !strings.Contains(err.Error(), "did not switch") {
		t.Errorf("a model switch that was not recorded: %q, %v", m, err)
	}
	f.mu.Lock()
	f.deaf = false
	f.mu.Unlock()
	if got, err := p.SetMode(t.Context(), tg, "plan"); err != nil || got != "plan" {
		t.Errorf("a switch that was recorded: %q, %v", got, err)
	}
	if m, e, err := p.SetModel(t.Context(), tg, "venice/glm-5", "high"); err != nil || m != "venice/glm-5" || e != "high" {
		t.Errorf("a model switch that was recorded: %q %q %v", m, e, err)
	}
}

// A folder the server has only just loaded may answer with an empty list.
// That list is not kept, and it is read once more before a name is refused.
func TestRemoteListReadTooEarly(t *testing.T) {
	quick(t)
	f := newFakeServer(t)
	tg := f.serve(t, 7008, fakePass)
	p := Provider{}
	base := "/api/session/" + fxSession
	f.mu.Lock()
	f.early = 1
	f.mu.Unlock()
	if got, err := p.SetMode(t.Context(), tg, "plan"); err != nil || got != "plan" {
		t.Fatalf("SetMode after an empty list: %q, %v", got, err)
	}
	if got := f.took(); !reflect.DeepEqual(got, []string{"GET /api/agent in " + fxCwd, "GET /api/agent in " + fxCwd, `POST ` + base + `/agent {"agent":"plan"}`}) {
		t.Errorf("requests %v", got)
	}
	// Two empty answers in a row: refused, nothing switched, nothing kept.
	(&endpoint{pid: os.Getpid()}).forgetLists()
	f.mu.Lock()
	f.early = 2
	f.mu.Unlock()
	if _, err := p.SetMode(t.Context(), tg, "build"); err == nil {
		t.Error("a mode was set from a list that never had it")
	}
	f.took()
	if got, err := p.SetMode(t.Context(), tg, "build"); err != nil || got != "build" {
		t.Errorf("SetMode once the list is there: %q, %v (an empty list was kept)", got, err)
	}
}

// What the daemon cannot reach it says it cannot reach: a server that is
// not known, one that is gone, and one that no longer takes its password.
func TestRemoteUnreachable(t *testing.T) {
	p := Provider{}
	if _, err := p.Asks(t.Context(), provider.Target{SessionID: fxSession, PID: 7999}); !errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("an interface with no known server: %v", err)
	}
	f := newFakeServer(t)
	tg := f.serve(t, 7003, "the-wrong-password")
	if _, err := p.Asks(t.Context(), tg); !errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("a refused password: %v", err)
	}
	if err := p.Prompt(t.Context(), tg, "x"); err == nil {
		t.Error("a prompt went to a server that refuses the password")
	} else if strings.Contains(err.Error(), "the-wrong-password") {
		t.Error("the error names the password")
	}
	tg = f.serve(t, 7004, fakePass)
	f.ts.Close()
	if err := p.Prompt(t.Context(), tg, "x"); !errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("a server that is gone: %v", err)
	}
	if _, err := p.SetMode(t.Context(), tg, "plan"); !errors.Is(err, provider.ErrUnreachable) {
		t.Errorf("SetMode with the server gone: %v", err)
	}
	// A session id that is no session id never becomes a request.
	f2 := newFakeServer(t)
	tg = f2.serve(t, 7005, fakePass)
	tg.SessionID = "../../api/experimental/secret"
	if err := p.Prompt(t.Context(), tg, "x"); err == nil {
		t.Error("a prompt for a bad session id was sent")
	}
	if got := f2.took(); len(got) != 0 {
		t.Errorf("requests %v", got)
	}
}

// Only the requests in the table are made, whatever asks.
func TestAllowlist(t *testing.T) {
	f := newFakeServer(t)
	f.serve(t, 7006, fakePass)
	ep, err := endpointOf(7006)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{"POST", "/api/experimental/fs/write"},
		{"GET", "/api/experimental/secret"},
		{"POST", "/api/session/" + fxSession + "/shell"},
		{"DELETE", "/api/session/" + fxSession},
		{"GET", "/api/credential"},
		{"POST", "/api/session/" + fxSession + "/permission/per_1/reply/../../shell"},
		{"GET", "/api/session/" + fxSession + "/permission?x=1"},
		{"PATCH", "/api/experimental/config"},
		{"GET", "/api/fs/read/etc/passwd"},
	} {
		if err := ep.call(t.Context(), c[0], c[1], nil, nil); err == nil || !strings.Contains(err.Error(), "not one the daemon makes") {
			t.Errorf("%s %s: %v", c[0], c[1], err)
		}
	}
	if got := f.took(); len(got) != 0 {
		t.Errorf("requests that are not allowed reached the server: %v", got)
	}
}

// The port of a server is the one its own process listens on.
func TestListenPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	f := newFakeServer(t)
	if got := listenPort(os.Getpid()); got != f.port() {
		// The test binary may hold other listeners; the fake's has to be
		// among what the process owns.
		t.Logf("listenPort = %d, the fake listens on %d", got, f.port())
		if got == 0 {
			t.Fatal("no listening socket of this process was found")
		}
	}
	if got := listenPort(1); got != 0 {
		t.Errorf("a port was found for a process whose files cannot be read: %d", got)
	}
}

// The lists of a server that serves no interface any more go with it.
func TestListsOfAServerThatIsGoneAreDropped(t *testing.T) {
	listMu.Lock()
	saved := listOf
	listOf = map[place]*lists{
		{pid: 4001, dir: "/w/a"}: {at: time.Now()},
		{pid: 4001, dir: "/w/b"}: {at: time.Now()},
		{pid: 4002, dir: "/w/a"}: {at: time.Now()},
	}
	listMu.Unlock()
	epMu.Lock()
	savedServers := servers
	servers = map[int]int{11: 4001, 12: 4002}
	epMu.Unlock()
	t.Cleanup(func() {
		listMu.Lock()
		listOf = saved
		listMu.Unlock()
		epMu.Lock()
		servers = savedServers
		epMu.Unlock()
	})

	// Interface 12 is gone, and with it the only use of server 4002.
	forgetServers(map[int]bool{11: true})
	listMu.Lock()
	defer listMu.Unlock()
	if len(listOf) != 2 {
		t.Fatalf("lists kept: %v", listOf)
	}
	for at := range listOf {
		if at.pid != 4001 {
			t.Errorf("kept the lists of server %d", at.pid)
		}
	}
}

// A request's text is bounded, and says where it was cut.
func TestClipAsk(t *testing.T) {
	if got := clipAsk("rm -r build"); got != "rm -r build" {
		t.Errorf("a short command = %q", got)
	}
	long := strings.Repeat("é", transcript.MaxInlineText)
	got := clipAsk(long)
	if len(got) > transcript.MaxInlineText+200 || !utf8.ValidString(got) {
		t.Fatalf("%d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	if !strings.HasPrefix(got, "éé") || !strings.Contains(got, "more bytes") || !strings.Contains(got, "at the machine") {
		t.Errorf("the cut is not said: %q", got[len(got)-120:])
	}
}
