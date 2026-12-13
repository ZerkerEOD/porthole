package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// transcriptLines writes lines as a transcript and returns its path.
func transcriptLines(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func promptLine(ts, text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"cwd":"/w","sessionId":"s","message":{"role":"user","content":%q}}`, ts, text)
}

func replyLine(ts string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":"m","role":"assistant","model":"claude-x","content":[{"type":"text","text":"done"}]}}`, ts)
}

// attachmentLine is one metadata line of about n bytes carrying a time, as
// the listings Claude Code writes after a compaction do.
func attachmentLine(ts string, n int) string {
	return fmt.Sprintf(`{"type":"attachment","timestamp":%q,"attachment":{"type":"skill_listing","content":%q}}`, ts, strings.Repeat("x", n))
}

func wantUpdated(t *testing.T, path, want string) {
	t.Helper()
	in, err := Summarize(path)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := time.Parse(time.RFC3339, want)
	if !in.UpdatedAt.Equal(w) {
		t.Errorf("UpdatedAt = %s, want %s", in.UpdatedAt.UTC().Format(time.RFC3339), want)
	}
}

// A session is dated by its last turn. What Claude Code appends when it
// compacts an idle session (a summary and then more listings than the tail
// that is read) is not work, and must not send the date back to the first
// minutes of the session either.
func TestSummarizeDatesASessionByItsLastTurn(t *testing.T) {
	const (
		start   = "2026-12-03T17:01:00Z"
		worked  = "2026-12-13T15:51:14Z"
		compact = "2026-12-13T16:46:40Z"
	)
	// A head of more than headBytes, so that head and tail are apart.
	head := []string{promptLine(start, "first prompt"), replyLine(start)}
	for i := 0; i < 6; i++ {
		head = append(head, attachmentLine(start, 40<<10))
	}
	lastTurn := []string{promptLine("2026-12-13T15:50:00Z", "go on"), replyLine(worked),
		fmt.Sprintf(`{"type":"system","subtype":"turn_duration","timestamp":%q}`, worked)}
	summary := fmt.Sprintf(`{"type":"user","isCompactSummary":true,"timestamp":%q,"message":{"role":"user","content":"This session is being continued"}}`, compact)
	var listings []string
	for i := 0; i < 5; i++ {
		listings = append(listings, attachmentLine(compact, 60<<10))
	}
	untimed := []string{`{"type":"last-prompt","lastPrompt":"go on"}`, `{"type":"mode","mode":"normal"}`}

	t.Run("the turn is in the tail", func(t *testing.T) {
		wantUpdated(t, transcriptLines(t, append(append([]string{}, head...), lastTurn...)...), worked)
	})
	t.Run("a compaction summary in the tail is not work", func(t *testing.T) {
		lines := append(append(append([]string{}, head...), lastTurn...), summary)
		wantUpdated(t, transcriptLines(t, lines...), worked)
	})
	t.Run("listings push the turn out of the tail", func(t *testing.T) {
		lines := append(append(append([]string{}, head...), lastTurn...), summary)
		lines = append(append(lines, listings...), untimed...)
		path := transcriptLines(t, lines...)
		// The file was touched long after the turn: its mtime is no answer.
		wantUpdated(t, path, worked)
	})
	t.Run("an over-long line does not end the search", func(t *testing.T) {
		long := fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%q}}`, "2026-12-13T15:52:00Z", strings.Repeat("i", workLineMax+10))
		lines := append(append(append([]string{}, head...), lastTurn...), long)
		lines = append(append(lines, replyLine("2026-12-13T15:53:00Z"), summary), listings...)
		wantUpdated(t, transcriptLines(t, lines...), "2026-12-13T15:53:00Z")
	})
	t.Run("nothing within reach falls back on the head", func(t *testing.T) {
		old := workWindows
		workWindows = []int64{64 << 10}
		t.Cleanup(func() { workWindows = old })
		lines := append(append(append([]string{}, head...), lastTurn...), summary)
		lines = append(append(lines, listings...), listings...)
		wantUpdated(t, transcriptLines(t, lines...), start)
	})
}

// A line that starts exactly where one window ends and the next begins is
// read by one of them, whichever way the boundary falls.
func TestLastWorkWindowsLoseNoLine(t *testing.T) {
	a, b := replyLine("2026-12-13T10:00:00Z"), attachmentLine("2026-12-13T11:00:00Z", 100)
	path := transcriptLines(t, attachmentLine("2026-12-13T09:00:00Z", 100), a, b)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	startA := int64(len(attachmentLine("2026-12-13T09:00:00Z", 100)) + 1)
	want, _ := time.Parse(time.RFC3339, "2026-12-13T10:00:00Z")
	for cut := startA - 3; cut <= startA+3; cut++ {
		got := lastWork(f, cut, st.Size())
		if got.IsZero() {
			got = lastWork(f, 0, cut)
		}
		if !got.Equal(want) {
			t.Errorf("windows split at %d (line starts at %d): got %v", cut, startA, got)
		}
	}
}
