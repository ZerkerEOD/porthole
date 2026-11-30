package claude

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/ZerkerEOD/porthole/daemon/internal/provider"
)

// The CLI changes the model with "/model <name>" and the effort with
// "/effort <level>". Either is a local command: it writes its own name and
// arguments to the transcript as one user record, and what it printed as
// the next:
//
//	<command-name>/model</command-name> … <command-args>fable</command-args>
//	<local-command-stdout>Set model to `Fable 5.1` and saved as your default for new sessions</local-command-stdout>
//
// The CLI saves the choice as the default for new sessions as well; that
// is its own behaviour and cannot be turned off from here.

var (
	modelSetRe  = regexp.MustCompile("^Set model to `?([^`\n]+?)`?(?: and saved|\\s*$|\n)")
	effortSetRe = regexp.MustCompile(`^Set effort level to ([A-Za-z]+)`)
	ansiRe      = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
)

// maxSwitchMessage bounds the CLI's own words passed on to the app.
const maxSwitchMessage = 200

// SwitchInput implements provider.SettingSwitcher.
func (Provider) SwitchInput(setting, value string) (string, error) {
	switch setting {
	case provider.SettingModel:
		if !provider.SafeArg(value) {
			return "", errors.New("bad model")
		}
		return "/model " + value, nil
	case provider.SettingEffort:
		if !provider.HasEffort(efforts, value) {
			return "", errors.New("bad effort")
		}
		return "/effort " + value, nil
	}
	return "", errors.New("unknown setting")
}

// SwitchResult implements provider.SettingSwitcher: the output of the
// first /model (or /effort) command among lines that was given value.
func (Provider) SwitchResult(setting, value string, lines [][]byte) (string, bool, error) {
	command, args := "<command-name>/"+setting+"</command-name>", "<command-args>"+value+"</command-args>"
	seen := false
	for _, line := range lines {
		text, ok := userText(line)
		if !ok {
			continue
		}
		if !seen {
			seen = strings.Contains(text, command) && strings.Contains(text, args)
			continue
		}
		out, stderr := "", false
		switch {
		case strings.Contains(text, "<local-command-stdout>"):
			out = rawTag(text, "local-command-stdout")
		case strings.Contains(text, "<local-command-stderr>"):
			out, stderr = rawTag(text, "local-command-stderr"), true
		default:
			continue
		}
		out = strings.TrimSpace(ansiRe.ReplaceAllString(out, ""))
		re := modelSetRe
		if setting == provider.SettingEffort {
			re = effortSetRe
		}
		if m := re.FindStringSubmatch(out); m != nil && !stderr {
			return strings.TrimSpace(m[1]), true, nil
		}
		// Anything else is the CLI saying why not, in its own words.
		msg := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
		if len(msg) > maxSwitchMessage {
			msg = msg[:maxSwitchMessage]
		}
		if msg == "" {
			msg = "the agent did not change the " + setting
		}
		return "", true, errors.New(msg)
	}
	return "", false, nil
}

// userText returns the text of a user record whose content is a string or
// a list of text blocks; ok is false for any other line.
func userText(line []byte) (string, bool) {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "user" || len(e.Message.Content) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return s, true
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", false
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
		}
	}
	return b.String(), b.Len() > 0
}
