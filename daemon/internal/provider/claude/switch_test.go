package claude

import (
	"encoding/json"
	"testing"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// userLine is a user record as the CLI writes one.
func switchLine(t *testing.T, content any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "user", "uuid": "u", "message": map[string]any{"role": "user", "content": content}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func slashCommand(name, args string) string {
	return "<command-name>/" + name + "</command-name>\n            <command-message>" + name + "</command-message>\n            <command-args>" + args + "</command-args>"
}

func TestSwitchInput(t *testing.T) {
	for _, c := range []struct {
		setting, value, want string
	}{
		{provider.SettingModel, "fable", "/model fable"},
		{provider.SettingModel, "claude-opus-5-5", "/model claude-opus-5-5"},
		{provider.SettingModel, "opus[1m]", "/model opus[1m]"},
		{provider.SettingEffort, "xhigh", "/effort xhigh"},
		// Nothing that could be read as more of a command line, or as a
		// second line.
		{provider.SettingModel, "fable\n/clear", ""},
		{provider.SettingModel, "fable; rm", ""},
		{provider.SettingModel, "--help", ""},
		{provider.SettingModel, "", ""},
		{provider.SettingEffort, "ultra", ""},
		{provider.SettingEffort, "high\n", ""},
		{"permission", "plan", ""},
	} {
		got, err := Provider{}.SwitchInput(c.setting, c.value)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("SwitchInput(%q, %q) = %q, %v; want %q", c.setting, c.value, got, err, c.want)
		}
	}
}

// The answers are the CLI's own, as transcripts of versions 2.1.220 to
// 2.1.319 hold them.
func TestSwitchResult(t *testing.T) {
	const stdout, stderr = "<local-command-stdout>", "<local-command-stderr>"
	out := func(s string) string { return stdout + s + "</local-command-stdout>" }
	cases := []struct {
		name    string
		setting string
		value   string
		lines   []any
		reached string
		done    bool
		refusal string
	}{
		{"model, quoted name", provider.SettingModel, "fable", []any{slashCommand("model", "fable"), out("Set model to `Fable 5.1` and saved as your default for new sessions")}, "Fable 5.1", true, ""},
		{"model, plain name and a second line", provider.SettingModel, "opus", []any{slashCommand("model", "opus"), out("Set model to Opus 5 and saved as your default for new sessions\n     .claude/settings.json pins Fable 5 — that applies on restart")}, "Opus 5", true, ""},
		{"model, coloured", provider.SettingModel, "opus", []any{slashCommand("model", "opus"), out("\x1b[1mSet model to `Opus 4.8`\x1b[0m and saved as your default for new sessions")}, "Opus 4.8", true, ""},
		{"effort", provider.SettingEffort, "high", []any{slashCommand("effort", "high"), out("Set effort level to high (saved as your default for new sessions): Comprehensive implementation with extensive testing and documentation")}, "high", true, ""},
		{"content as blocks", provider.SettingEffort, "low", []any{[]any{map[string]any{"type": "text", "text": slashCommand("effort", "low")}}, []any{map[string]any{"type": "text", "text": out("Set effort level to low")}}}, "low", true, ""},
		{"the command is typed, the answer not written yet", provider.SettingModel, "fable", []any{slashCommand("model", "fable")}, "", false, ""},
		{"nothing yet", provider.SettingModel, "fable", nil, "", false, ""},
		{"another command's output is not the answer", provider.SettingModel, "high", []any{slashCommand("effort", "high"), out("Set effort level to high")}, "", false, ""},
		{"output from before the command is not the answer", provider.SettingModel, "fable", []any{out("Set model to `Old`"), slashCommand("model", "fable")}, "", false, ""},
		{"the CLI says no on stdout", provider.SettingModel, "nope", []any{slashCommand("model", "nope"), out("Model 'nope' not found\nTry /model to pick one")}, "", true, "Model 'nope' not found"},
		{"the CLI says no on stderr", provider.SettingEffort, "max", []any{slashCommand("effort", "max"), stderr + "Effort max is not available for this model</local-command-stderr>"}, "", true, "Effort max is not available for this model"},
		{"an empty answer", provider.SettingModel, "x", []any{slashCommand("model", "x"), out("")}, "", true, "the agent did not change the model"},
		{"the same command given another value is not the answer", provider.SettingModel, "opus", []any{slashCommand("model", "fable"), out("Set model to `Fable 5.1` and saved")}, "", false, ""},
		{"an ordinary message in between", provider.SettingModel, "fable", []any{slashCommand("model", "fable"), "what next?", out("Set model to `Fable 5.1` and saved")}, "Fable 5.1", true, ""},
	}
	for _, c := range cases {
		var lines [][]byte
		lines = append(lines, []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"<command-name>/model</command-name>"}]}}`), []byte("not json"))
		for _, l := range c.lines {
			lines = append(lines, switchLine(t, l))
		}
		reached, done, err := Provider{}.SwitchResult(c.setting, c.value, lines)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if reached != c.reached || done != c.done || msg != c.refusal {
			t.Errorf("%s: reached=%q done=%v err=%q; want %q %v %q", c.name, reached, done, msg, c.reached, c.done, c.refusal)
		}
	}
	long := make([]byte, 500)
	for i := range long {
		long[i] = 'x'
	}
	if _, _, err := (Provider{}).SwitchResult(provider.SettingModel, "x", [][]byte{switchLine(t, slashCommand("model", "x")), switchLine(t, out(string(long)))}); err == nil || len(err.Error()) != maxSwitchMessage {
		t.Errorf("a long refusal is not cut: %v", err)
	}
}
