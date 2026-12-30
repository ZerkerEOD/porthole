package server

import (
	"strings"
	"testing"
)

// run.input and run.keys reach only a command that is running in a window
// of that session; anything else is refused with a reason and types
// nothing. (What they do to a real window is tested in core.)
func TestRunInputRequests(t *testing.T) {
	e := newInputEnv(t)
	c := e.conn("dev1")
	const secret = "hunter2-not-typed"
	cases := []struct {
		typ     string
		payload any
		want    string
	}{
		{"run.input", RunInputReq{Key: e.key, ID: "nope", Text: "x", Enter: true}, "unknown run"},
		{"run.input", RunInputReq{Key: e.key, ID: "nope", Text: secret, Secret: true}, "unknown run"},
		{"run.keys", RunKeysReq{Key: e.key, ID: "nope", Keys: []string{"Enter"}}, "unknown run"},
		{"run.input", RunInputReq{ID: "nope", Text: "x"}, "bad payload"},
		{"run.input", RunInputReq{Key: e.key, Text: "x"}, "bad payload"},
		{"run.keys", RunKeysReq{Key: e.key}, "bad payload"},
		{"run.input", "not an object", "bad payload"},
	}
	for _, tc := range cases {
		res := e.ask(c, tc.typ, tc.payload)
		if res.OK || !strings.Contains(res.Error, tc.want) {
			t.Errorf("%s %+v: ok %v, error %q, want %q", tc.typ, tc.payload, res.OK, res.Error, tc.want)
		}
		if strings.Contains(res.Error, secret) {
			t.Errorf("the refusal repeats what was to be typed: %q", res.Error)
		}
	}
	if e.typed("x") != 0 || e.typed(secret) != 0 {
		t.Error("a refused request typed into a pane")
	}
}
